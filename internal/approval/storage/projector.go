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
	"github.com/coldsmirk/vef-framework-go/lock"
	"github.com/coldsmirk/vef-framework-go/orm"
	"github.com/coldsmirk/vef-framework-go/result"
)

var logger = logx.Named("approval:storage")

const (
	// reprojectBatchSize is how many instances one reprojection transaction
	// locks and rewrites.
	reprojectBatchSize = 200
	// previewBatchSize is how many instances a preview reads at a time.
	previewBatchSize = 500
	// maxFailureSamples bounds the sample values a report keeps per key.
	maxFailureSamples = 10
)

// Projector maintains the projection tables of every flow that has table
// storage (approval.FormStorage). The tables hold each instance of the flow
// projected into the structure of one version (apv_form_storage.version_id);
// apv_instance.form_data stays the source of truth, so the tables can always
// be recomputed from it.
type Projector struct {
	db     orm.DB
	kind   config.DBKind
	engine expression.Engine
	locker lock.Locker

	mu      sync.Mutex
	mirrors map[string]*mirror
}

// NewProjector creates a Projector for the primary data source's dialect.
func NewProjector(db orm.DB, kind config.DBKind, engine expression.Engine, locker lock.Locker) *Projector {
	return &Projector{db: db, kind: kind, engine: engine, locker: locker, mirrors: map[string]*mirror{}}
}

// Report summarizes a reprojection: how many instances it wrote and which
// values could not be carried into their columns.
type Report struct {
	InstanceCount int                 `json:"instanceCount"`
	Failures      []ConversionFailure `json:"failures"`
}

// newReport is the report of a projection that wrote nothing; its lists are
// empty rather than nil, since clients iterate them as they are.
func newReport() *Report {
	return &Report{Failures: []ConversionFailure{}}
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

// LoadStorage returns a flow's table storage; nil when the flow has none.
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

	m, err := p.mirrorOf(ctx, db, storage)
	if err != nil {
		return err
	}

	misfit := func(key string, _ any) {
		logger.Warnf("Form projection of instance %s: the value of %q does not fit its column and is written as NULL", instance.ID, key)
	}

	data, ok := m.project(ctx, instance.FlowVersionID, instance.FormData, misfit)
	if !ok {
		logger.Warnf("Form projection of instance %s skipped: version %s is newer than the projection tables", instance.ID, instance.FlowVersionID)

		return nil
	}

	return writeProjection(ctx, db, m.tables, []projected{{
		instanceID: instance.ID,
		versionID:  instance.FlowVersionID,
		data:       data,
		misfit:     misfit,
	}})
}

// Publish publishes a version under the flow's storage lock. For a flow with
// table storage it first aligns the projection tables with the version —
// structure and, where the data moves, a full reprojection — outside any
// transaction, since DDL commits implicitly on MySQL; commit then runs the
// publish transaction. A failed alignment leaves the version a draft and is
// resumed by publishing again.
func (p *Projector) Publish(ctx context.Context, versionID string, commit func(context.Context) error) error {
	version, err := loadVersion(ctx, p.db, versionID)
	if err != nil {
		return err
	}

	return p.withFlowLock(ctx, version.FlowID, func(ctx context.Context) error {
		version, err := loadVersion(ctx, p.db, versionID)
		if err != nil {
			return err
		}

		if version.Status != approval.VersionDraft {
			return approval.ErrVersionNotDraft
		}

		storage, err := LoadStorage(ctx, p.db, version.FlowID)
		if err != nil {
			return err
		}

		if err := checkBase(ctx, p.db, storage, version); err != nil {
			return err
		}

		if storage != nil {
			flow, err := loadFlow(ctx, p.db, version.FlowID)
			if err != nil {
				return err
			}

			if _, err := p.align(ctx, flow, storage, version); err != nil {
				return err
			}
		}

		return commit(ctx)
	})
}

// align brings a flow's projection tables in line with a version: they get
// the version's structure and, when existing rows must change, a full
// reprojection. It answers the reprojection report, nil when none ran.
func (p *Projector) align(
	ctx context.Context,
	flow *approval.Flow,
	storage *approval.FormStorage,
	version *approval.FlowVersion,
) (*Report, error) {
	c, err := p.buildChain(ctx, p.db, storage.TableName, version)
	if err != nil {
		return nil, err
	}

	desired, err := c.layout(flow.Name, currentLayout)
	if err != nil {
		return nil, err
	}

	current, err := p.mirroredTables(ctx, storage)
	if err != nil {
		return nil, err
	}

	plan := planLayout(current, desired)
	stale := storage.IsStale || needsReprojection(storage, version, plan)

	if err := p.ddlScope(ctx, func(ctx context.Context, db orm.DB) error {
		if err := plan.execute(ctx, db, p.kind); err != nil {
			return err
		}

		return recordMirror(ctx, db, storage, &version.ID, stale)
	}); err != nil {
		return nil, err
	}

	if !stale {
		return nil, nil
	}

	return p.reproject(ctx, storage)
}

// needsReprojection reports whether moving the tables to version changes
// what existing rows hold: new tables, tables built by earlier derivation
// rules, a recreated column, conversion rules, or tables that do not mirror
// the version the rules were written against. Adding, retiring, restoring,
// dropping or relabeling fields changes no value that stays.
func needsReprojection(storage *approval.FormStorage, version *approval.FlowVersion, plan layoutPlan) bool {
	if storage.VersionID == nil || storage.LayoutRevision != currentLayout {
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
func (p *Projector) reproject(ctx context.Context, storage *approval.FormStorage) (*Report, error) {
	m, err := p.mirrorOf(ctx, p.db, storage)
	if err != nil {
		return nil, err
	}

	failures := newTally()
	report := newReport()
	cursor := ""

	for {
		var instances []approval.Instance

		if err := p.db.RunInTx(ctx, func(ctx context.Context, tx orm.DB) error {
			var err error
			if instances, err = nextInstances(ctx, tx, storage.FlowID, cursor, reprojectBatchSize, func(q orm.SelectQuery) {
				q.ForUpdate()
			}); err != nil {
				return err
			}

			return writeProjection(ctx, tx, m.tables, m.projectAll(ctx, instances, failures))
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
			cb.PKEquals(storage.ID).Equals("version_id", m.targetID)
		}).
		Exec(ctx); err != nil {
		return nil, fmt.Errorf("mark form storage current: %w", err)
	}

	report.Failures = failures.list()

	return report, nil
}

// scanInstances hands every instance of a flow to visit, a batch at a time,
// without locking them.
func (p *Projector) scanInstances(ctx context.Context, flowID string, visit func([]approval.Instance)) error {
	cursor := ""

	for {
		instances, err := nextInstances(ctx, p.db, flowID, cursor, previewBatchSize)
		if err != nil || len(instances) == 0 {
			return err
		}

		visit(instances)

		cursor = instances[len(instances)-1].ID
	}
}

// nextInstances loads what projecting takes of a flow's instances after the
// cursor, in id order.
func nextInstances(
	ctx context.Context,
	db orm.DB,
	flowID, cursor string,
	limit int,
	apply ...orm.ApplyFunc[orm.SelectQuery],
) ([]approval.Instance, error) {
	var instances []approval.Instance
	if err := db.NewSelect().
		Model(&instances).
		Select("id", "instance_no", "flow_version_id", "form_data").
		Where(func(cb orm.ConditionBuilder) {
			cb.Equals("flow_id", flowID)

			if cursor != "" {
				cb.GreaterThan("id", cursor)
			}
		}).
		OrderBy("id").
		Limit(limit).
		Apply(apply...).
		Scan(ctx); err != nil {
		return nil, fmt.Errorf("load instances to project: %w", err)
	}

	return instances, nil
}

// mirroredTables derives the tables as they stand, nil when none is built.
func (p *Projector) mirroredTables(ctx context.Context, storage *approval.FormStorage) ([]tableSpec, error) {
	if storage.VersionID == nil {
		return nil, nil
	}

	m, err := p.mirrorOf(ctx, p.db, storage)
	if err != nil {
		return nil, err
	}

	return m.tables, nil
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

// mirrorOf returns the conversion chain into the structure a flow's tables
// mirror, cached per flow until the tables change. Versions never change once
// deployed, so a cached mirror cannot go stale on another node.
func (p *Projector) mirrorOf(ctx context.Context, db orm.DB, storage *approval.FormStorage) (*mirror, error) {
	p.mu.Lock()
	cached := p.mirrors[storage.FlowID]
	p.mu.Unlock()

	if cached != nil && cached.isOf(storage) {
		return cached, nil
	}

	target, err := loadVersion(ctx, db, *storage.VersionID)
	if err != nil {
		return nil, err
	}

	c, err := p.buildChain(ctx, db, storage.TableName, target)
	if err != nil {
		return nil, err
	}

	tables, err := c.layout("", storage.LayoutRevision)
	if err != nil {
		return nil, err
	}

	m := &mirror{chain: c, revision: storage.LayoutRevision, tables: tables}

	p.mu.Lock()
	p.mirrors[storage.FlowID] = m
	p.mu.Unlock()

	return m, nil
}

// buildChain orders the flow's versions as they were published, the target
// last — after them when it is not published yet — and derives each version's
// structure and step from the one before.
func (p *Projector) buildChain(ctx context.Context, db orm.DB, tableName string, target *approval.FlowVersion) (*chain, error) {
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
		tableName:  tableName,
		targetID:   target.ID,
		formFields: target.FormFields,
		position:   make(map[string]int, len(ordered)),
		steps:      make([]*step, len(ordered)),
	}

	var structure []projectedField

	for i, version := range ordered {
		structure = succeed(tableName, structure, version.FormFields, version.FormMigration)

		s, err := compileStep(p.engine, structure, version.FormMigration)
		if err != nil {
			return nil, err
		}

		c.position[version.ID] = i
		c.steps[i] = s
	}

	return c, nil
}

// checkBase rejects publishing a version whose conversion rules were written
// against a version other than the published one — even while its flow has no
// table storage, which turned on later converts through those rules — and,
// for a flow that has it, a version saved without any.
func checkBase(ctx context.Context, db orm.DB, storage *approval.FormStorage, version *approval.FlowVersion) error {
	if version.FormMigration == nil {
		if storage != nil {
			return approval.ErrFormMigrationStale
		}

		return nil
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

// recordMirror records which version's structure a flow's tables have — nil
// for no tables — by the current derivation rules, and whether rows are left
// to project into it.
func recordMirror(ctx context.Context, db orm.DB, storage *approval.FormStorage, versionID *string, stale bool) error {
	storage.VersionID, storage.LayoutRevision, storage.IsStale = versionID, currentLayout, stale

	if _, err := db.NewUpdate().Model(storage).Select("version_id", "layout_revision", "is_stale").WherePK().Exec(ctx); err != nil {
		return fmt.Errorf("update form storage: %w", err)
	}

	return nil
}

// withFlowLock runs fn as the only operation changing a flow's projection
// tables: a publish, a rebuild, or table storage turned on or off.
func (p *Projector) withFlowLock(ctx context.Context, flowID string, fn func(context.Context) error) error {
	return lock.WithLock(ctx, p.locker, "approval:form_storage:"+flowID, fn)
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

func loadFlow(ctx context.Context, db orm.DB, flowID string, apply ...orm.ApplyFunc[orm.SelectQuery]) (*approval.Flow, error) {
	var flow approval.Flow

	flow.ID = flowID
	if err := db.NewSelect().Model(&flow).Select("id", "name", "business_kind").WherePK().Apply(apply...).Scan(ctx); err != nil {
		if result.IsRecordNotFound(err) {
			return nil, approval.ErrFlowNotFound
		}

		return nil, fmt.Errorf("load flow: %w", err)
	}

	return &flow, nil
}
