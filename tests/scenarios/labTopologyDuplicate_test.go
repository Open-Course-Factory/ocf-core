package scenarios_test

// A lab's copy has the same network: its machines, switches and cables.

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	configModels "soli/formations/src/configuration/models"
	"soli/formations/src/scenarios/models"
	"soli/formations/src/scenarios/services"
	terminalServices "soli/formations/src/terminalTrainer/services"
)

func TestDuplicateScenario_CopiesTheLabNetwork(t *testing.T) {
	db := freshTestDB(t)
	switchMachineTemplates(t, db, true)
	switchMultiMachineLabs(t, db, true)
	source := makeScenario(t, db, "network-source", "creator-1", nil, false)
	shared := makeTemplate(t, db, "client-template", nil, true)
	client := models.ScenarioMachine{ScenarioID: source.ID, Name: "client", Order: 1, MachineTemplateID: shared.ID, X: 10, Y: 20}
	require.NoError(t, db.Create(&client).Error)
	lan := models.ScenarioSwitch{ScenarioID: source.ID, Name: "lan", Kind: models.SwitchKindLab, X: 5}
	require.NoError(t, db.Create(&lan).Error)
	require.NoError(t, db.Create(&models.ScenarioCable{ScenarioID: source.ID, MachineID: client.ID, Port: "eth0",
		SwitchID: lan.ID, TaggedVlans: []int{10, 20}}).Error)

	copied, err := services.NewScenarioDuplicateService(db).DuplicateScenario(source.ID, "admin-1", administrator, nil)
	require.NoError(t, err)

	var machines []models.ScenarioMachine
	require.NoError(t, db.Where("scenario_id = ?", copied.ID).Order(`"order"`).Find(&machines).Error)
	require.Len(t, machines, 2)
	assert.Equal(t, source.MainMachine().Name, machines[0].Name)
	assert.NotEqual(t, source.MainMachine().MachineTemplateID, machines[0].MachineTemplateID, "the main machine gets a template of its own")
	assert.Equal(t, "client", machines[1].Name)
	assert.Equal(t, shared.ID, machines[1].MachineTemplateID, "another machine runs on the same template")
	assert.Equal(t, 10.0, machines[1].X)

	var switches []models.ScenarioSwitch
	require.NoError(t, db.Where("scenario_id = ?", copied.ID).Find(&switches).Error)
	require.Len(t, switches, 1)
	assert.Equal(t, "lan", switches[0].Name)
	assert.NotEqual(t, lan.ID, switches[0].ID)

	var cables []models.ScenarioCable
	require.NoError(t, db.Where("scenario_id = ?", copied.ID).Find(&cables).Error)
	require.Len(t, cables, 1)
	assert.Equal(t, machines[1].ID, cables[0].MachineID, "the cable plugs the copy's machine")
	assert.Equal(t, switches[0].ID, cables[0].SwitchID, "into the copy's switch")
	assert.Equal(t, []int{10, 20}, cables[0].TaggedVlans)
}

// A machine of the lab's own is copied with the lab, like the main machine:
// editing one lab's machine never changes the other's.
func TestDuplicateScenario_LabOwnedMachine_GetsACopyOfItsTemplate(t *testing.T) {
	db := freshTestDB(t)
	enableNetworkLabs(t, db)
	source, _, err := services.NewScenarioSeedService(db).SeedScenario(networkLabInput(), "admin-1", administrator, nil)
	require.NoError(t, err)
	var sourceClient models.ScenarioMachine
	require.NoError(t, db.First(&sourceClient, "scenario_id = ? AND name = ?", source.ID, "client").Error)

	copied, err := services.NewScenarioDuplicateService(db).DuplicateScenario(source.ID, "admin-1", administrator, nil)
	require.NoError(t, err)

	var client, router, sourceRouter models.ScenarioMachine
	require.NoError(t, db.Preload("MachineTemplate.CompatibleInstanceTypes").First(&client, "scenario_id = ? AND name = ?", copied.ID, "client").Error)
	require.NoError(t, db.First(&router, "scenario_id = ? AND name = ?", copied.ID, "router").Error)
	require.NoError(t, db.First(&sourceRouter, "scenario_id = ? AND name = ?", source.ID, "router").Error)
	assert.NotEqual(t, sourceClient.MachineTemplateID, client.MachineTemplateID, "the lab's own machine is copied")
	assert.True(t, client.MachineTemplate.LabOwned)
	assert.Equal(t, copied.Name+"-client", client.MachineTemplate.Name)
	assert.Equal(t, "echo client", client.MachineTemplate.SetupScript)
	require.Len(t, client.MachineTemplate.CompatibleInstanceTypes, 1)
	assert.Equal(t, copied.ID, client.MachineTemplate.CompatibleInstanceTypes[0].ScenarioID)
	assert.Equal(t, sourceRouter.MachineTemplateID, router.MachineTemplateID, "a public template stays shared")
}

// A copy is held to the import's rules, for the duplicating user in the
// target organization: the platform switch for any network, the plan's cap
// on machines. An administrator is bound by the switch, not by the plan.
// No plan caps a lab's machines: its budget is weighed at launch.
func TestDuplicateScenario_NetworkLab_HeldToTheSwitchAlone(t *testing.T) {
	db := freshTestDB(t)
	enableNetworkLabs(t, db)
	source, _, err := services.NewScenarioSeedService(db).SeedScenario(networkLabInput(), "admin-1", administrator, nil) // 3 machines
	require.NoError(t, err)
	author, orgID := seedLabAuthor(t, db)
	duplicator := services.NewScenarioDuplicateService(db)

	_, err = duplicator.DuplicateScenario(source.ID, author, []string{"member"}, &orgID)
	require.NoError(t, err, "3 machines on a plan that once allowed 2")

	require.NoError(t, db.Model(&configModels.Feature{}).Where("key = ?", terminalServices.MultiMachineLabsFeatureKey).Update("enabled", false).Error)
	labs := countLabRows(t, db, &models.Scenario{})
	_, err = duplicator.DuplicateScenario(source.ID, "admin-1", administrator, &orgID)
	require.ErrorIs(t, err, services.ErrLabTopologyRefused, "the switch binds administrators too")
	assert.Equal(t, labs, countLabRows(t, db, &models.Scenario{}), "nothing is written")
}

// Copying a network lab takes the template authoring right in the target
// organization, as importing it does.
func TestDuplicateScenario_NetworkLab_WithoutTheTemplateAuthoringRight_Refused(t *testing.T) {
	db := freshTestDB(t)
	enableNetworkLabs(t, db)
	source, _, err := services.NewScenarioSeedService(db).SeedScenario(networkLabInput(), "admin-1", administrator, nil)
	require.NoError(t, err)
	author, orgID := seedLabAuthorWithoutTemplateRight(t, db)

	_, err = services.NewScenarioDuplicateService(db).DuplicateScenario(source.ID, author, []string{"member"}, &orgID)

	require.ErrorIs(t, err, services.ErrLabTopologyRefused)
}

// A copy made in another organization does not run on the source
// organization's private templates: its machines on them get copies of their
// own in the copy's organization.
func TestDuplicateScenario_IntoAnotherOrganization_PrivateTemplatesCopied(t *testing.T) {
	db := freshTestDB(t)
	switchMachineTemplates(t, db, true)
	switchMultiMachineLabs(t, db, true)
	orgA, orgB := createTestOrg(t, db, "owner-a"), createTestOrg(t, db, "owner-b")
	private := makeTemplate(t, db, "org-a-router", &orgA, false)
	public := makeTemplate(t, db, "public-client", nil, true)
	source := makeScenario(t, db, "source", "creator-1", &orgA, false)
	require.NoError(t, db.Create(&models.ScenarioMachine{ScenarioID: source.ID, Name: "router", Order: 1, MachineTemplateID: private.ID}).Error)
	require.NoError(t, db.Create(&models.ScenarioMachine{ScenarioID: source.ID, Name: "client", Order: 2, MachineTemplateID: public.ID}).Error)

	copied, err := services.NewScenarioDuplicateService(db).DuplicateScenario(source.ID, "admin-1", administrator, &orgB)
	require.NoError(t, err)

	var router, client models.ScenarioMachine
	require.NoError(t, db.Preload("MachineTemplate").First(&router, "scenario_id = ? AND name = ?", copied.ID, "router").Error)
	require.NoError(t, db.First(&client, "scenario_id = ? AND name = ?", copied.ID, "client").Error)
	assert.NotEqual(t, private.ID, router.MachineTemplateID)
	require.NotNil(t, router.MachineTemplate.OrganizationID)
	assert.Equal(t, orgB, *router.MachineTemplate.OrganizationID)
	assert.Equal(t, public.ID, client.MachineTemplateID, "a public template is usable anywhere")
}

// The main machine follows the rule of the others: on a template the copy's
// organization may use, the copy runs on it too, and keeps its builds; on one
// it may not, the copy gets its own.
func TestDuplicateScenario_MainMachineOnASharedTemplate(t *testing.T) {
	db := freshTestDB(t)
	teacher, orgID := seedTemplateAuthor(t, db, "teacher", true)
	_, otherOrg := seedTemplateAuthor(t, db, "teacher", true)
	lab := makeScenario(t, db, "web-lab", teacher, &orgID, false)
	for name, c := range map[string]struct {
		template models.MachineTemplate
		kept     bool
	}{
		"public":                 {makeTemplate(t, db, "public-desk", nil, true), true},
		"the organization's":     {makeTemplate(t, db, "org-desk", &orgID, false), true},
		"another organization's": {makeTemplate(t, db, "foreign-desk", &otherOrg, false), false},
	} {
		pointLabAt(t, db, lab, c.template.ID)
		before := reloadTemplate(t, db, c.template.ID)

		copied, err := services.NewScenarioDuplicateService(db).DuplicateScenario(lab.ID, teacher, []string{"member"}, &orgID)

		require.NoError(t, err, name)
		assert.Equal(t, c.kept, labTemplateID(t, db, copied.ID) == c.template.ID, name)
		assert.Equal(t, before.SetupScript, reloadTemplate(t, db, labTemplateID(t, db, copied.ID)).SetupScript, name)
		assert.Equal(t, before, reloadTemplate(t, db, c.template.ID), name)
	}
}
