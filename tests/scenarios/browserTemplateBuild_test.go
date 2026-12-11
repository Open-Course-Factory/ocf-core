package scenarios_test

// Template builds for the machines of the learner's browser: a build service
// of their own (local-machine-image template-builds/) makes an image layer of
// what a template's setup script leaves, and a run boots it instead of running
// the script.

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"soli/formations/src/scenarios/models"
	"soli/formations/src/scenarios/services"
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
		"layer": map[string]any{"file": "5tack001/labinux-template-" + hash + "-feed.erofs", "size": 13_000_000, "on": []string{"ba5e", "0e7"}}}
}

func TestBrowserBuild_Ready_ItsLayerIsKeptUntilItIsLost(t *testing.T) {
	db := freshTestDB(t)
	newFakeTemplateBuildTT(t)
	browser := newFakeBrowserBuilds(t)
	template := browserTemplate(t, db, nil)
	require.NoError(t, models.RecordTemplateBuild(db, template.RecipeHash, browserBuildBackend, models.TemplateBuildBuilding, ""))
	browser.readyWithLayer(template.RecipeHash)

	services.NewTemplateBuildService(db).SweepBuilds()

	build := buildOn(db, template.RecipeHash, browserBuildBackend)
	require.NotNil(t, build)
	assert.Equal(t, models.TemplateBuildReady, build.Status)
	assert.Equal(t, models.TemplateLayer{File: "5tack001/labinux-template-" + template.RecipeHash + "-feed.erofs", Size: 13_000_000, On: []string{"ba5e", "0e7"}}, build.Layer)

	delete(browser.status, template.RecipeHash)
	_, err := services.NewTemplateBuildService(db).RefreshBuilds(template.RecipeHash)

	require.NoError(t, err)
	build = buildOn(db, template.RecipeHash, browserBuildBackend)
	assert.Equal(t, models.TemplateBuildError, build.Status)
	assert.Zero(t, build.Layer)
}
