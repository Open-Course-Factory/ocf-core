package scenarios_test

import (
	"fmt"
	"testing"

	configModels "soli/formations/src/configuration/models"
	paymentModels "soli/formations/src/payment/models"
	"soli/formations/src/scenarios/models"
	"soli/formations/src/scenarios/services"
	terminalModels "soli/formations/src/terminalTrainer/models"
	terminalServices "soli/formations/src/terminalTrainer/services"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

const (
	incus = models.ScenarioMachineIncus
	local = models.ScenarioMachineLocal
)

// Every cell of the plan's table, with the switch on, outside any assignment.
//
//	| Plan setting           | Local scenario | By account scenario |
//	| Off                    | Incus          | Incus               |
//	| Allowed                | local          | Incus               |
//	| Default for By account | local          | local               |
//	| Browser only           | local          | local               |
//
// An Incus scenario is Incus whatever the plan says, and an empty value on
// either side reads as its default (scenario: Incus, plan: off).
func TestScenarioMachine_PlanTable(t *testing.T) {
	cases := []struct {
		plan, scenario, want string
	}{
		{paymentModels.LocalMachinesOff, models.ScenarioMachineLocal, incus},
		{paymentModels.LocalMachinesOff, models.ScenarioMachineByAccount, incus},
		{paymentModels.LocalMachinesOff, models.ScenarioMachineIncus, incus},
		{paymentModels.LocalMachinesAllowed, models.ScenarioMachineLocal, local},
		{paymentModels.LocalMachinesAllowed, models.ScenarioMachineByAccount, incus},
		{paymentModels.LocalMachinesAllowed, models.ScenarioMachineIncus, incus},
		{paymentModels.LocalMachinesByAccountDefault, models.ScenarioMachineLocal, local},
		{paymentModels.LocalMachinesByAccountDefault, models.ScenarioMachineByAccount, local},
		{paymentModels.LocalMachinesByAccountDefault, models.ScenarioMachineIncus, incus},
		{paymentModels.LocalMachinesBrowserOnly, models.ScenarioMachineLocal, local},
		{paymentModels.LocalMachinesBrowserOnly, models.ScenarioMachineByAccount, local},
		{"", models.ScenarioMachineLocal, incus},
		{paymentModels.LocalMachinesByAccountDefault, "", incus},
	}
	for _, c := range cases {
		t.Run(fmt.Sprintf("plan=%q scenario=%q", c.plan, c.scenario), func(t *testing.T) {
			got, err := services.ScenarioMachine(services.MachineContext{
				SwitchOn: true, PlanSetting: c.plan, ScenarioMachine: c.scenario,
			})
			require.NoError(t, err)
			assert.Equal(t, c.want, got.Machine)
		})
	}
}

// Switch off: every new run goes to Incus, whatever the plan and scenario say.
func TestScenarioMachine_SwitchOffIsIncus(t *testing.T) {
	for _, scenario := range []string{models.ScenarioMachineLocal, models.ScenarioMachineByAccount} {
		got, err := services.ScenarioMachine(services.MachineContext{
			PlanSetting: paymentModels.LocalMachinesByAccountDefault, ScenarioMachine: scenario,
		})
		require.NoError(t, err)
		assert.Equal(t, incus, got.Machine, scenario)
	}
}

// Rule 4: a class or organization assignment runs a By account scenario on
// Incus (supervision, bulk start); an assigned Local scenario stays local.
func TestScenarioMachine_AssignmentKeepsByAccountOnIncus(t *testing.T) {
	ctx := services.MachineContext{SwitchOn: true, PlanSetting: paymentModels.LocalMachinesByAccountDefault, Assigned: true}

	ctx.ScenarioMachine = models.ScenarioMachineByAccount
	got, err := services.ScenarioMachine(ctx)
	require.NoError(t, err)
	assert.Equal(t, incus, got.Machine)

	ctx.ScenarioMachine = models.ScenarioMachineLocal
	got, err = services.ScenarioMachine(ctx)
	require.NoError(t, err)
	assert.Equal(t, local, got.Machine)
}

// On a browser-only plan there is no server to supervise the run on: an
// assigned By account scenario runs in the browser too.
func TestScenarioMachine_BrowserOnlyKeepsAssignedByAccountLocal(t *testing.T) {
	got, err := services.ScenarioMachine(services.MachineContext{
		SwitchOn: true, PlanSetting: paymentModels.LocalMachinesBrowserOnly, ScenarioMachine: models.ScenarioMachineByAccount, Assigned: true,
	})
	require.NoError(t, err)
	assert.Equal(t, local, got.Machine)
}

// A browser-only plan gives no server: an Incus scenario, or one with no
// setting (read as Incus), is refused with an offer of a paid plan.
func TestScenarioMachine_BrowserOnlyRefusesServerScenarios(t *testing.T) {
	for _, scenario := range []string{models.ScenarioMachineIncus, ""} {
		_, err := services.ScenarioMachine(services.MachineContext{
			SwitchOn: true, PlanSetting: paymentModels.LocalMachinesBrowserOnly, ScenarioMachine: scenario,
		})
		require.ErrorIs(t, err, services.ErrNeedsPaidPlan, "scenario=%q", scenario)
	}
}

// The showcase lab (Scenario.ServerTrial) runs on a server for a browser-only
// plan: it is how a free learner tries the paid offer.
func TestScenarioMachine_BrowserOnlyRunsAServerTrialOnAServer(t *testing.T) {
	got, err := services.ScenarioMachine(services.MachineContext{
		SwitchOn: true, PlanSetting: paymentModels.LocalMachinesBrowserOnly, ScenarioMachine: models.ScenarioMachineIncus, ServerTrial: true,
	})
	require.NoError(t, err)
	assert.Equal(t, incus, got.Machine)
}

// With the platform switch off the browser runs nothing, and a browser-only
// plan still gives no server: every lab is refused, none falls back.
func TestScenarioMachine_BrowserOnlyWithSwitchOffRefusesEverything(t *testing.T) {
	for _, scenario := range []string{models.ScenarioMachineLocal, models.ScenarioMachineByAccount, models.ScenarioMachineIncus} {
		_, err := services.ScenarioMachine(services.MachineContext{
			PlanSetting: paymentModels.LocalMachinesBrowserOnly, ScenarioMachine: scenario,
		})
		require.ErrorIs(t, err, services.ErrNeedsPaidPlan, scenario)
	}
}

// A By account scenario the browser cannot take never falls back to a
// container on a browser-only plan. Where the requesting browser alone cannot
// run it, the refusal offers another device or a paid plan; where the lab
// itself is beyond any browser (its shape, a virtual machine, no browser
// image) or the learner could fake it there, it offers only a paid plan; the
// organization's rule keeps its own error.
func TestScenarioMachine_BrowserOnlyNeverFallsBackToAContainer(t *testing.T) {
	cases := map[string]struct {
		ctx  services.MachineContext
		want error
	}{
		"over the browser's limits": {services.MachineContext{BrowserRefusal: models.LocalLabRunOverLimits}, services.ErrNeedsPaidPlan},
		"machine needs a server":    {services.MachineContext{BrowserRefusal: models.LocalLabRunNeedsServer}, services.ErrNeedsPaidPlan},
		"no browser image":          {services.MachineContext{BrowserRefusal: models.LocalLabRunNoImage}, services.ErrNeedsPaidPlan},
		"browser cannot run it":     {services.MachineContext{LocalMachineUnavailable: "browser"}, services.ErrNeedsPaidPlanOrDevice},
		"too little memory":         {services.MachineContext{LocalMachineUnavailable: "memory"}, services.ErrNeedsPaidPlanOrDevice},
		"device cannot run it":      {services.MachineContext{LocalMachineUnavailable: "device"}, services.ErrNeedsPaidPlanOrDevice},
		"lab shape and browser":     {services.MachineContext{BrowserRefusal: models.LocalLabRunOverLimits, LocalMachineUnavailable: "memory"}, services.ErrNeedsPaidPlan},
		"exam":                      {services.MachineContext{Exam: true}, services.ErrNeedsPaidPlan},
		"crash traps":               {services.MachineContext{CrashTraps: true}, services.ErrNeedsPaidPlan},
		"servers required":          {services.MachineContext{ServersRequired: true}, services.ErrServerRunsRequired},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			c.ctx.SwitchOn, c.ctx.PlanSetting = true, paymentModels.LocalMachinesBrowserOnly
			c.ctx.ScenarioMachine = models.ScenarioMachineByAccount
			_, err := services.ScenarioMachine(c.ctx)
			require.ErrorIs(t, err, c.want)
		})
	}
}

// Rule 5, and what the learner owning the machine breaks: an exam, and a
// crash-trap scenario (its config holds every flag of the run), never run
// locally. Set to Local, it is refused with a reason; set to By account, it goes
// to Incus, which that setting allows.
func TestScenarioMachine_RefusesWhatTheLearnerCouldFake(t *testing.T) {
	for name, c := range map[string]struct {
		ctx  services.MachineContext
		want error
	}{
		"exam":        {services.MachineContext{Exam: true}, services.ErrExamNeedsServer},
		"crash traps": {services.MachineContext{CrashTraps: true}, services.ErrScenarioNeedsContainer},
	} {
		t.Run(name, func(t *testing.T) {
			ctx := c.ctx
			ctx.SwitchOn, ctx.PlanSetting = true, paymentModels.LocalMachinesByAccountDefault

			ctx.ScenarioMachine = models.ScenarioMachineLocal
			_, err := services.ScenarioMachine(ctx)
			require.ErrorIs(t, err, c.want)

			ctx.ScenarioMachine = models.ScenarioMachineByAccount
			got, err := services.ScenarioMachine(ctx)
			require.NoError(t, err)
			assert.Equal(t, incus, got.Machine)
		})
	}

	// A plan that would put it on Incus anyway does not refuse it.
	got, err := services.ScenarioMachine(services.MachineContext{
		SwitchOn: true, PlanSetting: paymentModels.LocalMachinesOff, ScenarioMachine: models.ScenarioMachineLocal, Exam: true,
	})
	require.NoError(t, err)
	assert.Equal(t, incus, got.Machine)
}

// Flag steps run locally (decided 2026-11-25): a step's flag is as readable to
// a root learner in a container, and a verify step is as fakeable.
func TestRunMachine_FlagScenarioRunsLocally(t *testing.T) {
	db := freshTestDB(t)
	require.NoError(t, db.Create(&configModels.Feature{Key: terminalServices.LocalMachinesFeatureKey, Name: "x", Enabled: true}).Error)
	scenario := models.Scenario{Name: "flags-local", Title: "Flags Local", Machines: models.MainMachineOn(&models.MachineTemplate{InstanceType: "debian"}),
		CreatedByID: "author", Machine: models.ScenarioMachineLocal, FlagsEnabled: true}
	require.NoError(t, db.Create(&scenario).Error)

	got, err := services.ReadMachineSwitches(db).RunMachine(db, &scenario, services.RunRequest{Plan: &paymentModels.SubscriptionPlan{LocalMachines: paymentModels.LocalMachinesAllowed}})
	require.NoError(t, err)
	assert.Equal(t, local, got.Machine)
}

// The reading from the database: the switch fails closed, a nil plan is off,
// and the exam and crash-trap facts come from the scenario itself.
func TestRunMachine_ReadsTheSwitchPlanAndScenario(t *testing.T) {
	db := freshTestDB(t)
	scenario := models.Scenario{Name: "runs-here", Title: "Runs Here", Machines: models.MainMachineOn(&models.MachineTemplate{InstanceType: "debian"}),
		CreatedByID: "author", Machine: models.ScenarioMachineLocal}
	require.NoError(t, db.Create(&scenario).Error)
	require.NoError(t, db.Create(&models.ScenarioStep{ScenarioID: scenario.ID, Order: 1, Title: "Do", StepType: "terminal"}).Error)
	plan := &paymentModels.SubscriptionPlan{LocalMachines: paymentModels.LocalMachinesAllowed}

	got, err := services.ReadMachineSwitches(db).RunMachine(db, &scenario, services.RunRequest{Plan: plan})
	require.NoError(t, err)
	assert.Equal(t, incus, got.Machine, "no switch row: off")

	require.NoError(t, db.Create(&configModels.Feature{Key: terminalServices.LocalMachinesFeatureKey, Name: "x", Enabled: true}).Error)
	got, err = services.ReadMachineSwitches(db).RunMachine(db, &scenario, services.RunRequest{Plan: plan})
	require.NoError(t, err)
	assert.Equal(t, local, got.Machine)

	got, err = services.ReadMachineSwitches(db).RunMachine(db, &scenario, services.RunRequest{Plan: nil})
	require.NoError(t, err)
	assert.Equal(t, incus, got.Machine, "no plan: off")

	require.NoError(t, db.Create(&models.ScenarioStep{ScenarioID: scenario.ID, Order: 2, Title: "Exam",
		StepType: models.StepTypeQuiz, ShowImmediateFeedback: false}).Error)
	_, err = services.ReadMachineSwitches(db).RunMachine(db, &scenario, services.RunRequest{Plan: plan})
	require.ErrorIs(t, err, services.ErrExamNeedsServer, "an exam-mode quiz makes it an exam")
}

// A browser that cannot run a machine (the tab says why) sends a By account
// scenario to Incus, which that setting allows, and refuses a Local one.
func TestScenarioMachine_LocalMachineUnavailable(t *testing.T) {
	ctx := services.MachineContext{SwitchOn: true, PlanSetting: paymentModels.LocalMachinesByAccountDefault,
		LocalMachineUnavailable: "memory"}

	ctx.ScenarioMachine = models.ScenarioMachineByAccount
	got, err := services.ScenarioMachine(ctx)
	require.NoError(t, err)
	assert.Equal(t, incus, got.Machine)

	ctx.ScenarioMachine = models.ScenarioMachineLocal
	_, err = services.ScenarioMachine(ctx)
	require.ErrorIs(t, err, services.ErrLocalMachineUnavailable)

	ctx.ScenarioMachine = models.ScenarioMachineIncus
	got, err = services.ScenarioMachine(ctx)
	require.NoError(t, err)
	assert.Equal(t, incus, got.Machine, "an Incus scenario never needed the browser")
}

// Plan rule 3 (2026-11-28): on an Allowed plan, a By account run goes to a
// container while one fits the learner's budget, and to the browser when none
// does, saying why. An assignment, a browser that cannot run it, or what the
// learner could fake keep it on a container.
func TestScenarioMachine_ByAccountOnAnAllowedPlanFollowsTheBudget(t *testing.T) {
	base := services.MachineContext{SwitchOn: true, PlanSetting: paymentModels.LocalMachinesAllowed,
		ScenarioMachine: models.ScenarioMachineByAccount}
	cases := map[string]struct {
		edit func(*services.MachineContext)
		want services.MachineDecision
	}{
		"fits":              {func(*services.MachineContext) {}, services.MachineDecision{Machine: incus}},
		"full":              {func(c *services.MachineContext) { c.ContainerFull = true }, services.MachineDecision{Machine: local, Reason: services.MachineReasonQuota}},
		"full but assigned": {func(c *services.MachineContext) { c.ContainerFull, c.Assigned = true, true }, services.MachineDecision{Machine: incus}},
		"full, browser cannot": {func(c *services.MachineContext) { c.ContainerFull, c.LocalMachineUnavailable = true, "memory" },
			services.MachineDecision{Machine: incus}},
		"full, crash traps": {func(c *services.MachineContext) { c.ContainerFull, c.CrashTraps = true, true }, services.MachineDecision{Machine: incus}},
		"full, Default for By account": {func(c *services.MachineContext) {
			c.ContainerFull, c.PlanSetting = true, paymentModels.LocalMachinesByAccountDefault
		}, services.MachineDecision{Machine: local}},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			ctx := base
			c.edit(&ctx)
			got, err := services.ScenarioMachine(ctx)
			require.NoError(t, err)
			assert.Equal(t, c.want, got)
		})
	}
}

// The budget is weighed only where it decides: never for a Local scenario or
// on a Default for By account plan.
func TestRunMachine_AsksTheBudgetOnlyWhenItDecides(t *testing.T) {
	db := freshTestDB(t)
	require.NoError(t, db.Create(&configModels.Feature{Key: terminalServices.LocalMachinesFeatureKey, Name: "x", Enabled: true}).Error)
	scenario := models.Scenario{Name: "weighs", Title: "Weighs", Machines: models.MainMachineOn(&models.MachineTemplate{InstanceType: "s"}), CreatedByID: "author",
		Machine: models.ScenarioMachineByAccount}
	require.NoError(t, db.Create(&scenario).Error)
	asked := 0
	full := func() (bool, error) { asked++; return false, nil }
	switches := services.ReadMachineSwitches(db)

	got, err := switches.RunMachine(db, &scenario, services.RunRequest{
		Plan: &paymentModels.SubscriptionPlan{LocalMachines: paymentModels.LocalMachinesAllowed}, ContainerFits: full})
	require.NoError(t, err)
	assert.Equal(t, services.MachineDecision{Machine: local, Reason: services.MachineReasonQuota}, got)
	assert.Equal(t, 1, asked)

	_, err = switches.RunMachine(db, &scenario, services.RunRequest{
		Plan: &paymentModels.SubscriptionPlan{LocalMachines: paymentModels.LocalMachinesByAccountDefault}, ContainerFits: full})
	require.NoError(t, err)
	scenario.Machine = models.ScenarioMachineLocal
	_, err = switches.RunMachine(db, &scenario, services.RunRequest{
		Plan: &paymentModels.SubscriptionPlan{LocalMachines: paymentModels.LocalMachinesAllowed}, ContainerFits: full})
	require.NoError(t, err)
	assert.Equal(t, 1, asked, "not asked when the plan's table decides")
}

// A lab the browser holds (BrowserCapabilities) may run there: two machines
// set to Local go to the browser.
func TestRunMachine_LabTheBrowserHolds_GoesLocal(t *testing.T) {
	db := freshTestDB(t)
	require.NoError(t, db.Create(&configModels.Feature{Key: terminalServices.LocalMachinesFeatureKey, Name: "x", Enabled: true}).Error)
	lab := localLabOf(t, db, 2)
	plan := &paymentModels.SubscriptionPlan{LocalMachines: paymentModels.LocalMachinesByAccountDefault}

	got, err := services.ReadMachineSwitches(db).RunMachine(db, &lab, services.RunRequest{Plan: plan})

	require.NoError(t, err)
	assert.Equal(t, local, got.Machine)
}

// A lab beyond what the browser holds runs in containers: set to Local it is
// refused, set to By account it goes to Incus.
func TestRunMachine_LabBeyondTheBrowser_NeverLocal(t *testing.T) {
	db := freshTestDB(t)
	require.NoError(t, db.Create(&configModels.Feature{Key: terminalServices.LocalMachinesFeatureKey, Name: "x", Enabled: true}).Error)
	lab := localLabOf(t, db, terminalModels.BrowserCapabilities().MaxMachines+1)
	plan := &paymentModels.SubscriptionPlan{LocalMachines: paymentModels.LocalMachinesByAccountDefault}

	_, err := services.ReadMachineSwitches(db).RunMachine(db, &lab, services.RunRequest{Plan: plan})
	require.ErrorIs(t, err, services.ErrLabRunNeedsContainers)

	lab.Machine = models.ScenarioMachineByAccount
	got, err := services.ReadMachineSwitches(db).RunMachine(db, &lab, services.RunRequest{Plan: plan})
	require.NoError(t, err)
	assert.Equal(t, incus, got.Machine)
}

// localLabOf is a Local lab of machines machines.
func localLabOf(t *testing.T, db *gorm.DB, machines int) models.Scenario {
	t.Helper()
	lab := models.Scenario{Name: "network-local-" + uuid.NewString()[:8], Title: "Network", CreatedByID: "author", Machine: models.ScenarioMachineLocal,
		Machines: []models.ScenarioMachine{{MachineTemplate: &models.MachineTemplate{InstanceType: "debian"}}}}
	for i := 1; i < machines; i++ {
		name := fmt.Sprintf("client%d", i)
		lab.Machines = append(lab.Machines, models.ScenarioMachine{Name: name, Order: i, MachineTemplate: &models.MachineTemplate{InstanceType: "debian", Name: name}})
	}
	require.NoError(t, db.Create(&lab).Error)
	return lab
}

// Bug 2 of the runtimes design: a machine the browser cannot build, a virtual
// machine or one with extra disks, is refused there with a reason rather than
// started without them; set to By account, it goes to Incus.
func TestScenarioMachine_RefusesAMachineTheBrowserCannotBuild(t *testing.T) {
	for name, ctx := range map[string]services.MachineContext{
		"virtual machine or extra disks": {BrowserRefusal: models.LocalLabRunNeedsServer},
	} {
		t.Run(name, func(t *testing.T) {
			ctx.SwitchOn, ctx.PlanSetting = true, paymentModels.LocalMachinesByAccountDefault

			ctx.ScenarioMachine = models.ScenarioMachineLocal
			_, err := services.ScenarioMachine(ctx)
			require.ErrorIs(t, err, services.ErrMachineNeedsServer)

			ctx.ScenarioMachine = models.ScenarioMachineByAccount
			got, err := services.ScenarioMachine(ctx)
			require.NoError(t, err)
			assert.Equal(t, incus, got.Machine)
		})
	}
}

// The browser has the Debian image only: a lab one of whose machines names
// another distribution, by image or by package family, cannot run there. Set
// to Local it is refused as having no compatible environment; set to By
// account it goes to a server.
func TestRunMachine_AMachineOnAnotherDistribution_NeverLocal(t *testing.T) {
	for name, router := range map[string]*models.MachineTemplate{
		"named image":    {InstanceType: "s", Name: "router", CompatibleInstanceTypes: []models.ScenarioInstanceType{{InstanceType: "alpine", OsType: "apk"}}},
		"package family": {InstanceType: "s", Name: "router", OsType: "apk"},
	} {
		t.Run(name, func(t *testing.T) {
			db := freshTestDB(t)
			require.NoError(t, db.Create(&configModels.Feature{Key: terminalServices.LocalMachinesFeatureKey, Name: "x", Enabled: true}).Error)
			lab := localLabOf(t, db, 1)
			lab.Machines = append(lab.Machines, models.ScenarioMachine{Name: "router", Order: 1, MachineTemplate: router})
			plan := &paymentModels.SubscriptionPlan{LocalMachines: paymentModels.LocalMachinesByAccountDefault}

			_, err := services.ReadMachineSwitches(db).RunMachine(db, &lab, services.RunRequest{Plan: plan})
			require.ErrorIs(t, err, services.ErrNoBrowserImage)

			lab.Machine = models.ScenarioMachineByAccount
			got, err := services.ReadMachineSwitches(db).RunMachine(db, &lab, services.RunRequest{Plan: plan})
			require.NoError(t, err)
			assert.Equal(t, incus, got.Machine)
		})
	}
}

// A machine that names Debian, or the Debian package family, or nothing at
// all, runs on the browser's image.
func TestRunMachine_DebianMachines_MayRunLocally(t *testing.T) {
	db := freshTestDB(t)
	require.NoError(t, db.Create(&configModels.Feature{Key: terminalServices.LocalMachinesFeatureKey, Name: "x", Enabled: true}).Error)
	lab := localLabOf(t, db, 1)
	lab.Machines = append(lab.Machines,
		models.ScenarioMachine{Name: "a", Order: 1, MachineTemplate: &models.MachineTemplate{InstanceType: "s", CompatibleInstanceTypes: []models.ScenarioInstanceType{{InstanceType: "Debian"}}}},
		models.ScenarioMachine{Name: "b", Order: 2, MachineTemplate: &models.MachineTemplate{InstanceType: "s", OsType: "deb"}})
	plan := &paymentModels.SubscriptionPlan{LocalMachines: paymentModels.LocalMachinesByAccountDefault}

	got, err := services.ReadMachineSwitches(db).RunMachine(db, &lab, services.RunRequest{Plan: plan})

	require.NoError(t, err)
	assert.Equal(t, local, got.Machine)
}

// A By account lab on a plan that gives a container goes there when the
// learner's browser cannot run it, and the card says so.
func TestBrowserFallback_ByAccountLabOnAPlanWithServers_Server(t *testing.T) {
	for _, plan := range []string{paymentModels.LocalMachinesOff, paymentModels.LocalMachinesAllowed, paymentModels.LocalMachinesByAccountDefault} {
		got := services.BrowserFallback(services.MachineContext{SwitchOn: true, PlanSetting: plan, ScenarioMachine: models.ScenarioMachineByAccount})
		assert.Equal(t, services.BrowserFallbackServer, got, plan)
	}
}

// A Local lab has no container to go to, nor a By account lab on a plan that
// runs labs in the browser only: the run is refused.
func TestBrowserFallback_LocalLabOrBrowserOnlyPlan_None(t *testing.T) {
	cases := map[string]services.MachineContext{
		"local lab, paid plan":         {PlanSetting: paymentModels.LocalMachinesAllowed, ScenarioMachine: models.ScenarioMachineLocal},
		"local lab, browser only":      {PlanSetting: paymentModels.LocalMachinesBrowserOnly, ScenarioMachine: models.ScenarioMachineLocal},
		"by account lab, browser only": {PlanSetting: paymentModels.LocalMachinesBrowserOnly, ScenarioMachine: models.ScenarioMachineByAccount},
	}
	for name, ctx := range cases {
		ctx.SwitchOn = true
		assert.Equal(t, services.BrowserFallbackNone, services.BrowserFallback(ctx), name)
	}
}

// The card's fallback is the decision's: wherever a run goes to the browser,
// the same run from a browser that cannot run it goes to a container exactly
// when the fallback says "server".
func TestBrowserFallback_AgreesWithTheDecision(t *testing.T) {
	plans := []string{paymentModels.LocalMachinesOff, paymentModels.LocalMachinesAllowed, paymentModels.LocalMachinesByAccountDefault, paymentModels.LocalMachinesBrowserOnly}
	for _, plan := range plans {
		for _, scenario := range []string{models.ScenarioMachineLocal, models.ScenarioMachineByAccount} {
			ctx := services.MachineContext{SwitchOn: true, PlanSetting: plan, ScenarioMachine: scenario}
			if wanted, err := services.ScenarioMachine(ctx); err != nil || wanted.Machine != local {
				continue
			}
			ctx.LocalMachineUnavailable = "memory"
			decision, err := services.ScenarioMachine(ctx)
			toServer := err == nil && decision.Machine == incus
			assert.Equal(t, toServer, services.BrowserFallback(ctx) == services.BrowserFallbackServer, "plan=%s scenario=%s", plan, scenario)
		}
	}
}
