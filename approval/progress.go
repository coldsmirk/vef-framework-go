package approval

import (
	"context"

	"github.com/coldsmirk/vef-framework-go/orm"
	"github.com/coldsmirk/vef-framework-go/security"
	"github.com/coldsmirk/vef-framework-go/timex"
)

// ProgressAuthorizer is an optional business-handler capability. It opens the
// progress of the kind's instances to people who take no part in the approval
// but may see the business record — the staff who manage the records follow
// where one stands. A kind without it keeps the progress to its participants.
//
// It decides reading alone: whoever it admits is offered no action and gets
// neither the form data nor the annotations (see InstanceProgress).
type ProgressAuthorizer interface {
	// CanViewProgress reports whether the principal, who is not a participant,
	// may see the record behind the instance. Decide it by the rule that lists
	// the records — security.RecordAccessChecker applies a permission together
	// with its data scope — so the progress opens exactly where the record does.
	CanViewProgress(ctx context.Context, db orm.DB, pc *ProgressContext) (bool, error)
}

// ProgressContext describes one request to follow an instance.
type ProgressContext struct {
	// Instance runs in the principal's tenant. Its BusinessRef names the record.
	Instance  *Instance
	Principal *security.Principal
}

// InstanceProgress is how far an instance has come and who decided what on the
// way, opinions and their attachments included. It carries nothing of the
// submitted form, no annotation and no action, so a viewer admitted by the
// business record learns no more than the course of its approval.
type InstanceProgress struct {
	Instance  InstanceProgressInfo `json:"instance"`
	Timeline  []TimelineEntry      `json:"timeline"`
	FlowGraph InstanceFlowGraph    `json:"flowGraph"`
}

// InstanceProgressInfo identifies the instance a progress view is about.
type InstanceProgressInfo struct {
	InstanceID      string          `json:"instanceId"`
	InstanceNo      string          `json:"instanceNo"`
	Title           string          `json:"title"`
	FlowName        string          `json:"flowName"`
	Applicant       UserInfo        `json:"applicant"`
	Status          string          `json:"status"`
	CurrentNodeName *string         `json:"currentNodeName,omitempty"`
	CreatedAt       timex.DateTime  `json:"createdAt"`
	FinishedAt      *timex.DateTime `json:"finishedAt,omitempty"`
}
