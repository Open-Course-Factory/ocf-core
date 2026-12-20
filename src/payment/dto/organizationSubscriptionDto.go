// src/payment/dto/organizationSubscriptionDto.go
package dto

import (
	"time"

	"github.com/google/uuid"
)

// OrganizationSubscription DTOs
type CreateOrganizationSubscriptionInput struct {
	SubscriptionPlanID uuid.UUID `binding:"required" json:"subscription_plan_id" mapstructure:"subscription_plan_id"`
	PaymentMethodID    string    `json:"payment_method_id,omitempty" mapstructure:"payment_method_id"` // Stripe Payment Method ID
	CouponCode         string    `json:"coupon_code,omitempty" mapstructure:"coupon_code"`
}

type UpdateOrganizationSubscriptionInput struct {
	SubscriptionPlanID *uuid.UUID `json:"subscription_plan_id,omitempty" mapstructure:"subscription_plan_id"`
	Status             string     `json:"status,omitempty" mapstructure:"status"`
	CancelAtPeriodEnd  *bool      `json:"cancel_at_period_end,omitempty" mapstructure:"cancel_at_period_end"`
}

type OrganizationSubscriptionOutput struct {
	ID                   uuid.UUID              `json:"id"`
	OrganizationID       uuid.UUID              `json:"organization_id"`
	SubscriptionPlanID   uuid.UUID              `json:"subscription_plan_id"`
	SubscriptionPlan     *SubscriptionPlanOutput `json:"subscription_plan,omitempty"`
	StripeSubscriptionID *string                `json:"stripe_subscription_id,omitempty"` // Nullable for incomplete subscriptions
	StripeCustomerID     string                 `json:"stripe_customer_id"`
	Status               string                 `json:"status"`
	CurrentPeriodStart   time.Time              `json:"current_period_start"`
	CurrentPeriodEnd     time.Time              `json:"current_period_end"`
	CancelAtPeriodEnd    bool                   `json:"cancel_at_period_end"`
	CancelledAt          *time.Time             `json:"cancelled_at,omitempty"`
	CreatedAt            time.Time              `json:"created_at"`
	UpdatedAt            time.Time              `json:"updated_at"`
}

// User effective features (aggregated from all organizations)
// Matches frontend UserEffectiveFeatures type in types/user.ts
type UserEffectiveFeaturesOutput struct {
	UserID                  string                          `json:"user_id"`
	EffectiveFeatures       SubscriptionPlanOutput          `json:"effective_features"`       // Aggregated maximum features
	SourceOrganizations     []OrganizationFeatureSourceInfo `json:"source_organizations"`     // Orgs contributing features
	HasPersonalSubscription bool                            `json:"has_personal_subscription"` // Always false for now

	// CanRunClassrooms is the backend's verdict on whether this user may create
	// class groups, convert an organization to a team, or buy learner seats.
	//
	// It is served as a verdict rather than left to be inferred from the features
	// list because clients inferring it disagreed with the backend and with each
	// other (#453). A client MUST read this instead of testing EffectiveFeatures
	// for "group_management": the features list is a UNION across the user's
	// organizations, which answers "is this available to them somewhere" — a
	// different and more permissive question, useful only for gray-out
	// affordances.
	CanRunClassrooms bool `json:"can_run_classrooms"`

	// ClassroomDeniedReason is a machine-readable refusal code, empty when
	// CanRunClassrooms. Clients translate it; it is not a display string.
	ClassroomDeniedReason string `json:"classroom_denied_reason,omitempty"`

	// CanAuthorMachineTemplates is CanAuthorMachineTemplates in the requested
	// organization: the platform switch, the user's role and the plan there.
	// Only answered with an organization_id; false without one.
	CanAuthorMachineTemplates bool `json:"can_author_machine_templates"`

	// CanAuthorLabs is scenarios/hooks.CanWriteLabsIn in the requested
	// organization: the role that writes labs there and a plan there that
	// includes it. Only answered with an organization_id; false without one.
	CanAuthorLabs bool `json:"can_author_labs"`

	// AuthorsLabsSomewhere is CanWriteLabsIn in at least one of the user's
	// organizations: whether the lab editor is theirs at all.
	AuthorsLabsSomewhere bool `json:"authors_labs_somewhere"`

	// MaxMachinesPerLab is LabMachinesCap: how many machines a lab may have,
	// LabMachinesCeiling with the multi_machine_labs switch on, 1 with it off.
	// No plan caps it; a lab's budget is weighed at launch. Only answered with
	// an organization_id; 0 without one.
	MaxMachinesPerLab int `json:"max_machines_per_lab"`
	// AuthorsMachineTemplatesSomewhere is CanAuthorMachineTemplates in at
	// least one of the user's organizations, whatever organization_id says.
	AuthorsMachineTemplatesSomewhere bool `json:"authors_machine_templates_somewhere"`
}

type OrganizationFeatureSourceInfo struct {
	OrganizationID       uuid.UUID `json:"organization_id"`
	OrganizationName     string    `json:"organization_name"`
	Role                 string    `json:"role"` // "owner", "manager", "member"
	ContributingFeatures []string  `json:"contributing_features"`
}

// Organization usage limits
type OrganizationLimitsOutput struct {
	OrganizationID   uuid.UUID `json:"organization_id"`
	CurrentTerminals int       `json:"current_terminals"`
	CurrentCourses   int       `json:"current_courses"`
}
