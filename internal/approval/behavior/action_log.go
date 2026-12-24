package behavior

import (
	"context"
	"fmt"

	"github.com/coldsmirk/vef-framework-go/approval"
	"github.com/coldsmirk/vef-framework-go/contextx"
	"github.com/coldsmirk/vef-framework-go/internal/cqrs"
	"github.com/coldsmirk/vef-framework-go/orm"
)

// ActionLogCollector is the request-scoped buffer for approval ActionLog
// entries. Alias of Collector[*approval.ActionLog] for call-site clarity.
type ActionLogCollector = Collector[*approval.ActionLog]

// NewActionLogBehavior buffers ActionLog entries produced by a command
// handler and inserts them in a single batch after the handler succeeds.
// Failed handlers short-circuit so audit rows never describe a non-event.
//
// Order positions the behavior between Transaction (outermost) and
// EventPublish (innermost). Because each collector flushes after the wrapped
// handler returns, EventPublish (inner) flushes first and these audit rows
// persist AFTER the events publish — all inside the same Transaction tx, so
// the commit is still atomic.
func NewActionLogBehavior(db orm.DB) cqrs.Behavior {
	return &collectorBehavior[*approval.ActionLog]{
		order: 100,
		name:  "action log",
		flush: func(ctx context.Context, entries []*approval.ActionLog) error {
			tx := contextx.DB(ctx, db)
			_, err := tx.NewInsert().Model(&entries).Exec(ctx)

			return err
		},
	}
}

// ActionLogCollectorFromContext returns the request-scoped collector or a
// detached no-op collector (with a warning) when called outside the CQRS
// pipeline.
func ActionLogCollectorFromContext(ctx context.Context) *ActionLogCollector {
	return collectorFromContextOrWarn[*approval.ActionLog](ctx, "ActionLogCollector", "ActionLogBehavior")
}

// RecordActionLogs is the entry point for action logs written by code that
// also runs outside the CQRS pipeline, the counterpart of EmitEvents. Inside
// the pipeline it appends to the request-scoped collector; outside it (the
// timeout scanner driving the engine) it inserts into the caller's
// transaction. The detail views read who or what decided a node from these
// rows, so a system decision must leave one on either path. Like EmitEvents,
// it is called at the moment the action occurs, which keeps the rows in
// occurrence order.
func RecordActionLogs(ctx context.Context, db orm.DB, entries ...*approval.ActionLog) error {
	if len(entries) == 0 {
		return nil
	}

	if collector, ok := TryCollectorFromContext[*approval.ActionLog](ctx); ok {
		collector.Add(entries...)

		return nil
	}

	if _, err := db.NewInsert().Model(&entries).Exec(ctx); err != nil {
		return fmt.Errorf("insert action logs: %w", err)
	}

	return nil
}
