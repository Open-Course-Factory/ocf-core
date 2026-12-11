package authorization_tests

import (
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	scenarioModels "soli/formations/src/scenarios/models"
	terminalModels "soli/formations/src/terminalTrainer/models"
)

// A lab with a switch is a lab run (services.IsLabRun), which a browser cannot
// hold: a "by account" one goes to containers for a learner, and a guest, who
// has no container, is refused, as for a lab of several machines.
func TestStartChallenge_ByAccountLabWithASwitch_NotInTheBrowser(t *testing.T) {
	t.Setenv("GUEST_TOKEN_KEY", guestTestKey)
	stack := newMatrixStack(t)
	stack.freshWorld(t)
	openGuestChallenges(t, stack.db, true, roomySettings)
	labID := seedChallenge(t, stack.db, 1, scenarioModels.ScenarioMachineByAccount, time.Now().Add(-time.Hour))
	require.NoError(t, stack.db.Create(&scenarioModels.ScenarioSwitch{ScenarioID: labID, Name: "lan", Kind: scenarioModels.SwitchKindLab}).Error)

	assert.Equal(t, http.StatusConflict, startChallenge(t, stack, 1, "198.51.100.40").Code)
}

// A visitor's machine starts from its template's build too: it has no Debian
// mirror, so a prepared layer is its only way to a package.
func TestStartChallenge_TemplateWithAReadyBuild_TheGuestsMachineIsOfferedIt(t *testing.T) {
	t.Setenv("GUEST_TOKEN_KEY", guestTestKey)
	t.Setenv("LABINUX_BUILDS_URL", "http://builds.example.org")
	t.Setenv("LABINUX_BUILDS_API_KEY", "key")
	t.Setenv("LABINUX_BUILDS_LAYERS_URL", "https://layers.example.org")
	stack := newMatrixStack(t)
	stack.freshWorld(t)
	openGuestChallenges(t, stack.db, true, roomySettings)
	labID := seedChallenge(t, stack.db, 1, scenarioModels.ScenarioMachineLocal, time.Now().Add(-time.Hour))
	templateID, err := scenarioModels.MainMachineTemplateID(stack.db, labID)
	require.NoError(t, err)
	require.NoError(t, stack.db.Model(&scenarioModels.MachineTemplate{}).Where("id = ?", templateID).
		Updates(map[string]any{"setup_script": "apt-get install -y tree", "prebuild": true, "is_public": true, "browser_ready": true}).Error)
	require.NoError(t, scenarioModels.RefreshRecipeHash(stack.db, templateID))
	var template scenarioModels.MachineTemplate
	require.NoError(t, stack.db.First(&template, "id = ?", templateID).Error)
	require.NoError(t, stack.db.AutoMigrate(&scenarioModels.TemplateBuild{}))
	require.NoError(t, scenarioModels.RecordTemplateLayer(stack.db, template.RecipeHash, "browser/stack", scenarioModels.TemplateBuildReady, "",
		scenarioModels.TemplateLayer{File: "stack/a.erofs", Size: 1}))

	w := startChallenge(t, stack, 1, "198.51.100.42")

	require.Less(t, w.Code, 300, w.Body.String())
	var terminal terminalModels.Terminal
	require.NoError(t, stack.db.Where("user_id LIKE ?", "guest%").First(&terminal).Error)
	assert.Equal(t, template.RecipeHash, terminal.TemplateBuild)
}
