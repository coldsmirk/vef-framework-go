package exec

import (
	"context"

	"github.com/coldsmirk/vef-framework-go/integration"
	"github.com/coldsmirk/vef-framework-go/internal/integration/definition"
	"github.com/coldsmirk/vef-framework-go/orm"
)

// tableCodeMapLoader is the default CodeMapLoader, backed by the itg_code_map
// table. One bidirectional row answers both directions, so direction is
// ignored; only enabled rows are visible, and a disabled row fails identically
// to an absent one.
type tableCodeMapLoader struct {
	db orm.DB
}

// NewTableCodeMapLoader builds the table-backed code map loader. Replace it
// with vef.ProvideIntegrationCodeMapLoader when a host keeps its own
// translation tables.
func NewTableCodeMapLoader(db orm.DB) integration.CodeMapLoader {
	return &tableCodeMapLoader{db: db}
}

func (l *tableCodeMapLoader) Load(ctx context.Context, system *integration.System, codeSet string, _ integration.CodeMapDirection) (*integration.CodeMap, error) {
	if system == nil {
		return nil, integration.ErrMissingCodeMap(codeSet)
	}

	return definition.FindOne[integration.CodeMap](ctx, l.db, integration.ErrMissingCodeMap(codeSet),
		func(cb orm.ConditionBuilder) {
			cb.Equals("system_id", system.ID).
				Equals("code_set", codeSet).
				Equals("is_enabled", true)
		})
}
