package scenarios_test

// The lab network's uniqueness rules are unique indexes too: two writes that
// both passed the hooks' check cannot both land. A deleted part frees its
// name, place or port.

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	entityManagementController "soli/formations/src/entityManagement/routes"
	"soli/formations/src/scenarios/models"
)

func runLabNetworkUniqueIndexesContract(t *testing.T, db *gorm.DB) {
	require.NoError(t, db.AutoMigrate(&models.MachineTemplate{}, &models.ScenarioMachine{}, &models.ScenarioSwitch{}, &models.ScenarioCable{}))
	template := models.MachineTemplate{Name: "router", InstanceType: "s"}
	require.NoError(t, db.Create(&template).Error)
	lab, templateID := uuid.New(), template.ID
	machine := func(name string, order int) *models.ScenarioMachine {
		return &models.ScenarioMachine{ScenarioID: lab, Name: name, Order: order, MachineTemplateID: templateID}
	}
	main := machine("main", 0)
	require.NoError(t, db.Create(main).Error)
	sw := &models.ScenarioSwitch{ScenarioID: lab, Name: "lan", Kind: models.SwitchKindLab}
	require.NoError(t, db.Create(sw).Error)
	cable := func() *models.ScenarioCable {
		return &models.ScenarioCable{ScenarioID: lab, MachineID: main.ID, Port: "eth0", SwitchID: sw.ID}
	}
	require.NoError(t, db.Create(cable()).Error)

	cases := map[string]any{
		"a machine name taken":   machine("main", 1),
		"a machine place taken":  machine("client", 0),
		"a switch name taken":    &models.ScenarioSwitch{ScenarioID: lab, Name: "lan", Kind: models.SwitchKindLab},
		"a port with two cables": cable(),
	}
	for name, part := range cases {
		err := db.Create(part).Error
		require.Error(t, err, name)
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		entityManagementController.HandleEntityError(c, err)
		assert.Equal(t, http.StatusConflict, w.Code, "%s: %s", name, w.Body.String())
	}

	require.NoError(t, db.Delete(sw).Error)
	assert.NoError(t, db.Create(&models.ScenarioSwitch{ScenarioID: lab, Name: "lan", Kind: models.SwitchKindLab}).Error,
		"a deleted switch frees its name")
}

func TestLabNetworkUniqueIndexes_SQLite(t *testing.T) {
	runLabNetworkUniqueIndexesContract(t, memorySQLite(t))
}

func TestLabNetworkUniqueIndexes_Postgres(t *testing.T) {
	runLabNetworkUniqueIndexesContract(t, postgresSchema(t))
}
