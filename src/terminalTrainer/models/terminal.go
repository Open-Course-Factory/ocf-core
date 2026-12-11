package models

import (
	"encoding/json"
	entityManagementModels "soli/formations/src/entityManagement/models"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// TerminalState is the typed lifecycle state of a terminal session. The
// underlying string values are the wire format (GORM column + JSON field) and
// must NOT change — they are pinned by TestTerminalStateConstants and consumed
// by the ocf-front TerminalSession union type (src/types/terminal.ts).
type TerminalState string

const (
	StateRunning     TerminalState = "running"
	StateStopped     TerminalState = "stopped"
	StateDeleted     TerminalState = "deleted"
	StateStarting    TerminalState = "starting"
	StateResuming    TerminalState = "resuming"
	StateHibernating TerminalState = "hibernating"
	// StateRevoked marks a session torn down by a billing lapse / plan
	// revocation (subscription cancel, bulk-license revoke, org sub cancel),
	// as opposed to a normal TTL expiry ("deleted") or a user pause
	// ("stopped"). It is a slot- and budget-freeing END state — deliberately
	// excluded from TerminalStatesOccupyingSlot exactly like "deleted", so a
	// cancelled subscription stops consuming the plan the user no longer has.
	// The distinction is presentation only: the frontend discriminates on it
	// (GET /terminals/user-sessions, state="revoked") to show honest
	// revocation copy instead of the "Session Expired — time limit" banner.
	//
	// The label has a FINITE lifetime — it is a transient end-state banner, not
	// a permanent terminal state. The revoked row keeps its original expires_at,
	// so once that natural TTL passes, the ordinary expiry/orphan-reap paths flip
	// it to "deleted" (revocation != erasure, and the honest-revocation copy has
	// served its purpose by then). During the active window the sync guards keep
	// it "revoked" so tt-backend cannot resurrect a revoked learner's session.
	StateRevoked TerminalState = "revoked"
)

// TerminalStatesOccupyingSlot are the state values whose terminals consume
// the plan's CPU/RAM budget: a machine is charged only while it runs. A
// stopped (paused) machine is NOT charged — an Incus stop releases its CPU and
// RAM and keeps only the disk — so it frees its share of the budget, and
// resuming it must pass the budget gate again (terminalLifecycleService.
// StartSession). This reverses decision D6' of 2026-05-28 ("a stop is a stop,
// stopped sessions count"), which charged a paused machine for resources it
// no longer held.
//
// StateStarting is included because the composed-session path reserves
// budget by inserting a `starting` row INSIDE a locked transaction
// before it provisions the container on tt-backend (see
// terminalComposer.startComposedSession). A reservation must count
// against the budget the moment it is committed, otherwise concurrent
// starts would each read a pre-reservation sum and overshoot. The
// reservation carries a short expires_at TTL, so the OccupiesSlotScope
// `expires_at > NOW()` clause auto-reaps abandoned reservations without
// a sweeper.
//
// GetUserTerminalUsage reads the budget SUM through OccupiesSlotScope (so
// reservations correctly count toward the bars), but lists sessions through
// UsageListScope, which adds the paused ones, and drops reservation
// placeholders (IsReservationPlaceholderSessionID) — a placeholder has no
// console URL and may linger up to its TTL after a crash.
var TerminalStatesOccupyingSlot = []TerminalState{StateRunning, StateStarting}

// TerminalReservationSessionIDPrefix marks a Terminal row as a budget
// reservation placeholder rather than a real session. The composed-session
// reserve-first flow inserts a StateStarting row before it provisions the
// container on tt-backend, using "<prefix><uuid>" as a unique placeholder
// session_id (the real tt-backend id replaces it on finalize). Single source
// of truth: both the composer that builds the placeholder and the usage
// surface that hides it key off this constant via
// IsReservationPlaceholderSessionID, so neither side hard-codes the literal.
const TerminalReservationSessionIDPrefix = "reserving:"

// IsReservationPlaceholderSessionID reports whether a session_id is a budget
// reservation placeholder (see TerminalReservationSessionIDPrefix). Such rows
// count toward the budget (they hold a committed reservation) but are NOT
// real sessions: they have no console URL and vanish on finalize or TTL
// lapse, so the user-facing session LIST must exclude them while the budget
// sum keeps counting them. Keying on the placeholder prefix (rather than on
// state='starting') means a future legitimately-starting real session would
// still be listed.
func IsReservationPlaceholderSessionID(sessionID string) bool {
	return strings.HasPrefix(sessionID, TerminalReservationSessionIDPrefix)
}

// LocalSessionIDPrefix marks a session whose machine runs in the learner's
// browser tab, not in a container: tt-backend knows nothing of it, so nothing
// about it may be asked there. LocalBackend is the backend such a row names.
const (
	LocalSessionIDPrefix = "local-"
	LocalBackend         = "browser" // not "local", a name a real host could have
)

// IsLocalSessionID reports whether a session's machine runs in the learner's
// browser tab (see LocalSessionIDPrefix).
func IsLocalSessionID(sessionID string) bool {
	return strings.HasPrefix(sessionID, LocalSessionIDPrefix)
}

// OccupiesSlotScope is a GORM scope that filters terminals which consume
// the plan's CPU/RAM budget. Single source of truth for every counting
// surface that needs to know "is this row consuming the user's plan?".
//
// Used by:
//   - QuotaService.sumActiveResources* / lockAndSumActiveResources — the
//     CPU/RAM budget gate.
//   - QuotaService.GetBudgetUsage — the dashboard "Utilisation Actuelle"
//     bars.
//   - CountUserOccupiedSlots / CountOrgOccupiedSlots — org dashboard.
//
// The canonical rule is:
//
//	state IN ('running', 'starting')  -- a stopped machine holds no CPU/RAM
//	AND deleted_at IS NULL            -- gorm-soft-delete excluded
//	AND expires_at > NOW()            -- past-expiry rows are "zombie" slots
//	AND session_id NOT LIKE 'local-%' -- a machine in the browser uses none
//
// See TerminalStatesOccupyingSlot for why stopped sessions are not charged,
// and plan rule 8 (2026-11-28) for machines in the learner's browser.
// Terminal.CountsTowardQuota is this rule for a row in memory.
//
// The expires_at clause aligns the backend with the UI's
// `getEffectiveSessionState` invariant, which treats any row whose
// `expires_at` is in the past as effectively terminated. Without that
// clause, stale rows whose proxy session is long gone but whose state
// column was never updated would keep blocking new sessions ("30 active
// sessions" with zero visible) — a quota mismatch between the
// per-second-aware UI and the dumb state-only backend count.
//
// `expires_at` is compared against `time.Now()` bound as a SQL
// parameter (not `NOW()` / `CURRENT_TIMESTAMP`) for two reasons:
//   - SQLite (used in unit tests) does not have `NOW()`; production
//     PostgreSQL does. A bound parameter is dialect-portable.
//   - The Go side owns the clock, so there is no drift between the app
//     server and the database when the two are on different machines.
//
// Columns are qualified with the `terminals.` prefix so the scope is
// safe to combine with JOINs against other tables that share a
// `deleted_at` column (e.g. organization_members via gorm.Model).
//
// Usage:
//
//	db.Table("terminals").Scopes(models.OccupiesSlotScope).
//	    Where("terminals.user_id = ?", userID).Count(&count)
func OccupiesSlotScope(tx *gorm.DB) *gorm.DB {
	return liveInStates(tx, TerminalStatesOccupyingSlot).Scopes(OnRuntimesWith(chargesServerBudget))
}

// UsageListScope filters the sessions the usage panel lists: the ones
// OccupiesSlotScope charges plus the paused ones, which consume nothing but
// are still the user's. Each listed row says whether it is charged through
// Terminal.CountsTowardQuota.
func UsageListScope(tx *gorm.DB) *gorm.DB {
	return liveInStates(tx, append([]TerminalState{StateStopped}, TerminalStatesOccupyingSlot...))
}

func liveInStates(tx *gorm.DB, states []TerminalState) *gorm.DB {
	return tx.Where(
		"terminals.state IN ? AND terminals.deleted_at IS NULL AND terminals.expires_at > ?",
		states,
		time.Now(),
	)
}

// CountsTowardQuota is OccupiesSlotScope applied to a row already in memory:
// does this terminal consume the plan's CPU/RAM budget right now?
// TestCountsTowardQuota_MatchesOccupiesSlotScope pins the two together.
func (t *Terminal) CountsTowardQuota() bool {
	if t == nil || t.DeletedAt.Valid {
		return false
	}
	return slices.Contains(TerminalStatesOccupyingSlot, t.State) && t.ExpiresAt.After(time.Now()) &&
		chargesServerBudget(SessionCapabilities(t.SessionID))
}

// RunningDisplayScope is a GORM scope that filters terminals currently
// running and usable — the "is this terminal alive RIGHT NOW?" predicate.
// Distinct from OccupiesSlotScope, which also counts 'starting'
// reservations for quota purposes. Use this for display/listing surfaces that want to
// show only sessions the user can interact with this instant.
//
// The canonical rule is:
//
//	state = 'running'                 -- not stopped / deleted / errored
//	AND deleted_at IS NULL            -- gorm-soft-delete excluded
//	AND expires_at > NOW()            -- past-expiry rows are "zombie" running
//
// Mirrors the SSOT pattern set by OccupiesSlotScope: every display/listing
// query that wants "currently running" terminals must route through this
// scope so the rule stays expressed in exactly one place. Past-expiry
// rows whose state column was never updated (proxy session is gone, the
// stale row remains) are excluded — without this clause, the dumb
// state-only count drifts from the per-second-aware UI which already
// treats past-expiry as terminated.
//
// `expires_at` is compared against `time.Now()` bound as a SQL parameter
// (not `NOW()` / `CURRENT_TIMESTAMP`) for dialect portability (SQLite,
// used in unit tests, has no `NOW()`) and clock locality. Same rationale
// as OccupiesSlotScope.
//
// Columns are qualified with the `terminals.` prefix so the scope is
// safe to combine with JOINs against other tables that share these
// column names (e.g. organization_members via gorm.Model).
//
// Usage:
//
//	db.Table("terminals").Scopes(models.RunningDisplayScope).
//	    Where("terminals.user_id = ?", userID).Count(&count)
func RunningDisplayScope(tx *gorm.DB) *gorm.DB {
	return tx.Where(
		"terminals.state = ? AND terminals.deleted_at IS NULL AND terminals.expires_at > ?",
		StateRunning,
		time.Now(),
	)
}

// IsLive is RunningDisplayScope applied to a row already in memory: the same
// "is this terminal alive RIGHT NOW?" question, asked of a struct instead of a
// query. Callers that hold a Terminal must use this rather than testing
// `State == StateRunning` themselves — that shortcut ignores expiry, and
// `state` is only moved off "running" when something explicitly tears the
// container down. A terminal that simply reached its TTL keeps `state =
// "running"` indefinitely, so the shortcut reports long-dead containers as
// alive.
//
// The two forms are mechanically different (Go predicate vs SQL clause) but
// state one rule; TestIsLiveMatchesRunningDisplayScope runs both over the same
// rows and fails if they ever disagree.
func (t *Terminal) IsLive() bool {
	if t == nil {
		return false
	}
	return t.State == StateRunning &&
		!t.DeletedAt.Valid &&
		t.ExpiresAt.After(time.Now())
}

// LocalAgentStale: a replica refreshes LocalAgentSeenAt every 30 s (the
// agent's ping); three missed beats and it is presumed dead with its socket.
const LocalAgentStale = 90 * time.Second

// LocalAgentHolder returns the relay address of the replica holding this
// local session's tab now, "" when no live replica does. It is THE rule for
// "the tab is connected".
func (t *Terminal) LocalAgentHolder(now time.Time) string {
	if t == nil || t.LocalAgentAddr == "" || t.LocalAgentSeenAt == nil ||
		now.Sub(*t.LocalAgentSeenAt) >= LocalAgentStale {
		return ""
	}
	return t.LocalAgentAddr
}

// PersistenceModePersistent marks a terminal whose container (and disk)
// tt-backend keeps across a stop, until the reap deadline.
const PersistenceModePersistent = "persistent"

// StateAfterStop is the state a stop leaves the terminal in: stopped for a
// persistent lone session, whose container is kept; deleted for any other,
// an ephemeral one or a machine of a lab run, which lives or ends as a whole.
func (t *Terminal) StateAfterStop() TerminalState {
	if t.LabRunID == "" && t.PersistenceMode == PersistenceModePersistent {
		return StateStopped
	}
	return StateDeleted
}

// ContainerHeldScope filters terminals that still hold a container the learner
// can come back to — the "is there anything left to resume?" predicate. It is
// wider than RunningDisplayScope: a non-deleted terminal holds its container
// when it is running or stopped inside its expiry (live, or paused with the
// container kept until the reap deadline the stop moved into expires_at), or
// when it is running and persistent past its expiry (tt-backend auto-stopped
// it and kept the container, but no sync has moved the row off "running").
// A stopped row past its expiry has been, or is about to be, reaped.
//
// Same parameter binding and column qualification as RunningDisplayScope.
// HoldsContainer is this rule for a row in memory;
// TestHoldsContainerMatchesContainerHeldScope pins the two together.
func ContainerHeldScope(tx *gorm.DB) *gorm.DB {
	return tx.Where(
		"terminals.deleted_at IS NULL AND ("+
			"(terminals.state IN ? AND terminals.expires_at > ?) OR "+
			"(terminals.state = ? AND terminals.persistence_mode = ?))",
		[]TerminalState{StateRunning, StateStopped},
		time.Now(),
		StateRunning,
		PersistenceModePersistent,
	)
}

// HoldsContainer is ContainerHeldScope applied to a row already in memory.
func (t *Terminal) HoldsContainer() bool {
	if t == nil || t.DeletedAt.Valid {
		return false
	}
	withinWindow := (t.State == StateRunning || t.State == StateStopped) &&
		t.ExpiresAt.After(time.Now())
	autoStoppedPersistent := t.State == StateRunning &&
		t.PersistenceMode == PersistenceModePersistent
	return withinWindow || autoStoppedPersistent
}

// SupervisableByGroupOrgScope is the SINGLE home of the org-context supervision
// visibility rule on the terminals table: a session is supervisable by a
// class-group ONLY when the terminal's organization_id is NON-NULL and equals the
// group's organization_id. A nil groupOrg (the group carries no org) matches
// NOTHING — the safe default that an org-less group supervises no sessions. A
// non-null filter value also excludes NULL terminal orgs automatically (SQL
// `NULL = value` is never true), so personal sessions never appear.
//
// Applied by every teacher-facing group listing surface — the supervision wall
// (ListGroupSupervisionSessions) and group command history — so the rule lives in
// exactly one place. SupervisableByJoinedGroupOrgScope below is its multi-group
// form; the two must always change together. HasSupervisionAccess enforces the
// SYMMETRIC group-side equality
// (filtering the learner's candidate groups by the session's org) because it is
// keyed by a terminal, not a group; teachers-only — platform admins bypass it.
//
// Usage:
//
//	db.Table("terminals").Scopes(models.SupervisableByGroupOrgScope(group.OrganizationID)).
//	    Where("terminals.user_id IN ?", memberIDs).Find(&out)
func SupervisableByGroupOrgScope(groupOrg *uuid.UUID) func(*gorm.DB) *gorm.DB {
	return func(tx *gorm.DB) *gorm.DB {
		if groupOrg == nil {
			return tx.Where("1 = 0") // no org context → supervises nothing
		}
		return tx.Where("terminals.organization_id = ?", *groupOrg)
	}
}

// SupervisableByJoinedGroupOrgScope is SupervisableByGroupOrgScope for a query
// that spans SEVERAL groups at once: instead of comparing terminals.organization_id
// against one known org, it correlates it with the organization_id of a joined
// class_groups row (aliased groupAlias). Same rule, same NULL semantics — a group
// with no org matches nothing, and a personal (NULL-org) terminal is never
// supervisable — expressed per-row so a single aggregate can serve a whole
// dashboard instead of one query per group.
//
// It lives next to SupervisableByGroupOrgScope on purpose: the org-context
// supervision visibility rule has exactly two shapes and both must change
// together. Prefer the single-group form whenever the org is already in hand.
//
// groupAlias is supplied by the calling query, never by a request, so it is
// interpolated directly.
//
// Usage:
//
//	db.Table("terminals").
//	    Joins("JOIN group_members gm ON gm.user_id = terminals.user_id").
//	    Joins("JOIN class_groups cg ON cg.id = gm.group_id").
//	    Scopes(models.SupervisableByJoinedGroupOrgScope("cg"))
func SupervisableByJoinedGroupOrgScope(groupAlias string) func(*gorm.DB) *gorm.DB {
	return func(tx *gorm.DB) *gorm.DB {
		// Both sides are CAST to text because the live schema disagrees on the
		// column type: terminals.organization_id is text (pre-uuid migration era)
		// while class_groups.organization_id is uuid. A bound parameter gets
		// coerced, so the single-group form never trips on this — a correlated
		// column-to-column comparison does (42883 on PostgreSQL). Casting both
		// sides works on every schema vintage and on SQLite in tests.
		return tx.Where(groupAlias + ".organization_id IS NOT NULL AND CAST(terminals.organization_id AS TEXT) = CAST(" + groupAlias + ".organization_id AS TEXT)")
	}
}

// CountUserOccupiedSlots returns the number of terminals owned by the
// user that consume the budget (running or starting, not expired,
// not deleted). If orgID is nil, counts all terminals across all orgs
// (and personal). If orgID is non-nil, counts only terminals tied to
// that org context via the direct terminals.organization_id column.
//
// Single source of truth for "how many slots is this user using?".
// Always uses OccupiesSlotScope — callers must never write their own
// count query.
func CountUserOccupiedSlots(db *gorm.DB, userID string, orgID *uuid.UUID) (int64, error) {
	q := db.Model(&Terminal{}).Scopes(OccupiesSlotScope).Where("terminals.user_id = ?", userID)
	if orgID != nil {
		q = q.Where("terminals.organization_id = ?", orgID)
	}
	var count int64
	return count, q.Count(&count).Error
}

// CountOrgOccupiedSlots returns the number of terminals owned by any
// member of the org (joined via organization_members) that still
// "occupy a slot" — used by org dashboards and listing surfaces.
//
// Single source of truth for "how many slots is this org using?".
// Always uses OccupiesSlotScope. Mirrors the join shape used by
// payment/services/organizationSubscriptionService.go (the production
// quota gate), so an org's quota counter and the helper agree.
func CountOrgOccupiedSlots(db *gorm.DB, orgID uuid.UUID) (int64, error) {
	var count int64
	err := db.Model(&Terminal{}).Scopes(OccupiesSlotScope).
		Joins("JOIN organization_members ON organization_members.user_id = terminals.user_id").
		Where("organization_members.organization_id = ? AND organization_members.deleted_at IS NULL", orgID).
		Count(&count).Error
	return count, err
}

// Terminal représente une session de terminal actif
type Terminal struct {
	entityManagementModels.BaseModel
	SessionID            string     `gorm:"type:varchar(255);uniqueIndex" json:"session_id"`
	UserID               string     `gorm:"type:varchar(255);not null;index" json:"user_id"`
	Name                 string     `gorm:"type:varchar(255)" json:"name"` // User-friendly name for the terminal session
	// State is the session lifecycle field driven by the proxy + persistence
	// rules: running, stopped, hibernating, resuming, deleted, etc. It is the
	// SSOT — every reader and writer must use this field. The named string
	// type pins the wire format to TerminalState's constants while giving the
	// Go side typed comparisons and assignments.
	State                TerminalState `gorm:"type:varchar(50);default:'running'" json:"state"`
	// PersistenceMode controls whether the session is ephemeral (default) or
	// persistent across stop/start cycles. Values: "ephemeral", "persistent".
	PersistenceMode      string     `gorm:"type:varchar(20);default:'ephemeral'" json:"persistence_mode"`
	// LastStartedAt records the most recent transition into a running state.
	// Server-managed; not user-editable.
	LastStartedAt        time.Time  `json:"last_started_at"`
	// IdleUntil is the absolute deadline after which an idle session may be
	// reaped or hibernated. Nil means no idle policy currently applies.
	// Server-managed; not user-editable.
	IdleUntil            *time.Time `json:"idle_until,omitempty"`
	ExpiresAt            time.Time  `gorm:"not null" json:"expires_at"`
	InstanceType         string     `gorm:"type:varchar(100)" json:"instance_type"` // préfixe du type d'instance utilisé
	MachineSize          string     `gorm:"type:varchar(10)" json:"machine_size"`   // XS, S, M, L, XL (taille réelle utilisée)
	Backend              string     `gorm:"type:varchar(255);default:''" json:"backend"`
	OrganizationID       *uuid.UUID `gorm:"index" json:"organization_id,omitempty"`
	SubscriptionPlanID   *uuid.UUID `gorm:"type:uuid;index" json:"subscription_plan_id,omitempty"`
	UserTerminalKeyID    uuid.UUID  `gorm:"not null;index" json:"user_terminal_key_id"`
	ComposedDistribution string     `gorm:"type:varchar(100)" json:"composed_distribution,omitempty"`
	ComposedSize         string     `gorm:"type:varchar(10)" json:"composed_size,omitempty"`
	ComposedFeatures     string     `gorm:"type:text" json:"composed_features,omitempty"`
	// NetworkDisabled is true while a trainer has cut the session's internet
	// access (the session was composed with the network feature, tt-backend
	// detached its NIC). Mirrored from tt-backend's session list on sync.
	NetworkDisabled bool `gorm:"column:network_disabled;default:false" json:"network_disabled" mapstructure:"network_disabled"`
	// LocalBoot is the machine a local session's tab booted, recorded when
	// its agent connects, so that after a restart of ocf-core a fresh machine
	// is still told from the run's own. Empty for a container, and until the
	// tab first connects.
	LocalBoot string `gorm:"type:varchar(128);default:''" json:"-"`
	// LabRunID is the tt-backend lab run the session is a machine of, and
	// LabMachine that machine's name: every machine of a multi-machine lab
	// run has a row, the main one the run's terminal. Both are empty for a
	// lone session.
	LabRunID   string `gorm:"type:varchar(64);default:'';index" json:"lab_run_id,omitempty"`
	LabMachine string `gorm:"type:varchar(63);default:''" json:"lab_machine,omitempty"`
	// LabPorts are the ports of a machine of a lab run that no server keeps
	// (one in the learner's browser), each with whether its cable is plugged
	// in: core is their only record. Empty for a server's machine, whose
	// ports tt-backend keeps.
	LabPorts []LabPort `gorm:"type:text;serializer:json" json:"-"`
	// MachineTemplateID is the machine template a lab's or a template's
	// session was built from, nil for a session composed by hand: the record
	// of which machine the learner had, kept with the row after the session
	// ends.
	MachineTemplateID *uuid.UUID `gorm:"type:uuid" json:"machine_template_id,omitempty"`
	// MachineTemplateRecipeHash is the template's recipe hash when the
	// session started: which version of it the learner had. An edit applied
	// to every lab keeps the template's id, so the id alone cannot tell.
	MachineTemplateRecipeHash string `gorm:"type:varchar(16);default:''" json:"-"`
	// TemplateBuild is the template build the machine started from: its setup
	// script has already run in it. Empty for one built from its
	// distribution. Where the runtime only offers the build
	// (Capabilities.ConfirmsBuilds), it is so once the run is built.
	TemplateBuild string `gorm:"type:varchar(16);default:''" json:"-"`
	// BuildState is what a lab's build last did on this machine, one of the
	// BuildState* values; empty until it reaches the machine, and on a
	// session no lab built.
	BuildState string `gorm:"type:varchar(10);default:''" json:"-"`
	// The tab of a local session holds a socket on one ocf-core replica;
	// what every replica must know of it lives here (scenarios/services
	// LocalAgents). All are empty for a container.
	//
	// LocalAgentAddr is the relay address of the replica holding the tab's
	// socket, "" when none; LocalAgentSeenAt when the tab was last seen: that
	// replica's last heartbeat, or when its socket ended. Read them through
	// LocalAgentHolder.
	LocalAgentAddr   string     `gorm:"type:varchar(255);default:''" json:"-"`
	LocalAgentSeenAt *time.Time `json:"-"`
	// LocalMirrorKeyHash is the SHA-256, in hex, of the key the tab
	// announced for the Debian mirror; never the key itself.
	LocalMirrorKeyHash string `gorm:"type:varchar(64);default:''" json:"-"`
	// LocalBuildingSince is when a build of the session's world started, nil
	// when none runs.
	LocalBuildingSince *time.Time `json:"-"`
	// Denormalized resource footprint (MR-CORE-3). Populated by the
	// BeforeCreate hook in a later MR from the size catalog so the budget
	// quota counter can sum CPU/RAM without re-joining against tt-backend.
	// Existing rows remain at 0 until the backfill runs.
	//
	// SizeCPU is in millicores (mCPU): 1000 = 1 vCPU. Matches the unit
	// on catalog.MachineSize.CPU and SubscriptionPlan.MaxCPU so the budget
	// summing query stays a pure SQL aggregate without any conversion.
	SizeCPU      int `gorm:"default:0" json:"size_cpu,omitempty"`
	SizeMemoryMB int `gorm:"default:0" json:"size_memory_mb,omitempty"`

	// ExtraDiskGB is the extra disks the session was created with (its machine
	// template's), counted against its organization's disk quota while it
	// lives (ExtraDiskUsage). Recorded, not read from the template, which may
	// change while the session runs.
	ExtraDiskGB int `gorm:"default:0" json:"extra_disk_gb,omitempty"`

	UserTerminalKey      UserTerminalKey
}

// UserTerminalKey stocke la clé API Terminal Trainer pour chaque utilisateur
type UserTerminalKey struct {
	entityManagementModels.BaseModel
	UserID      string `gorm:"type:varchar(255);not null" json:"user_id"`
	APIKey      string `gorm:"type:varchar(255);not null" json:"api_key"`
	KeyName     string `gorm:"type:varchar(255);not null" json:"key_name"`
	IsActive    bool   `gorm:"default:true" json:"is_active"`
	// TerminalTrainerKeyID is the id tt-backend assigned to this key. Its admin
	// API addresses a key by that id, not by its value, so it is what a later
	// budget re-provision needs. Zero on keys created before it was recorded.
	TerminalTrainerKeyID int64 `gorm:"default:0" json:"terminal_trainer_key_id"`

	// Relations
	Terminals []Terminal
}

// Implémentation des interfaces pour le système générique
func (t Terminal) GetBaseModel() entityManagementModels.BaseModel {
	return t.BaseModel
}

func (t Terminal) GetReferenceObject() string {
	return "Terminal"
}

func (u UserTerminalKey) GetBaseModel() entityManagementModels.BaseModel {
	return u.BaseModel
}

func (u UserTerminalKey) GetReferenceObject() string {
	return "UserTerminalKey"
}

// What a lab's build last did on a machine (Terminal.BuildState).
const (
	BuildStateSetup  = "setup"  // its scripts are running
	BuildStateReady  = "ready"  // nothing is left to run on it
	BuildStateCopied = "copied" // ready, copied from its template's build
	BuildStateFailed = "failed" // one of its scripts failed
)

// ComposedWithNetwork reports whether the session was composed with the
// network feature: only such a session has internet access to cut or restore.
// ComposedFeatures is the composer's JSON object (`{"network":true}`).
func (t Terminal) ComposedWithNetwork() bool {
	if t.ComposedFeatures == "" {
		return false
	}
	var features map[string]bool
	if json.Unmarshal([]byte(t.ComposedFeatures), &features) != nil {
		return false
	}
	return features["network"]
}

// HasNetwork reports whether the session may reach the internet now: it was
// composed with the network (which the plan grants) and no trainer has cut it.
func (t Terminal) HasNetwork() bool {
	return t.ComposedWithNetwork() && !t.NetworkDisabled
}
