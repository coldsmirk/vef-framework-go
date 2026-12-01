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

// Update provides a fluent interface for building update endpoints.
// Loads existing model, merges changes, and supports pre/post processing hooks.
type Update[TModel, TParams any] interface {
	api.OperationsProvider
	Builder[Update[TModel, TParams]]

	// WithPreUpdate registers a processor that is called before the model is updated in the database.
	WithPreUpdate(processor PreUpdateProcessor[TModel, TParams]) Update[TModel, TParams]
	// WithPostUpdate registers a processor that is called after the model is updated within the same transaction.
	WithPostUpdate(processor PostUpdateProcessor[TModel, TParams]) Update[TModel, TParams]
	// DisableDataPerm disables automatic data permission filtering for update queries.
	DisableDataPerm() Update[TModel, TParams]
}

type updateOperation[TModel, TParams any] struct {
	Builder[Update[TModel, TParams]]

	preUpdate        PreUpdateProcessor[TModel, TParams]
	postUpdate       PostUpdateProcessor[TModel, TParams]
	dataPermDisabled bool
}

func (u *updateOperation[TModel, TParams]) Provide() []api.OperationSpec {
	return []api.OperationSpec{u.Build(u.update)}
}

func (u *updateOperation[TModel, TParams]) WithPreUpdate(processor PreUpdateProcessor[TModel, TParams]) Update[TModel, TParams] {
	u.preUpdate = processor

	return u
}

func (u *updateOperation[TModel, TParams]) WithPostUpdate(processor PostUpdateProcessor[TModel, TParams]) Update[TModel, TParams] {
	u.postUpdate = processor

	return u
}

func (u *updateOperation[TModel, TParams]) DisableDataPerm() Update[TModel, TParams] {
	u.dataPermDisabled = true

	return u
}

func (u *updateOperation[TModel, TParams]) update(db orm.DB, files storage.Files) (func(ctx fiber.Ctx, db orm.DB, params TParams, rawParams api.Params) error, error) {
	pks, err := requirePKFields[TModel](db)
	if err != nil {
		return nil, err
	}

	typedFiles := storage.NewFilesFor[TModel](files)

	merger, err := newUpdateMerger[TModel, TParams]()
	if err != nil {
		return nil, err
	}

	return func(ctx fiber.Ctx, db orm.DB, params TParams, rawParams api.Params) error {
		var (
			oldModel   TModel
			model      TModel
			modelValue = reflect.ValueOf(&model).Elem()
		)

		if err := copier.Copy(&params, &model); err != nil {
			return err
		}

		present, err := merger.prepareModel(rawParams, &model)
		if err != nil {
			return err
		}

		for _, pk := range pks {
			pkValue, err := pk.Value(modelValue)
			if err != nil {
				return err
			}

			if reflect.ValueOf(pkValue).IsZero() {
				return ErrPrimaryKeyRequired(pk.Name)
			}
		}

		if err := loadExistingByPK(ctx, db, &model, &oldModel, u.dataPermDisabled); err != nil {
			return err
		}

		return db.RunInTx(ctx.Context(), func(txCtx context.Context, tx orm.DB) error {
			// Snapshot the DB-resident state before any mutation so file diffs and
			// PostUpdate hooks observe the true pre-update record.
			snapshot := oldModel

			var beforeHook TModel
			if err := snapshotBeforeHook(&model, &beforeHook); err != nil {
				return err
			}

			query := tx.NewUpdate().Model(&oldModel)
			if u.preUpdate != nil {
				if err := u.preUpdate(&oldModel, &model, &params, query, ctx, tx); err != nil {
					return err
				}
			}

			merger.merge(&oldModel, &model, &beforeHook, present)

			if err := typedFiles.OnUpdate(txCtx, tx, contextx.Principal(txCtx), &snapshot, &oldModel); err != nil {
				return err
			}

			if _, err := query.WherePK().Exec(txCtx); err != nil {
				return err
			}

			if u.postUpdate != nil {
				if err := u.postUpdate(&snapshot, &oldModel, &params, ctx, tx); err != nil {
					return err
				}
			}

			return result.Ok(result.WithMessage(i18n.T(MessageUpdated))).Response(ctx)
		})
	}, nil
}
