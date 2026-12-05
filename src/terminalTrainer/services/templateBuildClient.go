package services

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"time"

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

// TemplateBuildClient calls tt-backend's admin template-build routes with the
// admin key: builds are platform operations, outside any user's key budget.
type TemplateBuildClient struct {
	baseURL    string
	apiVersion string
	adminKey   string
}

// NewTemplateBuildClient reads the same Terminal Trainer env vars as the
// terminal service.
func NewTemplateBuildClient() *TemplateBuildClient {
	apiVersion := os.Getenv("TERMINAL_TRAINER_API_VERSION")
	if apiVersion == "" {
		apiVersion = "1.0"
	}
	return &TemplateBuildClient{
		baseURL:    os.Getenv("TERMINAL_TRAINER_URL"),
		apiVersion: apiVersion,
		adminKey:   os.Getenv("TERMINAL_TRAINER_ADMIN_KEY"),
	}
}

// Request asks backend to build the recipe; tt-backend answers at once,
// building, ready or failed.
func (c *TemplateBuildClient) Request(backend string, request TemplateBuildRequest) (TemplateBuildStatus, error) {
	return c.call(http.MethodPost, backend, "", request)
}

// Status reads backend's build of hash.
func (c *TemplateBuildClient) Status(backend, hash string) (TemplateBuildStatus, error) {
	return c.call(http.MethodGet, backend, hash, nil)
}

// Delete deletes backend's build of hash; a build that is gone already is
// deleted.
func (c *TemplateBuildClient) Delete(backend, hash string) error {
	_, err := c.call(http.MethodDelete, backend, hash, nil)
	if errors.Is(err, ErrTemplateBuildNotFound) {
		return nil
	}
	return err
}

func (c *TemplateBuildClient) call(method, backend, hash string, body any) (TemplateBuildStatus, error) {
	url := fmt.Sprintf("%s/%s/admin/template-builds", c.baseURL, c.apiVersion)
	if hash != "" {
		url += "/" + hash
	}
	if backend != "" {
		url += "?backend=" + backend
	}
	opts := utils.DefaultHTTPClientOptions()
	utils.ApplyOptions(&opts, utils.WithAPIKey(c.adminKey), utils.WithTimeout(templateBuildCallTimeout))
	resp, err := utils.MakeExternalAPIRequest("Terminal Trainer", method, url, body, opts)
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
	if resp == nil {
		return ErrTerminalServerUnreachable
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
