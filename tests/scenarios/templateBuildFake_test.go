package scenarios_test

// A fake tt-backend for template builds, on top of newPersistenceTTBackend:
// two backends (b1 connected, b2 not), one Debian distribution, and the admin
// template-build routes, recording what ocf-core asks.

import (
	"cmp"
	"encoding/json"
	"io"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"

	ttServices "soli/formations/src/terminalTrainer/services"
)

// buildEnvKey is the env keys tt-backend accepts on a build (400 otherwise).
var buildEnvKey = regexp.MustCompile(`^OCF_[A-Z_]+$`)

type recordedBuildRequest struct {
	Backend string
	ttServices.TemplateBuildRequest
}

type fakeTemplateBuildTT struct {
	mu sync.Mutex
	// withoutBuildRoutes plays a tt-backend older than template builds.
	withoutBuildRoutes bool
	// refuseBuild, when set, answers POST /admin/template-builds with it,
	// under refuseStatus (400 when unset).
	refuseBuild  string
	refuseStatus int
	// status answers GET /admin/template-builds/{hash}; absent is a 404.
	status   map[string]ttServices.TemplateBuildStatus
	requests []recordedBuildRequest
	deleted  []string // backend/hash
	// running holds backend/hash of builds still running: DELETE answers 409.
	running map[string]bool
	// sessions are the bodies of POST /sessions; missingBuild answers the
	// first one naming a template build with 409 template_build_missing.
	sessions     []map[string]any
	missingBuild bool
	// ignoresTemplateBuild plays a tt-backend that did not copy the build:
	// applied_config carries template_build only when the container was
	// really copied, and is absent otherwise.
	ignoresTemplateBuild bool
	// launch is the fake this one stands on: execs, build-complete calls.
	launch *persistenceRecorder
}

func (f *fakeTemplateBuildTT) requested() []recordedBuildRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]recordedBuildRequest(nil), f.requests...)
}

func (f *fakeTemplateBuildTT) sessionBodies() []map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]map[string]any(nil), f.sessions...)
}

func newFakeTemplateBuildTT(t *testing.T) *fakeTemplateBuildTT {
	t.Helper()
	fake := &fakeTemplateBuildTT{status: map[string]ttServices.TemplateBuildStatus{}, running: map[string]bool{}}
	srv, rec := newPersistenceTTBackend(t)
	rec.intercept = fake.serve
	fake.launch = rec
	configureTTServerForPersistence(t, srv.URL)
	return fake
}

func writeJSON(w http.ResponseWriter, code int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(body)
}

// serve answers what differs from newPersistenceTTBackend, and reports
// whether it did.
func (f *fakeTemplateBuildTT) serve(w http.ResponseWriter, r *http.Request) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	path := r.URL.Path
	switch {
	case path == "/1.0/backends":
		writeJSON(w, 200, []map[string]any{{"id": "b1", "connected": true, "is_default": true}, {"id": "b2", "connected": false}})
	case path == "/1.0/distributions":
		writeJSON(w, 200, []map[string]any{{"name": "debian-12", "prefix": "deb", "os_type": "deb", "is_global": true,
			"min_size_key": "xs", "default_size_key": "s", "supported_features": []string{"network"}}})
	case path == "/1.0/features":
		writeJSON(w, 200, []map[string]any{{"key": "network", "name": "Network", "profile_name": "network"}})
	case strings.HasPrefix(path, "/1.0/admin/template-builds"):
		f.serveBuilds(w, r, r.URL.Query().Get("backend"), strings.TrimPrefix(strings.TrimPrefix(path, "/1.0/admin/template-builds"), "/"))
	case path == "/1.0/sessions" && r.Method == http.MethodPost:
		f.serveSession(w, r)
	default:
		return false
	}
	return true
}

func (f *fakeTemplateBuildTT) serveBuilds(w http.ResponseWriter, r *http.Request, backend, hash string) {
	if f.withoutBuildRoutes {
		http.Error(w, "404 page not found", http.StatusNotFound)
		return
	}
	switch r.Method {
	case http.MethodPost:
		if f.refuseBuild != "" {
			http.Error(w, f.refuseBuild, cmp.Or(f.refuseStatus, http.StatusBadRequest))
			return
		}
		var request ttServices.TemplateBuildRequest
		_ = json.NewDecoder(r.Body).Decode(&request)
		for key := range request.Env {
			if !buildEnvKey.MatchString(key) {
				http.Error(w, "env key "+key+" must match ^OCF_[A-Z_]+$", http.StatusBadRequest)
				return
			}
		}
		f.requests = append(f.requests, recordedBuildRequest{Backend: backend, TemplateBuildRequest: request})
		writeJSON(w, http.StatusAccepted, ttServices.TemplateBuildStatus{Hash: request.Hash, Status: "building", Message: "Starting the template build..."})
	case http.MethodGet:
		status, ok := f.status[backend+"/"+hash]
		if !ok {
			http.Error(w, "template build not found", http.StatusNotFound)
			return
		}
		writeJSON(w, 200, status)
	case http.MethodDelete:
		if f.running[backend+"/"+hash] {
			http.Error(w, "template build is running", http.StatusConflict)
			return
		}
		f.deleted = append(f.deleted, backend+"/"+hash)
		writeJSON(w, 200, map[string]any{"success": true})
	}
}

func (f *fakeTemplateBuildTT) serveSession(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(r.Body)
	body := map[string]any{}
	_ = json.Unmarshal(raw, &body)
	f.sessions = append(f.sessions, body)
	if build, named := body["template_build"]; named && f.missingBuild {
		f.missingBuild = false
		http.Error(w, "template_build_missing: no ready build "+build.(string)+" on this backend", http.StatusConflict)
		return
	}
	answer := map[string]any{"id": "fake-sess-" + uuid.NewString(), "expires_at": 4102444800, "backend": "b1", "status": 0}
	if build, named := body["template_build"]; named && !f.ignoresTemplateBuild {
		answer["applied_config"] = map[string]any{"template_build": build}
	}
	writeJSON(w, 200, answer)
}
