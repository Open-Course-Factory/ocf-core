package payment_tests

// Writing labs is for the plans that include it (#710): the free plan runs labs
// and writes none. Contract plans cost nothing on the platform and include it,
// so the rule is the plan flag, never the price.

import (
	"testing"

	"soli/formations/src/payment/models"
	"soli/formations/src/payment/services"

	"github.com/stretchr/testify/assert"
)

func TestCanAuthorLabs_FollowsThePlanThatAppliesInTheOrganization(t *testing.T) {
	db := freshTestDB(t)
	free := seedPlan(t, db, models.SubscriptionPlan{Name: "Découverte", IsDefaultFree: true})
	paying := seedPlan(t, db, models.SubscriptionPlan{Name: "Formateur", PriceAmount: 1990, Priority: 40, LabAuthoringEnabled: true})
	contract := seedPlan(t, db, models.SubscriptionPlan{Name: "Contrat — école", PriceAmount: 0, Priority: 50, LabAuthoringEnabled: true})

	cases := []struct {
		user string
		plan *models.SubscriptionPlan
		want bool
	}{
		{"free-user", free, false},
		{"paying-user", paying, true},
		{"contract-user", contract, true},
		{"no-plan-user", nil, false},
	}
	for _, c := range cases {
		if c.plan != nil {
			createUserSubscription(t, db, c.user, c.plan)
		}
		org := createTeamOrgWithoutSubscription(t, db, "org-of-"+c.user, c.user)
		assert.Equal(t, c.want, services.CanAuthorLabs(db, c.user, []string{"member"}, &org.ID), c.user)
	}
}

func TestCanAuthorLabs_AdministratorsPass(t *testing.T) {
	db := freshTestDB(t)
	org := createTeamOrgWithoutSubscription(t, db, "admin-org", "platform-admin")

	assert.True(t, services.CanAuthorLabs(db, "platform-admin", []string{"administrator"}, &org.ID))
}
