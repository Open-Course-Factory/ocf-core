package scenarios_test

// A lab created with a machine of its own gives that template the lab's
// identity: its name, title, description, organization and author. The
// template picker lists templates by these.

import (
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"soli/formations/src/scenarios/models"
)

func TestScenarioCreate_OwnTemplate_TakesTheLabIdentity(t *testing.T) {
	db := freshTestDB(t)
	orgID := uuid.New()
	lab := models.Scenario{Name: "web-lab", Title: "Web lab", Description: "A web server", CreatedByID: "author-1",
		OrganizationID: &orgID, IsPublic: true, Machines: models.MainMachineOn(&models.MachineTemplate{InstanceType: "s"})}
	require.NoError(t, db.Create(&lab).Error)

	var template models.MachineTemplate
	require.NoError(t, db.First(&template, "id = ?", lab.MainMachine().MachineTemplateID).Error)
	assert.Equal(t, "web-lab", template.Name)
	assert.Equal(t, "Web lab", template.Title)
	assert.Equal(t, "A web server", template.Description)
	assert.Equal(t, "author-1", template.CreatedByID)
	require.NotNil(t, template.OrganizationID)
	assert.Equal(t, orgID, *template.OrganizationID)
	assert.False(t, template.IsPublic, "a public lab does not publish its machine: only an administrator does")
	assert.Equal(t, models.MachineKindServer, template.Kind)
	assert.Equal(t, models.InstanceKindContainer, template.InstanceKind)
}
