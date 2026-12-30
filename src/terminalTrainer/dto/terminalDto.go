package dto

import (
	"encoding/json"
	"fmt"
	"strconv"
	"time"

	paymentDto "soli/formations/src/payment/dto"
	"soli/formations/src/terminalTrainer/models"

	"github.com/google/uuid"
)

// Terminal DTOs for generic system
type CreateTerminalInput struct {
	SessionID            string    `binding:"required" json:"session_id"`
	UserID               string    `binding:"required" json:"user_id"`
	Name                 string    `json:"name"` // User-friendly name for the terminal session
	ExpiresAt            time.Time `binding:"required" json:"expires_at"`
	TerminalTrainerKeyID uuid.UUID `binding:"required" json:"terminal_trainer_key_id"`
}

type UpdateTerminalInput struct {
	Name *string `json:"name,omitempty" mapstructure:"name"`
	// State is the lifecycle field (running, stopped, hibernating, deleted, etc.).
	// SSOT — the legacy `status` field has been removed.
	State *models.TerminalState `json:"state,omitempty" mapstructure:"state"`
	// PersistenceMode allows switching a session between ephemeral and persistent
	// when the plan permits it. Values: "ephemeral", "persistent".
	PersistenceMode *string `json:"persistence_mode,omitempty" mapstructure:"persistence_mode"`
}

type TerminalOutput struct {
	ID              uuid.UUID  `json:"id"`
	SessionID       string     `json:"session_id"`
	UserID          string     `json:"user_id"`
	Name            string     `json:"name"` // User-friendly name for the terminal session
	// State is the session lifecycle field (running, stopped, hibernating, deleted, etc.).
	// SSOT — the legacy `status` field has been removed from the wire contract.
	State           models.TerminalState `json:"state"`
	// PersistenceMode is "ephemeral" or "persistent".
	PersistenceMode string     `json:"persistence_mode,omitempty"`
	// IdleUntil is the absolute deadline after which the session may be reaped or
	// hibernated. Nil = no idle policy currently applies.
	IdleUntil       *time.Time `json:"idle_until,omitempty"`
	ExpiresAt       time.Time  `json:"expires_at"`
	InstanceType    string     `json:"instance_type"`
	MachineSize     string     `json:"machine_size"` // XS, S, M, L, XL
	Backend            string     `json:"backend,omitempty"`
	OrganizationID     *uuid.UUID `json:"organization_id,omitempty"`
	// ComposedFeatures is the raw composed-session feature JSON (e.g.
	// `{"network":true}`) passed through verbatim: whether the session was
	// composed with internet access. Whether that access is cut right now is
	// NetworkDisabled, below.
	ComposedFeatures string    `json:"composed_features,omitempty"`
	// NetworkDisabled is true while a trainer has cut the session's internet
	// access. Always present so the learner's list can show the cut.
	NetworkDisabled bool `json:"network_disabled"`
	CreatedAt        time.Time `json:"created_at"`
	// CountsTowardQuota says whether the session consumes the plan's CPU/RAM
	// budget right now (models.Terminal.CountsTowardQuota): true while it runs
	// or starts, false once stopped — a paused machine holds only its disk.
	CountsTowardQuota bool `json:"counts_toward_quota"`
	// LabRunID and LabMachine name the lab run the session is a machine of,
	// and that machine: a lab run is never paused, ending one machine ends
	// them all, and a list shows the run's machines as one entry.
	LabRunID   string `json:"lab_run_id,omitempty"`
	LabMachine string `json:"lab_machine,omitempty"`
	// LabTitle is the title of the lab the lab run plays (models.LabRunTitles),
	// set by the lists that carry lab runs.
	LabTitle string `json:"lab_title,omitempty"`
	// Runtime is what runs the machine, "incus" or "local", and Capabilities
	// what it can do for this session (models.TerminalCapabilities).
	Runtime      string              `json:"runtime"`
	Capabilities RuntimeCapabilities `json:"capabilities"`
}

// TerminalModelToTerminalOutput is the single Terminal wire mapping, shared by the
// generic entity routes and the custom session lists so they cannot drift apart.
func TerminalModelToTerminalOutput(terminal *models.Terminal) TerminalOutput {
	return TerminalOutput{
		ID:                terminal.ID,
		SessionID:         terminal.SessionID,
		UserID:            terminal.UserID,
		Name:              terminal.Name,
		State:             terminal.State,
		PersistenceMode:   terminal.PersistenceMode,
		IdleUntil:         terminal.IdleUntil,
		ExpiresAt:         terminal.ExpiresAt,
		InstanceType:      terminal.InstanceType,
		MachineSize:       terminal.MachineSize,
		Backend:           terminal.Backend,
		OrganizationID:    terminal.OrganizationID,
		ComposedFeatures:  terminal.ComposedFeatures,
		NetworkDisabled:   terminal.NetworkDisabled,
		CreatedAt:         terminal.CreatedAt,
		CountsTowardQuota: terminal.CountsTowardQuota(),
		LabRunID:          terminal.LabRunID,
		LabMachine:        terminal.LabMachine,
		Runtime:           models.RuntimeOfSession(terminal.SessionID),
		Capabilities:      RuntimeCapabilitiesOf(models.TerminalCapabilities(terminal)),
	}
}

// UserTerminalKey DTOs for generic system
type CreateUserTerminalKeyInput struct {
	UserID      string `binding:"required" json:"user_id"`
	KeyName     string `binding:"required" json:"key_name"`
}

type UpdateUserTerminalKeyInput struct {
	KeyName     *string `json:"key_name,omitempty" mapstructure:"key_name"`
	IsActive    *bool   `json:"is_active,omitempty" mapstructure:"is_active"`
}

type UserTerminalKeyOutput struct {
	ID          uuid.UUID `json:"id"`
	UserID      string    `json:"user_id"`
	KeyName     string    `json:"key_name"`
	IsActive    bool      `json:"is_active"`
	CreatedAt   time.Time `json:"created_at"`
}


type TerminalSessionResponse struct {
	SessionID  string    `json:"session_id"`
	ExpiresAt  time.Time `json:"expires_at"`
	ConsoleURL string    `json:"console_url"`
	Status     string    `json:"status"`
	Backend    string    `json:"backend,omitempty"`
	// Runtime and Capabilities are the started session's, as TerminalOutput's.
	Runtime      string              `json:"runtime"`
	Capabilities RuntimeCapabilities `json:"capabilities"`
}

// StartedSessionResponse is what starting session answers, its console at
// consoleURL ("" when the page runs it).
func StartedSessionResponse(session *models.Terminal, consoleURL string) *TerminalSessionResponse {
	return &TerminalSessionResponse{
		SessionID:    session.SessionID,
		ExpiresAt:    session.ExpiresAt,
		Status:       "active",
		Backend:      session.Backend,
		ConsoleURL:   consoleURL,
		Runtime:      models.RuntimeOfSession(session.SessionID),
		Capabilities: RuntimeCapabilitiesOf(models.TerminalCapabilities(session)),
	}
}

// Response du Terminal Trainer API (pour mapping)
type TerminalTrainerAPIKeyResponse struct {
	Success bool `json:"success"`
	Data    struct {
		ID         int64  `json:"id"`
		KeyValue   string `json:"key_value"`
		Name       string `json:"name"`
		IsAdmin    bool   `json:"is_admin"`
		IsActive   bool   `json:"is_active"`
		CreatedAt  int64  `json:"created_at"`
		UpdatedAt  int64  `json:"updated_at"`
		LastUsedAt *int64 `json:"last_used_at"`
		// LimitsDisabled is an operator switch tt-backend requires on every
		// update; a budget sync reads it back so it survives the write.
		LimitsDisabled bool `json:"limits_disabled"`
		// Terminal Trainer dropped max_concurrent_sessions from api_keys in
		// favour of the max_cpu_total / max_memory_mb_total budgets, so the
		// field is no longer sent and nothing decodes it. Removed rather than
		// left to decode as a permanent zero.
	} `json:"data"`
	Message string `json:"message"`
}

// FlexibleInt is a custom type that can unmarshal both string and int JSON values
type FlexibleInt int

// UnmarshalJSON implements custom JSON unmarshaling to handle both string and int
func (fi *FlexibleInt) UnmarshalJSON(data []byte) error {
	// Try to unmarshal as int first
	var i int
	if err := json.Unmarshal(data, &i); err == nil {
		*fi = FlexibleInt(i)
		return nil
	}

	// If that fails, try as string and convert to int
	var s string
	if err := json.Unmarshal(data, &s); err != nil {
		return fmt.Errorf("status must be either int or string: %v", err)
	}

	// Convert string to int
	i, err := strconv.Atoi(s)
	if err != nil {
		return fmt.Errorf("cannot convert status string to int: %v", err)
	}

	*fi = FlexibleInt(i)
	return nil
}

type TerminalTrainerSessionResponse struct {
	SessionID   string      `json:"id,omitempty"`
	Status      FlexibleInt `json:"status"`               // 0 = success, non-zero = error (can be string or int)
	ExpiresAt   int64       `json:"expires_at,omitempty"` // timestamp Unix
	CreatedAt   int64       `json:"created_at,omitempty"`
	MachineSize string      `json:"machine_size,omitempty"` // XS, S, M, L, XL
	Backend     string      `json:"backend,omitempty"`
	// AppliedConfig is what tt-backend actually built.
	AppliedConfig struct {
		// TemplateBuild is the template build the container was copied
		// from; empty when it was built from its distribution.
		TemplateBuild string `json:"template_build,omitempty"`
	} `json:"applied_config"`
}

// TerminalTrainerSession représente une session retournée par l'endpoint /1.0/sessions
type TerminalTrainerSession struct {
	ID          string      `json:"id"`
	SessionID   string      `json:"session_id"`
	Name        string      `json:"name"`
	Status      FlexibleInt `json:"status"` // Terminal Trainer returns integer status values
	ExpiresAt   int64       `json:"expires_at"`
	CreatedAt   int64       `json:"created_at"`
	IP          string      `json:"ip"`
	Username    string      `json:"username,omitempty"`
	Password    string      `json:"password,omitempty"`
	FQDN        string      `json:"fqdn,omitempty"`
	MachineSize string      `json:"machine_size,omitempty"` // XS, S, M, L, XL
	Backend     string      `json:"backend,omitempty"`
	// State is the lifecycle field driven by tt-backend (running, stopped,
	// hibernating, ...). tt-backend is the source of truth; ocf-core caches it.
	State models.TerminalState `json:"state,omitempty" mapstructure:"state"`
	// PersistenceMode is "ephemeral" or "persistent". A stopped persistent
	// session is still resumable and the frontend uses this to decide between
	// a "Resume" affordance and a "Session expirée" message.
	PersistenceMode string `json:"persistence_mode,omitempty" mapstructure:"persistence_mode"`
	// IdleUntil is the absolute deadline (Unix seconds) after which the session
	// may be reaped or hibernated by tt-backend.
	IdleUntil int64 `json:"idle_until,omitempty" mapstructure:"idle_until"`
	// NetworkDisabled reports a session whose internet access an operator cut.
	// Nil when tt-backend does not send it (older versions): nothing changes.
	NetworkDisabled *bool `json:"network_disabled,omitempty" mapstructure:"network_disabled"`
}

// TerminalTrainerSessionsResponse réponse de l'endpoint /1.0/sessions
type TerminalTrainerSessionsResponse struct {
	Sessions       []TerminalTrainerSession `json:"sessions"`
	Count          int                      `json:"count"`
	APIKeyID       int64                    `json:"api_key_id"`
	IncludeExpired bool                     `json:"include_expired"`
	Limit          int                      `json:"limit"`
}

// TerminalTrainerSessionInfo informations détaillées d'une session depuis /1.0/info
type TerminalTrainerSessionInfo struct {
	SessionID   string      `json:"id"`
	Status      FlexibleInt `json:"status"` // Terminal Trainer returns integer status values
	ExpiresAt   int64       `json:"expiry,omitempty"`
	StartedAt   int64       `json:"started_at,omitempty"`
	IP          string      `json:"ip,omitempty"`
	Username    string      `json:"username,omitempty"`
	Password    string      `json:"password,omitempty"`
	FQDN        string      `json:"fqdn,omitempty"`
	MachineSize string      `json:"machine_size,omitempty"` // XS, S, M, L, XL
	Backend     string      `json:"backend,omitempty"`
	// InstanceRunning is tt-backend's answer to "is the container actually
	// running right now". It is the only field that separates a container that
	// is present but stopped from one that is running — Status merely says
	// whether the instance record still exists.
	//
	// A nil pointer means a tt-backend that predates the field and therefore
	// has no opinion, which is NOT the same as false: ocf-core and tt-backend
	// deploy independently.
	InstanceRunning *bool `json:"instance_running,omitempty"`
}

// SyncSessionResponse représente le résultat de synchronisation d'une session.
// PreviousState/CurrentState carry the SSOT state names (running, stopped,
// deleted, ...). The legacy `previous_status`/`current_status` JSON keys were
// renamed to make the namespace explicit.
type SyncSessionResponse struct {
	SessionID    string    `json:"session_id"`
	Action       string    `json:"action"` // "created", "updated", "expired", "no_change"
	PreviousState string    `json:"previous_state"`
	CurrentState  string    `json:"current_state"`
	Updated      bool      `json:"updated"`
	Source       string    `json:"source"` // "api", "local", "both"
	ErrorMessage string    `json:"error_message,omitempty"`
	LastSyncAt   time.Time `json:"last_sync_at"`
}

// SyncAllSessionsResponse représente la réponse de synchronisation de toutes les sessions
type SyncAllSessionsResponse struct {
	TotalSessions   int                   `json:"total_sessions"`
	SyncedSessions  int                   `json:"synced_sessions"`
	UpdatedSessions int                   `json:"updated_sessions"`
	CreatedSessions int                   `json:"created_sessions"`
	ExpiredSessions int                   `json:"expired_sessions"`
	ErrorCount      int                   `json:"error_count"`
	Errors          []string              `json:"errors,omitempty"`
	SessionResults  []SyncSessionResponse `json:"session_results"`
	LastSyncAt      time.Time             `json:"last_sync_at"`
}

// ExtendedSessionStatusResponse pour les vérifications de statut détaillées
type ExtendedSessionStatusResponse struct {
	SessionID   string    `json:"session_id"`
	Status      string    `json:"status"`
	ExpiresAt   time.Time `json:"expires_at,omitempty"`
	LastChecked time.Time `json:"last_checked"`

	// Statuts comparés
	LocalStatus  string    `json:"local_status"`
	APIStatus    string    `json:"api_status"`
	APIExpiresAt time.Time `json:"api_expires_at,omitempty"`
	APIError     string    `json:"api_error,omitempty"`

	// État de la synchronisation
	ExistsInAPI     bool `json:"exists_in_api"`
	ExistsLocally   bool `json:"exists_locally"`
	SyncRecommended bool `json:"sync_recommended"`
	StatusMatch     bool `json:"status_match"`
}

// ServerMetricsResponse représente les métriques du serveur Terminal Trainer.
//
// CPUTotal and RAMTotalGB are the host's capacity as tt-backend reports it
// (tt-backend !130). An older tt-backend omits them, and they decode as 0.
type ServerMetricsResponse struct {
	CPUPercent     float64 `json:"cpu_percent"`
	CPUTotal       int     `json:"cpu_total"`
	RAMPercent     float64 `json:"ram_percent"`
	RAMAvailableGB float64 `json:"ram_available_gb"`
	RAMTotalGB     float64 `json:"ram_total_gb"`
	Timestamp      int64   `json:"timestamp"`
	Backend        string  `json:"backend,omitempty"`
}

// TotalRAMGB is the host's total RAM, the one owner of that number on the
// ocf-core side. It is what tt-backend reports; only when an older tt-backend
// reported nothing is it recovered from the available/percent pair, and a
// host at 100% with no reported total yields 0, which every caller treats as
// no headroom.
func (m ServerMetricsResponse) TotalRAMGB() float64 {
	if m.RAMTotalGB > 0 {
		return m.RAMTotalGB
	}
	free := 1.0 - m.RAMPercent/100.0
	if free <= 0 {
		return 0
	}
	return m.RAMAvailableGB / free
}

// BulkCreateTerminalsRequest for creating multiple terminals for a group
type BulkCreateTerminalsRequest struct {
	Terms          string `binding:"required" json:"terms"`
	Expiry         int    `json:"expiry,omitempty"`
	InstanceType   string `json:"instance_type,omitempty"`
	Size           string `json:"size,omitempty"`          // Machine size key (e.g. "xs", "s", "m", "l", "xl"); defaults to "S" when empty
	NameTemplate   string `json:"name_template,omitempty"` // Template with placeholders: {group_name}, {user_email}, {user_id}, {machine_size}
	Backend          string `json:"backend,omitempty"`
	OrganizationID   string `json:"organization_id,omitempty"`
	RecordingEnabled int    `json:"recording_enabled,omitempty"`
	ExternalRef      string `json:"external_ref,omitempty"` // Optional exercise/training session reference
	Hostname         string `json:"hostname,omitempty"`
}

// BulkCreateTerminalsResponse response for bulk terminal creation
type BulkCreateTerminalsResponse struct {
	Success      bool                         `json:"success"`
	CreatedCount int                          `json:"created_count"`
	FailedCount  int                          `json:"failed_count"`
	TotalMembers int                          `json:"total_members"`
	Terminals    []BulkTerminalCreationResult `json:"terminals"`
	Errors       []string                     `json:"errors,omitempty"`
}

// BulkTerminalCreationResult individual result for each terminal created
type BulkTerminalCreationResult struct {
	UserID     string  `json:"user_id"`
	UserEmail  string  `json:"user_email,omitempty"`
	TerminalID *string `json:"terminal_id,omitempty"`
	SessionID  *string `json:"session_id,omitempty"`
	Name       string  `json:"name"`
	Success    bool    `json:"success"`
	Error      string  `json:"error,omitempty"`
}

// EnumValue represents a single enum value with its metadata
type EnumValue struct {
	Value       int    `json:"value"`
	Name        string `json:"name"`
	Description string `json:"description"`
}

// EnumDefinition represents a complete enum type
type EnumDefinition struct {
	Name        string      `json:"name"`
	Description string      `json:"description"`
	Values      []EnumValue `json:"values"`
}

// TerminalTrainerEnumsResponse response from /1.0/enums endpoint
type TerminalTrainerEnumsResponse struct {
	Enums []EnumDefinition `json:"enums"`
}

// BackendInfo represents a Terminal Trainer backend
type BackendInfo struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Connected   bool   `json:"connected"`
	IsDefault   bool   `json:"is_default"`
}

// EnumServiceStatus represents the status of the enum service
type EnumServiceStatus struct {
	Initialized   bool     `json:"initialized"`
	LastFetch     time.Time `json:"last_fetch,omitempty"`
	Source        string    `json:"source"` // "local", "api", "mixed"
	EnumCount     int       `json:"enum_count"`
	HasMismatches bool      `json:"has_mismatches"`
	Mismatches    []string  `json:"mismatches,omitempty"`
}

// --- Composed Session DTOs (Phase 4) ---

// CreateComposedSessionInput is the request body for POST /terminals/start-composed-session
type CreateComposedSessionInput struct {
	Distribution     string          `binding:"required" json:"distribution"`
	Size             string          `binding:"required" json:"size"`
	Features         map[string]bool `json:"features"`
	// BuildFeatures are attached to provision the container and removed once
	// the caller reports the build finished. Forwarded verbatim to tt-backend,
	// which owns the attach/drop; see its ComposeSessionRequest.BuildFeatures.
	BuildFeatures    map[string]bool `json:"build_features,omitempty"`
	Terms            string          `binding:"required" json:"terms"`
	Name             string          `json:"name,omitempty"`
	Expiry           int             `json:"expiry,omitempty"`
	Backend          string          `json:"backend,omitempty"`
	OrganizationID   string          `json:"organization_id,omitempty"`
	Hostname         string          `json:"hostname,omitempty"`
	Packages         []string        `json:"packages,omitempty"`
	RecordingEnabled int             `json:"recording_enabled,omitempty"`
	ExternalRef      string          `json:"external_ref,omitempty"`
	// SessionUser is the uid the console runs as, when the caller wants one
	// other than the distribution's own (root, for every image we ship). Set by
	// the service layer from the scenario, never accepted from a public request
	// body: choosing your own uid is choosing your own privileges.
	SessionUser *int `json:"-"`
	// PersistenceMode requests an "ephemeral" (default) or "persistent" session.
	// Tier enforcement (free tier cannot request persistent) is applied by
	// StartComposedSession. The value is forwarded to tt-backend.
	PersistenceMode string `json:"persistence_mode,omitempty"`
	// NetworkDisabled starts the session without internet access: set by the
	// service layer when a trainer cut the learner's internet where the
	// session runs (a scenario launch passes its own finding); never accepted
	// from a public request body.
	NetworkDisabled bool `json:"-"`
	// InboundOnly gives the session tt-backend's inbound NIC, reachable through
	// exposed ports and opening no connection: a server-trial lab run on a
	// plan without network. Set by the service layer after the plan check,
	// never accepted from a public request body.
	InboundOnly bool `json:"-"`
	// InstanceKind and Disks come from the run's machine template ("" is
	// tt-backend's container); never accepted from a public request body.
	InstanceKind string        `json:"-"`
	Disks        []SessionDisk `json:"-"`
	// TemplateBuild is the template build to copy the container from (its
	// recipe hash); empty builds it from the distribution. Set by the
	// service layer, never accepted from a public request body.
	TemplateBuild string `json:"-"`
	// Set by service layer
	HistoryRetentionDays   int        `json:"-"`
	SubscriptionPlanID     *uuid.UUID `json:"-"`
	DistributionPrefix     string     `json:"-"` // Resolved from TTDistribution.Prefix
	// MachineTemplateID is the lab machine template the session is built
	// from, recorded on its row (Terminal.MachineTemplateID).
	MachineTemplateID *uuid.UUID `json:"-"`
	// MachineTemplateRecipeHash is that template's recipe hash, recorded
	// beside it (Terminal.MachineTemplateRecipeHash).
	MachineTemplateRecipeHash string `json:"-"`
	// IdleWindowSeconds is the org-level idle window override forwarded to
	// tt-backend (nil = let tt-backend use its global default for the mode).
	// Set by the service layer based on the resolved persistence mode + org
	// override; not accepted from the public request body.
	IdleWindowSeconds *int `json:"-"`
	// SizeCPU / SizeMemoryMB are snapshot from the size catalog by the
	// service layer so the persisted Terminal row carries its budget
	// footprint without a downstream catalog lookup. Only meaningful when
	// the size key was resolvable in the catalog; zero otherwise (legacy
	// behaviour). Mirrors what TerminalBudgetHook does on the generic
	// Create path.
	SizeCPU      int `json:"-"`
	SizeMemoryMB int `json:"-"`
}

// SessionDisk is an extra disk of a session, as tt-backend's POST
// /1.0/sessions takes it.
// ExtraDiskGB is the GB of extra disks the session is created with.
func (in CreateComposedSessionInput) ExtraDiskGB() int {
	total := 0
	for _, disk := range in.Disks {
		total += disk.SizeGB
	}
	return total
}

type SessionDisk struct {
	Name   string `json:"name"`
	SizeGB int    `json:"size_gb"`
	Type   string `json:"type"`
	Path   string `json:"path,omitempty"`
}

// TTDistribution mirrors tt-backend's Distribution struct
type TTDistribution struct {
	Name              string   `json:"name"`
	Prefix            string   `json:"prefix"`
	Description       string   `json:"description"`
	OsType            string   `json:"os_type,omitempty"`
	IsGlobal          bool     `json:"is_global"`
	MinSizeKey        string   `json:"min_size_key,omitempty"`
	DefaultSizeKey    string   `json:"default_size_key,omitempty"`
	SupportedFeatures []string `json:"supported_features,omitempty"`
}

// TTSize mirrors tt-backend's Size struct.
//
// CPU is tt-backend's raw cpuset integer (the number of vCPUs pinned to the
// container; XS=1). It is NOT the effective CPU budget cost — tt-backend
// applies a per-size cpu_allowance (e.g. 50% for XS), so the budget engine
// uses CPUMcpu instead.
//
// CPUMcpu is the effective CPU budget cost in millicores (1000 = 1 vCPU),
// sourced from ocf-core's payment/catalog. It is authoritative for budget
// math and for any frontend display that wants to show "0.5 vCPU" rather
// than the misleading cpuset count. Falls back to 0 when the size key is
// not in ocf-core's catalog (e.g. a custom tt-backend size unknown to
// ocf-core); frontends treat 0 as "unknown, fall back to raw CPU".
type TTSize struct {
	Key          string `json:"key"`
	Name         string `json:"name"`
	Description  string `json:"description,omitempty"`
	CPU          int    `json:"cpu"`
	// CPUMcpu is the effective CPU budget cost in millicores (1000 = 1 vCPU).
	// Authoritative for budget/display; falls back to 0 when the size is not
	// in ocf-core's catalog.
	CPUMcpu      int    `json:"cpu_mcpu"`
	CPUAllowance string `json:"cpu_allowance"`
	Memory       string `json:"memory"`
	Disk         string `json:"disk"`
	Processes    int    `json:"processes"`
	SortOrder    int    `json:"sort_order"`
}

// TTFeature mirrors tt-backend's Feature struct
type TTFeature struct {
	Key            string `json:"key"`
	Name           string `json:"name"`
	Description    string `json:"description,omitempty"`
	ProfileName    string `json:"profile_name"`
	MinSizeKey     string `json:"min_size_key,omitempty"`
	DefaultEnabled bool   `json:"default_enabled"`
	SortOrder      int    `json:"sort_order"`
	// AlwaysAvailable marks a feature that installs itself into the container
	// at session start rather than attaching a device or a prepared profile.
	// Such a feature works on any image, so it is offered regardless of the
	// image's supported_features — tt-backend sets this precisely so that
	// every image does not have to be edited before the capability can be
	// used. tt-backend owns the rule; this field mirrors it.
	AlwaysAvailable bool `json:"always_available"`
}

// SessionOptionsResponse is returned by GET /terminals/session-options.
//
// Budget fields (Quota, AllowedSizes[i].RemainingCount, AllowedSizes[i].MemoryMB)
// reflect the user's (or org's) current CPU/RAM footprint against the
// effective plan's caps. When no budget could be computed at all, Quota.Scope
// is "unknown" and the numeric fields are zero — see QuotaScope.
type SessionOptionsResponse struct {
	Distribution    TTDistribution         `json:"distribution"`
	AllowedSizes    []SessionOptionSize    `json:"allowed_sizes"`
	AllowedFeatures []SessionOptionFeature `json:"allowed_features"`
	// Quota carries the user's (or org's) budget snapshot. Always present
	// so the frontend can render generically; Scope="unknown" signals
	// "no budget could be computed, ignore the numeric fields".
	Quota *SessionQuotaInfo `json:"quota,omitempty"`
}

// QuotaScope identifies which counter a session's quota is being charged
// against. The underlying string values are the JSON wire format consumed
// by ocf-front and must not change — pinned by
// TestQuotaScopeConstants_PinnedWireFormat.
//
// Deliberately distinct from EffectivePlanSource (src/payment/services/
// effectivePlanService.go): PlanSource answers "where does this user's plan
// come from" (personal | organization), while QuotaScope answers "which
// counter is this quota being charged against" (user | organization |
// unknown). The vocabularies differ ("personal" vs "user") and QuotaScope
// carries a third value that has no PlanSource analog.
//
// That third value used to be "unlimited", which was a misnomer: it never
// meant "this plan is uncapped" but "there is no budget to report here",
// covering a plan with zero caps, an unwired quota service, and an
// unresolved plan alike. Plans can no longer be uncapped, but the other two
// cases remain and still need a wire value — so it is named for what it is.
//
// The frontend keys the "do not lock the size pills merely because
// RemainingCount is 0" behaviour off this value, which stays correct when
// the number could not be computed: the read path is allowed to be
// optimistic because EnforceBudgetTx enforces independently on the write
// path.
type QuotaScope string

const (
	ScopeUser         QuotaScope = "user"
	ScopeOrganization QuotaScope = "organization"
	ScopeUnknown      QuotaScope = "unknown"
)

// SessionQuotaInfo is the budget snapshot embedded in session-options and
// org-usage responses. Zeroed numeric fields paired with Scope="unknown" mean
// no budget could be computed, not that the plan is uncapped.
type SessionQuotaInfo struct {
	MaxCPU            int        `json:"max_cpu"`
	MaxMemoryMB       int        `json:"max_memory_mb"`
	UsedCPU           int        `json:"used_cpu"`
	UsedMemoryMB      int        `json:"used_memory_mb"`
	RemainingCPU      int        `json:"remaining_cpu"`
	RemainingMemoryMB int        `json:"remaining_memory_mb"`
	Scope             QuotaScope `json:"scope"` // see QuotaScope constants
}

// SessionOptionSize describes a size with its allowed status. RemainingCount
// and MemoryMB are populated in budget mode so the frontend can disable
// sizes whose remaining count is 0 and skip re-parsing the Memory string.
type SessionOptionSize struct {
	TTSize
	Allowed        bool   `json:"allowed"`
	Reason         string `json:"reason,omitempty"`
	RemainingCount int    `json:"remaining_count"`
	MemoryMB       int    `json:"memory_mb"`
}

// SessionOptionFeature describes a feature with its allowed status (no ProfileName exposed)
type SessionOptionFeature struct {
	Key         string `json:"key"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Allowed     bool   `json:"allowed"`
	Reason      string `json:"reason,omitempty"`
	// MinSizeKey is the catalogue's smallest size the feature runs on, so a
	// size_too_small refusal can name the size to pick.
	MinSizeKey string `json:"min_size_key,omitempty"`
}

// CommandHistoryEntry represents a single command from a terminal session
type CommandHistoryEntry struct {
	SequenceNum int    `json:"sequence_num"`
	CommandText string `json:"command_text"`
	ExecutedAt  int64  `json:"executed_at"`
}

// CommandHistoryResponse wraps the history entries list
type CommandHistoryResponse struct {
	SessionID string                `json:"session_id"`
	Commands  []CommandHistoryEntry `json:"commands"`
	Count     int                   `json:"count"`
	Limit     int                   `json:"limit,omitempty"`
	Offset    int                   `json:"offset,omitempty"`
}

// OrgTerminalUsageUser holds per-user terminal counts for an organization.
//
// ActiveCount reports running sessions only (state='running'). OccupyingSlots
// reports every session that consumes the budget under the canonical rule in
// models.TerminalStatesOccupyingSlot (running + starting). The two values
// differ only by in-flight starts: a stopped session consumes nothing — see
// models.OccupiesSlotScope for the single source of truth.
//
// ActiveCPU / ActiveMemoryMB sum the budget-counted resources for this user
// under the same scope.
type OrgTerminalUsageUser struct {
	UserID         string `json:"user_id"`
	DisplayName    string `json:"display_name"`
	Email          string `json:"email"`
	ActiveCount    int    `json:"active_count"`
	OccupyingSlots int    `json:"occupying_slots"`
	ActiveCPU      int    `json:"active_cpu"`
	ActiveMemoryMB int    `json:"active_memory_mb"`
}

// SizeRemainingDTO is an alias to paymentDto.SizeRemaining — the
// canonical shape lives in src/payment/dto/sizeRemaining.go. The alias
// preserves existing call-site spellings while removing the duplicate.
type SizeRemainingDTO = paymentDto.SizeRemaining

// OrgDiskQuotaResponse is returned by GET /organizations/:id/disk-quota: the
// GB of extra disks the organization's runs may hold at once, and hold now.
type OrgDiskQuotaResponse struct {
	DiskQuotaGB int `json:"disk_quota_gb"`
	DiskUsedGB  int `json:"disk_used_gb"`
}

// OrgTerminalUsageResponse is returned by GET /organizations/:id/terminal-usage.
//
// ActiveTerminals is the "what's running right now" display count. OccupyingSlots
// is the count of sessions that consume the budget (running + starting — see
// models.TerminalStatesOccupyingSlot; stopped sessions are not charged). The dashboard pairs both
// with the Quota envelope to show "5 running / 7 slots used / X vCPU left".
//
// Budget fields (Quota, RemainingBySize) reflect the org's current CPU/RAM
// footprint against the effective plan's caps. When no budget could be
// computed, Quota.Scope is "unknown" and RemainingBySize is empty.
type OrgTerminalUsageResponse struct {
	OrganizationID  string                 `json:"organization_id"`
	ActiveTerminals int                    `json:"active_terminals"`
	OccupyingSlots  int                    `json:"occupying_slots"`
	PlanName        string                 `json:"plan_name"`
	IsFallback      bool                   `json:"is_fallback"`
	PlanSource      string                 `json:"plan_source"`      // the viewer's plan source, as plan_source of my-usage
	PlanSourceName  string                 `json:"plan_source_name"` // the team org it was resolved in, "" otherwise
	Users           []OrgTerminalUsageUser `json:"users"`
	Quota           *SessionQuotaInfo      `json:"quota,omitempty"`
	RemainingBySize []SizeRemainingDTO     `json:"remaining_by_size,omitempty"`
}

// MyTerminalUsageSession is one entry of the session list returned by
// GET /terminals/my-usage. The list (models.UsageListScope) holds the sessions
// the bars charge plus the paused ones; CountsTowardQuota tells them apart
// with the bars' own rule, so the two cannot disagree.
//
// Name falls back to InstanceType when the user-provided name is blank — the
// list is user-facing.
type MyTerminalUsageSession struct {
	SessionID       string    `json:"session_id"`
	Name            string    `json:"name"`
	SizeKey         string    `json:"size_key"`
	SizeCPU         int       `json:"size_cpu"`
	SizeMemoryMB    int                  `json:"size_memory_mb"`
	State           models.TerminalState `json:"state"`
	PersistenceMode string               `json:"persistence_mode"`
	LastStartedAt   time.Time `json:"last_started_at"`
	ExpiresAt       time.Time `json:"expires_at"`
	// CountsTowardQuota: see TerminalOutput.CountsTowardQuota.
	CountsTowardQuota bool `json:"counts_toward_quota"`
}

// MyTerminalUsageResponse is returned by GET /terminals/my-usage. It is the
// live budget snapshot powering the dashboard "Utilisation Actuelle" panel.
//
// Plan envelope (plan_name / plan_source / plan_source_name / max_*) comes
// from EffectivePlanService.GetUserEffectivePlan. Live counters
// (used_cpu / used_memory_mb) come from QuotaService and OccupiesSlotScope, the
// budget gate's own sum; active_sessions also lists paused sessions, each
// flagged by counts_toward_quota.
type MyTerminalUsageResponse struct {
	PlanName                  string                   `json:"plan_name"`
	PlanSource                string                   `json:"plan_source"`      // personal | role_plan | organization | own_plan | seat | free
	PlanSourceName            string                   `json:"plan_source_name"` // the team org the plan was resolved in, "" otherwise
	MaxCPU                    int                      `json:"max_cpu"`          // mCPU budget; every plan states a positive one
	MaxMemoryMB               int                      `json:"max_memory_mb"`    // MiB budget; every plan states a positive one
	MaxSessionDurationMinutes int                      `json:"max_session_duration_minutes"`
	UsedCPU                   int                      `json:"used_cpu"`
	UsedMemoryMB              int                      `json:"used_memory_mb"`
	ActiveSessions            []MyTerminalUsageSession `json:"active_sessions"`
}
