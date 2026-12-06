package payment_tests

// GET /users/me/features?organization_id= carries the verdict of
// CanAuthorMachineTemplates, so the front shows the template pages and the
// picker exactly when the authoring routes would accept the user.

import (
	"encoding/json"
	"net/http"
	"testing"

	configModels "soli/formations/src/configuration/models"
	"soli/formations/src/payment/models"
	terminalServices "soli/formations/src/terminalTrainer/services"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestUsersMeFeatures_OrgContext_SaysWhetherTheUserMayAuthorMachineTemplates(t *testing.T) {
	for _, switchOn := range []bool{false, true} {
		db := freshTestDB(t)
		require.NoError(t, db.Create(&configModels.Feature{Key: terminalServices.MachineTemplatesFeatureKey, Name: "x", Enabled: switchOn}).Error)
		const userID = "template-author"
		plan := seedPlan(t, db, models.SubscriptionPlan{Name: "Formateur", Priority: 20, IsCatalog: true, MachineTemplatesEnabled: true})
		createUserSubscription(t, db, userID, plan)
		org := createTeamOrgWithoutSubscription(t, db, "templates-org", userID)

		w := getFeaturesInOrg(t, db, userID, org.ID)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		var resp struct {
			CanAuthorMachineTemplates bool `json:"can_author_machine_templates"`
		}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		assert.Equal(t, switchOn, resp.CanAuthorMachineTemplates, "switch on: %v", switchOn)
	}
}

func TestUsersMeFeatures_OrgContext_GivesTheLabMachinesCap(t *testing.T) {
	for switchOn, want := range map[bool]int{false: 1, true: terminalServices.LabMachinesCeiling} {
		db := freshTestDB(t)
		require.NoError(t, db.Create(&configModels.Feature{Key: terminalServices.MachineTemplatesFeatureKey, Name: "x", Enabled: true}).Error)
		require.NoError(t, db.Create(&configModels.Feature{Key: terminalServices.MultiMachineLabsFeatureKey, Name: "y", Enabled: switchOn}).Error)
		const userID = "lab-author"
		plan := seedPlan(t, db, models.SubscriptionPlan{Name: "Réseau", Priority: 20, IsCatalog: true, MaxMachinesPerLab: 4})
		createUserSubscription(t, db, userID, plan)
		org := createTeamOrgWithoutSubscription(t, db, "network-org", userID)

		w := getFeaturesInOrg(t, db, userID, org.ID)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		var resp struct {
			MaxMachinesPerLab int `json:"max_machines_per_lab"`
		}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		assert.Equal(t, want, resp.MaxMachinesPerLab, "switch on: %v", switchOn)
	}
}
