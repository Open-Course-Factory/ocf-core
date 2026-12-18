package models

import (
	"time"

	entityManagementModels "soli/formations/src/entityManagement/models"

	"github.com/google/uuid"
)

// UserSubscription represents a user's subscription
// DEPRECATED in Phase 2: New subscriptions should use OrganizationSubscription
// Kept for backward compatibility with existing user subscriptions
type UserSubscription struct {
	entityManagementModels.BaseModel
	UserID                  string           `gorm:"type:varchar(100);index" json:"user_id"`                       // Who uses it (nullable for unassigned)
	PurchaserUserID         *string          `gorm:"type:varchar(100);index" json:"purchaser_user_id,omitempty"`   // Who purchased it (null = self-purchase)
	SubscriptionBatchID     *uuid.UUID       `gorm:"type:uuid;index" json:"subscription_batch_id,omitempty"`       // Link to bulk purchase batch
	SubscriptionType        string           `gorm:"type:varchar(20);default:'personal'" json:"subscription_type"` // "personal" (self-purchased) or "assigned" (from batch)
	SubscriptionPlanID      uuid.UUID        `json:"subscription_plan_id"`
	SubscriptionPlan        SubscriptionPlan `gorm:"foreignKey:SubscriptionPlanID" json:"subscription_plan"`
	StripeSubscriptionID    *string          `gorm:"type:varchar(100);uniqueIndex:idx_user_stripe_sub_not_null,where:stripe_subscription_id IS NOT NULL" json:"stripe_subscription_id,omitempty"`
	StripeCustomerID        *string          `gorm:"type:varchar(100);index" json:"stripe_customer_id,omitempty"`
	Status                  string           `gorm:"type:varchar(50);default:'active'" json:"status"` // active, cancelled, past_due, unpaid, unassigned, assigned
	CurrentPeriodStart      time.Time        `json:"current_period_start"`
	CurrentPeriodEnd        time.Time        `json:"current_period_end"`
	CancelAtPeriodEnd       bool             `gorm:"default:false" json:"cancel_at_period_end"`
	// ExpiresAt is OCF's entitlement deadline: NULL means no deadline.
	//
	// Deliberately NOT CurrentPeriodEnd, which mirrors Stripe's billing window and
	// is zero on rows Stripe has not filled in — making the liveness predicate read
	// that would have silently un-entitled every such row. It is also a different
	// question: when does billing renew, versus when does access stop. One column
	// answering both is how the liveness rule fragmented in the first place.
	//
	// Set for admin assignments with a duration and for prepaid packs, which have
	// no Stripe subscription to flip a status for them (#440).
	ExpiresAt *time.Time `gorm:"index" json:"expires_at,omitempty"`
	CancelledAt             *time.Time       `json:"cancelled_at,omitempty"`
	PastDueSince            *time.Time       `json:"past_due_since,omitempty"` // When the sub entered past_due (nil = not past_due); drives the dunning grace window
	RenewalNotificationSent bool             `gorm:"default:false" json:"renewal_notification_sent"`
	LastInvoiceID           *string          `gorm:"type:varchar(100)" json:"last_invoice_id,omitempty"`
	AssignedByUserID        *string          `gorm:"type:varchar(100)" json:"assigned_by_user_id,omitempty"` // Admin who assigned this subscription
	// PaidDirectly: the customer pays Labinux outside the platform (contract,
	// quote, bank transfer). Nothing to pay, change or invoice here, and the
	// account page must not call a 0 € contract plan free (#700).
	PaidDirectly bool `gorm:"default:false" json:"paid_directly"`
}

func (u UserSubscription) GetBaseModel() entityManagementModels.BaseModel {
	return u.BaseModel
}

func (u UserSubscription) GetReferenceObject() string {
	return "UserSubscription"
}

// OwnStripeCustomerID returns the Stripe customer of the newest subscription in subs that userID
// bought themselves, or "" if none: a batch licence carries its purchaser's customer.
func OwnStripeCustomerID(userID string, subs []UserSubscription) string {
	for _, s := range subs {
		if (s.PurchaserUserID == nil || *s.PurchaserUserID == userID) && s.StripeCustomerID != nil && *s.StripeCustomerID != "" {
			return *s.StripeCustomerID
		}
	}
	return ""
}
