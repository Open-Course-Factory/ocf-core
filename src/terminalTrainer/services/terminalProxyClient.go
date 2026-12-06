package services

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"soli/formations/src/terminalTrainer/dto"
	"soli/formations/src/terminalTrainer/repositories"
	"soli/formations/src/utils"

	"golang.org/x/sync/singleflight"
)

// ErrContainerGone reports that tt-backend no longer knows a session's
// container — reaped, or its host rebuilt — so there is nothing to start.
var ErrContainerGone = errors.New("the terminal's container no longer exists")

// terminalProxyClient owns the tt-backend HTTP layer: session start/stop/delete
// API calls, session/metrics/distribution/size/backend fetches, and the
// backend-list cache. It was carved out of terminalTrainerService to shrink
// that god object; terminalTrainerService now embeds a *terminalProxyClient and
// delegates the relevant interface methods to it.
type terminalProxyClient struct {
	adminKey     string
	baseURL      string
	apiVersion   string
	terminalType string
	repository   repositories.TerminalRepository

	backendCache     []dto.BackendInfo
	backendCacheTime time.Time
	backendCacheMu   sync.RWMutex
	backendCacheSF   singleflight.Group

	rankingMetrics map[string]timedMetrics
	rankingMu      sync.Mutex
}

// newTerminalProxyClient reads the same Terminal Trainer env vars as the
// service constructor and returns a ready proxy client.
func newTerminalProxyClient(repository repositories.TerminalRepository) *terminalProxyClient {
	apiVersion := os.Getenv("TERMINAL_TRAINER_API_VERSION")
	if apiVersion == "" {
		apiVersion = "1.0"
	}
	terminalType := os.Getenv("TERMINAL_TRAINER_TYPE")

	return &terminalProxyClient{
		adminKey:     os.Getenv("TERMINAL_TRAINER_ADMIN_KEY"),
		baseURL:      os.Getenv("TERMINAL_TRAINER_URL"),
		apiVersion:   apiVersion,
		terminalType: terminalType,
		repository:   repository,
	}
}

// buildAPIPath construit le chemin API avec version et type d'instance optionnel
func (p *terminalProxyClient) buildAPIPath(endpoint string, instanceType string) string {
	path := fmt.Sprintf("/%s", p.apiVersion)

	// Utiliser le type d'instance fourni, sinon celui par défaut du service
	if instanceType != "" {
		path += fmt.Sprintf("/%s", instanceType)
	} else if p.terminalType != "" {
		path += fmt.Sprintf("/%s", p.terminalType)
	}

	path += endpoint
	return path
}

// sessionCreateTimeout bounds the one call that provisions a container, rather
// than leaving it on the 30s default meant for ordinary API traffic. It matches
// the 180s the frontend allows a scenario launch, so the two ends of the same
// request agree on how long provisioning may take.
const sessionCreateTimeout = 3 * time.Minute

// createSession calls POST /sessions on tt-backend, which provisions the
// container and answers once it is up. A budget refusal for the key comes back
// as a *BudgetRejection, so the caller can repair the key and ask again.
//
// This call builds a container: tt-backend pulls or copies an image, boots
// the instance, waits for it, and only then answers. The shared default is
// 30s, which is a sensible bound for an API call and far too short for
// provisioning — a Debian image on a cold host takes longer than that
// routinely.
//
// Timing out here is worse than slow. tt-backend keeps building and the
// container comes up; only our side has given up, so the reservation is
// released, the learner is told the launch failed, and the instance is left
// running with nothing referencing it. Every retry leaks another one.
func (p *terminalProxyClient) createSession(backend string, body map[string]any, userAPIKey string) (*dto.TerminalTrainerSessionResponse, error) {
	url := fmt.Sprintf("%s/%s/sessions", p.baseURL, p.apiVersion)
	if backend != "" {
		url += fmt.Sprintf("?backend=%s", backend)
	}

	utils.Debug("createSession - POST %s", url)

	opts := utils.DefaultHTTPClientOptions()
	utils.ApplyOptions(&opts, utils.WithAPIKey(userAPIKey), utils.WithTimeout(sessionCreateTimeout))

	resp, err := utils.MakeExternalAPIRequest("Terminal Trainer", "POST", url, body, opts)
	if refusal := keyBudgetRefusalIn(resp); refusal != nil {
		return nil, refusal
	}
	if templateBuildMissingIn(resp) {
		return nil, ErrTemplateBuildMissing
	}
	if err != nil {
		return nil, err
	}

	// tt-backend may stream NDJSON progress before the final answer.
	var created dto.TerminalTrainerSessionResponse
	if err := resp.DecodeLastJSON(&created); err != nil {
		return nil, utils.ExternalAPIError("Terminal Trainer", "decode response", err)
	}
	return &created, nil
}

// ErrTemplateBuildMissing is tt-backend holding no ready build of the
// requested template, or one of another distribution or kind: the caller
// starts the session again without it.
var ErrTemplateBuildMissing = errors.New("template build missing on the backend")

func templateBuildMissingIn(resp *utils.HTTPResponse) bool {
	return resp != nil && resp.StatusCode == http.StatusConflict && strings.HasPrefix(string(resp.Body), "template_build_missing")
}

// keyBudgetRefusalIn reads tt-backend's budget refusal, nil for any other answer.
// Its 429 can also mean rate limiting, which the body tells apart.
func keyBudgetRefusalIn(resp *utils.HTTPResponse) *BudgetRejection {
	if resp == nil || resp.StatusCode != http.StatusTooManyRequests {
		return nil
	}
	var refusal struct {
		Error string `json:"error"`
		Axis  string `json:"axis"`
	}
	if err := json.Unmarshal(resp.Body, &refusal); err != nil || refusal.Error != "budget_exhausted" {
		return nil
	}
	if refusal.Axis == "memory" {
		return &BudgetRejection{Reason: "budget_memory_exceeded"}
	}
	return &BudgetRejection{Reason: "budget_cpu_exceeded"}
}

// stopSession appelle POST /sessions/{id}/stop sur tt-backend.
// Retourne idle_until (unix seconds côté tt-backend) pour un stop persistant ;
// nil pour un stop éphémère, qui répond {"state":"deleted"} sans idle_until.
func (p *terminalProxyClient) stopSession(sessionID, userAPIKey string) (*time.Time, error) {
	url := fmt.Sprintf("%s/%s/sessions/%s/stop", p.baseURL, p.apiVersion, sessionID)

	utils.Debug("stopSession - calling %s", url)

	opts := utils.DefaultHTTPClientOptions()
	utils.ApplyOptions(&opts, utils.WithAPIKey(userAPIKey))

	var resp struct {
		IdleUntil int64 `json:"idle_until,omitempty"`
	}
	if err := utils.MakeExternalAPIJSONRequest("Terminal Trainer", "POST", url, nil, &resp, opts); err != nil {
		return nil, err
	}
	if resp.IdleUntil == 0 {
		return nil, nil
	}
	idleUntil := time.Unix(resp.IdleUntil, 0).Local()
	return &idleUntil, nil
}

// startSession appelle POST /sessions/{id}/start sur tt-backend.
// Retourne le nouveau expires_at (unix seconds) tel que tt-backend l'a recalculé
// au redémarrage de l'instance. Retourne 0 si le champ est absent (instance
// sans expiry fini côté backend) — l'appelant doit alors conserver la valeur
// locale actuelle.
//
// expirySeconds, lorsqu'il est > 0, est envoyé dans le corps JSON comme
// {"expiry": N} pour que tt-backend recalcule instance_expiry sur la base
// de la limite du plan plutôt que sur la valeur par défaut de l'instance.
// Quand expirySeconds == 0, le corps est nil et tt-backend utilise son défaut.
//
// Un 404 de tt-backend veut dire que le conteneur n'existe plus : l'erreur
// porte alors ErrContainerGone.
func (p *terminalProxyClient) startSession(sessionID, userAPIKey string, expirySeconds int) (int64, error) {
	url := fmt.Sprintf("%s/%s/sessions/%s/start", p.baseURL, p.apiVersion, sessionID)

	utils.Debug("startSession - calling %s (expiry=%d)", url, expirySeconds)

	opts := utils.DefaultHTTPClientOptions()
	utils.ApplyOptions(&opts, utils.WithAPIKey(userAPIKey))

	// Build body only when we have a positive expiry to forward. A nil body
	// preserves tt-backend's instance-config default for legacy sessions.
	var body any
	if expirySeconds > 0 {
		body = map[string]any{"expiry": expirySeconds}
	}

	resp, err := utils.MakeExternalAPIRequest("Terminal Trainer", "POST", url, body, opts)
	if resp != nil && resp.StatusCode == http.StatusNotFound {
		return 0, fmt.Errorf("%w: %v", ErrContainerGone, err)
	}
	if err != nil {
		return 0, err
	}
	var started struct {
		ExpiresAt int64 `json:"expires_at,omitempty"`
	}
	if err := resp.DecodeJSON(&started); err != nil {
		return 0, utils.ExternalAPIError("Terminal Trainer", "decode response", err)
	}
	return started.ExpiresAt, nil
}

// restartSessionExpiry calls POST /sessions/{id}/expiry on tt-backend: the
// running session gets a new expiry, expirySeconds from now (tt-backend's
// default when 0). It returns that expiry, unix seconds, or 0 when tt-backend
// gives the session none.
func (p *terminalProxyClient) restartSessionExpiry(sessionID, userAPIKey string, expirySeconds int) (int64, error) {
	url := fmt.Sprintf("%s/%s/sessions/%s/expiry", p.baseURL, p.apiVersion, sessionID)
	opts := utils.DefaultHTTPClientOptions()
	utils.ApplyOptions(&opts, utils.WithAPIKey(userAPIKey))
	var body any
	if expirySeconds > 0 {
		body = map[string]any{"expiry": expirySeconds}
	}
	resp, err := utils.MakeExternalAPIRequest("Terminal Trainer", "POST", url, body, opts)
	if err != nil {
		return 0, err
	}
	var restarted struct {
		ExpiresAt int64 `json:"expires_at,omitempty"`
	}
	if err := resp.DecodeJSON(&restarted); err != nil {
		return 0, utils.ExternalAPIError("Terminal Trainer", "decode response", err)
	}
	return restarted.ExpiresAt, nil
}

// deleteSession appelle DELETE /sessions/{id} sur tt-backend.
func (p *terminalProxyClient) deleteSession(sessionID, userAPIKey string) error {
	url := fmt.Sprintf("%s/%s/sessions/%s", p.baseURL, p.apiVersion, sessionID)

	utils.Debug("deleteSession - calling %s", url)

	opts := utils.DefaultHTTPClientOptions()
	utils.ApplyOptions(&opts, utils.WithAPIKey(userAPIKey))

	_, err := utils.MakeExternalAPIRequest("Terminal Trainer", "DELETE", url, nil, opts)
	return err
}

// GetAllSessionsFromAPI récupère toutes les sessions de la clé depuis l'API
// Terminal Trainer, en un seul appel : tt-backend liste par clé API, quel que
// soit le type d'instance du chemin. Interroger un chemin par type d'instance
// de l'historique échouait (404) dès qu'une distribution était retirée.
//
// La liste est complète ou c'est une erreur, jamais une liste partielle :
// SyncUserSessions la traite comme la vérité sur les conteneurs existants et
// marque deleted toute ligne locale absente.
func (p *terminalProxyClient) GetAllSessionsFromAPI(userAPIKey string) (*dto.TerminalTrainerSessionsResponse, error) {
	path := p.buildAPIPath("/sessions", "")
	url := fmt.Sprintf("%s%s?include_expired=true&limit=1000", p.baseURL, path)

	var sessionsResp dto.TerminalTrainerSessionsResponse
	opts := utils.DefaultHTTPClientOptions()
	utils.ApplyOptions(&opts, utils.WithAPIKey(userAPIKey))

	err := utils.MakeExternalAPIJSONRequest("Terminal Trainer", "GET", url, nil, &sessionsResp, opts)
	if err != nil {
		return nil, err
	}

	return &sessionsResp, nil
}

// GetSessionInfoFromAPI récupère les infos d'une session directement depuis l'API
func (p *terminalProxyClient) GetSessionInfoFromAPI(sessionID string) (*dto.TerminalTrainerSessionInfo, error) {
	// Récupérer la session locale pour obtenir la clé API
	terminal, err := p.repository.GetTerminalSessionByID(sessionID)
	if err != nil {
		return nil, fmt.Errorf("session not found locally: %w", err)
	}

	// Construire le chemin avec version et type d'instance dynamique
	path := p.buildAPIPath("/info", terminal.InstanceType)
	url := fmt.Sprintf("%s%s?id=%s", p.baseURL, path, sessionID)

	var sessionInfo dto.TerminalTrainerSessionInfo
	opts := utils.DefaultHTTPClientOptions()
	utils.ApplyOptions(&opts, utils.WithAPIKey(terminal.UserTerminalKey.APIKey))

	// The status code, never the error text, says 404: the text carries the
	// URL, whose port or session id may contain "404" when the call failed.
	resp, err := utils.MakeExternalAPIRequest("Terminal Trainer", "GET", url, nil, opts)
	if resp != nil && resp.StatusCode == http.StatusNotFound {
		return nil, fmt.Errorf("%w: session not found on Terminal Trainer", ErrContainerGone)
	}
	if err != nil {
		return nil, err
	}
	if err := resp.DecodeJSON(&sessionInfo); err != nil {
		return nil, utils.ExternalAPIError("Terminal Trainer", "decode response", err)
	}
	return &sessionInfo, nil
}

// GetServerMetrics récupère les métriques du serveur Terminal Trainer
func (p *terminalProxyClient) GetServerMetrics(nocache bool, backend string) (*dto.ServerMetricsResponse, error) {
	// Skip if Terminal Trainer is not configured
	if p.baseURL == "" {
		return nil, fmt.Errorf("terminal trainer not configured")
	}

	// Construire l'URL des métriques
	path := fmt.Sprintf("/%s/metrics", p.apiVersion)
	url := fmt.Sprintf("%s%s", p.baseURL, path)

	// Ajouter les paramètres
	params := []string{}
	if nocache {
		params = append(params, "nocache=true")
	}
	if backend != "" {
		params = append(params, fmt.Sprintf("backend=%s", backend))
	}
	if len(params) > 0 {
		url += "?" + strings.Join(params, "&")
	}

	// Exécuter la requête (pas besoin d'authentification selon les specs)
	var metrics dto.ServerMetricsResponse
	opts := utils.DefaultHTTPClientOptions()
	utils.ApplyOptions(&opts, utils.WithTimeout(10*time.Second))

	err := utils.MakeExternalAPIJSONRequest("Terminal Trainer", "GET", url, nil, &metrics, opts)
	if err != nil {
		return nil, err
	}

	metrics.Backend = backend
	return &metrics, nil
}

// GetDistributions fetches available distributions from tt-backend
func (p *terminalProxyClient) GetDistributions(backend string) ([]dto.TTDistribution, error) {
	url := fmt.Sprintf("%s/%s/distributions", p.baseURL, p.apiVersion)
	if backend != "" {
		url += fmt.Sprintf("?backend=%s", backend)
	}

	var distributions []dto.TTDistribution
	opts := utils.DefaultHTTPClientOptions()
	utils.ApplyOptions(&opts, utils.WithAPIKey(p.adminKey))

	err := utils.MakeExternalAPIJSONRequest("Terminal Trainer", "GET", url, nil, &distributions, opts)
	if err != nil {
		return nil, err
	}
	return distributions, nil
}

// FetchRawSizes performs a one-shot, uncached HTTP GET against
// tt-backend's /sizes endpoint. Used by the startup catalog hydration;
// the deadline carried by ctx is honored via a per-call client timeout
// (the lower of ctx's remaining time and the default). Returns the raw
// tt-backend Size records — CPUMcpu stamping is the catalog's job once
// it has been hydrated.
func (p *terminalProxyClient) FetchRawSizes(ctx context.Context) ([]dto.TTSize, error) {
	url := fmt.Sprintf("%s/%s/sizes", p.baseURL, p.apiVersion)
	var sizes []dto.TTSize
	opts := utils.DefaultHTTPClientOptions()
	utils.ApplyOptions(&opts, utils.WithAPIKey(p.adminKey))

	// The utils HTTP layer has no context plumbing; translate the
	// context deadline into a client-side timeout so the hydration call
	// cannot block startup indefinitely.
	if deadline, ok := ctx.Deadline(); ok {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return nil, ctx.Err()
		}
		if remaining < opts.Timeout {
			opts.Timeout = remaining
		}
	}

	err := utils.MakeExternalAPIJSONRequest("Terminal Trainer", "GET", url, nil, &sizes, opts)
	if err != nil {
		return nil, err
	}
	return sizes, nil
}

// GetBackends retrieves all available backends from Terminal Trainer
func (p *terminalProxyClient) GetBackends() ([]dto.BackendInfo, error) {
	if p.baseURL == "" {
		return nil, fmt.Errorf("terminal trainer not configured")
	}

	url := fmt.Sprintf("%s/%s/backends", p.baseURL, p.apiVersion)

	var backends []dto.BackendInfo
	opts := utils.DefaultHTTPClientOptions()
	utils.ApplyOptions(&opts, utils.WithAPIKey(p.adminKey))

	err := utils.MakeExternalAPIJSONRequest("Terminal Trainer", "GET", url, nil, &backends, opts)
	if err != nil {
		return nil, err
	}

	for i := range backends {
		// Default Name to ID if upstream doesn't provide one
		if backends[i].Name == "" {
			backends[i].Name = backends[i].ID
		}
	}

	return backends, nil
}

// getBackendsCached returns cached backends or refreshes if older than 30s.
// Uses singleflight to coalesce concurrent cache misses into a single upstream call.
func (p *terminalProxyClient) getBackendsCached() ([]dto.BackendInfo, error) {
	p.backendCacheMu.RLock()
	if p.backendCache != nil && time.Since(p.backendCacheTime) < 30*time.Second {
		cached := make([]dto.BackendInfo, len(p.backendCache))
		copy(cached, p.backendCache)
		p.backendCacheMu.RUnlock()
		return cached, nil
	}
	p.backendCacheMu.RUnlock()

	// Use singleflight to prevent cache stampede: concurrent callers that find
	// stale cache will share a single upstream GetBackends() call.
	v, err, _ := p.backendCacheSF.Do("backends", func() (any, error) {
		backends, err := p.GetBackends()
		if err != nil {
			return nil, err
		}

		p.backendCacheMu.Lock()
		p.backendCache = backends
		p.backendCacheTime = time.Now()
		p.backendCacheMu.Unlock()

		return backends, nil
	})
	if err != nil {
		return nil, err
	}

	return v.([]dto.BackendInfo), nil
}

// getSystemDefault returns SystemDefaultOf the cached backend list, or "" when
// tt-backend cannot be reached.
func (p *terminalProxyClient) getSystemDefault() string {
	backends, err := p.getBackendsCached()
	if err != nil {
		return ""
	}
	return SystemDefaultOf(backends)
}

// invalidateBackendCache clears the cached backends so the next read
// fetches fresh data from tt-backend.
func (p *terminalProxyClient) invalidateBackendCache() {
	p.backendCacheMu.Lock()
	p.backendCache = nil
	p.backendCacheTime = time.Time{}
	p.backendCacheMu.Unlock()
	// Cancel any in-flight singleflight request that could repopulate the
	// cache with stale data.
	p.backendCacheSF.Forget("backends")
}

// IsBackendOnline checks if a specific backend is connected.
// An empty backendName means "use system default", which is assumed online
// since tt-backend routes empty backend to its own default.
func (p *terminalProxyClient) IsBackendOnline(backendName string) (bool, error) {
	if backendName == "" {
		return true, nil
	}

	backends, err := p.getBackendsCached()
	if err != nil {
		return false, err
	}

	for _, b := range backends {
		if b.ID == backendName {
			return b.Connected, nil
		}
	}

	// Backend not found in list - assume offline
	return false, nil
}

// SetSystemDefaultBackend sets the system-wide default backend by calling
// tt-backend's admin API to mark the backend as default.
func (p *terminalProxyClient) SetSystemDefaultBackend(backendID string) (*dto.BackendInfo, error) {
	// Verify backend exists and is connected
	backends, err := p.getBackendsCached()
	if err != nil {
		return nil, fmt.Errorf("failed to fetch backends: %w", err)
	}

	var target *dto.BackendInfo
	for i := range backends {
		if backends[i].ID == backendID {
			target = &backends[i]
			break
		}
	}
	if target == nil {
		return nil, fmt.Errorf("backend not found: %s", backendID)
	}
	if !target.Connected {
		return nil, fmt.Errorf("backend is offline: %s", backendID)
	}

	// Find the numeric DB ID by listing admin backends
	adminBackends, err := p.getAdminBackends()
	if err != nil {
		return nil, fmt.Errorf("failed to list admin backends: %w", err)
	}

	var adminEntry *adminBackendEntry
	for i := range adminBackends {
		if adminBackends[i].BackendID == backendID {
			adminEntry = &adminBackends[i]
			break
		}
	}
	if adminEntry == nil {
		return nil, fmt.Errorf("backend not found in admin API: %s", backendID)
	}

	// Call PUT /admin/backends/{id} with is_default=true, preserving all existing fields
	isDefault := true
	updateReq := struct {
		Name              string `json:"name"`
		Description       string `json:"description,omitempty"`
		IsDefault         *bool  `json:"is_default"`
		IsActive          bool   `json:"is_active"`
		ServerURL         string `json:"server_url,omitempty"`
		ServerCertificate string `json:"server_certificate,omitempty"`
		ClientCertificate string `json:"client_certificate,omitempty"`
		Project           string `json:"project,omitempty"`
		Target            string `json:"target,omitempty"`
	}{
		Name:              adminEntry.Name,
		Description:       adminEntry.Description,
		IsDefault:         &isDefault,
		IsActive:          adminEntry.IsActive,
		ServerURL:         adminEntry.ServerURL,
		ServerCertificate: adminEntry.ServerCertificate,
		ClientCertificate: adminEntry.ClientCertificate,
		Project:           adminEntry.Project,
		Target:            adminEntry.Target,
	}

	url := fmt.Sprintf("%s/%s/admin/backends/%d", p.baseURL, p.apiVersion, adminEntry.ID)
	opts := utils.DefaultHTTPClientOptions()
	utils.ApplyOptions(&opts, utils.WithAPIKey(p.adminKey))

	_, err = utils.MakeExternalAPIRequest("Terminal Trainer", "PUT", url, updateReq, opts)
	if err != nil {
		return nil, fmt.Errorf("failed to set default backend on tt-backend: %w", err)
	}

	// Invalidate backend cache so next read picks up the change
	p.invalidateBackendCache()

	target.IsDefault = true
	return target, nil
}

// adminBackendEntry represents a backend from tt-backend's admin API
type adminBackendEntry struct {
	ID                int64  `json:"id"`
	BackendID         string `json:"backend_id"`
	Name              string `json:"name"`
	Description       string `json:"description,omitempty"`
	IsDefault         bool   `json:"is_default"`
	IsActive          bool   `json:"is_active"`
	ServerURL         string `json:"server_url,omitempty"`
	ServerCertificate string `json:"server_certificate,omitempty"`
	ClientCertificate string `json:"client_certificate,omitempty"`
	Project           string `json:"project,omitempty"`
	Target            string `json:"target,omitempty"`
	Connected         bool   `json:"connected"`
}

type adminAPIResponse struct {
	Success bool            `json:"success"`
	Data    json.RawMessage `json:"data"`
}

func (p *terminalProxyClient) getAdminBackends() ([]adminBackendEntry, error) {
	url := fmt.Sprintf("%s/%s/admin/backends", p.baseURL, p.apiVersion)
	opts := utils.DefaultHTTPClientOptions()
	utils.ApplyOptions(&opts, utils.WithAPIKey(p.adminKey))

	var resp adminAPIResponse
	err := utils.MakeExternalAPIJSONRequest("Terminal Trainer", "GET", url, nil, &resp, opts)
	if err != nil {
		return nil, err
	}

	var backends []adminBackendEntry
	if err := json.Unmarshal(resp.Data, &backends); err != nil {
		return nil, fmt.Errorf("failed to decode admin backends: %w", err)
	}
	return backends, nil
}

// ErrBuildCompleteRefused is tt-backend refusing a build-complete (a 4xx):
// final, unlike a 5xx, which it answers when a retry may succeed.
var ErrBuildCompleteRefused = errors.New("tt-backend refused the build-complete")

// buildCompleteInAPI calls POST /sessions/{id}/build-complete on tt-backend,
// which removes the features the container was given only to be provisioned.
//
// Returns the profiles tt-backend actually removed, so the caller can log what
// happened rather than assume. An empty list is a normal answer: the session
// declared no build features, or a retry found them already gone.
func (p *terminalProxyClient) buildCompleteInAPI(sessionID, userAPIKey string) ([]string, error) {
	url := fmt.Sprintf("%s/%s/sessions/%s/build-complete", p.baseURL, p.apiVersion, sessionID)

	utils.Debug("buildCompleteInAPI - calling %s", url)

	opts := utils.DefaultHTTPClientOptions()
	utils.ApplyOptions(&opts, utils.WithAPIKey(userAPIKey))

	answer, err := utils.MakeExternalAPIRequest("Terminal Trainer", "POST", url, nil, opts)
	if err != nil {
		if answer != nil && answer.StatusCode >= 400 && answer.StatusCode < 500 {
			return nil, fmt.Errorf("%w: %w", ErrBuildCompleteRefused, err)
		}
		return nil, err
	}
	var resp struct {
		DroppedProfiles []string `json:"dropped_profiles"`
	}
	if err := answer.DecodeJSON(&resp); err != nil {
		return nil, fmt.Errorf("decode the build-complete answer: %w", err)
	}
	return resp.DroppedProfiles, nil
}

// NetworkToggleError is tt-backend refusing or failing a network toggle: its
// HTTP status and its error code (feature_not_in_session, session_not_running,
// vm_not_supported, network_renew_failed, network_still_present,
// state_not_recorded). Code is empty when tt-backend could not be reached or
// answered without one.
type NetworkToggleError struct {
	Status int
	Code   string
	Err    error
}

func (e *NetworkToggleError) Error() string {
	return fmt.Sprintf("network toggle refused by tt-backend (status %d, code %q): %v", e.Status, e.Code, e.Err)
}

func (e *NetworkToggleError) Unwrap() error { return e.Err }

// networkToggleTimeout bounds the network toggle call. tt-backend holds a
// session's network lock while the session starts (up to ~30 s), so a toggle
// can queue behind a start before its own work begins.
const networkToggleTimeout = 60 * time.Second

// setSessionNetworkInAPI calls tt-backend's admin POST /sessions/{id}/network,
// which attaches (enabled) or detaches the NIC of a session composed with the
// network feature, and records the choice so a restart keeps it. Admin key:
// the learner's own key must not be able to undo a trainer's cut.
func (p *terminalProxyClient) setSessionNetworkInAPI(sessionID string, enabled bool) error {
	url := fmt.Sprintf("%s/%s/admin/sessions/%s/network", p.baseURL, p.apiVersion, sessionID)
	opts := utils.DefaultHTTPClientOptions()
	utils.ApplyOptions(&opts, utils.WithAPIKey(p.adminKey), utils.WithTimeout(networkToggleTimeout))

	resp, err := utils.MakeExternalAPIRequest("Terminal Trainer", "POST", url, map[string]bool{"enabled": enabled}, opts)
	if err == nil {
		return nil
	}
	toggleErr := &NetworkToggleError{Status: http.StatusBadGateway, Err: err}
	if resp != nil {
		toggleErr.Status = resp.StatusCode
		var body struct {
			Code string `json:"code"`
		}
		if json.Unmarshal(resp.Body, &body) == nil {
			toggleErr.Code = body.Code
		}
	}
	return toggleErr
}
