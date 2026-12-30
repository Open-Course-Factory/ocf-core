package services

import (
	entityManagementModels "soli/formations/src/entityManagement/models"
	"errors"
	"fmt"
	"time"

	groupModels "soli/formations/src/groups/models"
	scenarioModels "soli/formations/src/scenarios/models"
	"soli/formations/src/terminalTrainer/dto"
	"soli/formations/src/terminalTrainer/models"
	"soli/formations/src/terminalTrainer/repositories"
	"soli/formations/src/utils"

	paymentModels "soli/formations/src/payment/models"
	paymentServices "soli/formations/src/payment/services"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// terminalLifecycleService owns the local-session lifecycle concern: the
// state transitions a single terminal row goes through (stop / start /
// delete), access validation against the local row + tt-backend, and the
// local-row read helpers. It was carved out of terminalTrainerService to
// shrink that god object; terminalTrainerService embeds a
// *terminalLifecycleService and delegates the relevant interface methods to
// it.
//
// API session calls go through the shared terminalProxyClient. The stopped
// transition is delegated to terminalSyncService.markSessionStopped (the
// SSOT for that transition — there is exactly one definition, on the sync
// service), so lifecycle holds a reference to the sync service. Local-row
// reads/writes go through the repository; db is used for the plan lookup in
// StartSession, the group-owner access query, and the scenario-session
// auto-abandon updates.
type terminalLifecycleService struct {
	proxy        *terminalProxyClient
	hosts        ByRuntime[MachineHost]
	sync         *terminalSyncService
	repository   repositories.TerminalRepository
	quotaService paymentServices.QuotaService
	db           *gorm.DB
}

// newTerminalLifecycleService returns a lifecycle service driving local-row
// transitions through the supplied proxy (tt-backend calls; it is also the
// host that stops, starts and deletes the machines) and sync
// (markSessionStopped SSOT). The proxy, sync, repository and db are shared
// with the facade so all reuse the same HTTP configuration and DB.
func newTerminalLifecycleService(proxy *terminalProxyClient, sync *terminalSyncService, repository repositories.TerminalRepository, quotaService paymentServices.QuotaService, db *gorm.DB) *terminalLifecycleService {
	return &terminalLifecycleService{
		proxy:        proxy,
		hosts:        newMachineHosts(proxy, db),
		sync:         sync,
		repository:   repository,
		quotaService: quotaService,
		db:           db,
	}
}

func (l *terminalLifecycleService) GetSessionInfo(sessionID string) (*models.Terminal, error) {
	return l.repository.GetTerminalSessionByID(sessionID)
}

func (l *terminalLifecycleService) GetTerminalByUUID(terminalUUID string) (*models.Terminal, error) {
	return l.repository.GetTerminalByUUID(terminalUUID)
}

// GetActiveUserSessions récupère toutes les sessions actives d'un utilisateur
func (l *terminalLifecycleService) GetActiveUserSessions(userID string) (*[]models.Terminal, error) {
	return l.repository.GetTerminalSessionsByUserID(userID, true)
}

// StopSession arrête une session en appelant l'endpoint /stop de tt-backend.
// Le comportement de la ligne locale dépend du PersistenceMode :
//
//   - persistent : tt-backend conserve le disque, la session est résumable.
//     On délègue à markSessionStopped, qui passe state=StateStopped et étend
//     ExpiresAt à la fenêtre de reap réelle (idleUntil renvoyé par /stop, ou
//     fallback plan.MaxSessionDurationMinutes). Une ligne StateStopped ne
//     consomme plus de budget (OccupiesSlotScope ne compte que running et
//     starting : un stop Incus libère CPU et RAM, seul le disque reste) ;
//     la reprise repasse donc par le contrôle de budget (StartSession).
//
//   - ephemeral (ou non renseigné) : tt-backend détruit le conteneur
//     immédiatement, il n'y a plus rien à garder en ligne. On passe
//     directement state=StateDeleted — la ligne devient une pierre tombale,
//     ExpiresAt et IdleUntil sont laissés tels quels. Pas de passage par
//     StateStopped : ce serait un état fantôme (aucun conteneur à reprendre).
//     OccupiesSlotScope sort la ligne dès la transition deleted.
//
// Le sort d'un run de scénario lié à ce terminal n'est PAS décidé ici : un
// stop persistant est une pause (le run reste ouvert, reprise à la même
// étape), et pour un stop éphémère c'est la règle de reprise
// (scenarios/services.RunResumeMode via Terminal.HoldsContainer) et le cron
// zombie qui concluent que le run est terminé. Une seconde définition ici
// transformait le bouton Pause en « abandonner le scénario ».
//
// Aucune métrique de quota n'est mise à jour ici : la capacité terminale
// est exclusivement régie par le moteur de budget CPU/RAM
// (QuotaService.CheckBudget via OccupiesSlotScope), qui lit en direct.
func (l *terminalLifecycleService) StopSession(sessionID string) error {
	utils.Debug("StopSession called for session %s", sessionID)

	terminal, err := l.repository.GetTerminalSessionByID(sessionID)
	if err != nil {
		return fmt.Errorf("session not found: %w", err)
	}
	// A lab run is ephemeral and lives or ends as a whole.
	if terminal.LabRunID != "" {
		return l.deleteLabRun(terminal)
	}

	utils.Debug("Session %s current state: %s (persistence_mode=%s)",
		sessionID, terminal.State, terminal.PersistenceMode)

	// 1. Appeler le nouvel endpoint /sessions/{id}/stop de tt-backend.
	idleUntil, err := l.hosts.ForSession(sessionID).StopRun(RunRefOf(terminal))
	if err != nil {
		// Log mais on continue : la ligne locale doit refléter l'intention
		// même si tt-backend est temporairement injoignable. Pour une session
		// persistante, on garde l'expires_at actuel (best-effort) ; pour une
		// éphémère, on la marque deleted comme si la destruction avait eu lieu.
		utils.Warn("failed to stop session in Terminal Trainer API: %v", err)
	}

	// Relire la ligne : pendant l'appel /stop, quelqu'un d'autre (permadeath
	// d'un crash trap, suppression admin) a pu la passer à deleted. Réécrire
	// la copie lue avant l'appel ressusciterait la pierre tombale en
	// "stopped", résumable alors que son conteneur est condamné.
	terminal, err = l.repository.GetTerminalSessionByID(sessionID)
	if err != nil {
		return fmt.Errorf("session not found: %w", err)
	}

	// 2. Brancher sur le mode de persistance. Une ligne déjà deleted n'a rien
	// à écrire.
	if terminal.State == models.StateDeleted {
		utils.Debug("Session %s was deleted while stopping — leaving it deleted", sessionID)
	} else {
		if terminal.StateAfterStop() == models.StateStopped {
			// Persistent : markSessionStopped est la SSOT — même chemin que la
			// propagation depuis sync (étape 5a) quand tt-backend signale stop.
			l.sync.markSessionStopped(terminal, idleUntil)
		} else {
			// Ephemeral (ou mode vide / inconnu) : le conteneur n'existe plus
			// côté tt-backend, la ligne locale doit le refléter directement —
			// pas de transition StateStopped intermédiaire. ExpiresAt/IdleUntil
			// sont laissés tels quels : la ligne est une pierre tombale, les
			// filtres aval (OccupiesSlotScope) la sortent dès le state=StateDeleted.
			utils.Debug("Marking ephemeral session %s as deleted (container destroyed by tt-backend)", sessionID)
			terminal.State = models.StateDeleted
		}

		if err := l.repository.UpdateTerminalSession(terminal); err != nil {
			utils.Error("Failed to update session %s state: %v", sessionID, err)
			return err
		}
	}

	// A stopped/resumable session may come back with a different container
	// IP (tt-backend reassigns on resume) — any exposed-port row created
	// before the stop would then route Traefik to a stale address. Drop them
	// here rather than relying on GetActiveExposedPortsForTraefik's
	// RunningDisplayScope filter, which only stops advertising them while
	// stopped but would resurrect the (now wrong) IP the moment the session
	// resumes to running.
	if err := l.repository.DeleteExposedPortsBySessionID(sessionID); err != nil {
		utils.Warn("failed to clear exposed ports for stopped session %s: %v", sessionID, err)
	}

	return nil
}

// resolvePlanExpirySeconds is the SSOT for converting a plan's
// MaxSessionDurationMinutes into the `expiry` seconds value posted to
// tt-backend. Both the create path (StartComposedSession) and the resume
// path (StartSession) must derive expiry through this helper so the plan
// cap is honored uniformly.
//
// Returns 0 when the plan is nil or has no positive duration cap — callers
// should then OMIT the expiry field on the wire so tt-backend can fall
// back to its instance config default.
func resolvePlanExpirySeconds(plan *paymentModels.SubscriptionPlan) int {
	if plan == nil || plan.MaxSessionDurationMinutes <= 0 {
		return 0
	}
	return plan.MaxSessionDurationMinutes * 60
}

// terminalPlanExpirySeconds is the expiry the terminal's plan allows
// (resolvePlanExpirySeconds). A terminal that predates the SubscriptionPlanID
// column (legacy row), or whose plan cannot be read, gets 0: the call sends no
// expiry field and tt-backend uses its default.
func (l *terminalLifecycleService) terminalPlanExpirySeconds(terminal *models.Terminal) int {
	if terminal.SubscriptionPlanID == nil {
		return 0
	}
	var plan paymentModels.SubscriptionPlan
	if err := l.db.First(&plan, "id = ?", *terminal.SubscriptionPlanID).Error; err != nil {
		utils.Warn("failed to load plan %s for terminal %s: %v — falling back to tt-backend default expiry",
			terminal.SubscriptionPlanID.String(), terminal.SessionID, err)
		return 0
	}
	return resolvePlanExpirySeconds(&plan)
}

// RestartClock gives a running session its plan's whole duration again,
// counted from now, on every machine of its lab run. A run prepared for a
// learner ahead of the slot gets it when the learner opens it, so the time
// the run waited for them is not taken from their time.
func (l *terminalLifecycleService) RestartClock(sessionID string) error {
	terminal, err := l.repository.GetTerminalSessionByID(sessionID)
	if err != nil {
		return fmt.Errorf("session not found: %w", err)
	}
	machines := []models.Terminal{*terminal}
	if terminal.LabRunID != "" {
		if err := l.db.Where("lab_run_id = ?", terminal.LabRunID).Find(&machines).Error; err != nil {
			return fmt.Errorf("load the lab run's machines: %w", err)
		}
	}
	expirySeconds := l.terminalPlanExpirySeconds(terminal)
	for _, machine := range machines {
		run := RunRef{SessionID: machine.SessionID, UserAPIKey: terminal.UserTerminalKey.APIKey}
		expiresAt, err := l.hosts.ForSession(machine.SessionID).ExtendExpiry(run, expirySeconds)
		if err != nil {
			return fmt.Errorf("restart the expiry of session %s: %w", machine.SessionID, err)
		}
		if expiresAt > 0 {
			if err := l.db.Model(&models.Terminal{}).Where("session_id = ?", machine.SessionID).
				Update("expires_at", time.Unix(expiresAt, 0)).Error; err != nil {
				return fmt.Errorf("record the new expiry of session %s: %w", machine.SessionID, err)
			}
		}
	}
	return nil
}

// StartSession reprend une session précédemment arrêtée via l'endpoint
// /sessions/{id}/start de tt-backend. Le disque est restauré côté backend.
//
// La réponse de tt-backend porte le nouveau expires_at (unix seconds) calculé
// côté backend après réinitialisation du timer d'auto-stop. On le mire dans
// terminal.ExpiresAt pour que le front voie immédiatement la nouvelle échéance
// (sinon il affiche "Session expirée" sur une session qui vient d'être reprise,
// jusqu'à la prochaine synchro). Si tt-backend ne renvoie pas d'expires_at
// (instance sans expiry fini), on conserve la valeur actuelle.
//
// L'expiry envoyé à tt-backend dérive de la SubscriptionPlan référencée par
// le terminal (terminal.SubscriptionPlanID). Sans cela, le resume retombait
// sur la valeur par défaut de tt-backend (~1h), bypassant la limite du plan
// (bug observé avec MaxSessionDurationMinutes=1: création 60s OK, reprise 1h).
// Si SubscriptionPlanID est nil (ancien terminal créé avant que le champ
// existe), on n'envoie pas d'expiry et tt-backend utilise son défaut.
//
// Une session arrêtée ne consomme pas de budget : la reprendre la fait
// consommer à nouveau, elle passe donc le même contrôle transactionnel que la
// création (reserveResumeBudget) contre le plan fourni par l'appelant. Un
// budget plein renvoie une *BudgetRejection, comme la création.
//
// Si tt-backend ne connaît plus le conteneur, la ligne passe à StateDeleted et
// l'erreur porte ErrContainerGone.
func (l *terminalLifecycleService) StartSession(sessionID string, plan *paymentModels.SubscriptionPlan) error {
	utils.Debug("StartSession called for session %s", sessionID)

	terminal, err := l.repository.GetTerminalSessionByID(sessionID)
	if err != nil {
		return fmt.Errorf("session not found: %w", err)
	}

	// Resuming is starting: a block on the terminal's context refuses it
	// before any budget is reserved or tt-backend is asked.
	if err := models.SessionStartRefusal(l.db, terminal.UserID, terminal.OrganizationID); err != nil {
		return err
	}
	if err := l.scenarioRunRefusal(terminal); err != nil {
		return err
	}

	pausedState, pausedExpiresAt := terminal.State, terminal.ExpiresAt
	reserved, err := l.reserveResumeBudget(terminal, plan)
	if err != nil {
		return err
	}

	expiresAtUnix, err := l.hosts.ForSession(sessionID).ResumeRun(RunRefOf(terminal), l.terminalPlanExpirySeconds(terminal))
	if err != nil {
		// Released first, even for a lost container: should the deleted
		// write below fail, the row must read paused again, not live.
		if reserved {
			l.releaseResumeReservation(terminal, pausedState, pausedExpiresAt)
		}
		if errors.Is(err, ErrContainerGone) {
			// La ligne disait « arrêté » mais il n'y a plus rien à reprendre :
			// elle le dit désormais, pour que personne ne retente.
			terminal.State = models.StateDeleted
			if updateErr := l.repository.UpdateTerminalSession(terminal); updateErr != nil {
				utils.Error("Failed to mark session %s deleted after its container vanished: %v", sessionID, updateErr)
			}
		}
		return fmt.Errorf("failed to start session in Terminal Trainer API: %w", err)
	}

	terminal.State = models.StateRunning
	terminal.LastStartedAt = time.Now()
	terminal.IdleUntil = nil
	// Without an expiry from tt-backend the row keeps the one it had before
	// the reservation shortened it.
	terminal.ExpiresAt = pausedExpiresAt
	if expiresAtUnix > 0 {
		terminal.ExpiresAt = time.Unix(expiresAtUnix, 0)
	}
	if err := l.repository.UpdateTerminalSession(terminal); err != nil {
		utils.Error("Failed to update session %s after start: %v", sessionID, err)
		return err
	}

	return nil
}

// reserveResumeBudget charges a stopped terminal's size to its owner's budget
// before it is resumed, with the creation path's race-safe gate: inside one
// transaction it runs EnforceBudgetTx and, when the size fits, marks the row
// running with a reservationTTL expiry so it counts before tt-backend is
// called — the composer's reserve-first pattern, so two concurrent resumes
// cannot both fit into the same headroom. It reports whether it reserved; a
// terminal that already counts toward the quota is already paid for and is
// left alone. Running (not starting) is the reservation state because the
// resume rule and the zombie cron read a starting row as holding no
// container.
func (l *terminalLifecycleService) reserveResumeBudget(terminal *models.Terminal, plan *paymentModels.SubscriptionPlan) (bool, error) {
	if terminal.CountsTowardQuota() {
		return false, nil
	}
	err := l.db.Transaction(func(tx *gorm.DB) error {
		enforcement, err := l.quotaService.EnforceBudgetTx(tx, terminal.UserID, nil, plan, terminal.SizeCPU, terminal.SizeMemoryMB)
		if err != nil {
			return fmt.Errorf("budget check failed: %w", err)
		}
		if !enforcement.Allowed {
			return rejectionFromBudgetCheck(enforcement.BudgetCheck)
		}
		terminal.State = models.StateRunning
		terminal.ExpiresAt = time.Now().Add(reservationTTL)
		return tx.Model(terminal).Select("state", "expires_at").Updates(terminal).Error
	})
	return err == nil, err
}

// releaseResumeReservation gives back the budget a failed resume reserved:
// the terminal gets back the state and reap deadline it had before. Best-effort,
// like the composer's releaseReservation — a failure leaves a running row that
// stops counting once its reservationTTL lapses.
func (l *terminalLifecycleService) releaseResumeReservation(terminal *models.Terminal, pausedState models.TerminalState, pausedExpiresAt time.Time) {
	terminal.State = pausedState
	terminal.ExpiresAt = pausedExpiresAt
	if err := l.repository.UpdateTerminalSession(terminal); err != nil {
		utils.Warn("failed to release the resume reservation of session %s: %v", terminal.SessionID, err)
	}
}

// DeleteSession supprime définitivement une session via DELETE /sessions/{id}
// de tt-backend et marque la ligne locale comme StateDeleted.
//
// Comme pour StopSession, le sort d'un run de scénario lié n'est PAS décidé
// ici : c'est la règle de reprise (scenarios/services.RunResumeMode) et le
// cron zombie qui concluent. Un run normal garde sa progression et son
// environnement est reconstruit à la reprise ; un run crash-trap ou de
// prévisualisation est abandonné par le cron (ou tout de suite par le
// lancement suivant).
//
// Aucune métrique de quota n'est touchée : la capacité terminale est
// exclusivement régie par le moteur de budget CPU/RAM
// (QuotaService.CheckBudget via OccupiesSlotScope). La ligne locale
// passée à state=StateDeleted sort automatiquement de la portée sans
// écriture supplémentaire.
func (l *terminalLifecycleService) DeleteSession(sessionID string) error {
	utils.Debug("DeleteSession called for session %s", sessionID)

	terminal, err := l.repository.GetTerminalSessionByID(sessionID)
	if err != nil {
		return fmt.Errorf("session not found: %w", err)
	}
	if terminal.LabRunID != "" {
		return l.deleteLabRun(terminal)
	}

	if err := l.hosts.ForSession(sessionID).DeleteRun(RunRefOf(terminal)); err != nil {
		// Log mais on continue : la session locale doit être marquée StateDeleted
		// même si tt-backend est injoignable, sinon l'utilisateur reste bloqué
		// avec un slot consommé.
		utils.Warn("failed to delete session in Terminal Trainer API: %v", err)
	}

	terminal.State = models.StateDeleted
	if err := l.repository.UpdateTerminalSession(terminal); err != nil {
		utils.Error("Failed to update session %s after delete: %v", sessionID, err)
		return err
	}

	if err := l.repository.DeleteExposedPortsBySessionID(sessionID); err != nil {
		utils.Warn("failed to clear exposed ports for deleted session %s: %v", sessionID, err)
	}

	return nil
}

// deleteLabRun deletes the lab run terminal is a machine of, every machine
// and switch (DELETE /1.0/labs/{id}), and marks each machine's row deleted.
// As for a lone session, the rows are marked even when tt-backend cannot be
// reached: a machine left counting would hold its budget.
func (l *terminalLifecycleService) deleteLabRun(terminal *models.Terminal) error {
	if err := l.hosts.ForSession(terminal.SessionID).DeleteRun(RunRefOf(terminal)); err != nil {
		utils.Warn("failed to delete lab run %s in Terminal Trainer API: %v", terminal.LabRunID, err)
	}
	var sessionIDs []string
	if err := l.db.Model(&models.Terminal{}).Where("lab_run_id = ?", terminal.LabRunID).Pluck("session_id", &sessionIDs).Error; err != nil {
		return fmt.Errorf("load the lab run's machines: %w", err)
	}
	if err := l.db.Model(&models.Terminal{}).Where("lab_run_id = ?", terminal.LabRunID).
		Update("state", models.StateDeleted).Error; err != nil {
		return fmt.Errorf("mark the lab run's machines deleted: %w", err)
	}
	for _, sessionID := range sessionIDs {
		if err := l.repository.DeleteExposedPortsBySessionID(sessionID); err != nil {
			utils.Warn("failed to clear exposed ports for deleted session %s: %v", sessionID, err)
		}
	}
	return nil
}

// SetLabPort plugs or unplugs a port of a machine of the lab run terminal is
// a machine of.
func (l *terminalLifecycleService) SetLabPort(sessionID, machine, port string, connected bool) error {
	terminal, err := l.repository.GetTerminalSessionByID(sessionID)
	if err != nil {
		return fmt.Errorf("session not found: %w", err)
	}
	if terminal.LabRunID == "" {
		return ErrNotALabRun
	}
	return l.hosts.ForSession(sessionID).SetPort(RunRefOf(terminal), machine, port, connected)
}

// LabState is, for the lab run terminal is a machine of, whether each port
// of each machine is connected, as tt-backend reads it from Incus (a port the
// learner unplugged and an internet port a trainer cut are not), and whether
// the run's backend lets the learner cut them.
func (l *terminalLifecycleService) LabState(sessionID string) (*dto.LabState, error) {
	terminal, err := l.repository.GetTerminalSessionByID(sessionID)
	if err != nil {
		return nil, fmt.Errorf("session not found: %w", err)
	}
	if terminal.LabRunID == "" {
		return nil, ErrNotALabRun
	}
	return l.hosts.ForSession(sessionID).PortStates(RunRefOf(terminal))
}

// ErrNotALabRun is a lab operation on a session that is no lab run's machine.
var ErrNotALabRun = errors.New("this session is not a machine of a lab run")

// HasTerminalAccess checks if a user has access to a terminal.
// Only terminal owners and the managers of a class of the owner, in the
// terminal's own organization, have access.
func (l *terminalLifecycleService) HasTerminalAccess(terminalIDOrSessionID, userID string) (bool, error) {
	// Try to get terminal by UUID first (most common case from API)
	terminal, err := l.repository.GetTerminalByUUID(terminalIDOrSessionID)
	if err != nil {
		// If UUID lookup fails, try SessionID lookup
		terminal, err = l.repository.GetTerminalSessionBySessionID(terminalIDOrSessionID)
		if err != nil {
			return false, fmt.Errorf("failed to get terminal: %w", err)
		}
		if terminal == nil {
			return false, fmt.Errorf("terminal not found")
		}
	}

	// The terminal owner always has access
	if terminal.UserID == userID {
		return true, nil
	}

	managesOwner, err := l.managesAClassOf(terminal.UserID, terminal.OrganizationID, userID)
	if err == nil && managesOwner {
		return true, nil
	}

	return false, nil
}

// managesAClassOf checks if requestingUserID manages (ManagedByScope) an open
// (not archived) class that terminalOwnerUserID is an active member of, in the
// terminal's organization: a class of none for a terminal of none. A class
// reaches nothing of its learners outside its own organization, as supervision.
func (l *terminalLifecycleService) managesAClassOf(terminalOwnerUserID string, terminalOrgID *uuid.UUID, requestingUserID string) (bool, error) {
	var count int64
	query := l.db.Table("class_groups").
		Joins("JOIN group_members ON class_groups.id = group_members.group_id").
		Scopes(groupModels.ManagedByScope(requestingUserID)).
		Where("group_members.user_id = ?", terminalOwnerUserID).
		Where("group_members.is_active = ? AND group_members.deleted_at IS NULL", true).
		Scopes(entityManagementModels.NotArchived("class_groups"))
	if terminalOrgID == nil {
		query = query.Where("class_groups.organization_id IS NULL")
	} else {
		query = query.Where("class_groups.organization_id = ?", *terminalOrgID)
	}
	err := query.Count(&count).Error
	if err != nil {
		return false, err
	}
	return count > 0, nil
}

// ValidateSessionAccess checks if a session is accessible for console operations
// Returns: (isValid bool, reason string, error)
//   - isValid: true if session can be accessed, false otherwise
//   - reason: a denial reason string (empty when isValid). Either a terminal
//     state name (e.g. "stopped", or any TerminalState surfaced by the default
//     switch arm) or a non-state sentinel: "expired" (deleted / empty / expired
//     ephemeral) or "backend_offline". Kept as string, not TerminalState,
//     because the sentinels are not lifecycle states.
//   - error: any error encountered during validation
func (l *terminalLifecycleService) ValidateSessionAccess(sessionID string, checkAPI bool) (bool, string, error) {
	// 1. Get session from local database
	terminal, err := l.repository.GetTerminalSessionByID(sessionID)
	if err != nil {
		return false, "", fmt.Errorf("session not found: %w", err)
	}

	// 2. Check local lifecycle state.
	//
	// State is the canonical SSOT, populated by SyncUserSessions from
	// tt-backend's authoritative session.state. The legacy parallel Status
	// field has been removed — every reader and writer now agrees on State.
	switch terminal.State {
	case models.StateRunning:
		// continue to backend + expiration checks below
	case models.StateStopped:
		return false, string(models.StateStopped), nil
	case models.StateRevoked:
		// Billing-revoked (#388): deny access and surface "revoked" verbatim so
		// the FE shows honest revocation copy, NOT the "expired" wire format
		// StateDeleted maps to. An explicit case (rather than the default) pins
		// this so a future default refactor cannot silently relabel it.
		return false, string(models.StateRevoked), nil
	case models.StateDeleted:
		// Preserve the existing wire format the FE maps to "Session ended".
		return false, "expired", nil
	case "":
		// Defensive fallback for rows that pre-date State being populated.
		// Treat as deleted — without State we cannot prove the session is
		// alive, so we conservatively deny access (matches what the legacy
		// Status="expired" path used to return).
		return false, "expired", nil
	default:
		// Surface other lifecycle states (paused, hibernating, resuming, ...)
		// to the caller; the middleware will 403 with the state name.
		return false, string(terminal.State), nil
	}

	// A machine with no record on tt-backend (one in the learner's browser)
	// has no host there: there is nothing to ask, and its 404 would read as gone.
	recorded := models.SessionCapabilities(sessionID).ServerRecord

	// 3. Check backend online status
	if terminal.Backend != "" && recorded {
		online, err := l.proxy.IsBackendOnline(terminal.Backend)
		if err != nil {
			utils.Warn("failed to check backend status: %v", err)
		} else if !online {
			return false, "backend_offline", nil
		}
	}

	// 4. Check expiration time.
	//
	// For State=StateRunning sessions, ExpiresAt in the past means the sync
	// hasn't caught up yet — tt-backend's auto-stop will land on the next
	// poll. The handling diverges by PersistenceMode:
	//
	//   - persistent: the container is kept, so the terminal still holds it
	//     (Terminal.HoldsContainer — the same rule that keeps its scenario
	//     run open). Report StateStopped so the lifecycle middleware's
	//     allowStopped branch lets Resume / Delete pass through during
	//     tt-backend's graceful auto-stop window. Otherwise the user gets a
	//     410 when clicking Resume on a session that still exists and is
	//     about to (or has just) auto-stopped.
	//
	//   - ephemeral (default): the container is being destroyed; "expired"
	//     is correct — there is nothing to resume.
	if time.Now().After(terminal.ExpiresAt) {
		if terminal.HoldsContainer() {
			return false, string(models.StateStopped), nil
		}
		return false, "expired", nil
	}

	// 4. Optional API verification (for critical operations)
	if checkAPI && recorded {
		apiInfo, err := l.proxy.GetSessionInfoFromAPI(sessionID)
		if err != nil {
			// Handle 404 = session doesn't exist in Terminal Trainer
			if errors.Is(err, ErrContainerGone) {
				terminal.State = models.StateDeleted
				updateErr := l.repository.UpdateTerminalSession(terminal)
				if updateErr != nil {
					utils.Warn("failed to update session %s state after API 404: %v", sessionID, updateErr)
				}
				return false, "expired", nil
			}
			// For other API errors, return error but don't block access
			// This allows fail-open behavior when API is unavailable
			utils.Warn("API validation failed for session %s: %v", sessionID, err)
			return false, "", fmt.Errorf("failed to validate session with API: %w", err)
		}

		// A container that still exists but is no longer running settles the
		// question here. InstanceCreationStatus cannot express that case — it
		// only separates "instance record exists" from "instance is gone" — so
		// a crashed or powered-off environment used to answer 0 and pass the
		// gate, and the learner reconnected forever into a dead container.
		//
		// Deliberately not written to the local row: the stopped transition has
		// to fix IdleUntil and ExpiresAt together (markSessionStopped, in the
		// sync service) or the row silently drops out of budget scope. The next
		// sync pass owns that write; this is only the gate verdict.
		//
		// A nil InstanceRunning is an older tt-backend with no opinion, not a
		// "no" — treating its silence as bad news would lock every learner out
		// of a healthy terminal during a staggered deploy.
		if apiInfo.Status == 0 && apiInfo.InstanceRunning != nil && !*apiInfo.InstanceRunning {
			return false, string(models.StateStopped), nil
		}

		// Map InstanceCreationStatus from /info endpoint to terminal lifecycle state.
		// /info returns InstanceCreationStatus: 0=started (instance running), 6=expired (instance gone).
		// These are different from SessionStatus (0=active, 1=expired) used by /sessions.
		apiStateName := models.StateDeleted
		if apiInfo.Status == 0 {
			apiStateName = models.StateRunning
		}

		// Sync state if mismatch detected
		if apiStateName != terminal.State {
			previousState := terminal.State
			terminal.State = apiStateName
			err := l.repository.UpdateTerminalSession(terminal)
			if err != nil {
				utils.Warn("failed to sync session %s state from '%s' to '%s': %v",
					sessionID, previousState, apiStateName, err)
			}
			if terminal.State == models.StateRunning {
				return true, "active", nil
			}
			return false, "expired", nil
		}
	}

	return true, "active", nil
}

// BuildComplete tells tt-backend the container is provisioned, so the features
// it was given only to be built come off.
//
// Failing here leaves the session usable but still holding whatever the build
// needed — network, in every case today. That is a security regression rather
// than a broken session, so the error is returned for the caller to log and
// retry, never swallowed.
func (l *terminalLifecycleService) BuildComplete(sessionID string) error {
	host := l.hosts.ForSession(sessionID)
	// A runtime that gives no build features has none to take back.
	if !host.Capabilities(false).BuildFeatures {
		return nil
	}
	terminal, err := l.repository.GetTerminalSessionByID(sessionID)
	if err != nil {
		return fmt.Errorf("session not found: %w", err)
	}
	// A deleted machine holds nothing; a stopped one may start again with
	// its build features, so it is asked like a running one.
	if terminal.State == models.StateDeleted {
		return nil
	}
	if err := host.BuildComplete(RunRefOf(terminal)); err != nil {
		return fmt.Errorf("build-complete failed for session %s: %w", sessionID, err)
	}
	return nil
}

// scenarioRunRefusal refuses starting a terminal that backs an open scenario
// run when the learner is blocked in the class or organization the run exists
// through, whatever organization the terminal names: starting it is resuming
// that run. A terminal with no open run has nothing to refuse here.
func (l *terminalLifecycleService) scenarioRunRefusal(terminal *models.Terminal) error {
	runSessions, err := models.RunSessionIDs(l.db, terminal.SessionID)
	if err != nil {
		return fmt.Errorf("failed to read the terminal's lab run: %w", err)
	}
	var scenarioIDs []uuid.UUID
	if err := l.db.Model(&scenarioModels.ScenarioSession{}).
		Where("terminal_session_id IN ? AND user_id = ? AND status IN ?", runSessions, terminal.UserID, scenarioModels.OpenSessionStatuses).
		Pluck("scenario_id", &scenarioIDs).Error; err != nil {
		return fmt.Errorf("failed to find the scenario run on the terminal: %w", err)
	}
	for _, scenarioID := range scenarioIDs {
		refusal, err := models.ScenarioBlockRefusal(l.db, terminal.UserID, scenarioID, false)
		if err != nil {
			return fmt.Errorf("failed to read the blocks on the scenario run: %w", err)
		}
		if refusal != nil {
			return refusal
		}
	}
	return nil
}
