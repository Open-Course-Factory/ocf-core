package scenarios_test

// Template builds for the machines of the learner's browser: a build service
// of their own (local-machine-image template-builds/) makes an image layer of
// what a template's setup script leaves, and a run boots it instead of running
// the script.

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"soli/formations/src/scenarios/dto"
	"soli/formations/src/scenarios/models"
	"soli/formations/src/scenarios/services"
	terminalModels "soli/formations/src/terminalTrainer/models"
	ttServices "soli/formations/src/terminalTrainer/services"
)

// browserBuildBackend is the backend the fake build service builds on.
const browserBuildBackend = "browser/5tack001"

// fakeBrowserBuilds plays the build service as its README says it answers:
// one backend, Debian containers, no feature but the network.
type fakeBrowserBuilds struct {
	mu       sync.Mutex
	backend  string
	status   map[string]map[string]any // by hash; absent is a 404
	requests []ttServices.TemplateBuildRequest
	deleted  []string
	calls    int
	server   *httptest.Server
}

// newFakeBrowserBuilds serves the build service and configures core with it.
func newFakeBrowserBuilds(t *testing.T) *fakeBrowserBuilds {
	t.Helper()
	fake := &fakeBrowserBuilds{backend: browserBuildBackend, status: map[string]map[string]any{}}
	fake.server = httptest.NewServer(fake)
	t.Cleanup(fake.server.Close)
	t.Setenv("LABINUX_BUILDS_URL", fake.server.URL)
	t.Setenv("LABINUX_BUILDS_API_KEY", "builds-key")
	t.Setenv("LABINUX_BUILDS_LAYERS_URL", "https://layers.example.org/")
	return fake
}

func (f *fakeBrowserBuilds) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	hash := strings.TrimPrefix(strings.TrimPrefix(r.URL.Path, "/1.0/admin/template-builds"), "/")
	switch asked := r.URL.Query().Get("backend"); {
	case r.Header.Get("X-API-Key") != "builds-key":
		http.Error(w, "Unauthorized: Admin API key required", http.StatusUnauthorized)
	case r.URL.Path == "/1.0/backends":
		writeJSON(w, 200, []map[string]any{{"id": f.backend, "name": "Browser", "connected": true, "is_default": true}})
	case asked != f.backend:
		http.Error(w, "Backend '"+asked+"' unavailable: this service builds on '"+f.backend+"'", http.StatusBadRequest)
	case r.Method == http.MethodPost:
		f.create(w, r)
	case r.Method == http.MethodGet:
		if status, ok := f.status[hash]; ok {
			writeJSON(w, 200, status)
			return
		}
		http.Error(w, "template build not found", http.StatusNotFound)
	case r.Method == http.MethodDelete:
		f.deleted = append(f.deleted, hash)
		writeJSON(w, 200, map[string]any{"success": true})
	}
}

func (f *fakeBrowserBuilds) create(w http.ResponseWriter, r *http.Request) {
	var request ttServices.TemplateBuildRequest
	_ = json.NewDecoder(r.Body).Decode(&request)
	if request.Distribution != "debian" {
		http.Error(w, "distribution '"+request.Distribution+"' not found", http.StatusNotFound)
		return
	}
	for feature, on := range request.Features {
		if on && feature != "network" {
			http.Error(w, "a browser machine has no feature '"+feature+"'", http.StatusBadRequest)
			return
		}
	}
	f.requests = append(f.requests, request)
	writeJSON(w, http.StatusAccepted, map[string]any{"hash": request.Hash, "status": "building", "message": "Waiting for the builds before it"})
}

func (f *fakeBrowserBuilds) requested() []ttServices.TemplateBuildRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]ttServices.TemplateBuildRequest(nil), f.requests...)
}

// browserTemplate is a public template the browser may build, changed by change.
func browserTemplate(t *testing.T, db *gorm.DB, change func(*models.MachineTemplate)) models.MachineTemplate {
	t.Helper()
	template := models.MachineTemplate{Name: "router", IsPublic: true, InstanceType: "S", OsType: "deb", Prebuild: true, BrowserReady: true,
		InstanceKind: models.InstanceKindContainer, SetupScript: "apt-get install -y frr", BuildFeatures: `["network"]`}
	if change != nil {
		change(&template)
	}
	require.NoError(t, db.Create(&template).Error)
	return reloadTemplate(t, db, template.ID)
}

func buildOn(db *gorm.DB, hash, backend string) *models.TemplateBuild {
	for _, build := range storedBuilds(db, hash) {
		if build.Backend == backend {
			return &build
		}
	}
	return nil
}

func TestBrowserBuild_PublicBrowserReadyTemplate_AskedAsARunRunsIt(t *testing.T) {
	db := freshTestDB(t)
	servers := newFakeTemplateBuildTT(t)
	browser := newFakeBrowserBuilds(t)
	template := browserTemplate(t, db, nil)

	services.NewTemplateBuildService(db).RequestBuilds(template)

	require.Len(t, browser.requested(), 1)
	request := browser.requested()[0]
	assert.Equal(t, template.RecipeHash, request.Hash)
	assert.Equal(t, asRun("apt-get install -y frr"), request.Script)
	assert.Equal(t, map[string]bool{"network": true}, request.Features)
	build := buildOn(db, template.RecipeHash, browserBuildBackend)
	require.NotNil(t, build)
	assert.Equal(t, models.TemplateBuildBuilding, build.Status)
	assert.Len(t, servers.requested(), 1, "the servers build it too")
}

// Everything the build service publishes is public, so only public templates
// go there, and only the machines a browser runs.
func TestBrowserBuild_OtherTemplates_NeverSentToTheService(t *testing.T) {
	for name, change := range map[string]func(*models.MachineTemplate){
		"an organization's": func(m *models.MachineTemplate) { org := uuid.New(); m.IsPublic, m.OrganizationID = false, &org },
		"not browser ready": func(m *models.MachineTemplate) { m.BrowserReady = false },
		"virtual machine":   func(m *models.MachineTemplate) { m.InstanceKind = models.InstanceKindVM },
		"extra disk": func(m *models.MachineTemplate) {
			m.Disks = []models.MachineDisk{{Name: "data", SizeGB: 1, Type: "filesystem", Path: "/srv"}}
		},
		"another system": func(m *models.MachineTemplate) { m.OsType = "apk" },
		"prebuild off":   func(m *models.MachineTemplate) { m.Prebuild = false },
	} {
		t.Run(name, func(t *testing.T) {
			db := freshTestDB(t)
			newFakeTemplateBuildTT(t)
			browser := newFakeBrowserBuilds(t)
			template := browserTemplate(t, db, change)
			switchMachineTemplates(t, db, true)

			services.NewTemplateBuildService(db).RequestBuilds(template)
			services.NewTemplateBuildService(db).SweepBuilds()

			assert.Empty(t, browser.requested())
		})
	}
}

// The service moved to another base: its backend has another name, and the
// sweep forgets the builds of the older one and asks for new ones.
func TestBrowserBuildSweep_NewStack_OldBuildsForgottenAndAskedAgain(t *testing.T) {
	db := freshTestDB(t)
	newFakeTemplateBuildTT(t)
	browser := newFakeBrowserBuilds(t)
	switchMachineTemplates(t, db, true)
	template := browserTemplate(t, db, nil)
	require.NoError(t, models.RecordTemplateBuild(db, template.RecipeHash, "browser/01dstack", models.TemplateBuildReady, ""))
	require.NoError(t, models.RecordTemplateBuild(db, template.RecipeHash, "b1", models.TemplateBuildReady, ""))

	services.NewTemplateBuildService(db).SweepBuilds()

	assert.Nil(t, buildOn(db, template.RecipeHash, "browser/01dstack"))
	assert.NotNil(t, buildOn(db, template.RecipeHash, browserBuildBackend))
	assert.NotNil(t, buildOn(db, template.RecipeHash, "b1"), "the servers' build is none of the service's business")
	assert.Len(t, browser.requested(), 1)
}

// A runtime that does not answer keeps its builds, and holds no other back.
func TestBrowserBuildSweep_OneRuntimeDown_ItsBuildsKeptTheOtherSwept(t *testing.T) {
	for down, kept := range map[string]string{"build service": browserBuildBackend, "terminal servers": "gone-server"} {
		t.Run(down, func(t *testing.T) {
			db := freshTestDB(t)
			newFakeTemplateBuildTT(t)
			browser := newFakeBrowserBuilds(t)
			switchMachineTemplates(t, db, true)
			template := browserTemplate(t, db, nil)
			require.NoError(t, models.RecordTemplateBuild(db, template.RecipeHash, kept, models.TemplateBuildReady, ""))
			asked := "b1"
			if down == "build service" {
				browser.server.Close()
			} else {
				t.Setenv("TERMINAL_TRAINER_URL", "http://127.0.0.1:1")
				asked = browserBuildBackend
			}

			services.NewTemplateBuildService(db).SweepBuilds()

			require.NotNil(t, buildOn(db, template.RecipeHash, kept))
			assert.Equal(t, models.TemplateBuildReady, buildOn(db, template.RecipeHash, kept).Status)
			assert.NotNil(t, buildOn(db, template.RecipeHash, asked), "the other runtime is swept")
		})
	}
}

// Without the build service's address, a sweep is the one it always was.
func TestBrowserBuildSweep_NoServiceConfigured_OnlyTheServersAreSwept(t *testing.T) {
	db := freshTestDB(t)
	servers := newFakeTemplateBuildTT(t)
	switchMachineTemplates(t, db, true)
	template := browserTemplate(t, db, nil)

	services.NewTemplateBuildService(db).SweepBuilds()

	assert.Len(t, servers.requested(), 1)
	assert.Len(t, storedBuilds(db, template.RecipeHash), 1)
}

// A frozen copy shares its original's recipe, and may predate its browser
// mark: the marked one is still built.
func TestBrowserBuildSweep_RecipeSharedWithATemplateNotForTheBrowser_StillAsked(t *testing.T) {
	db := freshTestDB(t)
	newFakeTemplateBuildTT(t)
	browser := newFakeBrowserBuilds(t)
	switchMachineTemplates(t, db, true)
	older := browserTemplate(t, db, func(m *models.MachineTemplate) { m.BrowserReady = false })
	template := browserTemplate(t, db, nil)
	require.Equal(t, older.RecipeHash, template.RecipeHash)

	services.NewTemplateBuildService(db).SweepBuilds()

	assert.Len(t, browser.requested(), 1)
}

// readyWithLayer has the service answer hash's build ready, its layer stored.
func (f *fakeBrowserBuilds) readyWithLayer(hash string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.status[hash] = map[string]any{"hash": hash, "status": "ready", "message": "Template is ready",
		"layer": map[string]any{"file": "5tack001/labinux-template-" + hash + "-feed.erofs", "size": 13_000_000, "on": []string{"ba5e", "0e7"}, "sha256": layerSHA256}}
}

func TestBrowserBuild_Ready_ItsLayerIsKeptUntilItIsLost(t *testing.T) {
	db := freshTestDB(t)
	newFakeTemplateBuildTT(t)
	browser := newFakeBrowserBuilds(t)
	template := browserTemplate(t, db, nil)
	require.NoError(t, models.RecordTemplateBuild(db, template.RecipeHash, browserBuildBackend, models.TemplateBuildBuilding, ""))
	browser.readyWithLayer(template.RecipeHash)

	services.NewTemplateBuildService(db).RefreshRunningBuilds()

	build := buildOn(db, template.RecipeHash, browserBuildBackend)
	require.NotNil(t, build)
	assert.Equal(t, models.TemplateBuildReady, build.Status)
	assert.Equal(t, models.TemplateLayer{File: "5tack001/labinux-template-" + template.RecipeHash + "-feed.erofs", Size: 13_000_000, On: []string{"ba5e", "0e7"},
		SHA256: layerSHA256}, build.Layer, "the page checks the layer's bytes against its SHA-256 before it mounts it")

	delete(browser.status, template.RecipeHash)
	_, err := services.NewTemplateBuildService(db).RefreshBuilds(template.RecipeHash)

	require.NoError(t, err)
	build = buildOn(db, template.RecipeHash, browserBuildBackend)
	assert.Equal(t, models.TemplateBuildError, build.Status)
	assert.Zero(t, build.Layer)
}

// newPrebuiltBrowserLab is a browser lab whose router has a ready build, its
// layer on the fake build service; its main machine has no script.
func newPrebuiltBrowserLab(t *testing.T) (labRunFixture, *fakeBrowserBuilds, string) {
	t.Helper()
	f := newBrowserLabFixture(t)
	builds := newFakeBrowserBuilds(t)
	var router models.MachineTemplate
	require.NoError(t, f.db.First(&router, "name = ?", "router").Error)
	require.NoError(t, f.db.Model(&router).Updates(map[string]any{"setup_script": "echo router-setup", "prebuild": true, "browser_ready": true}).Error)
	require.NoError(t, models.RefreshRecipeHash(f.db, router.ID))
	hash := reloadTemplate(t, f.db, router.ID).RecipeHash
	builds.readyWithLayer(hash)
	require.NoError(t, models.RecordTemplateLayer(f.db, hash, browserBuildBackend, models.TemplateBuildReady, "",
		models.TemplateLayer{File: "5tack001/labinux-template-" + hash + "-feed.erofs", Size: 13_000_000, On: []string{"ba5e", "0e7"}, SHA256: layerSHA256}))
	return f, builds, hash
}

// layerSHA256 is the SHA-256 of the fake build service's layers.
const layerSHA256 = "feed0000feed0000feed0000feed0000feed0000feed0000feed0000feed0000"

func TestLaunchBrowserLab_ReadyBuild_TheMachineIsToBootItsLayer(t *testing.T) {
	f, builds, hash := newPrebuiltBrowserLab(t)
	builds.server.Close() // a ready layer is used with the service down

	require.Equal(t, http.StatusOK, f.launch(t).Code)

	terminals := f.labTerminals(t)
	assert.Equal(t, hash, terminals["router"].TemplateBuild)
	assert.Empty(t, terminals[f.lab.MainMachine().Name].TemplateBuild)
}

// Between a new stack and the next sweep, both are ready: the newest is used.
func TestReadyTemplateBuild_TwoStacks_TheNewest(t *testing.T) {
	db := freshTestDB(t)
	for backend, age := range map[string]time.Duration{"browser/01d": 2 * time.Hour, "browser/new": time.Hour, "b1": 0} {
		require.NoError(t, models.RecordTemplateBuild(db, "0123456789abcdef", backend, models.TemplateBuildReady, ""))
		require.NoError(t, db.Model(&models.TemplateBuild{}).Where("backend = ?", backend).UpdateColumn("created_at", time.Now().Add(-age)).Error)
	}

	build, err := models.ReadyTemplateBuild(db, "0123456789abcdef", terminalModels.LocalBackend)

	require.NoError(t, err)
	require.NotNil(t, build)
	assert.Equal(t, "browser/new", build.Backend)
}

// The service refuses a feature a browser machine has not: the build says so.
func TestBrowserBuild_FeatureTheBrowserHasNot_TheBuildSaysWhy(t *testing.T) {
	db := freshTestDB(t)
	newFakeTemplateBuildTT(t)
	newFakeBrowserBuilds(t)
	template := browserTemplate(t, db, func(m *models.MachineTemplate) { m.RequiredFeatures = `["docker"]` })

	services.NewTemplateBuildService(db).RequestBuilds(template)

	build := buildOn(db, template.RecipeHash, browserBuildBackend)
	require.NotNil(t, build)
	assert.Equal(t, models.TemplateBuildError, build.Status)
	assert.Equal(t, "a browser machine has no feature 'docker'", build.Message)
}

func TestLaunchBrowserLab_NoUsableBuild_TheMachineBuildsItself(t *testing.T) {
	for name, undo := range map[string]func(t *testing.T, f labRunFixture, hash string){
		"still building": func(t *testing.T, f labRunFixture, hash string) {
			require.NoError(t, models.RecordTemplateBuild(f.db, hash, browserBuildBackend, models.TemplateBuildBuilding, ""))
		},
		"only a server's": func(t *testing.T, f labRunFixture, hash string) {
			require.NoError(t, f.db.Model(&models.TemplateBuild{}).Where("hash = ?", hash).Update("backend", "b1").Error)
		},
		"no service configured": func(t *testing.T, _ labRunFixture, _ string) { t.Setenv("LABINUX_BUILDS_URL", "") },
		"prebuild switched off": func(t *testing.T, f labRunFixture, _ string) {
			require.NoError(t, f.db.Model(&models.MachineTemplate{}).Where("name = ?", "router").Update("prebuild", false).Error)
		},
	} {
		t.Run(name, func(t *testing.T) {
			f, _, hash := newPrebuiltBrowserLab(t)
			undo(t, f, hash)

			require.Equal(t, http.StatusOK, f.launch(t).Code)

			assert.Empty(t, f.labTerminals(t)["router"].TemplateBuild)
		})
	}
}

// layeredMachines plays the machines of a browser lab: each answers for the
// layer it booted, by terminal, and keeps the scripts it was asked to run.
type layeredMachines struct {
	mu      sync.Mutex
	booted  map[string]string // the recipe in the machine's layer; none, no layer
	away    int               // how many times the layer is asked of a tab that left
	failing bool              // the question fails, the tab still there
	scripts map[string][]string
	onAsk   func()
	// reloadOn is a script the tab is reloaded under, once: every machine
	// comes back without its layer.
	reloadOn string
	onScript func(script string)
}

func (m *layeredMachines) ExecInContainer(sessionID string, command []string, _ map[string]string, _ int) (int, string, string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if slices.Equal(command, []string{"cat", "/usr/lib/kw-layers/template"}) {
		if m.onAsk != nil {
			m.onAsk()
		}
		if m.away > 0 {
			m.away--
			return -1, "", "", services.ErrNoMachineAgent
		}
		if m.failing {
			return -1, "", "", errors.New("the machine did not answer in time")
		}
		if recipe := m.booted[sessionID]; recipe != "" {
			return 0, recipe + "\n", "", nil
		}
		return 1, "", "cat: no such file", nil
	}
	script := strings.Join(command, " ")
	if m.reloadOn != "" && strings.Contains(script, m.reloadOn) {
		m.reloadOn, m.booted = "", nil
		return -1, "", "", services.ErrNoMachineAgent
	}
	if m.onScript != nil {
		m.onScript(script)
	}
	if m.scripts == nil {
		m.scripts = map[string][]string{}
	}
	m.scripts[sessionID] = append(m.scripts[sessionID], script)
	return 0, "", "", nil
}

func (m *layeredMachines) PushFile(string, string, string, string) error { return nil }
func (m *layeredMachines) WriteToConsole(string, string) error           { return nil }
func (m *layeredMachines) VerifyStep(string, *models.ScenarioStep) (bool, string, error) {
	return true, "", nil
}
func (m *layeredMachines) BuildOn(string) func()    { return func() {} }
func (m *layeredMachines) AwaitMachine(string) bool { return true }

func (m *layeredMachines) ran(sessionID, script string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return strings.Contains(strings.Join(m.scripts[sessionID], "\n"), script)
}

// offeredRun is a run of f's lab in the browser whose router was offered the
// build of hash: its machines' terminals, started and not built yet.
func offeredRun(t *testing.T, f labRunFixture, hash string) (main, router string) {
	t.Helper()
	main, router = terminalModels.LocalSessionIDPrefix+"main-"+uuid.NewString()[:8], terminalModels.LocalSessionIDPrefix+"router-"+uuid.NewString()[:8]
	for name, sessionID := range map[string]string{f.lab.MainMachine().Name: main, "router": router} {
		terminal := terminalModels.Terminal{SessionID: sessionID, UserID: f.learner, State: terminalModels.StateRunning,
			ExpiresAt: time.Now().Add(time.Hour), Backend: terminalModels.LocalBackend, LabRunID: "browser-run", LabMachine: name}
		if name == "router" {
			terminal.TemplateBuild = hash
		}
		require.NoError(t, f.db.Create(&terminal).Error)
	}
	return main, router
}

func terminalRow(t *testing.T, db *gorm.DB, sessionID string) terminalModels.Terminal {
	t.Helper()
	var terminal terminalModels.Terminal
	require.NoError(t, db.First(&terminal, "session_id = ?", sessionID).Error)
	return terminal
}

func buildRunOn(t *testing.T, f labRunFixture, machines *layeredMachines, main string) {
	t.Helper()
	session, err := services.NewScenarioSessionService(f.db, &mockFlagService{}, machines).StartScenario(f.learner, f.lab.ID, main, "")
	require.NoError(t, err)
	require.Equal(t, "active", waitForSetupDone(t, f.db, session.ID))
}

func TestBrowserLabBuild_MachineHasItsLayer_TheScriptIsSkipped(t *testing.T) {
	f, _, hash := newPrebuiltBrowserLab(t)
	main, router := offeredRun(t, f, hash)
	machines := &layeredMachines{booted: map[string]string{router: hash}}

	buildRunOn(t, f, machines, main)

	assert.False(t, machines.ran(router, "router-setup"))
	assert.Equal(t, hash, terminalRow(t, f.db, router).TemplateBuild)
	assert.Equal(t, terminalModels.BuildStateCopied, terminalRow(t, f.db, router).BuildState)
	assert.Equal(t, terminalModels.BuildStateReady, terminalRow(t, f.db, main).BuildState)
}

// Whatever kept the layer out of the machine, its script runs and nothing
// says it was copied, a step's script following or not.
func TestBrowserLabBuild_MachineWithoutItsLayer_TheScriptRuns(t *testing.T) {
	for name, machines := range map[string]*layeredMachines{
		"no layer":         {},
		"another recipe's": {booted: map[string]string{"router": "0ther0ther0ther0"}},
		"question unheard": {failing: true},
	} {
		for _, stepScript := range []string{"", "echo router-step"} {
			t.Run(name+" "+stepScript, func(t *testing.T) {
				f, _, hash := newPrebuiltBrowserLab(t)
				require.NoError(t, f.db.Model(&models.ScenarioStep{}).Where("scenario_id = ?", f.lab.ID).Update("background_script", stepScript).Error)
				main, router := offeredRun(t, f, hash)
				played := &layeredMachines{failing: machines.failing, booted: map[string]string{router: machines.booted["router"]}}

				buildRunOn(t, f, played, main)

				assert.True(t, played.ran(router, "router-setup"))
				assert.Empty(t, terminalRow(t, f.db, router).TemplateBuild)
				assert.Equal(t, terminalModels.BuildStateReady, terminalRow(t, f.db, router).BuildState)
			})
		}
	}
}

// The tab left before its machine answered: the build starts over on the
// machine that comes back, and asks it again.
func TestBrowserLabBuild_TabReloadedBeforeTheAnswer_AskedAgain(t *testing.T) {
	f, _, hash := newPrebuiltBrowserLab(t)
	main, router := offeredRun(t, f, hash)
	machines := &layeredMachines{away: 1, booted: map[string]string{router: hash}}

	buildRunOn(t, f, machines, main)

	assert.False(t, machines.ran(router, "router-setup"))
	assert.Equal(t, terminalModels.BuildStateCopied, terminalRow(t, f.db, router).BuildState)
}

// The tab is reloaded after the script was skipped, and the machine comes
// back without its layer: it is asked again, and its script runs.
func TestBrowserLabBuild_TabReloadedWithoutTheLayer_TheScriptRuns(t *testing.T) {
	f, _, hash := newPrebuiltBrowserLab(t)
	require.NoError(t, f.db.Model(&models.ScenarioStep{}).Where("scenario_id = ?", f.lab.ID).Update("background_script", "echo router-step").Error)
	main, router := offeredRun(t, f, hash)
	machines := &layeredMachines{booted: map[string]string{router: hash}, reloadOn: "router-step"}

	buildRunOn(t, f, machines, main)

	assert.True(t, machines.ran(router, "router-setup"))
	assert.True(t, machines.ran(router, "router-step"))
	assert.Equal(t, terminalModels.BuildStateReady, terminalRow(t, f.db, router).BuildState)
}

// The layer's file is gone from the bucket: the build is no longer offered.
// One the service still has, left out by the page, stays ready.
func TestBrowserLabBuild_LayerRefused_TheBuildIsCheckedAtTheService(t *testing.T) {
	for name, want := range map[string]string{"file gone": models.TemplateBuildError, "file there": models.TemplateBuildReady} {
		t.Run(name, func(t *testing.T) {
			f, builds, hash := newPrebuiltBrowserLab(t)
			if name == "file gone" {
				delete(builds.status, hash)
			}
			main, _ := offeredRun(t, f, hash)

			buildRunOn(t, f, &layeredMachines{}, main)

			require.Eventually(t, func() bool { return builds.callCount() > 0 && buildOn(f.db, hash, browserBuildBackend).Status == want },
				5*time.Second, 20*time.Millisecond)
		})
	}
}

// The main machine is asked too, after the launch was answered: its tab boots
// only then.
func TestBrowserLabBuild_MainMachineOffered_TheLaunchDoesNotWait(t *testing.T) {
	f, _, hash := newPrebuiltBrowserLab(t)
	require.NoError(t, f.db.Model(&models.MachineTemplate{}).Where("id = ?", f.lab.MainMachine().MachineTemplateID).
		Update("setup_script", "echo main-setup").Error)
	main, router := offeredRun(t, f, hash)
	require.NoError(t, f.db.Model(&terminalModels.Terminal{}).Where("session_id = ?", main).Update("template_build", "ma1nma1nma1nma1n").Error)
	answered := make(chan struct{})
	machines := &layeredMachines{booted: map[string]string{main: "ma1nma1nma1nma1n", router: hash}, onAsk: func() { <-answered }}

	session, err := services.NewScenarioSessionService(f.db, &mockFlagService{}, machines).StartScenario(f.learner, f.lab.ID, main, "")

	require.NoError(t, err)
	assert.Equal(t, "provisioning", session.Status)
	close(answered)
	require.Equal(t, "active", waitForSetupDone(t, f.db, session.ID))
	assert.False(t, machines.ran(main, "main-setup"))
	assert.Equal(t, terminalModels.BuildStateCopied, terminalRow(t, f.db, main).BuildState)
}

func (f *fakeBrowserBuilds) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

// runLab is the lab of the run on main as the page reads it, its cables
// plugged in as they are drawn.
func runLab(t *testing.T, f labRunFixture, main string) map[string]dto.RunLabMachine {
	t.Helper()
	lab, err := services.RunLabOf(f.db, f.lab.ID, main)
	require.NoError(t, err)
	services.DescribeMachineNetworks(f.db, lab, "")
	machines := map[string]dto.RunLabMachine{}
	for _, machine := range lab.Machines {
		machines[machine.Name] = machine
	}
	return machines
}

// The page boots a machine offered a build over the network layer, which the
// template's layer was built on, with or without a lab cable; a machine
// offered none boots the network layer alone, as every browser machine.
func TestRunLab_MachineOfferedABuild_SaysWhichLayerToBoot(t *testing.T) {
	f, _, hash := newPrebuiltBrowserLab(t)
	main, _ := offeredRun(t, f, hash)

	machines := runLab(t, f, main)

	answer, err := json.Marshal(machines["router"].TemplateLayer)
	require.NoError(t, err)
	assert.JSONEq(t, `{"url":"https://layers.example.org/5tack001/labinux-template-`+hash+`-feed.erofs","size":13000000,"on":["ba5e","0e7"],"sha256":"`+layerSHA256+`"}`, string(answer))
	assert.Equal(t, []string{"network"}, machines["router"].Layers)
	assert.Nil(t, machines[f.lab.MainMachine().Name].TemplateLayer)
	assert.Equal(t, []string{"network"}, machines[f.lab.MainMachine().Name].Layers)
}

func TestRunLab_NoBuildToBoot_NoTemplateLayerIsNamed(t *testing.T) {
	for name, undo := range map[string]func(t *testing.T, f labRunFixture, hash, router string){
		"refused": func(t *testing.T, f labRunFixture, _, router string) {
			require.NoError(t, f.db.Model(&terminalModels.Terminal{}).Where("session_id = ?", router).Update("template_build", "").Error)
		},
		"build lost": func(t *testing.T, f labRunFixture, hash, _ string) {
			require.NoError(t, models.RecordTemplateBuild(f.db, hash, browserBuildBackend, models.TemplateBuildError, ""))
		},
		"build without a file": func(t *testing.T, f labRunFixture, hash, _ string) {
			require.NoError(t, models.RecordTemplateBuild(f.db, hash, browserBuildBackend, models.TemplateBuildReady, ""))
		},
		"no service configured": func(t *testing.T, _ labRunFixture, _, _ string) { t.Setenv("LABINUX_BUILDS_LAYERS_URL", "") },
		"on a server": func(t *testing.T, f labRunFixture, hash, _ string) {
			require.NoError(t, f.db.Exec("UPDATE terminals SET session_id = REPLACE(session_id, 'local-', ''), backend = 'browser'").Error)
		},
	} {
		t.Run(name, func(t *testing.T) {
			f, _, hash := newPrebuiltBrowserLab(t)
			main, router := offeredRun(t, f, hash)
			undo(t, f, hash, router)
			if name == "on a server" {
				main = strings.TrimPrefix(main, "local-")
			}

			machines := runLab(t, f, main)

			assert.Nil(t, machines["router"].TemplateLayer)
			if name == "on a server" {
				assert.Empty(t, machines["router"].Layers, "a server boots no layers")
			} else {
				assert.Equal(t, []string{"network"}, machines["router"].Layers, "every browser machine boots the network layer")
			}
		})
	}
}
