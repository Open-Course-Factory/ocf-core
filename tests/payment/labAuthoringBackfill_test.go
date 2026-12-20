package payment_tests

// #710 adds LabAuthoringEnabled with a default of false, so every plan sold
// before it would stop writing labs on deploy. The startup backfill gives it,
// once, to every plan but the default free one and the seats a trainer buys
// for learners.

import (
	"testing"

	"soli/formations/src/initialization"
	"soli/formations/src/payment/models"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func writesLabs(t *testing.T, db *gorm.DB, id uuid.UUID) bool {
	t.Helper()
	var plan models.SubscriptionPlan
	require.NoError(t, db.Where("id = ?", id).First(&plan).Error)
	return plan.LabAuthoringEnabled
}

func TestLabAuthoringBackfill_GivesEveryPlanButTheFreeOneAndSeatsLabAuthoring(t *testing.T) {
	db := freshTestDB(t)
	free := seedPlan(t, db, models.SubscriptionPlan{Name: "Découverte", IsDefaultFree: true})
	seat := seedPlan(t, db, models.SubscriptionPlan{Name: "Siège élève", PriceAmount: 1000, BulkPurchasable: true})
	paying := seedPlan(t, db, models.SubscriptionPlan{Name: "Formateur", PriceAmount: 1990})
	contract := seedPlan(t, db, models.SubscriptionPlan{Name: "Contrat — école", PriceAmount: 0})

	initialization.BackfillLabAuthoring(db)

	assert.False(t, writesLabs(t, db, free.ID), "the free plan runs labs and writes none")
	assert.False(t, writesLabs(t, db, seat.ID), "a learner on a seat their trainer bought gets no editor by a migration")
	assert.True(t, writesLabs(t, db, paying.ID))
	assert.True(t, writesLabs(t, db, contract.ID), "a contract plan costs nothing on the platform and still writes labs")
}

// Seeds once: a plan an administrator switched off stays off after a restart.
func TestLabAuthoringBackfill_DoesNotFightTheAdministrator(t *testing.T) {
	db := freshTestDB(t)
	keep := seedPlan(t, db, models.SubscriptionPlan{Name: "Formateur", PriceAmount: 1990})
	switchedOff := seedPlan(t, db, models.SubscriptionPlan{Name: "Solo", PriceAmount: 1190})
	initialization.BackfillLabAuthoring(db)
	require.NoError(t, db.Model(switchedOff).Update("lab_authoring_enabled", false).Error)

	initialization.BackfillLabAuthoring(db)

	assert.False(t, writesLabs(t, db, switchedOff.ID))
	assert.True(t, writesLabs(t, db, keep.ID))
}
