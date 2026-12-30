package services

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"os"
	"slices"
	entityManagementModels "soli/formations/src/entityManagement/models"

	authModels "soli/formations/src/auth/models"
	configRepositories "soli/formations/src/configuration/repositories"
	groupModels "soli/formations/src/groups/models"
	orgModels "soli/formations/src/organizations/models"
	"soli/formations/src/payment/catalog"
	paymentModels "soli/formations/src/payment/models"
	paymentServices "soli/formations/src/payment/services"
	"soli/formations/src/terminalTrainer/dto"
	"soli/formations/src/terminalTrainer/models"
	"soli/formations/src/terminalTrainer/repositories"
	"soli/formations/src/utils"

	"github.com/casdoor/casdoor-go-sdk/casdoorsdk"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

type TerminalTrainerService interface {
	// User key management
	CreateUserKey(userID, userName string) error
	GetUserKey(userID string) (*models.UserTerminalKey, error)
	DisableUserKey(userID string) error
	// SyncUserKeyBudget recomputes the user's budget ceiling and pushes it to
	// their existing tt-backend key. Called after any change that can move
	// the ceiling; without it the key kept the budget computed at creation.
	SyncUserKeyBudget(userID string) error

	// Session management
	GetSessionInfo(sessionID string) (*models.Terminal, error)
	GetTerminalByUUID(terminalUUID string) (*models.Terminal, error)
	GetActiveUserSessions(userID string) (*[]models.Terminal, error)
	StopSession(sessionID string) error
	StartSession(sessionID string, plan *paymentModels.SubscriptionPlan) error
	DeleteSession(sessionID string) error
	HasTerminalAccess(terminalIDOrSessionID, userID string) (bool, error)

	// Synchronization methods (nouvelle approche avec API comme source de vérité)
	GetAllSessionsFromAPI(userAPIKey string) (*dto.TerminalTrainerSessionsResponse, error)
	SyncUserSessions(userID string) (*dto.SyncAllSessionsResponse, error)
	SyncAllActiveSessions() error
	GetSessionInfoFromAPI(sessionID string) (*dto.TerminalTrainerSessionInfo, error)

	// Utilities
	GetRepository() repositories.TerminalRepository
	CleanupExpiredSessions() error

	// Configuration
	GetTerms() (string, error)

	// Metrics
	GetServerMetrics(nocache bool, backend string) (*dto.ServerMetricsResponse, error)

	// Backend management
	GetBackends() ([]dto.BackendInfo, error)
	GetBackendsForContext(orgID uuid.UUID, userID string) ([]dto.BackendInfo, error)
	BackendPolicyFor(orgID *uuid.UUID, plan *paymentModels.SubscriptionPlan) (BackendPolicy, error)
	RankBackends(candidates []string) []string
	LaunchCapacity(candidates []string, distribution string, plan *paymentModels.SubscriptionPlan, size string) CapacityResult
	IsBackendOnline(backendName string) (bool, error)
	SetSystemDefaultBackend(backendID string) (*dto.BackendInfo, error)

	// Bulk operations
	BulkCreateTerminalsForGroup(groupID string, requestingUserID string, userRoles []string, request dto.BulkCreateTerminalsRequest, planInterface any) (*dto.BulkCreateTerminalsResponse, error)

	// Enum service access
	GetEnumService() TerminalTrainerEnumService

	// Session validation
	ValidateSessionAccess(sessionID string, checkAPI bool) (bool, string, error)

	// Command history
	GetSessionCommandHistory(sessionID string, since *int64, format string, limit, offset int) ([]byte, string, error)
	GetSessionCommandHistoryAdmin(sessionUUID string, limit, offset int) ([]byte, string, error)
	DeleteSessionCommandHistory(sessionID string) error
	DeleteAllUserCommandHistory(apiKey string) (int64, error)

	// Organization session management
	GetOrganizationTerminalSessions(orgID uuid.UUID) (*[]models.Terminal, error)
	GetOrgTerminalUsage(orgID uuid.UUID, viewerID string) (*dto.OrgTerminalUsageResponse, error)

	// User-facing usage snapshot — powers the dashboard "Utilisation Actuelle"
	// panel. When orgID is non-nil, the response reflects the org's effective
	// plan and the org-aggregated usage (mirrors GetOrgTerminalUsage's join
	// semantics via QuotaService). Otherwise it reflects the personal plan
	// and the user's own usage.
	GetUserTerminalUsage(userID string, orgID *uuid.UUID) (*dto.MyTerminalUsageResponse, error)

	// Group command history
	GetGroupCommandHistory(groupID string, userID string, since *int64, format string, limit, offset int, includeStopped bool, search string) ([]byte, string, error)

	// Group command history stats
	GetGroupCommandHistoryStats(groupID string, userID string, includeStopped bool) ([]byte, string, error)

	// Consent status
	GetUserConsentStatus(userID string) (consentHandled bool, source string, err error)

	// Authorization helpers
	IsUserAuthorizedForSession(userID string, terminal *models.Terminal, isAdmin bool) bool
	IsUserOrgManagerOrAdmin(userID string, orgID uuid.UUID, isAdmin bool) bool

	// Composed session (Phase 4)
	// GetDistributions returns every distribution the backend can run.
	// This is the one to call when resolving an image by name — the scenario
	// launcher does, and a scenario naming a withheld image must still start.
	GetDistributions(backend string) ([]dto.TTDistribution, error)
	// GetOfferedDistributions returns only what a person may pick, and belongs
	// to presentation. See terminalCatalogService.GetOfferedDistributions.
	GetOfferedDistributions(backend string) ([]dto.TTDistribution, error)
	SetWithheldDistributions(names []string) error
	GetCatalogSizes() ([]dto.TTSize, error)
	// FetchRawSizes performs a one-shot, uncached HTTP GET against
	// tt-backend's /sizes endpoint. Used by the startup catalog
	// hydration; honors the caller's context for timeout. Returns the
	// raw tt-backend Size records (no CPUMcpu stamping — that's the
	// catalog's job once hydrated).
	FetchRawSizes(ctx context.Context) ([]dto.TTSize, error)
	GetCatalogFeatures() ([]dto.TTFeature, error)
	GetSessionOptions(plan *paymentModels.SubscriptionPlan, distribution string, backend string) (*dto.SessionOptionsResponse, error)

	// Template builds (tt-backend's admin template-build routes)
	RequestTemplateBuild(backend string, request TemplateBuildRequest) (TemplateBuildStatus, error)
	GetTemplateBuild(backend, hash string) (TemplateBuildStatus, error)
	DeleteTemplateBuild(backend, hash string) error
	// EnrichSessionOptionsBudget populates the per-size RemainingCount /
	// MemoryMB fields and the top-level Quota block on a SessionOptionsResponse.
	// With no plan or no quota service, Quota.Scope is "unknown" and per-size
	// remaining counts are left at zero — no budget could be computed, and the
	// frontend must not lock the sizes on that. Mutates opts in place.
	// The budget is the user's own, whatever plan resolved for them.
	EnrichSessionOptionsBudget(opts *dto.SessionOptionsResponse, plan *paymentModels.SubscriptionPlan, userID string)
	StartComposedSession(userID string, input dto.CreateComposedSessionInput, planInterface any) (*dto.TerminalSessionResponse, error)
	// StartLocalSession starts a session whose machine runs in the learner's
	// browser tab: the row and its budget, nothing on tt-backend.
	StartLocalSession(userID string, input dto.CreateComposedSessionInput, plan *paymentModels.SubscriptionPlan) (*dto.TerminalSessionResponse, error)
	// StartLocalLabRun starts every machine of a lab run in the learner's
	// browser (terminalComposer.StartLocalLabRun).
	StartLocalLabRun(userID string, run dto.LabRunInput, plan *paymentModels.SubscriptionPlan) (*dto.TerminalSessionResponse, error)
	// StartLabRun starts every machine of a lab run, all or nothing, under
	// one budget check: each machine a terminal row of the run. It answers
	// the main machine's session.
	StartLabRun(userID string, run dto.LabRunInput, plan *paymentModels.SubscriptionPlan) (*dto.TerminalSessionResponse, error)
	// SetLabPort plugs (connected) or unplugs a port of a machine of the lab
	// run sessionID is a machine of.
	SetLabPort(sessionID, machine, port string, connected bool) error
	// LabState reads whether each port of the lab run sessionID is a
	// machine of is connected, and whether its backend can cut them.
	LabState(sessionID string) (*dto.LabState, error)
	// RestartClock gives a running session, and every machine of its lab
	// run, its plan's whole duration again, counted from now.
	RestartClock(sessionID string) error
	// BuildComplete removes the features a session held only while it was
	// being provisioned. Called once the scenario's setup has run.
	BuildComplete(sessionID string) error

	// Exposed ports (opt-in: operator config + plan.PortExposureEnabled).
	// See exposedPortService for the full contract; these delegate.
	CreateExposedPort(sessionID string, containerPort int) (*dto.ExposedPortResponse, error)
	ListExposedPorts(sessionID string) ([]dto.ExposedPortResponse, error)
	DeleteExposedPort(sessionID string, exposedPortID uuid.UUID) error
	GetActiveExposedPortsForTraefik() ([]models.ExposedPort, error)
}

type terminalTrainerService struct {
	adminKey               string
	baseURL                string
	apiVersion             string
	terminalType           string
	repository             repositories.TerminalRepository
	orgSubscriptionService *paymentServices.OrganizationSubscriptionService
	quotaService           paymentServices.QuotaService
	effectivePlanService   paymentServices.EffectivePlanService
	enumService            TerminalTrainerEnumService
	db                     *gorm.DB
	// Embedded so their exported methods satisfy TerminalTrainerService
	// directly: each collaborator owns one concern (tt-backend HTTP, catalog
	// caches, session reconciliation, local lifecycle, composed sessions,
	// command history) and the facade adds nothing on those paths.
	*terminalProxyClient
	*terminalCatalogService
	*terminalSyncService
	*terminalLifecycleService
	*terminalComposer
	*terminalHistoryService
	*exposedPortService
}

func NewTerminalTrainerService(db *gorm.DB) TerminalTrainerService {
	apiVersion := os.Getenv("TERMINAL_TRAINER_API_VERSION")
	if apiVersion == "" {
		apiVersion = "1.0" // default version
	}

	terminalType := os.Getenv("TERMINAL_TRAINER_TYPE")
	if terminalType == "" {
		terminalType = "" // no prefix by default
	}

	baseURL := os.Getenv("TERMINAL_TRAINER_URL") // http://localhost:8090

	adminKey := os.Getenv("TERMINAL_TRAINER_ADMIN_KEY")
	eps := paymentServices.NewEffectivePlanService(db)
	repository := repositories.NewTerminalRepository(db)
	proxy := newTerminalProxyClient(repository)
	sync := newTerminalSyncService(proxy, repository, db)
	catalog := newTerminalCatalogService(proxy, baseURL, apiVersion, adminKey, configRepositories.NewFeatureRepository(db))
	quotaService := paymentServices.NewQuotaService(db, eps)
	enumService := NewTerminalTrainerEnumService(baseURL, apiVersion)

	tts := &terminalTrainerService{
		adminKey:                 adminKey,
		baseURL:                  baseURL,
		apiVersion:               apiVersion,
		terminalType:             terminalType,
		repository:               repository,
		orgSubscriptionService:   paymentServices.NewOrganizationSubscriptionService(db),
		quotaService:             quotaService,
		effectivePlanService:     eps,
		enumService:              enumService,
		db:                       db,
		terminalProxyClient:      proxy,
		terminalCatalogService:   catalog,
		terminalSyncService:      sync,
		terminalLifecycleService: newTerminalLifecycleService(proxy, sync, repository, quotaService, db),
		terminalHistoryService:   newTerminalHistoryService(proxy, repository, db, baseURL, apiVersion, adminKey),
		exposedPortService:       newExposedPortService(proxy, repository, db),
	}

	// Constructed last: the composer takes the facade's CreateUserKey as a
	// callback so the bulk flow can auto-provision keys without owning the
	// key-management concern.
	tts.terminalComposer = newTerminalComposer(proxy, catalog, repository, quotaService, enumService, db, baseURL, tts.CreateUserKey, tts.SyncUserKeyBudget)

	return tts
}

// CreateUserKey crée une clé Terminal Trainer et la stocke en DB
func (tts *terminalTrainerService) CreateUserKey(userID, keyName string) error {
	// Blocking disables the account's key; every launch path re-creates a
	// missing key on the fly, so this is the one gate that keeps it disabled.
	blocked, err := authModels.IsAccountBlocked(tts.db, userID)
	if err != nil {
		return fmt.Errorf("could not check whether account %s is blocked: %w", userID, err)
	}
	if blocked {
		return authModels.ErrAccountBlocked
	}
	// A platform-wide session block disables the key too; organization and
	// class blocks do not, the key serving every context.
	if err := models.SessionStartRefusal(tts.db, userID, nil); err != nil {
		return err
	}

	// Skip if Terminal Trainer is not configured
	if tts.baseURL == "" || tts.adminKey == "" {
		return fmt.Errorf("terminal trainer not configured")
	}

	// Vérifier si l'utilisateur a déjà une clé
	existingKey, err := tts.repository.GetUserTerminalKeyByUserID(userID, true)
	if err == nil && existingKey.IsActive {
		return fmt.Errorf("user already has an active terminal trainer key")
	}

	// Per-key CPU/RAM budget from the user's plan entitlement.
	//
	// This replaces the historical "max_concurrent_sessions": 5, which
	// tt-backend DROPPED (see its migration dropping the api_keys column in
	// favour of max_cpu_total / max_memory_mb_total). The field was silently
	// ignored on arrival, so every key was provisioned with no budget at all
	// — which is why a single learner could consume an entire class pool.
	//
	// A resolution failure must not block key creation: without a key the
	// user cannot open any terminal, whereas without a budget they are still
	// gated by ocf-core's own quota. Fall back to no cap and warn.
	ceiling, ceilingErr := tts.effectivePlanService.GetUserBudgetCeiling(userID)
	if ceilingErr != nil {
		utils.Warn("Failed to resolve budget ceiling for user %s, provisioning key without a per-key budget: %v", userID, ceilingErr)
		ceiling = paymentServices.UserBudgetCeiling{}
	}
	maxCPUTotal, maxMemoryMBTotal := BudgetForTerminalKey(ceiling)

	// Appel à l'API Terminal Trainer
	payload := map[string]any{
		"name":     keyName,
		"is_admin": false,
	}
	// Omitted rather than sent as zero: tt-backend models "no budget" as a
	// NULL column and rejects an explicit 0 as invalid.
	if maxCPUTotal != nil {
		payload["max_cpu_total"] = *maxCPUTotal
	}
	if maxMemoryMBTotal != nil {
		payload["max_memory_mb_total"] = *maxMemoryMBTotal
	}

	url := fmt.Sprintf("%s/%s/admin/api-keys", tts.baseURL, tts.apiVersion)
	var apiResponse dto.TerminalTrainerAPIKeyResponse

	opts := utils.DefaultHTTPClientOptions()
	utils.ApplyOptions(&opts, utils.WithAPIKey(tts.adminKey))
	err = utils.MakeExternalAPIJSONRequest("Terminal Trainer", "POST", url, payload, &apiResponse, opts)
	if err != nil {
		return err
	}

	// Sauvegarder en base
	userTerminalKey := &models.UserTerminalKey{
		UserID:               userID,
		APIKey:               apiResponse.Data.KeyValue,
		KeyName:              apiResponse.Data.Name,
		IsActive:             true,
		TerminalTrainerKeyID: apiResponse.Data.ID,
	}

	return tts.repository.CreateUserTerminalKey(userTerminalKey)
}

// GetUserKey récupère la clé Terminal Trainer d'un utilisateur
func (tts *terminalTrainerService) GetUserKey(userID string) (*models.UserTerminalKey, error) {
	return tts.repository.GetUserTerminalKeyByUserID(userID, true)
}

// DisableUserKey deactivates a user's key on tt-backend, then locally. If
// tt-backend cannot confirm it, the error comes back and the local row stays
// active, so a key that still works is never reported as revoked and a retry
// can still find it.
func (tts *terminalTrainerService) DisableUserKey(userID string) error {
	key, err := tts.repository.GetUserTerminalKeyByUserID(userID, true)
	if err != nil {
		return err
	}

	if err := tts.deactivateKeyOnTTBackend(key); err != nil {
		return fmt.Errorf("disable terminal key of user %s on tt-backend: %w", userID, err)
	}

	key.IsActive = false
	return tts.repository.UpdateUserTerminalKey(key)
}

// EnableUserTerminalKey gives userID a working terminal key back after a
// platform block took it away: the key the block disabled is re-activated on
// tt-backend then locally, or, when there is none tt-backend still knows, a
// new key is created. A user who already holds an active key is left as is,
// and so is one whose account is blocked: that block keeps the key disabled.
func EnableUserTerminalKey(db *gorm.DB, userID string) error {
	if blocked, err := authModels.IsAccountBlocked(db, userID); err != nil || blocked {
		return err
	}
	tts := NewTerminalTrainerService(db).(*terminalTrainerService)
	if _, err := tts.repository.GetUserTerminalKeyByUserID(userID, true); err == nil {
		return nil
	} else if !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}

	var key models.UserTerminalKey
	err := db.Where("user_id = ? AND is_active = ?", userID, false).Order("updated_at DESC").First(&key).Error
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	if err == nil && key.TerminalTrainerKeyID != 0 {
		err = tts.updateKeyOnTTBackend(key.TerminalTrainerKeyID, map[string]any{"is_active": true})
		if err == nil {
			key.IsActive = true
			return tts.repository.UpdateUserTerminalKey(&key)
		}
		if !errors.Is(err, errKeyNotOnTTBackend) {
			return fmt.Errorf("enable terminal key of user %s on tt-backend: %w", userID, err)
		}
	}
	// Same placeholder name as the self-service regenerate path.
	return tts.CreateUserKey(userID, "user-"+userID)
}

// deactivateKeyOnTTBackend returns nil for the two keys it can do nothing about,
// so that the caller can still disable them locally and a new key can be
// created: one with no recorded tt-backend id, and one tt-backend no longer has.
func (tts *terminalTrainerService) deactivateKeyOnTTBackend(key *models.UserTerminalKey) error {
	if key.TerminalTrainerKeyID == 0 {
		utils.Warn("terminal key of user %s has no tt-backend id: it stays active on tt-backend until it expires", key.UserID)
		return nil
	}

	err := tts.updateKeyOnTTBackend(key.TerminalTrainerKeyID, map[string]any{"is_active": false})
	if errors.Is(err, errKeyNotOnTTBackend) {
		utils.Warn("terminal key %d of user %s no longer exists on tt-backend", key.TerminalTrainerKeyID, key.UserID)
		return nil
	}
	return err
}

// errKeyNotOnTTBackend means tt-backend answered 404 for a key id.
var errKeyNotOnTTBackend = errors.New("key not found on tt-backend")

// updateKeyOnTTBackend applies changes to a key on tt-backend. Its update
// endpoint requires name, is_active and limits_disabled on every call and keeps
// any budget field left out, so the current key is read first and written back
// with only the changes applied.
func (tts *terminalTrainerService) updateKeyOnTTBackend(keyID int64, changes map[string]any) error {
	keyURL := fmt.Sprintf("%s/%s/admin/api-keys/%d", tts.baseURL, tts.apiVersion, keyID)
	opts := utils.DefaultHTTPClientOptions()
	utils.ApplyOptions(&opts, utils.WithAPIKey(tts.adminKey))

	resp, err := utils.MakeExternalAPIRequest("Terminal Trainer", "GET", keyURL, nil, opts)
	if resp != nil && resp.StatusCode == http.StatusNotFound {
		return errKeyNotOnTTBackend
	}
	if err != nil {
		return fmt.Errorf("read key %d: %w", keyID, err)
	}
	var current dto.TerminalTrainerAPIKeyResponse
	if err := resp.DecodeJSON(&current); err != nil {
		return fmt.Errorf("decode key %d: %w", keyID, err)
	}

	update := map[string]any{
		"name":            current.Data.Name,
		"is_active":       current.Data.IsActive,
		"limits_disabled": current.Data.LimitsDisabled,
	}
	maps.Copy(update, changes)

	if _, err := utils.MakeExternalAPIRequest("Terminal Trainer", "PUT", keyURL, update, opts); err != nil {
		return fmt.Errorf("update key %d: %w", keyID, err)
	}
	return nil
}

// GetRepository expose le repository pour les contrôleurs
func (tts *terminalTrainerService) GetRepository() repositories.TerminalRepository {
	return tts.repository
}

// CleanupExpiredSessions nettoie les sessions expirées
func (tts *terminalTrainerService) CleanupExpiredSessions() error {
	return tts.repository.CleanupExpiredSessions()
}

// GetTerms fetches the terms of service text from Terminal Trainer
func (tts *terminalTrainerService) GetTerms() (string, error) {
	path := fmt.Sprintf("/%s/terms", tts.apiVersion)
	url := fmt.Sprintf("%s%s", tts.baseURL, path)

	var termsResp struct {
		Terms string `json:"terms"`
		Hash  string `json:"hash"`
	}
	opts := utils.DefaultHTTPClientOptions()
	err := utils.MakeExternalAPIJSONRequest("Terminal Trainer", "GET", url, nil, &termsResp, opts)
	if err != nil {
		return "", err
	}

	return termsResp.Terms, nil
}

// BackendPolicyFor returns the backend policy of an organization context;
// orgID and plan may each be nil.
func (tts *terminalTrainerService) BackendPolicyFor(orgID *uuid.UUID, plan *paymentModels.SubscriptionPlan) (BackendPolicy, error) {
	return loadBackendPolicy(tts.db, tts.terminalProxyClient, orgID, plan)
}

// GetBackendsForContext lists the backends a user may pick in an organization:
// the org's own settings, else those of the user's effective plan there.
func (tts *terminalTrainerService) GetBackendsForContext(orgID uuid.UUID, userID string) ([]dto.BackendInfo, error) {
	var plan *paymentModels.SubscriptionPlan
	if result, err := tts.effectivePlanService.GetUserEffectivePlan(userID, &orgID); err == nil && result != nil {
		plan = result.Plan
	}
	return tts.listBackends(&orgID, plan)
}

// listBackends returns the known backends the policy allows, its default marked.
func (tts *terminalTrainerService) listBackends(orgID *uuid.UUID, plan *paymentModels.SubscriptionPlan) ([]dto.BackendInfo, error) {
	policy, err := tts.BackendPolicyFor(orgID, plan)
	if err != nil {
		return nil, err
	}
	allBackends, err := tts.getBackendsCached()
	if err != nil {
		return nil, err
	}
	listed := []dto.BackendInfo{}
	for _, b := range allBackends {
		if slices.Contains(policy.Allowed, b.ID) {
			b.IsDefault = b.ID == policy.Default
			listed = append(listed, b)
		}
	}
	return listed, nil
}

// GetEnumService returns the enum service for external access
func (tts *terminalTrainerService) GetEnumService() TerminalTrainerEnumService {
	return tts.enumService
}

func (tts *terminalTrainerService) GetOrganizationTerminalSessions(orgID uuid.UUID) (*[]models.Terminal, error) {
	return tts.repository.GetTerminalSessionsByOrganizationID(orgID)
}

// LookupCasdoorUserForOrgUsage is a swappable seam for the Casdoor user
// lookup used by GetOrgTerminalUsage to enrich the per-user breakdown with
// DisplayName + Email. Defaults to the package-level Casdoor SDK function;
// tests replace it with a fake to avoid standing up a real Casdoor server.
//
// Mirrors the pattern used in src/auth/routes/usersRoutes/getCurrentUser.go
// (LookupCasdoorUser). Resolution logically duplicates a slice-loop over
// auth/services.UserService.GetUsersByIds, but importing auth/services here
// would create a cycle (auth/services already imports this package). The
// seam keeps the call site honest about graceful degradation without
// introducing the cycle — see code comment in GetOrgTerminalUsage below.
var LookupCasdoorUserForOrgUsage = casdoorsdk.GetUserByUserId

// orgUserUsageEntry is the per-user terminal footprint for an organization,
// keyed by user_id. Every field derives from the canonical member-join
// (organization_members) so the breakdown matches the enforced budget and
// excludes terminals owned by non-members (even if org-tagged).
type orgUserUsageEntry struct {
	occupying int // budget-consuming sessions under OccupiesSlotScope (running+starting, live)
	running   int // currently-running display count under RunningDisplayScope
	cpu       int // SUM(size_cpu) under OccupiesSlotScope
	memMB     int // SUM(size_memory_mb) under OccupiesSlotScope
}

// perUserOrgOccupancy returns the per-user terminal footprint for an org,
// summed across the org's active members via the organization_members join.
//
// Both queries mirror the canonical member-join shape used by
// quotaService.sumActiveResourcesForOrg / models.CountOrgOccupiedSlots
// (JOIN organization_members ON organization_members.user_id =
// terminals.user_id WHERE organization_members.organization_id = ? AND
// organization_members.deleted_at IS NULL). This is the SSOT predicate the
// budget gate enforces, so the dashboard breakdown cannot drift from it:
//   - occupancy/cpu/mem route through OccupiesSlotScope (running+starting,
//     live), so sum(occupancy) == CountOrgOccupiedSlots and
//     sum(cpu)/sum(mem) == GetBudgetUsage(org).
//   - running routes through RunningDisplayScope (the "what's alive right
//     now" display field), narrower than occupancy on purpose.
//
// A user with only a starting reservation appears in the occupancy set but not
// the running set, so the two are unioned by user_id.
func (tts *terminalTrainerService) perUserOrgOccupancy(orgID uuid.UUID) (map[string]*orgUserUsageEntry, error) {
	const memberJoin = "JOIN organization_members ON organization_members.user_id = terminals.user_id"
	const memberWhere = "organization_members.organization_id = ? AND organization_members.deleted_at IS NULL"

	byUser := make(map[string]*orgUserUsageEntry)
	entryFor := func(userID string) *orgUserUsageEntry {
		e, ok := byUser[userID]
		if !ok {
			e = &orgUserUsageEntry{}
			byUser[userID] = e
		}
		return e
	}

	// Slot occupancy + CPU/RAM footprint in one grouped query under the
	// canonical OccupiesSlotScope member-join.
	type occupancyRow struct {
		UserID         string
		OccupyingCount int64
		SumCPU         int64
		SumMemory      int64
	}
	var occupancyRows []occupancyRow
	if err := tts.db.Table("terminals").
		Scopes(models.OccupiesSlotScope).
		Joins(memberJoin).
		Where(memberWhere, orgID).
		Select("terminals.user_id as user_id, COUNT(*) as occupying_count, " +
			"COALESCE(SUM(terminals.size_cpu), 0) as sum_cpu, " +
			"COALESCE(SUM(terminals.size_memory_mb), 0) as sum_memory").
		Group("terminals.user_id").
		Scan(&occupancyRows).Error; err != nil {
		return nil, fmt.Errorf("failed to aggregate org slot occupancy: %w", err)
	}
	for _, row := range occupancyRows {
		e := entryFor(row.UserID)
		e.occupying = int(row.OccupyingCount)
		e.cpu = int(row.SumCPU)
		e.memMB = int(row.SumMemory)
	}

	// Running-only display count under the canonical RunningDisplayScope
	// member-join.
	type runningRow struct {
		UserID       string
		RunningCount int64
	}
	var runningRows []runningRow
	if err := tts.db.Table("terminals").
		Scopes(models.RunningDisplayScope).
		Joins(memberJoin).
		Where(memberWhere, orgID).
		Select("terminals.user_id as user_id, COUNT(*) as running_count").
		Group("terminals.user_id").
		Scan(&runningRows).Error; err != nil {
		return nil, fmt.Errorf("failed to count running org terminals: %w", err)
	}
	for _, row := range runningRows {
		entryFor(row.UserID).running = int(row.RunningCount)
	}

	return byUser, nil
}

// GetOrgTerminalUsage returns aggregated terminal usage for an organization:
// the plan that applies to the viewer there, and a per-user breakdown. Every
// number derives from the enforced budget SSOT (quotaService.GetBudgetUsage and
// the OccupiesSlotScope member-join) so the dashboard cannot disagree with the
// quota gate.
//
// The plan is the viewer's: an organization with a subscription answers with
// it (or the viewer's role plan), one without answers per member, and the
// owner's own plan is his, not the organization's.
func (tts *terminalTrainerService) GetOrgTerminalUsage(orgID uuid.UUID, viewerID string) (*dto.OrgTerminalUsageResponse, error) {
	if err := tts.db.First(&orgModels.Organization{}, "id = ?", orgID).Error; err != nil {
		return nil, fmt.Errorf("organization not found: %w", err)
	}

	// The controller admits only the organization's managers and owners, a
	// platform administrator among them only as a member: the viewer's own
	// resolution always applies, with no fallback to another plan.
	planResult, _ := paymentServices.NewEffectivePlanService(tts.db).GetUserEffectivePlan(viewerID, &orgID)
	planName := "unknown"
	isFallback := false
	planSource, planSourceName := "", ""
	var resolvedPlan *paymentModels.SubscriptionPlan
	if planResult != nil && planResult.Plan != nil {
		planName = planResult.Plan.Name
		isFallback = planResult.IsFallback
		planSource, planSourceName = string(planResult.Source), planResult.OrganizationName
		resolvedPlan = planResult.Plan
	}
	orgIDPtr := orgID

	// Per-user breakdown through the canonical member-join (excludes
	// non-members even if their terminals are org-tagged).
	byUser, err := tts.perUserOrgOccupancy(orgID)
	if err != nil {
		return nil, err
	}

	// Resolve DisplayName + Email per user via Casdoor. The Casdoor SDK
	// has no bulk endpoint, so this is an N+1 loop. Acceptable for a
	// dashboard with a handful of users on a ~30s auto-refresh; if the
	// shape ever grows to hundreds of users, introduce caching at the
	// seam. Fallback chain: DisplayName -> Name -> Email -> userID, so
	// users with missing or partial Casdoor records still get a sensible
	// label.
	//
	// SSOT note: this mirrors authServices.UserService.GetUsersByIds
	// (auth/services/userService.go) which loops over GetUserByUserId
	// with the same graceful-degradation contract. We cannot reuse that
	// helper here because auth/services already imports this package
	// (would create an import cycle). The seam below keeps the resolution
	// rule visible in one place. If a third caller appears, lift this
	// loop into a shared helper in a leaf package both can import.
	type userInfo struct {
		DisplayName string
		Email       string
	}
	infoByUser := make(map[string]userInfo, len(byUser))
	for userID := range byUser {
		user, lookupErr := LookupCasdoorUserForOrgUsage(userID)
		if lookupErr != nil || user == nil {
			infoByUser[userID] = userInfo{DisplayName: userID, Email: ""}
			continue
		}
		label := user.DisplayName
		if label == "" {
			label = user.Name
		}
		if label == "" {
			label = user.Email
		}
		if label == "" {
			label = userID
		}
		infoByUser[userID] = userInfo{DisplayName: label, Email: user.Email}
	}

	totalRunning := 0
	users := make([]dto.OrgTerminalUsageUser, 0, len(byUser))
	for userID, e := range byUser {
		totalRunning += e.running
		info := infoByUser[userID]
		users = append(users, dto.OrgTerminalUsageUser{
			UserID:         userID,
			DisplayName:    info.DisplayName,
			Email:          info.Email,
			ActiveCount:    e.running,
			OccupyingSlots: e.occupying,
			ActiveCPU:      e.cpu,
			ActiveMemoryMB: e.memMB,
		})
	}

	// Org totals come straight from the enforced budget SSOT, not from
	// re-summing the per-user rows: GetBudgetUsage and CountOrgOccupiedSlots
	// are the exact predicates the quota gate uses. By construction the
	// per-user CPU/mem/occupancy rows (same OccupiesSlotScope member-join)
	// sum to these, but reading the canonical totals directly keeps the
	// headline numbers pinned to the gate.
	occupyingSlots, err := models.CountOrgOccupiedSlots(tts.db, orgID)
	if err != nil {
		return nil, fmt.Errorf("failed to count org occupied slots: %w", err)
	}
	usedCPU, usedMem := 0, 0
	if tts.quotaService != nil {
		usedCPU, usedMem, err = tts.quotaService.GetBudgetUsage("", &orgIDPtr)
		if err != nil {
			return nil, fmt.Errorf("failed to read org budget usage: %w", err)
		}
	}

	resp := &dto.OrgTerminalUsageResponse{
		OrganizationID:  orgID.String(),
		ActiveTerminals: totalRunning,
		OccupyingSlots:  int(occupyingSlots),
		PlanName:        planName,
		IsFallback:      isFallback,
		PlanSource:      planSource,
		PlanSourceName:  planSourceName,
		Users:           users,
	}

	// Budget enrichment. Always emit a Quota envelope for shape stability —
	// Scope="unknown" signals "no budget could be computed, ignore the numeric
	// fields". RemainingBySize is populated whenever a plan resolved (frontend
	// keys off the non-empty slice); a zero budget yields zero everywhere.
	if resolvedPlan != nil && tts.quotaService != nil {
		resp.Quota = tts.quotaService.BudgetSnapshot(resolvedPlan, usedCPU, usedMem, dto.ScopeOrganization)

		sizeRemaining := tts.quotaService.ComputeRemainingBySize(resolvedPlan, usedCPU, usedMem)
		// Largest sizes first so the dashboard renders xl → xs by default.
		out := make([]dto.SizeRemainingDTO, 0, len(sizeRemaining))
		for _, sr := range slices.Backward(sizeRemaining) {

			out = append(out, dto.SizeRemainingDTO{
				Key:            sr.Key,
				CPU:            sr.CPU,
				MemoryMB:       sr.MemoryMB,
				RemainingCount: sr.RemainingCount,
			})
		}
		resp.RemainingBySize = out
	} else {
		resp.Quota = &dto.SessionQuotaInfo{Scope: dto.ScopeUnknown}
	}

	return resp, nil
}

// GetUserTerminalUsage returns the live budget snapshot for the dashboard
// "Utilisation Actuelle" panel.
//
// Resolution:
//   - Plan envelope: EffectivePlanService.GetUserEffectivePlan(userID, orgID).
//     plan_source = result.Source. plan_source_name is the team organization
//     the plan was resolved in, whichever rung answered; "" otherwise.
//   - Used CPU/RAM: QuotaService.GetBudgetUsage(userID, orgID) — same path as
//     CheckBudget, so the bars cannot disagree with the budget gate.
//   - Session list: the user's own terminals under models.UsageListScope —
//     the ones the bars charge plus the paused ones, which the user still
//     has. Each entry carries counts_toward_quota (Terminal.CountsTowardQuota,
//     the bars' own rule), so the list can show paused sessions without
//     disagreeing with the totals.
//
// The session list is ordered by last_started_at DESC so the newest sessions
// come first.
func (tts *terminalTrainerService) GetUserTerminalUsage(userID string, orgID *uuid.UUID) (*dto.MyTerminalUsageResponse, error) {
	resp := &dto.MyTerminalUsageResponse{
		PlanSource:     string(paymentServices.PlanSourcePersonal),
		ActiveSessions: []dto.MyTerminalUsageSession{},
	}

	// 1. Resolve effective plan.
	effectivePlanSvc := paymentServices.NewEffectivePlanService(tts.db)
	planResult, err := effectivePlanSvc.GetUserEffectivePlan(userID, orgID)

	// The usage below is the user's own, the same count the gate charges, so the
	// panel never reports a headroom the launcher then refuses.

	if err == nil && planResult != nil && planResult.Plan != nil {
		resp.PlanName = planResult.Plan.Name
		resp.MaxCPU = planResult.Plan.MaxCPU
		resp.MaxMemoryMB = planResult.Plan.MaxMemoryMB
		resp.MaxSessionDurationMinutes = planResult.Plan.MaxSessionDurationMinutes
		resp.PlanSource = string(planResult.Source)
		resp.PlanSourceName = planResult.OrganizationName
	}

	// 2. Used CPU / RAM via the SSOT helper. Routes through
	// sumActiveResources* which uses OccupiesSlotScope.
	if tts.quotaService != nil {
		usedCPU, usedMem, usageErr := tts.quotaService.GetBudgetUsage(userID, nil)
		if usageErr != nil {
			return nil, fmt.Errorf("failed to load budget usage: %w", usageErr)
		}
		resp.UsedCPU = usedCPU
		resp.UsedMemoryMB = usedMem
	}

	// 3. Sessions — the user's own, the same owner as the totals above. Paused
	// sessions are listed too; counts_toward_quota marks which ones the bars sum.
	var rows []models.Terminal
	if err := tts.db.Scopes(models.UsageListScope).
		Order("terminals.last_started_at DESC").
		Where("terminals.user_id = ?", userID).
		Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("failed to load active sessions: %w", err)
	}

	sessions := make([]dto.MyTerminalUsageSession, 0, len(rows))
	for _, r := range rows {
		// Reservation placeholders count toward the budget sum above but are
		// not real sessions (no console URL; may linger up to their TTL after
		// a crash). Keep them out of the user-facing list while leaving the
		// bars unchanged. See models.IsReservationPlaceholderSessionID.
		if models.IsReservationPlaceholderSessionID(r.SessionID) {
			continue
		}
		name := r.Name
		if name == "" {
			name = r.InstanceType
		}
		sessions = append(sessions, dto.MyTerminalUsageSession{
			SessionID:       r.SessionID,
			Name:            name,
			SizeKey:         r.MachineSize,
			SizeCPU:         r.SizeCPU,
			SizeMemoryMB:    r.SizeMemoryMB,
			State:           r.State,
			PersistenceMode: r.PersistenceMode,
			LastStartedAt:   r.LastStartedAt,
			ExpiresAt:       r.ExpiresAt,
			CountsTowardQuota: r.CountsTowardQuota(),
		})
	}
	resp.ActiveSessions = sessions

	return resp, nil
}

// IsUserAuthorizedForSession checks if a user is authorized to access a terminal session.
// Returns true if the user is the session owner, an admin in the session's org,
// or an org owner/manager of the session's org.
func (tts *terminalTrainerService) IsUserAuthorizedForSession(userID string, terminal *models.Terminal, isAdmin bool) bool {
	// Session owner always has access
	if terminal.UserID == userID {
		return true
	}
	// Check organization-scoped access (admin, org owner, or org manager)
	if terminal.OrganizationID != nil {
		var orgMember orgModels.OrganizationMember
		err := tts.db.Where(
			"organization_id = ? AND user_id = ? AND is_active = ?",
			*terminal.OrganizationID, userID, true,
		).First(&orgMember).Error
		if err == nil {
			if orgMember.IsManager() || isAdmin {
				return true
			}
		}
		// Also check if user is the organization owner directly
		var org orgModels.Organization
		err = tts.db.Where("id = ?", *terminal.OrganizationID).First(&org).Error
		if err == nil && org.OwnerUserID == userID {
			return true
		}
	}
	return false
}

// IsUserOrgManagerOrAdmin checks if a user is an org owner/manager or a system admin
// who is also a member of the given organization.
func (tts *terminalTrainerService) IsUserOrgManagerOrAdmin(userID string, orgID uuid.UUID, isAdmin bool) bool {
	var orgMember orgModels.OrganizationMember
	err := tts.db.Where(
		"organization_id = ? AND user_id = ? AND is_active = ?",
		orgID, userID, true,
	).First(&orgMember).Error
	if err == nil {
		if orgMember.IsManager() || isAdmin {
			return true
		}
	}
	return false
}

// GetUserConsentStatus checks if recording consent policy is handled at the org or group level
// for a given user. Returns consentHandled=true if any org or group the user belongs to
// has recording_consent_handled set. The source indicates "organization" or "group".
// Note: recording is always enabled (RGPD Art. 6.1.f), this checks org/group policy status.
func (tts *terminalTrainerService) GetUserConsentStatus(userID string) (bool, string, error) {
	// Check organizations: find orgs where user is an active member with consent handled
	var orgMembers []orgModels.OrganizationMember
	if err := tts.db.Where("user_id = ? AND is_active = ?", userID, true).Find(&orgMembers).Error; err != nil {
		return false, "", fmt.Errorf("failed to check organization membership: %w", err)
	}

	for _, member := range orgMembers {
		var org orgModels.Organization
		if err := tts.db.Where("id = ? AND is_active = ?", member.OrganizationID, true).First(&org).Error; err != nil {
			continue
		}
		if org.RecordingConsentHandled {
			return true, "organization", nil
		}
	}

	// Check groups: find groups where user is an active member
	var groupMembers []groupModels.GroupMember
	if err := tts.db.Where("user_id = ? AND is_active = ?", userID, true).Find(&groupMembers).Error; err != nil {
		return false, "", fmt.Errorf("failed to check group membership: %w", err)
	}

	for _, member := range groupMembers {
		var group groupModels.ClassGroup
		if err := tts.db.Where("id = ?", member.GroupID).
			Scopes(entityManagementModels.NotArchived("class_groups")).First(&group).Error; err != nil {
			continue
		}
		// Group-level override: explicit true means consent handled
		if group.RecordingConsentHandled != nil && *group.RecordingConsentHandled {
			return true, "group", nil
		}
		// Group inherits from org if nil and org has consent handled
		if group.RecordingConsentHandled == nil && group.OrganizationID != nil {
			var org orgModels.Organization
			if err := tts.db.Where("id = ? AND is_active = ?", *group.OrganizationID, true).First(&org).Error; err == nil {
				if org.RecordingConsentHandled {
					return true, "organization", nil
				}
			}
		}
	}

	return false, "", nil
}

// EnrichSessionOptionsBudget — see interface doc.
//
// With no plan, no quota service or a failed usage lookup, Quota.Scope is
// "unknown", every numeric field is zero, and per-size RemainingCount stays
// at zero (the existing Allowed flag remains authoritative). Otherwise we
// read the current footprint via QuotaService.GetBudgetUsage, fan it out
// across catalog sizes via ComputeRemainingBySize, and stamp the top-level
// Quota block.
func (tts *terminalTrainerService) EnrichSessionOptionsBudget(
	opts *dto.SessionOptionsResponse,
	plan *paymentModels.SubscriptionPlan,
	userID string,
) {
	if opts == nil {
		return
	}

	// Always seed memory_mb per size so the frontend can stop re-parsing
	// the human-readable Memory string. This is independent of budget mode.
	for i := range opts.AllowedSizes {
		key := catalog.NormalizeSizeKey(opts.AllowedSizes[i].Key)
		if cataSize, found := catalog.LookupSize(key); found {
			opts.AllowedSizes[i].MemoryMB = cataSize.MemoryMB
		}
	}

	// Default "unknown" envelope — overwritten below once a plan is resolved
	// AND the quota service is wired AND the usage lookup succeeds. It means
	// no budget could be computed, so the frontend must not lock sizes on it.
	opts.Quota = &dto.SessionQuotaInfo{Scope: dto.ScopeUnknown}

	if plan == nil || tts.quotaService == nil {
		return
	}
	usedCPU, usedMem, err := tts.quotaService.GetBudgetUsage(userID, nil)
	if err != nil {
		utils.Warn("EnrichSessionOptionsBudget: usage lookup failed for user=%s: %v", userID, err)
		return
	}

	// Per-size remaining counts.
	remainingBySize := tts.quotaService.ComputeRemainingBySize(plan, usedCPU, usedMem)
	remByKey := make(map[string]int, len(remainingBySize))
	for _, sr := range remainingBySize {
		remByKey[catalog.NormalizeSizeKey(sr.Key)] = sr.RemainingCount
	}
	for i := range opts.AllowedSizes {
		key := catalog.NormalizeSizeKey(opts.AllowedSizes[i].Key)
		if rc, ok := remByKey[key]; ok {
			opts.AllowedSizes[i].RemainingCount = rc
		}
	}

	opts.Quota = tts.quotaService.BudgetSnapshot(plan, usedCPU, usedMem, dto.ScopeUser)
}

// BudgetRejection is the structured error surfaced by StartComposedSession
// when CheckBudget rejects a request in budget-mode. Carries enough context
// for the controller to translate into a 403 with body
// {error_code, error_message, source:"budget", reason, remaining}.
type BudgetRejection struct {
	Reason            string // "budget_cpu_exceeded" | "budget_memory_exceeded" | "plan_restriction"
	RemainingCPU      int
	RemainingMemoryMB int
	// Lab is set when a lab run of several machines was refused.
	Lab *LabBudgetShortfall
}

// LabBudgetShortfall says, of a lab run refused for its budget, how many
// machines it needs and how many of its largest size the remaining budget
// takes.
type LabBudgetShortfall struct {
	Machines int    `json:"machines"`
	Fits     int    `json:"fits"`
	Size     string `json:"size"`
}

func (e *BudgetRejection) Error() string {
	return fmt.Sprintf("budget rejected: %s (remaining_cpu=%d, remaining_mem_mb=%d)",
		e.Reason, e.RemainingCPU, e.RemainingMemoryMB)
}

// rejectionFromBudgetCheck builds the controller-facing *BudgetRejection
// from a QuotaService BudgetCheck verdict. The reserve-first composed
// path runs the race-safe EnforceBudgetTx (which returns a BudgetCheck)
// inside its reservation transaction, then reuses this translation so the
// rejected response is identical to the unlocked EnforceBudget path the
// controller already maps to a 403.
func rejectionFromBudgetCheck(check paymentServices.BudgetCheck) *BudgetRejection {
	return &BudgetRejection{
		Reason:            check.Reason,
		RemainingCPU:      check.RemainingCPU,
		RemainingMemoryMB: check.RemainingMemMB,
	}
}
