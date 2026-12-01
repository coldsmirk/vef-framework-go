package crud

import (
	"context"
	"reflect"

	"github.com/gofiber/fiber/v3"

	"github.com/coldsmirk/vef-framework-go/api"
	"github.com/coldsmirk/vef-framework-go/contextx"
	"github.com/coldsmirk/vef-framework-go/copier"
	"github.com/coldsmirk/vef-framework-go/i18n"
	"github.com/coldsmirk/vef-framework-go/orm"
	"github.com/coldsmirk/vef-framework-go/result"
	"github.com/coldsmirk/vef-framework-go/storage"
)

// UpdateMany provides a fluent interface for building batch update endpoints.
// Updates multiple models atomically with validation, merge, and pre/post hooks.
type UpdateMany[TModel, TParams any] interface {
	api.OperationsProvider
	Builder[UpdateMany[TModel, TParams]]

	// WithPreUpdateMany registers a processor that is called before the models are updated in the database.
	WithPreUpdateMany(processor PreUpdateManyProcessor[TModel, TParams]) UpdateMany[TModel, TParams]
	// WithPostUpdateMany registers a processor that is called after the models are updated within the same transaction.
	WithPostUpdateMany(processor PostUpdateManyProcessor[TModel, TParams]) UpdateMany[TModel, TParams]
	// DisableDataPerm disables automatic data permission filtering for batch update queries.
	DisableDataPerm() UpdateMany[TModel, TParams]
}

type updateManyOperation[TModel, TParams any] struct {
	Builder[UpdateMany[TModel, TParams]]

	preUpdateMany    PreUpdateManyProcessor[TModel, TParams]
	postUpdateMany   PostUpdateManyProcessor[TModel, TParams]
	dataPermDisabled bool
}

func (u *updateManyOperation[TModel, TParams]) Provide() []api.OperationSpec {
	return []api.OperationSpec{u.Build(u.updateMany)}
}

func (u *updateManyOperation[TModel, TParams]) WithPreUpdateMany(processor PreUpdateManyProcessor[TModel, TParams]) UpdateMany[TModel, TParams] {
	u.preUpdateMany = processor

	return u
}

func (u *updateManyOperation[TModel, TParams]) WithPostUpdateMany(processor PostUpdateManyProcessor[TModel, TParams]) UpdateMany[TModel, TParams] {
	u.postUpdateMany = processor

	return u
}

func (u *updateManyOperation[TModel, TParams]) DisableDataPerm() UpdateMany[TModel, TParams] {
	u.dataPermDisabled = true

	return u
}

func (u *updateManyOperation[TModel, TParams]) updateMany(db orm.DB, files storage.Files) (func(ctx fiber.Ctx, db orm.DB, params UpdateManyParams[TParams], rawParams api.Params) error, error) {
	pks, err := requirePKFields[TModel](db)
	if err != nil {
		return nil, err
	}

	typedFiles := storage.NewFilesFor[TModel](files)

	merger, err := newUpdateMerger[TModel, TParams]()
	if err != nil {
		return nil, err
	}

	return func(ctx fiber.Ctx, db orm.DB, params UpdateManyParams[TParams], rawParams api.Params) error {
		if len(params.List) == 0 {
			return result.Ok().Response(ctx)
		}

		rawItems := extractRawParamList(rawParams, len(params.List))
		oldModels := make([]TModel, len(params.List))
		models := make([]TModel, len(params.List))
		presentList := make([][]bool, len(params.List))

		for i := range params.List {
			if err := copier.Copy(&params.List[i], &models[i]); err != nil {
				return err
			}

			present, err := merger.prepareModel(rawItems[i], &models[i])
			if err != nil {
				return err
			}

			presentList[i] = present

			modelValue := reflect.ValueOf(&models[i]).Elem()
			for _, pk := range pks {
				pkValue, err := pk.Value(modelValue)
				if err != nil {
					return err
				}

				if reflect.ValueOf(pkValue).IsZero() {
					return ErrPrimaryKeyRequired(pk.Name)
				}
			}

			if err := loadExistingByPK(ctx, db, &models[i], &oldModels[i], u.dataPermDisabled); err != nil {
				return err
			}
		}

		return db.RunInTx(ctx.Context(), func(txCtx context.Context, tx orm.DB) error {
			// Snapshot DB-resident state per row before any merge so file diffs
			// and PostUpdateMany hooks observe the true pre-update records.
			snapshots := make([]TModel, len(oldModels))
			copy(snapshots, oldModels)

			beforeHooks := make([]TModel, len(models))
			for i := range models {
				if err := snapshotBeforeHook(&models[i], &beforeHooks[i]); err != nil {
					return err
				}
			}

			query := tx.NewUpdate().Model(&oldModels)

			if u.preUpdateMany != nil {
				if err := u.preUpdateMany(oldModels, models, params.List, query, ctx, tx); err != nil {
					return err
				}
			}

			for i := range models {
				merger.merge(&oldModels[i], &models[i], &beforeHooks[i], presentList[i])
			}

			principal := contextx.Principal(txCtx)

			for i := range oldModels {
				if err := typedFiles.OnUpdate(txCtx, tx, principal, &snapshots[i], &oldModels[i]); err != nil {
					return err
				}
			}

			if _, err := query.Bulk().Exec(txCtx); err != nil {
				return err
			}

			if u.postUpdateMany != nil {
				if err := u.postUpdateMany(snapshots, oldModels, params.List, ctx, tx); err != nil {
					return err
				}
			}

			return result.Ok(result.WithMessage(i18n.T(MessageUpdated))).Response(ctx)
		})
	}, nil
}
