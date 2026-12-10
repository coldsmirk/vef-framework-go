package storage

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/coldsmirk/vef-framework-go/approval"
	"github.com/coldsmirk/vef-framework-go/config"
	"github.com/coldsmirk/vef-framework-go/expression"
	"github.com/coldsmirk/vef-framework-go/internal/logx"
	"github.com/coldsmirk/vef-framework-go/internal/sqlmigration"
	"github.com/coldsmirk/vef-framework-go/lock"
	"github.com/coldsmirk/vef-framework-go/orm"
	"github.com/coldsmirk/vef-framework-go/result"
)

var logger = logx.Named("approval:storage")

const (
	// reprojectBatchSize is how many instances one reprojection transaction
	// locks and rewrites.
	reprojectBatchSize = 200
	// maxFailureSamples bounds the sample values a report keeps per key.
	maxFailureSamples = 10
)

// Projector maintains the projection tables of every table-storage flow. The
// tables hold each instance of the flow projected into the structure of one
// version (apv_form_storage.version_id); apv_instance.form_data stays the
// source of truth, so the tables can always be recomputed from it.
type Projector struct {
	db     orm.DB
	kind   config.DBKind
	engine expression.Engine
	locker lock.Locker

	mu     sync.Mutex
	chains map[string]*chain
}

// NewProjector creates a Projector for the primary data source's dialect.
func NewProjector(db orm.DB, kind config.DBKind, engine expression.Engine, locker lock.Locker) *Projector {
	return &Projector{db: db, kind: kind, engine: engine, locker: locker, chains: map[string]*chain{}}
}

// Report summarizes a reprojection: how many instances it wrote and which
// values could not be carried into their columns.
type Report struct {
	InstanceCount int                 `json:"instanceCount"`
	Failures      []ConversionFailure `json:"failures"`
}

// ConversionFailure counts the values of one field — or "<table>.<column>"
// — that did not fit, with a few samples.
type ConversionFailure struct {
	Key     string          `json:"key"`
	Count   int             `json:"count"`
	Samples []FailureSample `json:"samples,omitempty"`
}

// FailureSample is one value that did not fit, and the instance holding it.
type FailureSample struct {
	InstanceNo string `json:"instanceNo"`
	Value      any    `json:"value"`
}

// tally collects conversion failures by key.
type tally struct {
	failures map[string]*ConversionFailure
}

func newTally() *tally {
	return &tally{failures: map[string]*ConversionFailure{}}
}

// recorder returns the misfitFunc recording failures of one instance.
func (t *tally) recorder(instanceNo string) misfitFunc {
	return func(key string, value any) {
		failure := t.failures[key]
		if failure == nil {
			failure = &ConversionFailure{Key: key}
			t.failures[key] = failure
		}

		failure.Count++
		if len(failure.Samples) < maxFailureSamples {
			failure.Samples = append(failure.Samples, FailureSample{InstanceNo: instanceNo, Value: value})
		}
	}
}

func (t *tally) list() []ConversionFailure {
	list := make([]ConversionFailure, 0, len(t.failures))
	for _, failure := range t.failures {
		list = append(list, *failure)
	}

	slices.SortFunc(list, func(a, b ConversionFailure) int { return strings.Compare(a.Key, b.Key) })

	return list
}

// LoadStorage returns a flow's table-storage state; nil when the flow has no
// storage table name.
func LoadStorage(ctx context.Context, db orm.DB, flowID string) (*approval.FormStorage, error) {
	var storage approval.FormStorage
	if err := db.NewSelect().
		Model(&storage).
		Where(func(cb orm.ConditionBuilder) { cb.Equals("flow_id", flowID) }).
		Scan(ctx); err != nil {
		if result.IsRecordNotFound(err) {
			return nil, nil
		}

		return nil, fmt.Errorf("load form storage: %w", err)
	}

	return &storage, nil
}

// SaveTableName sets a flow's storage table name; an empty name clears it.
// The name is fixed once the flow's tables exist, unique across flows, and
// must not name a table the database already holds.
func (p *Projector) SaveTableName(ctx context.Context, db orm.DB, flowID, name string) error {
	storage, err := LoadStorage(ctx, db, flowID)
	if err != nil {
		return err
	}

	if storage != nil && storage.TableName == name {
		return nil
	}

	if storage != nil && storage.VersionID != nil {
		return approval.ErrFormTableNameLocked
	}

	if name == "" {
		if storage == nil {
			return nil
		}

		if _, err := db.NewDelete().Model(storage).WherePK().Exec(ctx); err != nil {
			return fmt.Errorf("clear form storage: %w", err)
		}

		return nil
	}

	if err := ValidateTableName(name); err != nil {
		return err
	}

	taken, err := db.NewSelect().
		Model((*approval.FormStorage)(nil)).
		Where(func(cb orm.ConditionBuilder) { cb.Equals("table_name", name) }).
		Exists(ctx)
	if err != nil {
		return fmt.Errorf("check form storage name: %w", err)
	}

	if !taken {
		if taken, err = sqlmigration.TableExists(ctx, db, p.kind, MainTableName(name)); err != nil {
			return fmt.Errorf("check form table: %w", err)
		}
	}

	if taken {
		return approval.ErrFormTableNameTaken
	}

	if storage == nil {
		storage = &approval.FormStorage{FlowID: flowID, TableName: name}
		if _, err := db.NewInsert().Model(storage).Exec(ctx); err != nil {
			return fmt.Errorf("insert form storage: %w", err)
		}

		return nil
	}

	storage.TableName = name
	if _, err := db.NewUpdate().Model(storage).Select("table_name").WherePK().Exec(ctx); err != nil {
		return fmt.Errorf("update form storage: %w", err)
	}

	return nil
}

// SyncInstanceProjection writes an instance's current form data into its
// flow's projection tables, inside the caller's transaction. A flow without
// tables is a no-op. A value that does not fit its column is written as NULL
// and logged: the original stays in form_data, and a rebuild restores it once
// the conversion is corrected.
func (p *Projector) SyncInstanceProjection(ctx context.Context, db orm.DB, instance *approval.Instance) error {
	storage, err := LoadStorage(ctx, db, instance.FlowID)
	if err != nil || storage == nil || storage.VersionID == nil {
		return err
	}

	c, err := p.chainFor(ctx, db, storage)
	if err != nil {
		return err
	}

	misfit := func(key string, _ any) {
		logger.Warnf("Form projection of instance %s: the value of %q does not fit its column and is written as NULL", instance.ID, key)
	}

	data, ok := c.project(ctx, instance.FlowVersionID, instance.FormData, misfit)
	if !ok {
		logger.Warnf("Form projection of instance %s skipped: version %s is newer than the projection tables", instance.ID, instance.FlowVersionID)

		return nil
	}

	return writeProjection(ctx, db, c.tables, []projected{{
		instanceID: instance.ID,
		versionID:  instance.FlowVersionID,
		data:       data,
		misfit:     misfit,
	}})
}

// Publish publishes a version under the flow's storage lock. It first aligns
// the flow's projection tables with the version — structure and, where the
// data moves, a full reprojection — outside any transaction, since DDL
// commits implicitly on MySQL; commit then runs the publish transaction. A
// failed alignment leaves the version a draft and is resumed by publishing
// again.
func (p *Projector) Publish(ctx context.Context, versionID string, commit func(context.Context) error) error {
	version, err := loadVersion(ctx, p.db, versionID)
	if err != nil {
		return err
	}

	return lock.WithLock(ctx, p.locker, lockName(version.FlowID), func(ctx context.Context) error {
		version, err := loadVersion(ctx, p.db, versionID)
		if err != nil {
			return err
		}

		if version.Status != approval.VersionDraft {
			return approval.ErrVersionNotDraft
		}

		flow, err := loadFlow(ctx, p.db, version.FlowID)
		if err != nil {
			return err
		}

		if version.StorageMode == approval.StorageTable {
			if err := checkBase(ctx, p.db, version); err != nil {
				return err
			}
		}

		if _, err := p.align(ctx, flow, version); err != nil {
			return err
		}

		return commit(ctx)
	})
}

// Rebuild drops a flow's projection tables and builds them again from every
// instance, projected into the published version. It recovers from an
// abandoned interrupted publish, from derivation rules changed by a framework
// upgrade, and from a corrected conversion rule.
func (p *Projector) Rebuild(ctx context.Context, flowID string) (*Report, error) {
	var report *Report

	err := lock.WithLock(ctx, p.locker, lockName(flowID), func(ctx context.Context) error {
		flow, err := loadFlow(ctx, p.db, flowID)
		if err != nil {
			return err
		}

		version, err := loadPublishedVersion(ctx, p.db, flowID)
		if err != nil {
			return err
		}

		if version == nil || version.StorageMode != approval.StorageTable {
			return approval.ErrFormTableNotApplicable
		}

		storage, err := LoadStorage(ctx, p.db, flowID)
		if err != nil {
			return err
		}

		if storage == nil {
			return approval.ErrFormTableNameRequired
		}

		target, err := buildTables(storage.TableName, flow.Name, version.FormFields)
		if err != nil {
			return err
		}

		if err := p.dropTables(ctx, flow, storage, target); err != nil {
			return err
		}

		if report, err = p.align(ctx, flow, version); err != nil {
			return err
		}

		return nil
	})

	return report, err
}

// align brings a flow's projection tables in line with a version: a JSON
// version drops them; a table version gets the version's structure and, when
// existing rows must change, a full reprojection. It answers the reprojection
// report, nil when none ran.
func (p *Projector) align(ctx context.Context, flow *approval.Flow, version *approval.FlowVersion) (*Report, error) {
	storage, err := LoadStorage(ctx, p.db, flow.ID)
	if err != nil {
		return nil, err
	}

	if version.StorageMode != approval.StorageTable {
		if storage == nil || storage.VersionID == nil {
			return nil, nil
		}

		return nil, p.dropTables(ctx, flow, storage, nil)
	}

	if storage == nil {
		return nil, approval.ErrFormTableNameRequired
	}

	desired, err := buildTables(storage.TableName, flow.Name, version.FormFields)
	if err != nil {
		return nil, err
	}

	current, err := p.mirroredTables(ctx, flow, storage)
	if err != nil {
		return nil, err
	}

	plan := planLayout(current, desired)
	stale := storage.IsStale || needsReprojection(storage, version, plan)

	if err := p.ddlScope(ctx, func(ctx context.Context, db orm.DB) error {
		if err := plan.execute(ctx, db, p.kind); err != nil {
			return err
		}

		return updateStorage(ctx, db, storage.ID, &version.ID, stale)
	}); err != nil {
		return nil, err
	}

	if !stale {
		return nil, nil
	}

	return p.reproject(ctx, flow.ID)
}

// needsReprojection reports whether moving the tables to version changes
// what existing rows hold: new tables, a recreated column, conversion rules,
// or tables that do not mirror the version the rules were written against.
// Adding or dropping fields, or relabeling them, changes no existing value.
func needsReprojection(storage *approval.FormStorage, version *approval.FlowVersion, plan layoutPlan) bool {
	if storage.VersionID == nil {
		return true
	}

	if *storage.VersionID == version.ID {
		return false
	}

	migration := version.FormMigration
	if migration == nil {
		return true
	}

	return plan.recreated || len(migration.Fields) > 0 || *storage.VersionID != migration.BaseVersionID
}

// reproject rewrites every instance of a flow into its tables, in batches
// that each lock their instance rows: an approval action writing the same
// instance waits, and whichever writes last works from the current form data.
func (p *Projector) reproject(ctx context.Context, flowID string) (*Report, error) {
	storage, err := LoadStorage(ctx, p.db, flowID)
	if err != nil {
		return nil, err
	}

	c, err := p.chainFor(ctx, p.db, storage)
	if err != nil {
		return nil, err
	}

	failures := newTally()
	report := &Report{}
	cursor := ""

	for {
		var instances []approval.Instance

		if err := p.db.RunInTx(ctx, func(ctx context.Context, tx orm.DB) error {
			if err := tx.NewSelect().
				Model(&instances).
				Select("id", "instance_no", "flow_version_id", "form_data").
				Where(func(cb orm.ConditionBuilder) {
					cb.Equals("flow_id", flowID)

					if cursor != "" {
						cb.GreaterThan("id", cursor)
					}
				}).
				OrderBy("id").
				Limit(reprojectBatchSize).
				ForUpdate().
				Scan(ctx); err != nil {
				return fmt.Errorf("load instances to reproject: %w", err)
			}

			items := make([]projected, 0, len(instances))

			for _, instance := range instances {
				misfit := failures.recorder(instance.InstanceNo)

				data, ok := c.project(ctx, instance.FlowVersionID, instance.FormData, misfit)
				if !ok {
					logger.Warnf("Form reprojection skipped instance %s: version %s is outside the projection chain", instance.ID, instance.FlowVersionID)

					continue
				}

				items = append(items, projected{instanceID: instance.ID, versionID: instance.FlowVersionID, data: data, misfit: misfit})
			}

			return writeProjection(ctx, tx, c.tables, items)
		}); err != nil {
			return nil, err
		}

		if len(instances) == 0 {
			break
		}

		report.InstanceCount += len(instances)
		cursor = instances[len(instances)-1].ID
	}

	if _, err := p.db.NewUpdate().
		Model((*approval.FormStorage)(nil)).
		Set("is_stale", false).
		Where(func(cb orm.ConditionBuilder) {
			cb.PKEquals(storage.ID).Equals("version_id", c.targetID)
		}).
		Exec(ctx); err != nil {
		return nil, fmt.Errorf("mark form storage current: %w", err)
	}

	report.Failures = failures.list()

	return report, nil
}

// dropTables drops a flow's projection tables — those of the mirrored
// version and any extra layout — and records that no table exists.
func (p *Projector) dropTables(ctx context.Context, flow *approval.Flow, storage *approval.FormStorage, extra []tableSpec) error {
	current, err := p.mirroredTables(ctx, flow, storage)
	if err != nil {
		return err
	}

	return p.ddlScope(ctx, func(ctx context.Context, db orm.DB) error {
		for _, table := range append(current, extra...) {
			if _, err := db.NewRaw(dropTableStatement(table.Name)).Exec(ctx); err != nil {
				return fmt.Errorf("drop projection table %q: %w", table.Name, err)
			}
		}

		return updateStorage(ctx, db, storage.ID, nil, false)
	})
}

// mirroredTables derives the tables as they stand: the layout of the
// mirrored version, nil when none exists.
func (p *Projector) mirroredTables(ctx context.Context, flow *approval.Flow, storage *approval.FormStorage) ([]tableSpec, error) {
	if storage.VersionID == nil {
		return nil, nil
	}

	mirrored, err := loadVersion(ctx, p.db, *storage.VersionID)
	if err != nil {
		return nil, err
	}

	return buildTables(storage.TableName, flow.Name, mirrored.FormFields)
}

// ddlScope runs DDL with the storage record it implies. PostgreSQL and SQLite
// run DDL transactionally, so both commit together; MySQL commits each DDL
// statement on its own, which the catalog checks in layoutPlan.execute let a
// retry resume.
func (p *Projector) ddlScope(ctx context.Context, fn func(context.Context, orm.DB) error) error {
	if p.kind == config.MySQL {
		return fn(ctx, p.db)
	}

	return p.db.RunInTx(ctx, fn)
}

// chainFor returns the conversion chain into the structure a flow's tables
// mirror, cached per flow until the mirrored version changes. Versions never
// change once deployed, so a cached chain cannot go stale on another node.
func (p *Projector) chainFor(ctx context.Context, db orm.DB, storage *approval.FormStorage) (*chain, error) {
	p.mu.Lock()
	cached := p.chains[storage.FlowID]
	p.mu.Unlock()

	if cached != nil && cached.targetID == *storage.VersionID && cached.tableName == storage.TableName {
		return cached, nil
	}

	target, err := loadVersion(ctx, db, *storage.VersionID)
	if err != nil {
		return nil, err
	}

	c, err := p.buildChain(ctx, db, target)
	if err != nil {
		return nil, err
	}

	if c.tables, err = buildTables(storage.TableName, "", target.FormFields); err != nil {
		return nil, err
	}

	c.tableName = storage.TableName

	p.mu.Lock()
	p.chains[storage.FlowID] = c
	p.mu.Unlock()

	return c, nil
}

// buildChain orders the flow's versions as they were published, the target
// last — after them when it is not published yet — and compiles each
// version's step.
func (p *Projector) buildChain(ctx context.Context, db orm.DB, target *approval.FlowVersion) (*chain, error) {
	var versions []approval.FlowVersion
	if err := db.NewSelect().
		Model(&versions).
		Select("id", "form_fields", "form_migration").
		Where(func(cb orm.ConditionBuilder) {
			cb.Equals("flow_id", target.FlowID).IsNotNull("published_at")
		}).
		OrderBy("published_at", "version").
		Scan(ctx); err != nil {
		return nil, fmt.Errorf("load published versions: %w", err)
	}

	ordered := make([]approval.FlowVersion, 0, len(versions)+1)

	for _, version := range versions {
		ordered = append(ordered, version)
		if version.ID == target.ID {
			break
		}
	}

	if len(ordered) == 0 || ordered[len(ordered)-1].ID != target.ID {
		ordered = append(ordered, *target)
	}

	c := &chain{
		targetID: target.ID,
		position: make(map[string]int, len(ordered)),
		steps:    make([]*step, len(ordered)),
	}

	for i, version := range ordered {
		s, err := compileStep(p.engine, version.FormFields, version.FormMigration)
		if err != nil {
			return nil, err
		}

		c.position[version.ID] = i
		c.steps[i] = s
	}

	return c, nil
}

// checkBase rejects publishing a table version whose conversion rules were
// written against a version other than the published one.
func checkBase(ctx context.Context, db orm.DB, version *approval.FlowVersion) error {
	if version.FormMigration == nil {
		return approval.ErrFormMigrationStale
	}

	published, err := loadPublishedVersion(ctx, db, version.FlowID)
	if err != nil {
		return err
	}

	publishedID := ""
	if published != nil {
		publishedID = published.ID
	}

	if publishedID != version.FormMigration.BaseVersionID {
		return approval.ErrFormMigrationStale
	}

	return nil
}

func updateStorage(ctx context.Context, db orm.DB, storageID string, versionID *string, stale bool) error {
	if _, err := db.NewUpdate().
		Model((*approval.FormStorage)(nil)).
		Set("version_id", versionID).
		Set("is_stale", stale).
		Where(func(cb orm.ConditionBuilder) { cb.PKEquals(storageID) }).
		Exec(ctx); err != nil {
		return fmt.Errorf("update form storage: %w", err)
	}

	return nil
}

func lockName(flowID string) string {
	return "approval:form_storage:" + flowID
}

func loadVersion(ctx context.Context, db orm.DB, versionID string) (*approval.FlowVersion, error) {
	var version approval.FlowVersion

	version.ID = versionID
	if err := db.NewSelect().Model(&version).WherePK().Scan(ctx); err != nil {
		if result.IsRecordNotFound(err) {
			return nil, approval.ErrVersionNotFound
		}

		return nil, fmt.Errorf("load flow version: %w", err)
	}

	return &version, nil
}

// loadPublishedVersion returns a flow's published version, nil when none is.
func loadPublishedVersion(ctx context.Context, db orm.DB, flowID string) (*approval.FlowVersion, error) {
	var version approval.FlowVersion
	if err := db.NewSelect().
		Model(&version).
		Where(func(cb orm.ConditionBuilder) {
			cb.Equals("flow_id", flowID).Equals("status", approval.VersionPublished)
		}).
		Scan(ctx); err != nil {
		if result.IsRecordNotFound(err) {
			return nil, nil
		}

		return nil, fmt.Errorf("load published version: %w", err)
	}

	return &version, nil
}

func loadFlow(ctx context.Context, db orm.DB, flowID string) (*approval.Flow, error) {
	var flow approval.Flow

	flow.ID = flowID
	if err := db.NewSelect().Model(&flow).Select("id", "name").WherePK().Scan(ctx); err != nil {
		if result.IsRecordNotFound(err) {
			return nil, approval.ErrFlowNotFound
		}

		return nil, fmt.Errorf("load flow: %w", err)
	}

	return &flow, nil
}
