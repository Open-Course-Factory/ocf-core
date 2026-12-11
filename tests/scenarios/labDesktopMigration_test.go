package scenarios_test

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"soli/formations/src/initialization"
	"soli/formations/src/scenarios/models"
)

// The labs of before needs_desktop keep being refused where their own desktop
// cannot show; the others take it as a preference. Once: what an author says
// after that is theirs.
func runDecideWhichLabsNeedTheirDesktop(t *testing.T, db *gorm.DB) {
	migrateCurrentModels(t, db)
	frozen := time.Now()
	lab := func(name, machine string, template models.MachineTemplate) uuid.UUID {
		template.Name, template.InstanceType = name, "s"
		require.NoError(t, db.Create(&template).Error)
		lab := models.Scenario{Name: name, Title: name, CreatedByID: "a", Machine: machine,
			Machines: []models.ScenarioMachine{{Name: "main", MachineTemplateID: template.ID}}}
		require.NoError(t, db.Create(&lab).Error)
		return lab.ID
	}
	desktop, terminal := models.ScenarioMachineDisplayDesktop, models.ScenarioMachineDisplayTerminal
	local := models.ScenarioMachineLocal
	ids := map[string]uuid.UUID{
		"its own desktop, in the browser": lab("own", local, models.MachineTemplate{LabOwned: true, MachineDisplay: desktop}),
		"a shared desktop":                lab("shared", local, models.MachineTemplate{MachineDisplay: desktop, IsPublic: true}),
		"a frozen shared desktop":         lab("frozen", local, models.MachineTemplate{LabOwned: true, MachineDisplay: desktop, FrozenAt: &frozen}),
		"its own desktop, by account":     lab("account", models.ScenarioMachineByAccount, models.MachineTemplate{LabOwned: true, MachineDisplay: desktop}),
		"its own desktop, on a server":    lab("server", models.ScenarioMachineIncus, models.MachineTemplate{LabOwned: true, MachineDisplay: desktop}),
		"its own terminal":                lab("terminal", local, models.MachineTemplate{LabOwned: true, MachineDisplay: terminal}),
	}
	second := models.MachineTemplate{Name: "second", InstanceType: "s", LabOwned: true, MachineDisplay: desktop}
	require.NoError(t, db.Create(&second).Error)
	ids["another machine's own desktop"] = lab("other", local, models.MachineTemplate{LabOwned: true, MachineDisplay: terminal})
	require.NoError(t, db.Create(&models.ScenarioMachine{ScenarioID: ids["another machine's own desktop"], Name: "desk", Order: 1, MachineTemplateID: second.ID}).Error)

	// The table as it was before the column, then the start that adds it.
	require.NoError(t, db.Migrator().DropColumn(&models.Scenario{}, "needs_desktop"))
	migrateCurrentModels(t, db)
	require.NoError(t, initialization.DecideWhichLabsNeedTheirDesktop(db))

	needs := func(id uuid.UUID) bool {
		var lab models.Scenario
		require.NoError(t, db.First(&lab, "id = ?", id).Error)
		return lab.NeedsDesktop
	}
	for name, id := range ids {
		want := name == "its own desktop, in the browser" || name == "another machine's own desktop"
		assert.Equal(t, want, needs(id), name)
	}

	// The author unticks it, makes a new lab with a desktop, and core starts again.
	own := ids["its own desktop, in the browser"]
	require.NoError(t, db.Model(&models.Scenario{}).Where("id = ?", own).Update("needs_desktop", false).Error)
	later := lab("later", local, models.MachineTemplate{LabOwned: true, MachineDisplay: desktop})
	migrateCurrentModels(t, db)
	require.NoError(t, initialization.DecideWhichLabsNeedTheirDesktop(db))

	assert.False(t, needs(own), "unticked stays unticked")
	assert.False(t, needs(later), "a new lab says for itself")
}

func TestDecideWhichLabsNeedTheirDesktop_SQLite(t *testing.T) {
	runDecideWhichLabsNeedTheirDesktop(t, memorySQLite(t))
}

func TestDecideWhichLabsNeedTheirDesktop_Postgres(t *testing.T) {
	runDecideWhichLabsNeedTheirDesktop(t, postgresSchema(t))
}

// From before machine templates, in one start: the lab's desktop is in its own
// columns until the moves make it a template of its own.
func runDecideFromBeforeMachineTemplates(t *testing.T, db *gorm.DB) {
	upgradeFrom(t, db, &legacyScenario{})
	local := insertLegacyScenario(t, db, "legacy-local", nil, false)
	server := insertLegacyScenario(t, db, "legacy-server", nil, false)
	require.NoError(t, db.Exec("UPDATE scenarios SET machine = 'local' WHERE id = ?", local).Error)
	require.NoError(t, db.Exec("UPDATE scenarios SET machine = 'incus' WHERE id = ?", server).Error)

	moveMachines(t, db)
	require.NoError(t, initialization.DecideWhichLabsNeedTheirDesktop(db))

	assert.True(t, needsDesktop(t, db, local))
	assert.False(t, needsDesktop(t, db, server))
}

func TestDecideWhichLabsNeedTheirDesktop_FromBeforeMachineTemplates_SQLite(t *testing.T) {
	runDecideFromBeforeMachineTemplates(t, memorySQLite(t))
}

func TestDecideWhichLabsNeedTheirDesktop_FromBeforeMachineTemplates_Postgres(t *testing.T) {
	runDecideFromBeforeMachineTemplates(t, postgresSchema(t))
}
