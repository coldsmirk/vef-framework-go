package storage

import (
	"go.uber.org/fx"

	"github.com/coldsmirk/vef-framework-go/config"
	"github.com/coldsmirk/vef-framework-go/expression"
	"github.com/coldsmirk/vef-framework-go/lock"
	"github.com/coldsmirk/vef-framework-go/orm"
)

// Module provides the Projector, bound to the primary data source's dialect —
// the dialect the approval migrations target.
var Module = fx.Module(
	"vef:approval:storage",

	fx.Provide(newProjector),
)

func newProjector(db orm.DB, dataSources *config.DataSourcesConfig, engine expression.Engine, locker lock.Locker) *Projector {
	return NewProjector(db, dataSources.Primary().Kind, engine, locker)
}
