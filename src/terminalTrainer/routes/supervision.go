package terminalController

// supervision.go — authorization, audit, and listing for terminal supervision
// (issue #425). A trainer (group manager+) may live-watch a learner's terminal
// and take the interactive hand.
//
// SECURITY MODEL:
//   - The learner's class-group is derived SERVER-SIDE from the session record.
//     No client-supplied group id is ever trusted (IDOR guard).
//   - "manager+" means the caller OWNS the group (ClassGroup.OwnerUserID, while
//     the class has no organization or a live one) OR holds an active
//     group_members role of manager/owner — checkGroupOwnerAccess only honours
//     ownership, which is insufficient here.
//   - Platform administrators bypass the group checks (still audited).
//   - Take-hand is audit-BEFORE-act, fail-closed: if the audit write fails, the
//     promotion is refused.

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"

	auditModels "soli/formations/src/audit/models"
	auditServices "soli/formations/src/audit/services"
	"soli/formations/src/auth/identity"
	groupModels "soli/formations/src/groups/models"
	paymentServices "soli/formations/src/payment/services"
	"soli/formations/src/terminalTrainer/httperrors"
	terminalModels "soli/formations/src/terminalTrainer/models"
)

// HasSupervisionAccess decides whether callerUserID may supervise the learner who
// owns sessionID, deriving the learner's group SERVER-SIDE from the session
// record. It returns the id of the group the caller manages and through which
// access is granted (needed for the audit trail).
//
// Fail-closed with no error return: an unknown/unowned session, a caller who
// manages no group the learner belongs to, or a peer member all yield ("", false)
// — never a leak of whether the session exists. isAdmin bypasses the group checks.
func HasSupervisionAccess(db *gorm.DB, callerUserID string, isAdmin bool, sessionID string) (groupID string, ok bool) {
	if isAdmin {
		return "", true
	}

	// Resolve the learner from the session record (NEVER from the request).
	var terminal terminalModels.Terminal
	if err := db.Where("session_id = ?", sessionID).First(&terminal).Error; err != nil {
		return "", false
	}
	// Org-context visibility rule: only a session launched in an org is supervisable,
	// and only through a group in that SAME org — the group-side half of
	// models.SupervisableByGroupOrgScope (its single home is on the terminals table).
	// A personal (NULL-org) session is invisible to every teacher.
	if terminal.OrganizationID == nil {
		return "", false
	}
	learnerID := terminal.UserID

	// The groups the learner is an active member of.
	var learnerGroupIDs []uuid.UUID
	if err := db.Model(&groupModels.GroupMember{}).
		Where("user_id = ? AND is_active = ?", learnerID, true).
		Pluck("group_id", &learnerGroupIDs).Error; err != nil || len(learnerGroupIDs) == 0 {
		return "", false
	}

	// Keep only the learner's groups that share the session's org. This drops a
	// managing group whose own org is NULL (safe default: supervises nothing) or
	// differs from the session's — mirroring SupervisableByGroupOrgScope's equality.
	var orgMatchedGroupIDs []uuid.UUID
	if err := db.Model(&groupModels.ClassGroup{}).
		Where("id IN ? AND organization_id = ?", learnerGroupIDs, *terminal.OrganizationID).
		Pluck("id", &orgMatchedGroupIDs).Error; err != nil || len(orgMatchedGroupIDs) == 0 {
		return "", false
	}

	// Of those, one the caller manages (groupModels.ManagedByScope, on an
	// active group) grants access.
	return managedActiveGroupAmong(db, orgMatchedGroupIDs, callerUserID)
}

// SupervisionStillAuthorized is the periodic re-authorization check (M1) for a
// long-lived supervise stream: it re-evaluates HasSupervisionAccess so a stream
// opened by a manager is torn down once their membership is deactivated or their
// role drops below manager. Admin stays authorized.
func SupervisionStillAuthorized(db *gorm.DB, callerUserID string, isAdmin bool, sessionID string) bool {
	_, ok := HasSupervisionAccess(db, callerUserID, isAdmin, sessionID)
	return ok
}

// SupervisionPlanRefusal reports why the plan that applies to the caller in
// the class's organization refuses supervision, nil when it carries the
// session-supervision feature. That rule, with being manager of the class,
// decides who supervises it. The plan comes from the shared resolution
// (EffectivePlanService): the organization's subscription or role plan when
// it has one, else the plan a trainer holds himself, so an independent
// trainer supervises the classes of his own organization on his own
// Formateur. A class outside any organization is never supervisable.
func SupervisionPlanRefusal(db *gorm.DB, groupID, callerUserID string) *SupervisionRefusal {
	var class groupModels.ClassGroup
	if err := db.Select("organization_id").First(&class, "id = ?", groupID).Error; err != nil || class.OrganizationID == nil {
		return &SupervisionRefusal{}
	}
	result, err := paymentServices.NewEffectivePlanService(db).GetUserEffectivePlan(callerUserID, class.OrganizationID)
	if err != nil {
		return &SupervisionRefusal{}
	}
	if !result.Plan.SessionSupervisionEnabled {
		return &SupervisionRefusal{Plan: result}
	}
	return nil
}

// ReasonSupervisionNotInPlan is the refusal reason of a supervision the plan
// that applies to the trainer does not include. The front switches its copy
// on it, as on the launch refusals.
const ReasonSupervisionNotInPlan = "supervision_not_in_plan"

// orgPlanLacksSupervision is the refusal a manager sees when the plan that
// applies to him in the class's organization does not include supervision.
const orgPlanLacksSupervision = "Your plan in this organization does not include terminal supervision"

// SupervisionRefusal is a supervision the plan refuses. Plan is the plan that
// refused, nil when none could be resolved (no organization, no plan).
type SupervisionRefusal struct {
	Plan *paymentServices.EffectivePlanResult
}

func (r *SupervisionRefusal) Error() string { return orgPlanLacksSupervision }

// Respond answers the refusal in the shape of the launch refusals: reason,
// plan_source and plan_source_name.
func (r *SupervisionRefusal) Respond(ctx *gin.Context) {
	body := gin.H{
		"error_code":    http.StatusForbidden,
		"error_message": orgPlanLacksSupervision,
		"reason":        ReasonSupervisionNotInPlan,
	}
	httperrors.AddPlanSourceOf(body, r.Plan)
	ctx.JSON(http.StatusForbidden, body)
}

// SessionSupportsSupervision reports whether a session is in a supervisable
// context — i.e. its owner is an active member of at least one class-group. This
// gates whether the learner's OWN console is opened with control frames on (so
// the "being watched" indicator can activate). A standalone session (owner in no
// group) stays on the default, control-free console path.
func SessionSupportsSupervision(db *gorm.DB, sessionID string) bool {
	var terminal terminalModels.Terminal
	if err := db.Where("session_id = ?", sessionID).First(&terminal).Error; err != nil {
		return false
	}
	var count int64
	if err := db.Model(&groupModels.GroupMember{}).
		Where("user_id = ? AND is_active = ?", terminal.UserID, true).
		Count(&count).Error; err != nil {
		return false
	}
	return count > 0
}

// buildSupervisionAudit assembles a content-rich audit entry for a supervision
// event. Actor, target session, and managing group are recorded in Metadata (and
// mirrored onto typed fields where the identifiers are real UUIDs) so the trail
// answers "who supervised whom, via which group".
func buildSupervisionAudit(event auditModels.AuditEventType, actorUserID, sessionID, groupID string) auditModels.AuditLogCreate {
	return buildSupervisionAuditStatus(event, actorUserID, sessionID, groupID, "success")
}

// buildSupervisionAuditStatus is buildSupervisionAudit with an explicit status,
// used to record a distinct "failed" outcome (e.g. a take-hand PATCH that could
// not be applied) without silently swallowing the error.
func buildSupervisionAuditStatus(event auditModels.AuditEventType, actorUserID, sessionID, groupID, status string) auditModels.AuditLogCreate {
	meta, _ := json.Marshal(map[string]string{
		"actor_user_id": actorUserID,
		"session_id":    sessionID,
		"group_id":      groupID,
	})
	entry := auditModels.AuditLogCreate{
		EventType:  event,
		Severity:   auditModels.AuditSeverityInfo,
		TargetType: "terminal_session",
		TargetName: sessionID,
		Action:     string(event),
		Status:     status,
		Metadata:   string(meta),
		SessionID:  sessionID,
	}
	// Actor/target ids are Casdoor user ids / session ids which are UUIDs in
	// production; set the typed fields when parseable (tests use plain strings).
	if id, err := uuid.Parse(actorUserID); err == nil {
		entry.ActorID = &id
	}
	// The managing class-group goes on the dedicated GroupID column, NOT overloaded
	// onto OrganizationID: this builder has no way to know a real org id (no DB
	// handle, no org param), so OrganizationID is left nil for supervision events.
	if id, err := uuid.Parse(groupID); err == nil {
		entry.GroupID = &id
	}
	return entry
}

// StartSupervision authorizes the caller (via HasSupervisionAccess) and, once
// allowed, emits AuditEventSupervisionStarted referencing the actor, session, and
// resolved group. It returns the resolved managing group id.
func StartSupervision(db *gorm.DB, audit auditServices.AuditService, actorUserID string, isAdmin bool, sessionID string) (groupID string, err error) {
	groupID, ok := HasSupervisionAccess(db, actorUserID, isAdmin, sessionID)
	if !ok {
		return "", fmt.Errorf("supervision not authorized")
	}
	if err := audit.Log(buildSupervisionAudit(auditModels.AuditEventSupervisionStarted, actorUserID, sessionID, groupID)); err != nil {
		return "", err
	}
	return groupID, nil
}

// TakeHandForSupervision performs the audit-BEFORE-act step for a trainer taking
// the interactive hand. It (1) re-verifies group authorization (long-lived WS
// recheck), (2) re-checks the plan feature — a plan revoked mid-session denies the
// promotion even when authz/group are still valid — and only then (3) writes
// AuditEventSupervisionTakeHand. If any of these fails the promotion is refused
// (fail-closed) and the caller MUST NOT promote.
func TakeHandForSupervision(db *gorm.DB, audit auditServices.AuditService, actorUserID string, isAdmin bool, sessionID, groupID string) error {
	managedGroupID, ok := HasSupervisionAccess(db, actorUserID, isAdmin, sessionID)
	if !ok {
		return fmt.Errorf("supervision not authorized")
	}
	if !isAdmin {
		if refusal := SupervisionPlanRefusal(db, managedGroupID, actorUserID); refusal != nil {
			return refusal
		}
	}
	if err := audit.Log(buildSupervisionAudit(auditModels.AuditEventSupervisionTakeHand, actorUserID, sessionID, groupID)); err != nil {
		return err
	}
	return nil
}

// EndSupervision bounds the supervision window in the audit trail when the observe
// WebSocket closes. If handHeld is true — the trainer disconnected while STILL
// holding the interactive hand, with no explicit release_hand frame — it first
// emits AuditEventSupervisionReleased so the trail can bound who held control and
// until when, then AuditEventSupervisionStopped. When the hand was not held it
// emits only Stopped.
func EndSupervision(db *gorm.DB, audit auditServices.AuditService, actorUserID string, isAdmin bool, sessionID, groupID string, handHeld bool) error {
	if handHeld {
		if err := audit.Log(buildSupervisionAudit(auditModels.AuditEventSupervisionReleased, actorUserID, sessionID, groupID)); err != nil {
			return err
		}
	}
	return audit.Log(buildSupervisionAudit(auditModels.AuditEventSupervisionStopped, actorUserID, sessionID, groupID))
}

// SupervisionSession is a wall tile: a live member terminal enriched with the
// learner's display identity so the trainer sees WHO owns each session, not just
// an opaque user_id. It embeds the raw Terminal (all its JSON fields are promoted)
// and adds the resolved name/email. UserName/UserEmail are empty when identity
// resolution fails — the session is listed regardless (the wall never goes blank).
type SupervisionSession struct {
	terminalModels.Terminal
	UserName  string `json:"user_name"`
	UserEmail string `json:"user_email"`
	// LabTitle is the title of the lab a machine of a lab run plays.
	LabTitle string `json:"lab_title,omitempty"`
}

// ListGroupSupervisionSessions returns the live member terminal sessions of a
// single group, but only when the caller is manager+ of that group (or admin).
// Authorization and member scoping are delegated to MayListGroupSessions /
// groupMemberSessions (groupSessionScope.go), shared with the group filter on
// GET /terminals/user-sessions, so the two listings can never diverge on who
// sees what. ok=false denies a non-manager caller.
//
// The supervision-specific narrowing is "live": models.RunningDisplayScope (the
// SSOT "alive right now?" predicate, expiry-aware) so past-expiry zombie rows —
// state still 'running' but their tt-backend session long gone — never render as
// dead, unsupervisable tiles.
//
// Each session is enriched with the learner's display name/email, resolved in one
// batch through the shared, cached identity lookup (src/auth/identity).
// A resolver error leaves the session listed with an empty name — identity is a
// display nicety, not a gate.
func ListGroupSupervisionSessions(db *gorm.DB, groupID, callerUserID string, isAdmin bool) (sessions []SupervisionSession, ok bool) {
	gid, allowed := MayListGroupSessions(db, groupID, callerUserID, isAdmin)
	if !allowed {
		return nil, false
	}

	terminals, err := groupMemberSessions(db, gid, isAdmin, terminalModels.RunningDisplayScope)
	if err != nil {
		return nil, false
	}

	userIDs := make([]string, 0, len(terminals))
	for _, t := range terminals {
		userIDs = append(userIDs, t.UserID)
	}
	identityOf := newIdentityResolver(userIDs)
	titles, err := terminalModels.LabRunTitles(db, terminals)
	if err != nil {
		slog.Warn("could not read the titles of the lab runs supervised", "err", err)
	}
	out := make([]SupervisionSession, 0, len(terminals))
	for _, t := range terminals {
		id := identityOf(t.UserID)
		out = append(out, SupervisionSession{Terminal: t, UserName: id.name, UserEmail: id.email, LabTitle: titles[t.LabRunID]})
	}
	return out, true
}

// displayIdentity is a learner's name and email as a trainer sees them.
type displayIdentity struct{ name, email string }

// newIdentityResolver resolves the display identities of userIDs in one batch
// through the shared, cached identity lookup. An id that cannot be resolved
// yields an empty identity — a display nicety, never a gate.
func newIdentityResolver(userIDs []string) func(userID string) displayIdentity {
	found := identity.LookupUsers(userIDs)
	return func(userID string) displayIdentity {
		id := found[userID]
		return displayIdentity{id.Name, id.Email}
	}
}
