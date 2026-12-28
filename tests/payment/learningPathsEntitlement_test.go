package payment_tests

// Following the public learning paths is for the paid plans (#713): the free
// plan still runs the public labs, one by one.

import (
	"testing"

	"soli/formations/src/payment/models"
	"soli/formations/src/payment/services"

	"github.com/stretchr/testify/assert"
)

func TestCanFollowLearningPaths_FollowsThePlanThatAppliesInTheOrganization(t *testing.T) {
	db := freshTestDB(t)
	free := seedPlan(t, db, models.SubscriptionPlan{Name: "Découverte", IsDefaultFree: true})
	paying := seedPlan(t, db, models.SubscriptionPlan{Name: "Solo", PriceAmount: 990, Priority: 30, LearningPathsEnabled: true})

	cases := []struct {
		user string
		plan *models.SubscriptionPlan
		want bool
	}{
		{"free-user", free, false},
		{"paying-user", paying, true},
		{"no-plan-user", nil, false},
	}
	for _, c := range cases {
		if c.plan != nil {
			createUserSubscription(t, db, c.user, c.plan)
		}
		org := createTeamOrgWithoutSubscription(t, db, "org-of-"+c.user, c.user)
		assert.Equal(t, c.want, services.CanFollowLearningPaths(db, c.user, []string{"member"}, &org.ID), c.user)
	}
}

func TestCanFollowLearningPaths_AdministratorsPass(t *testing.T) {
	db := freshTestDB(t)

	assert.True(t, services.CanFollowLearningPaths(db, "platform-admin", []string{"administrator"}, nil))
}
