package licensing

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/coldsmirk/vef-framework-go/config"
	"github.com/coldsmirk/vef-framework-go/internal/sqlmigration"
	"github.com/coldsmirk/vef-framework-go/orm"
	"github.com/coldsmirk/vef-framework-go/timex"
)

// record is a product's row in sys_license.
type record struct {
	orm.BaseModel `bun:"table:sys_license,alias:sl"`

	ID               string          `bun:"id,pk"`
	DeploymentID     string          `bun:"deployment_id"`
	Content          *string         `bun:"content"`
	ImportedAt       *timex.DateTime `bun:"imported_at"`
	ImportedBy       *string         `bun:"imported_by"`
	ObservedAtUnixMs int64           `bun:"observed_at_unix_ms"`
}

func (r *record) stored() stored {
	st := stored{}
	if r.Content != nil {
		st.content = *r.Content
	}

	if r.ImportedAt != nil {
		importedAt := time.Time(*r.ImportedAt)
		st.importedAt = &importedAt
	}

	if r.ObservedAtUnixMs > 0 {
		st.watermark = time.UnixMilli(r.ObservedAtUnixMs)
	}

	return st
}

// store reads and writes one product's row.
type store struct {
	db      orm.DB
	product string
}

// ensure returns the product's row, creating it with a fresh deployment ID the
// first time. Replicas booting together serialize on the migration lock, so
// exactly one ID is ever generated.
func (s *store) ensure(ctx context.Context, kind config.DBKind) (*record, error) {
	var rec *record

	err := sqlmigration.WithLock(ctx, s.db, kind, "license:"+s.product, func(ctx context.Context, db orm.DB) error {
		found, err := (&store{db: db, product: s.product}).load(ctx)
		if err != nil || found != nil {
			rec = found

			return err
		}

		rec = &record{ID: s.product, DeploymentID: uuid.NewString()}
		if _, err := db.NewInsert().Model(rec).Exec(ctx); err != nil {
			return fmt.Errorf("create %s row: %w", tableLicense, err)
		}

		return nil
	})

	return rec, err
}

// load returns the product's row, or nil when there is none yet.
func (s *store) load(ctx context.Context) (*record, error) {
	var rows []record
	if err := s.db.NewSelect().Model(&rows).Where(func(cb orm.ConditionBuilder) {
		cb.Equals("id", s.product)
	}).Limit(1).Scan(ctx); err != nil {
		return nil, fmt.Errorf("load %s row: %w", tableLicense, err)
	}

	if len(rows) == 0 {
		return nil, nil
	}

	return &rows[0], nil
}

func (s *store) saveContent(ctx context.Context, content, importedBy string, importedAt time.Time) error {
	_, err := s.db.NewUpdate().Model((*record)(nil)).
		Set("content", content).
		Set("imported_at", timex.DateTime(importedAt)).
		Set("imported_by", importedBy).
		Where(func(cb orm.ConditionBuilder) {
			cb.Equals("id", s.product)
		}).
		Exec(ctx)
	if err != nil {
		return fmt.Errorf("store license: %w", err)
	}

	return nil
}

// observe raises the clock watermark to now. It only ever moves forward, so a
// replica whose clock lags cannot pull it back.
func (s *store) observe(ctx context.Context, now time.Time) error {
	_, err := s.db.NewUpdate().Model((*record)(nil)).
		Set("observed_at_unix_ms", now.UnixMilli()).
		Where(func(cb orm.ConditionBuilder) {
			cb.Equals("id", s.product)
			cb.LessThan("observed_at_unix_ms", now.UnixMilli())
		}).
		Exec(ctx)
	if err != nil {
		return fmt.Errorf("record observed time: %w", err)
	}

	return nil
}
