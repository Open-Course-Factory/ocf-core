package scenarios_test

import (
	"testing"

	"soli/formations/src/entityManagement/hooks"
	scenarioHooks "soli/formations/src/scenarios/hooks"
	"soli/formations/src/scenarios/models"
	"soli/formations/src/scenarios/services"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A scenario says where it runs: an Incus container (the default), a machine in
// the learner's browser, or whichever the learner's plan prefers. The value is a
// closed set, refused at every door when unknown: an unknown value would quietly
// read as Incus at launch and the author would never learn why.
func TestScenarioMachineProblem_ClosedSet(t *testing.T) {
	for _, value := range []string{"", models.ScenarioMachineIncus, models.ScenarioMachineLocal, models.ScenarioMachineByAccount} {
		assert.Empty(t, models.ScenarioMachineProblem(value), "%q is a machine", value)
	}
	assert.NotEmpty(t, models.ScenarioMachineProblem("cloud"))
}

func TestScenarioMachineHook_RefusesUnknownValues(t *testing.T) {
	h := scenarioHooks.NewScenarioMachineHook()
	run := func(hookType hooks.HookType, entity any) error {
		return h.Execute(&hooks.HookContext{EntityName: "Scenario", HookType: hookType, NewEntity: entity})
	}
	require.NoError(t, run(hooks.BeforeCreate, &models.Scenario{Machine: models.ScenarioMachineLocal}))
	require.Error(t, run(hooks.BeforeCreate, &models.Scenario{Machine: "cloud"}))

	local, cloud := models.ScenarioMachineLocal, "cloud"
	require.NoError(t, run(hooks.BeforeUpdate, map[string]any{"machine": local}))
	require.Error(t, run(hooks.BeforeUpdate, map[string]any{"machine": cloud}))
	require.NoError(t, run(hooks.BeforeUpdate, map[string]any{"title": "renamed"}), "a patch without machine")
}

func TestScenarioMachine_ImportRefusesUnknownAndDefaultsToIncus(t *testing.T) {
	db := freshTestDB(t)
	seeder := services.NewScenarioSeedService(db)
	org := uuid.New()

	input := fullyPopulatedScenarioInput()
	input.Machine = nil
	seeded, _, err := seeder.SeedScenario(input, "author", nil, &org)
	require.NoError(t, err)
	var stored models.Scenario
	require.NoError(t, db.Preload("Machines.MachineTemplate.CompatibleInstanceTypes").First(&stored, "id = ?", seeded.ID).Error)
	assert.Equal(t, models.ScenarioMachineIncus, stored.Machine, "a scenario that says nothing runs on Incus")

	cloud := "cloud"
	input.Title, input.Machine = "Elsewhere", &cloud
	_, _, err = seeder.SeedScenario(input, "author", nil, &org)
	require.Error(t, err, "an unknown machine is refused at import")
}

// A scenario names the apps its machine in the browser offers to install, from
// the platform's list only: games and the like are not in it, and an unknown id
// is refused at every door rather than silently dropped.
func TestScenarioMachineAppsProblem_OnlyThePlatformList(t *testing.T) {
	assert.Empty(t, models.ScenarioMachineAppsProblem(""), "none offers nothing")
	assert.Empty(t, models.ScenarioMachineAppsProblem(`["python","postgres"]`))
	assert.NotEmpty(t, models.ScenarioMachineAppsProblem(`["python","doom"]`))
	assert.NotEmpty(t, models.ScenarioMachineAppsProblem(`python`), "not a JSON array")
}

func TestScenarioMachineHook_RefusesAppsOutsideTheList(t *testing.T) {
	h := scenarioHooks.NewScenarioMachineHook()
	run := func(hookType hooks.HookType, entity any) error {
		return h.Execute(&hooks.HookContext{EntityName: "Scenario", HookType: hookType, NewEntity: entity})
	}
	require.NoError(t, run(hooks.BeforeCreate, &models.Scenario{Machines: models.MainMachineOn(&models.MachineTemplate{MachineApps: `["nvim"]`})}))
	require.Error(t, run(hooks.BeforeCreate, &models.Scenario{Machines: models.MainMachineOn(&models.MachineTemplate{MachineApps: `["doom"]`})}))

	require.NoError(t, run(hooks.BeforeUpdate, map[string]any{"machine_apps": `["nvim"]`}))
	require.Error(t, run(hooks.BeforeUpdate, map[string]any{"machine_apps": `["doom"]`}))
}

func TestScenarioMachineApps_SeedKeepsWhenAbsentAndRefusesUnknown(t *testing.T) {
	db := freshTestDB(t)
	seeder := services.NewScenarioSeedService(db)
	org := uuid.New()

	input := fullyPopulatedScenarioInput()
	input.MachineApps = []string{"python"}
	seeded, _, err := seeder.SeedScenario(input, "author", nil, &org)
	require.NoError(t, err)

	input.MachineApps = nil
	_, _, err = seeder.SeedScenario(input, "author", nil, &org)
	require.NoError(t, err)
	var stored models.Scenario
	require.NoError(t, db.Preload("Machines.MachineTemplate.CompatibleInstanceTypes").First(&stored, "id = ?", seeded.ID).Error)
	assert.JSONEq(t, `["python"]`, stored.MainTemplate().MachineApps, "a re-seed that says nothing keeps the list")

	input.Title, input.MachineApps = "With a game", []string{"doom"}
	_, _, err = seeder.SeedScenario(input, "author", nil, &org)
	require.Error(t, err, "an app outside the platform's list is refused at import")
}

func TestScenarioMachineDisplayProblem_ClosedSet(t *testing.T) {
	for _, value := range []string{"", models.ScenarioMachineDisplayTerminal, models.ScenarioMachineDisplayDesktop, models.ScenarioMachineDisplayNone} {
		assert.Empty(t, models.ScenarioMachineDisplayProblem(value), "%q is a display", value)
	}
	assert.NotEmpty(t, models.ScenarioMachineDisplayProblem("fullscreen"))
}

func TestScenarioMachineHook_RefusesUnknownDisplay(t *testing.T) {
	h := scenarioHooks.NewScenarioMachineHook()
	run := func(hookType hooks.HookType, entity any) error {
		return h.Execute(&hooks.HookContext{EntityName: "Scenario", HookType: hookType, NewEntity: entity})
	}
	require.NoError(t, run(hooks.BeforeCreate, &models.Scenario{Machines: models.MainMachineOn(&models.MachineTemplate{MachineDisplay: models.ScenarioMachineDisplayDesktop})}))
	require.Error(t, run(hooks.BeforeCreate, &models.Scenario{Machines: models.MainMachineOn(&models.MachineTemplate{MachineDisplay: "fullscreen"})}))

	require.NoError(t, run(hooks.BeforeUpdate, map[string]any{"machine_display": models.ScenarioMachineDisplayDesktop}))
	require.Error(t, run(hooks.BeforeUpdate, map[string]any{"machine_display": "fullscreen"}))
}

func TestScenarioMachineDisplay_SeedDefaultsToTerminalKeepsWhenAbsentAndRefusesUnknown(t *testing.T) {
	db := freshTestDB(t)
	seeder := services.NewScenarioSeedService(db)
	org := uuid.New()
	stored := func(id uuid.UUID) string {
		var s models.Scenario
		require.NoError(t, db.Preload("Machines.MachineTemplate.CompatibleInstanceTypes").First(&s, "id = ?", id).Error)
		return s.MainTemplate().MachineDisplay
	}

	input := fullyPopulatedScenarioInput()
	input.MachineDisplay = nil
	seeded, _, err := seeder.SeedScenario(input, "author", nil, &org)
	require.NoError(t, err)
	assert.Equal(t, models.ScenarioMachineDisplayTerminal, stored(seeded.ID), "a scenario that says nothing shows a terminal")

	desktop := models.ScenarioMachineDisplayDesktop
	input.MachineDisplay = &desktop
	_, _, err = seeder.SeedScenario(input, "author", nil, &org)
	require.NoError(t, err)
	input.MachineDisplay = nil
	_, _, err = seeder.SeedScenario(input, "author", nil, &org)
	require.NoError(t, err)
	assert.Equal(t, models.ScenarioMachineDisplayDesktop, stored(seeded.ID), "a re-seed that says nothing keeps the display")

	fullscreen := "fullscreen"
	input.Title, input.MachineDisplay = "Fullscreen", &fullscreen
	_, _, err = seeder.SeedScenario(input, "author", nil, &org)
	require.Error(t, err, "an unknown display is refused at import")
}

// A scenario overrides some of the platform's boot keys, never the kernel
// command line: that one belongs to the platform's administrators.
func TestScenarioMachineBootProblem_PartialKeysOnlyAndNoAppend(t *testing.T) {
	assert.Empty(t, models.ScenarioMachineBootProblem(""), "nothing overrides nothing")
	assert.Empty(t, models.ScenarioMachineBootProblem(`{}`))
	assert.Empty(t, models.ScenarioMachineBootProblem(`{"jit":false,"console_hidden":true}`))
	assert.NotEmpty(t, models.ScenarioMachineBootProblem(`{"append":"quiet"}`), "append is the platform's")
	assert.NotEmpty(t, models.ScenarioMachineBootProblem(`{"turbo":true}`), "unknown key")
	assert.NotEmpty(t, models.ScenarioMachineBootProblem(`{"jit":"no"}`), "wrong type")
	assert.NotEmpty(t, models.ScenarioMachineBootProblem(`[]`), "not an object")
}

func TestScenarioMachineHook_RefusesABadMachineBoot(t *testing.T) {
	h := scenarioHooks.NewScenarioMachineHook()
	run := func(hookType hooks.HookType, entity any) error {
		return h.Execute(&hooks.HookContext{EntityName: "Scenario", HookType: hookType, NewEntity: entity})
	}
	require.NoError(t, run(hooks.BeforeCreate, &models.Scenario{Machines: models.MainMachineOn(&models.MachineTemplate{MachineBoot: `{"sound":false}`})}))
	require.NoError(t, run(hooks.BeforeCreate, &models.Scenario{}))
	require.Error(t, run(hooks.BeforeCreate, &models.Scenario{Machines: models.MainMachineOn(&models.MachineTemplate{MachineBoot: `{"append":"quiet"}`})}))

	require.NoError(t, run(hooks.BeforeUpdate, map[string]any{"machine_boot": `{"sound":false}`}))
	require.Error(t, run(hooks.BeforeUpdate, map[string]any{"machine_boot": `{"turbo":true}`}))
}

// The seed and archive paths refuse the same machine_boot the hooks do.
func TestScenarioMachineBoot_ImportRefusesAppend(t *testing.T) {
	db := freshTestDB(t)
	input := fullyPopulatedScenarioInput()
	kernel := "init=/bin/sh"
	input.MachineBoot = &models.LocalMachineBoot{Append: &kernel}
	_, _, err := services.NewScenarioSeedService(db).SeedScenario(input, "author", nil, nil)
	require.ErrorContains(t, err, "append")
}

// tt-backend records a command by cutting the console line after the prompt's
// last "$ ", "# ", "> " or "% " (stripPrompt). A prompt without one of those
// endings would be recorded as part of every command the learner types.
func TestScenarioShellPromptProblem_NeedsAnEndingTheRecorderCuts(t *testing.T) {
	for _, prompt := range []string{"", `\u@\h:\w\$ `, "routeur # ", "R1> ", "zsh% "} {
		assert.Empty(t, models.ScenarioShellPromptProblem(prompt), "%q is a prompt the recorder cuts", prompt)
	}
	for _, prompt := range []string{"[routeur] ", `\u@\h:\w\$`, "routeur:"} {
		assert.NotEmpty(t, models.ScenarioShellPromptProblem(prompt), "%q has no ending the recorder cuts", prompt)
	}
}

func TestScenarioMachineHook_RefusesAPromptTheRecorderCannotCut(t *testing.T) {
	h := scenarioHooks.NewScenarioMachineHook()
	run := func(hookType hooks.HookType, entity any) error {
		return h.Execute(&hooks.HookContext{EntityName: "Scenario", HookType: hookType, NewEntity: entity})
	}
	require.NoError(t, run(hooks.BeforeCreate, &models.Scenario{Machines: models.MainMachineOn(&models.MachineTemplate{ShellPrompt: "routeur # "})}))
	require.Error(t, run(hooks.BeforeCreate, &models.Scenario{Machines: models.MainMachineOn(&models.MachineTemplate{ShellPrompt: "[routeur] "})}))

	require.NoError(t, run(hooks.BeforeUpdate, map[string]any{"shell_prompt": "routeur # "}))
	require.NoError(t, run(hooks.BeforeUpdate, map[string]any{"shell_prompt": ""}), "clearing it keeps the image's prompt")
	require.Error(t, run(hooks.BeforeUpdate, map[string]any{"shell_prompt": "[routeur] "}))
}
