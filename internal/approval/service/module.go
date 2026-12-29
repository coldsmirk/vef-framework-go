package service

import (
	"go.uber.org/fx"

	"github.com/coldsmirk/vef-framework-go/approval"
	"github.com/coldsmirk/vef-framework-go/calendar"
	"github.com/coldsmirk/vef-framework-go/config"
	"github.com/coldsmirk/vef-framework-go/internal/approval/business"
	"github.com/coldsmirk/vef-framework-go/internal/approval/strategy"
	"github.com/coldsmirk/vef-framework-go/mold"
)

// Module provides all approval services.
var Module = fx.Module(
	"vef:approval:service",

	fx.Provide(
		// Deploy validation accepts exactly the boot-registered vocabularies
		// — aggregate kinds from vef.ProvideApprovalAggregator, assignee, CC
		// and grouping kinds from the composite resolvers — so a host extension becomes
		// deployable automatically, with no second list to update.
		fx.Annotate(
			func(
				aggregators []approval.Aggregator,
				assignees *strategy.CompositeAssigneeResolver,
				ccs *strategy.CompositeCCResolver,
				groupings *strategy.CompositeGroupingResolver,
			) *FlowDefinitionService {
				kinds := make([]approval.AggregateKind, 0, len(aggregators))
				for _, aggregator := range aggregators {
					kinds = append(kinds, aggregator.Kind())
				}

				return NewFlowDefinitionService(
					WithAggregateKinds(kinds...),
					WithAssigneeKinds(assignees.Descriptors()...),
					WithCCKinds(ccs.Descriptors()...),
					WithGroupingKinds(groupings.Descriptors()...),
				)
			},
			fx.ParamTags(`group:"vef:approval:aggregators"`),
		),
		// The form-data cap is host policy, so it is resolved from
		// configuration here rather than baked into the constructors — a flow
		// whose detail tables carry thousands of rows raises it without a
		// framework rebuild. The host's data-dictionary loader is optional: a
		// host with none accepts any value for a code-set select field.
		fx.Annotate(
			func(
				cfg *config.ApprovalConfig,
				codeSets mold.CodeSetLoader,
				biz *business.Registry,
				groupings *strategy.CompositeGroupingResolver,
			) *TaskService {
				return NewTaskService(
					WithBusinessRegistry(biz),
					WithFormDataMaxBytes(cfg.EffectiveFormDataMaxBytes()),
					WithCodeSetLoader(codeSets),
					WithGroupings(groupings),
				)
			},
			fx.ParamTags(``, `optional:"true"`),
		),
		fx.Annotate(
			func(initiators *strategy.CompositeInitiatorResolver, cfg *config.ApprovalConfig, codeSets mold.CodeSetLoader, cal calendar.Calendar) *ValidationService {
				return NewValidationService(initiators, WithCalendar(cal), WithFormDataMaxBytes(cfg.EffectiveFormDataMaxBytes()), WithCodeSetLoader(codeSets))
			},
			fx.ParamTags(``, ``, `optional:"true"`),
		),
		NewParticipationReader,
		NewAnnotationEditor,
		NewNodeService,
		NewFormGlobalsService,
	),
)
