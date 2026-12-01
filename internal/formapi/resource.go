package formapi

import (
	"reflect"

	"github.com/gofiber/fiber/v3"

	"github.com/coldsmirk/vef-framework-go/api"
	"github.com/coldsmirk/vef-framework-go/crud"
	"github.com/coldsmirk/vef-framework-go/formapi"
	"github.com/coldsmirk/vef-framework-go/orm"
	"github.com/coldsmirk/vef-framework-go/page"
	"github.com/coldsmirk/vef-framework-go/result"
	"github.com/coldsmirk/vef-framework-go/sortx"
)

const (
	permissionQuery  = "sys.form_api.query"
	permissionManage = "sys.form_api.manage"
)

// EntrySearch filters sys/form_api.find_page via Request.Meta.
type EntrySearch struct {
	crud.Sortable

	Keyword   string `json:"keyword" search:"contains,column=label|resource|action"`
	GroupName string `json:"groupName" search:"eq,column=group_name"`
	IsEnabled *bool  `json:"isEnabled" search:"eq,column=is_enabled"`
}

// SaveParams carries create and update inputs for sys/form_api entries.
type SaveParams struct {
	api.P

	ID          string                 `json:"id"`
	Resource    string                 `json:"resource" validate:"required"`
	Action      string                 `json:"action" validate:"required"`
	Version     string                 `json:"version"`
	Label       string                 `json:"label" validate:"required"`
	Description string                 `json:"description"`
	GroupName   string                 `json:"groupName"`
	SortOrder   int                    `json:"sortOrder"`
	Mapping     *formapi.OptionMapping `json:"mapping"`
	Params      []ParamConfig          `json:"params"`
	IsEnabled   *bool                  `json:"isEnabled"`
}

// CandidateSearch filters sys/form_api.find_candidates via Request.Meta.
type CandidateSearch struct {
	api.M

	Keyword string `json:"keyword"`
}

// DescribeOperationParams identifies one registered operation for sys/form_api.describe_operation.
type DescribeOperationParams struct {
	api.P

	Resource string `json:"resource" validate:"required"`
	Action   string `json:"action" validate:"required"`
	Version  string `json:"version"`
}

// ToggleEnabledParams toggles whether a sys/form_api entry is enabled.
type ToggleEnabledParams struct {
	api.P

	ID        string `json:"id" validate:"required"`
	IsEnabled bool   `json:"isEnabled"`
}

// Resource exposes the sys/form_api management, inspection, and designer catalog endpoints.
type Resource struct {
	api.Resource

	crud.FindPage[Entry, EntrySearch]
	crud.Create[Entry, SaveParams]
	crud.Update[Entry, SaveParams]
	crud.Delete[Entry]

	svc *service
}

func newResource(svc *service) api.Resource {
	r := &Resource{
		svc: svc,
		FindPage: crud.NewFindPage[Entry, EntrySearch]().
			RequiredPermission(permissionQuery).
			WithDefaultSort(
				&sortx.OrderSpec{Column: "group_name", Direction: sortx.OrderAsc},
				&sortx.OrderSpec{Column: "sort_order", Direction: sortx.OrderAsc},
				&sortx.OrderSpec{Column: "label", Direction: sortx.OrderAsc},
			).
			WithProcessor(func(models []Entry, _ EntrySearch, _ fiber.Ctx) any {
				return svc.enrichEntries(models)
			}).
			Result(reflect.TypeFor[page.Page[EntryListItem]]()),
		Create: crud.NewCreate[Entry, SaveParams]().
			RequiredPermission(permissionManage).
			EnableAudit().
			WithPreCreate(func(model *Entry, params *SaveParams, _ orm.InsertQuery, ctx fiber.Ctx, tx orm.DB) error {
				if params.IsEnabled == nil {
					model.IsEnabled = true
				} else {
					model.IsEnabled = *params.IsEnabled
				}

				return svc.validateForSave(ctx.Context(), tx, model, "")
			}),
		Update: crud.NewUpdate[Entry, SaveParams]().
			RequiredPermission(permissionManage).
			EnableAudit().
			WithPreUpdate(func(oldModel, model *Entry, _ *SaveParams, _ orm.UpdateQuery, ctx fiber.Ctx, tx orm.DB) error {
				if model.Version == "" {
					model.Version = oldModel.Version
				}

				return svc.validateForSave(ctx.Context(), tx, model, oldModel.ID)
			}),
		Delete: crud.NewDelete[Entry]().
			RequiredPermission(permissionManage).
			EnableAudit(),
	}

	r.Resource = api.NewRPCResource(
		"sys/form_api",
		api.WithOperations(
			api.OperationSpec{
				Action:             "find_candidates",
				RequiredPermission: permissionManage,
				ReadOnly:           true,
				Result:             reflect.TypeFor[page.Page[CandidateOperation]](),
			},
			api.OperationSpec{
				Action:             "describe_operation",
				RequiredPermission: permissionManage,
				ReadOnly:           true,
				Result:             reflect.TypeFor[OperationDescription](),
			},
			api.OperationSpec{
				Action:             "find_catalog",
				RequiredPermission: permissionQuery,
				ReadOnly:           true,
				Result:             reflect.TypeFor[[]CatalogAPI](),
			},
			api.OperationSpec{
				Action:             "toggle_enabled",
				RequiredPermission: permissionManage,
				EnableAudit:        true,
			},
		),
	)

	return r
}

// FindCandidates lists uncataloged read-only RPC operations with keyword search and pagination.
func (r *Resource) FindCandidates(ctx fiber.Ctx, db orm.DB, pageable page.Pageable, search CandidateSearch) error {
	candidates, err := r.svc.listCandidates(ctx.Context(), db, pageable, search.Keyword)
	if err != nil {
		return err
	}

	return result.Ok(candidates).Response(ctx)
}

// DescribeOperation returns live permission, channel parameters, and derived record fields for one operation.
func (r *Resource) DescribeOperation(ctx fiber.Ctx, params DescribeOperationParams) error {
	desc, err := r.svc.describeOperation(params.Resource, params.Action, params.Version)
	if err != nil {
		return err
	}

	return result.Ok(desc).Response(ctx)
}

// FindCatalog returns the enabled, healthy form API catalog shaped for React DataSourceApi[].
func (r *Resource) FindCatalog(ctx fiber.Ctx, db orm.DB) error {
	catalog, err := r.svc.findCatalog(ctx.Context(), db)
	if err != nil {
		return err
	}

	return result.Ok(catalog).Response(ctx)
}

// ToggleEnabled toggles an entry's enabled state without running full save validation.
func (r *Resource) ToggleEnabled(ctx fiber.Ctx, db orm.DB, params ToggleEnabledParams) error {
	if err := r.svc.toggleEnabled(ctx.Context(), db, params.ID, params.IsEnabled); err != nil {
		return err
	}

	return result.Ok().Response(ctx)
}
