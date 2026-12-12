package services

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"soli/formations/src/terminalTrainer/dto"
	"soli/formations/src/utils"
)

// TemplateBuildRequest is tt-backend's POST /admin/template-builds body: the
// recipe a backend builds once, under its hash.
type TemplateBuildRequest struct {
	Hash         string          `json:"hash"`
	Distribution string          `json:"distribution"`
	InstanceKind string          `json:"instance_kind,omitempty"`
	Size         string          `json:"size"`
	Features     map[string]bool `json:"features,omitempty"`
	Script       string          `json:"script,omitempty"`
	// Env is the environment the script runs with, as a run's setup has it.
	Env map[string]string `json:"env,omitempty"`
}

// TemplateBuildStatus is how tt-backend reports a build.
type TemplateBuildStatus struct {
	Hash        string `json:"hash"`
	Status      string `json:"status"` // building, ready or error
	Message     string `json:"message"`
	ErrorDetail string `json:"error_detail,omitempty"`
	// Output is the end of what the setup script printed.
	Output string `json:"output,omitempty"`
	// Layer is a ready build's, from the browser's build service alone.
	Layer TemplateBuildLayer `json:"layer"`
}

// TemplateBuildLayer is the file of an image layer in its bucket, its bytes,
// the images it fits, and its whole SHA-256 (hex).
type TemplateBuildLayer struct {
	File   string   `json:"file"`
	Size   int64    `json:"size"`
	On     []string `json:"on"`
	SHA256 string   `json:"sha256"`
}

var (
	// ErrTemplateBuildsUnsupported is a tt-backend without the template-build
	// routes (older than template builds): nothing is built, runs go on.
	ErrTemplateBuildsUnsupported = errors.New("tt-backend does not build templates")
	// ErrTemplateBuildNotFound is a backend that holds no build of the hash.
	ErrTemplateBuildNotFound = errors.New("no such template build")
	// ErrTerminalServerUnreachable is a call that got no answer.
	ErrTerminalServerUnreachable = errors.New("terminal server unreachable")
)

// templateBuildCallTimeout bounds every build call: tt-backend answers them
// at once, the build itself runs in the background.
const templateBuildCallTimeout = 10 * time.Second

// TemplateBuildClient calls a service that builds templates: tt-backend, or
// one with its routes.
type TemplateBuildClient interface {
	GetBackends() ([]dto.BackendInfo, error)
	RequestTemplateBuild(backend string, request TemplateBuildRequest) (TemplateBuildStatus, error)
	GetTemplateBuild(backend, hash string) (TemplateBuildStatus, error)
	DeleteTemplateBuild(backend, hash string) error
}

// NewTemplateBuildClient calls the build service at baseURL with its key.
func NewTemplateBuildClient(baseURL, apiKey string) TemplateBuildClient {
	return &terminalProxyClient{baseURL: baseURL, adminKey: apiKey, apiVersion: "1.0"}
}

// Template builds are platform operations: the calls carry the admin key,
// outside any user's key budget.

// RequestTemplateBuild asks backend to build the recipe; tt-backend answers
// at once, building, ready or failed.
func (p *terminalProxyClient) RequestTemplateBuild(backend string, request TemplateBuildRequest) (TemplateBuildStatus, error) {
	return p.callTemplateBuilds(http.MethodPost, backend, "", request)
}

// GetTemplateBuild reads backend's build of hash.
func (p *terminalProxyClient) GetTemplateBuild(backend, hash string) (TemplateBuildStatus, error) {
	return p.callTemplateBuilds(http.MethodGet, backend, hash, nil)
}

// DeleteTemplateBuild deletes backend's build of hash; a build that is gone
// already is deleted.
func (p *terminalProxyClient) DeleteTemplateBuild(backend, hash string) error {
	_, err := p.callTemplateBuilds(http.MethodDelete, backend, hash, nil)
	if errors.Is(err, ErrTemplateBuildNotFound) {
		return nil
	}
	return err
}

func (p *terminalProxyClient) callTemplateBuilds(method, backend, hash string, body any) (TemplateBuildStatus, error) {
	endpoint := fmt.Sprintf("%s/%s/admin/template-builds", p.baseURL, p.apiVersion)
	if hash != "" {
		endpoint += "/" + hash
	}
	endpoint += "?backend=" + url.QueryEscape(backend)
	opts := utils.DefaultHTTPClientOptions()
	utils.ApplyOptions(&opts, utils.WithAPIKey(p.adminKey), utils.WithTimeout(templateBuildCallTimeout))
	resp, err := utils.MakeExternalAPIRequest("Terminal Trainer", method, endpoint, body, opts)
	if err != nil {
		return TemplateBuildStatus{}, templateBuildError(resp, err)
	}
	var status TemplateBuildStatus
	if method != http.MethodDelete {
		if err := resp.DecodeJSON(&status); err != nil {
			return TemplateBuildStatus{}, utils.ExternalAPIError("Terminal Trainer", "decode template build", err)
		}
	}
	return status, nil
}

// templateBuildError reads tt-backend's refusals. A 404 from the router
// itself ("404 page not found") is a tt-backend without the routes; any other
// 404 is a missing build or distribution. What it returns ends up in the
// build's message, which template readers see: tt-backend's own words, never
// its address, so the full error goes to the log only.
func templateBuildError(resp *utils.HTTPResponse, err error) error {
	slog.Warn("template builds: tt-backend call failed", "err", err)
	if resp == nil || resp.StatusCode >= http.StatusInternalServerError {
		return ErrTerminalServerUnreachable // a 5xx body is tt-backend's or Incus's internals
	}
	body := strings.TrimSpace(string(resp.Body))
	if resp.StatusCode == http.StatusNotFound && body == "404 page not found" {
		return ErrTemplateBuildsUnsupported
	}
	if resp.StatusCode == http.StatusNotFound && strings.Contains(body, "template build not found") {
		return ErrTemplateBuildNotFound
	}
	if body == "" {
		return ErrTerminalServerUnreachable
	}
	return errors.New(body)
}
