package scenarios_test

// A fake tt-backend for template builds: two backends (b1 connected, b2 not),
// one Debian distribution, and the admin template-build routes, recording
// what ocf-core asks.

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"

	ttServices "soli/formations/src/terminalTrainer/services"
)

type recordedBuildRequest struct {
	Backend string
	ttServices.TemplateBuildRequest
}

type fakeTemplateBuildTT struct {
	mu sync.Mutex
	// withoutBuildRoutes plays a tt-backend older than template builds.
	withoutBuildRoutes bool
	// refuseBuild, when set, answers POST /admin/template-builds 400 with it.
	refuseBuild string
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
	// ignoresTemplateBuild plays a tt-backend older than template builds:
	// it builds the session from the distribution and says nothing of it.
	ignoresTemplateBuild bool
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
	srv := httptest.NewServer(http.HandlerFunc(fake.serve))
	t.Cleanup(srv.Close)
	configureTTServerForPersistence(t, srv.URL)
	return fake
}

func writeJSON(w http.ResponseWriter, code int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(body)
}

func (f *fakeTemplateBuildTT) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	backend := r.URL.Query().Get("backend")
	path := r.URL.Path
	switch {
	case path == "/1.0/backends":
		writeJSON(w, 200, []map[string]any{{"id": "b1", "connected": true, "is_default": true}, {"id": "b2", "connected": false}})
	case path == "/1.0/distributions":
		writeJSON(w, 200, []map[string]any{{"name": "debian-12", "prefix": "deb", "os_type": "deb", "is_global": true,
			"min_size_key": "xs", "default_size_key": "s", "supported_features": []string{"network"}}})
	case path == "/1.0/sizes":
		writeJSON(w, 200, []map[string]any{{"key": "xs", "cpu": 1, "memory": "256MiB", "sort_order": 0},
			{"key": "s", "cpu": 1, "memory": "512MiB", "sort_order": 1}, {"key": "m", "cpu": 1, "memory": "1GiB", "sort_order": 2}})
	case path == "/1.0/features":
		writeJSON(w, 200, []map[string]any{{"key": "network", "name": "Network", "profile_name": "network"}})
	case path == "/1.0/metrics":
		writeJSON(w, 200, map[string]any{"ram_available_gb": 8.0, "ram_percent": 25.0})
	case path == "/1.0/terms":
		writeJSON(w, 200, map[string]any{"terms": "accepted", "hash": "deadbeef"})
	case strings.HasPrefix(path, "/1.0/admin/template-builds"):
		f.serveBuilds(w, r, backend, strings.TrimPrefix(strings.TrimPrefix(path, "/1.0/admin/template-builds"), "/"))
	case path == "/1.0/sessions" && r.Method == http.MethodPost:
		f.serveSession(w, r)
	case strings.HasPrefix(path, "/1.0/sessions/") && r.Method == http.MethodDelete:
		writeJSON(w, 200, map[string]any{})
	default:
		http.Error(w, "unexpected: "+r.Method+" "+path, http.StatusNotFound)
	}
}

func (f *fakeTemplateBuildTT) serveBuilds(w http.ResponseWriter, r *http.Request, backend, hash string) {
	if f.withoutBuildRoutes {
		http.Error(w, "404 page not found", http.StatusNotFound)
		return
	}
	switch r.Method {
	case http.MethodPost:
		if f.refuseBuild != "" {
			http.Error(w, f.refuseBuild, http.StatusBadRequest)
			return
		}
		var request ttServices.TemplateBuildRequest
		_ = json.NewDecoder(r.Body).Decode(&request)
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
