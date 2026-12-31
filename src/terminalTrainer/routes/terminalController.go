package terminalController

import (
	"cmp"
	"encoding/csv"
	stderrors "errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"runtime/debug"
	"soli/formations/src/auth/casdoor"
	config "soli/formations/src/configuration"
	"strconv"
	"strings"
	"time"

	access "soli/formations/src/auth/access"
	"soli/formations/src/auth/errors"
	controller "soli/formations/src/entityManagement/routes"
	paymentMiddleware "soli/formations/src/payment/middleware"
	paymentModels "soli/formations/src/payment/models"
	"soli/formations/src/terminalTrainer/dto"
	"soli/formations/src/terminalTrainer/httperrors"
	"soli/formations/src/terminalTrainer/models"
	services "soli/formations/src/terminalTrainer/services"
	"soli/formations/src/utils"

	"github.com/gin-gonic/gin"
	"github.com/gin-gonic/gin/binding"
	"github.com/google/uuid"
	"github.com/gorilla/websocket"
	"gorm.io/gorm"
)

type TerminalController interface {
	// Méthodes génériques (héritées)
	AddEntity(ctx *gin.Context)
	EditEntity(ctx *gin.Context)
	DeleteEntity(ctx *gin.Context)
	GetEntities(ctx *gin.Context)
	GetEntity(ctx *gin.Context)

	// Méthodes spécialisées Terminal Trainer
	ConnectConsole(ctx *gin.Context)
	SuperviseSession(ctx *gin.Context)
	GetGroupTerminalSessions(ctx *gin.Context)

	// Trainer controls on class participants (#580)
	GetParticipantControls(ctx *gin.Context)
	StopParticipantSessions(ctx *gin.Context)
	SetParticipantNetwork(ctx *gin.Context)
	SetParticipantSessionBlock(ctx *gin.Context)
	StopSession(ctx *gin.Context)
	StartSession(ctx *gin.Context)
	DeleteSession(ctx *gin.Context)
	GetUserSessions(ctx *gin.Context)

	// Méthodes de synchronisation
	SyncSession(ctx *gin.Context)
	SyncAllSessions(ctx *gin.Context)
	SyncUserSessions(ctx *gin.Context)
	GetSessionStatus(ctx *gin.Context)
	GetSyncStatistics(ctx *gin.Context)

	// Méthodes de métriques
	GetServerMetrics(ctx *gin.Context)

	// Bulk operations
	BulkCreateTerminalsForGroup(ctx *gin.Context)

	// Enum service endpoints
	GetEnumStatus(ctx *gin.Context)
	RefreshEnums(ctx *gin.Context)

	// Backend management
	GetBackends(ctx *gin.Context)
	SetDefaultBackend(ctx *gin.Context)

	// Session access validation
	GetAccessStatus(ctx *gin.Context)

	// Command history
	GetSessionHistory(ctx *gin.Context)
	DeleteSessionHistory(ctx *gin.Context)
	DeleteAllUserHistory(ctx *gin.Context)

	// Organization session management
	GetOrganizationTerminalSessions(ctx *gin.Context)
	GetOrgTerminalUsage(ctx *gin.Context)
	GetOrgDiskQuota(ctx *gin.Context)
	GetOrgUsageExport(ctx *gin.Context)

	// Group command history
	GetGroupCommandHistory(ctx *gin.Context)

	// Group command history stats
	GetGroupCommandHistoryStats(ctx *gin.Context)

	// Consent status
	GetConsentStatus(ctx *gin.Context)

	// Composed session (Phase 4)
	GetDistributions(ctx *gin.Context)
	GetDistributionCatalog(ctx *gin.Context)
	UpdateDistributionCatalog(ctx *gin.Context)
	GetCatalogSizes(ctx *gin.Context)
	GetCatalogFeatures(ctx *gin.Context)
	GetSizes(ctx *gin.Context)
	GetSessionOptions(ctx *gin.Context)
	StartComposedSession(ctx *gin.Context)

	// CapacityCheck answers, without side effects, the host RAM check a
	// launch makes, so the frontend's indicator reads the same decision.
	CapacityCheck(ctx *gin.Context)

	// MyTerminalUsage returns the live budget snapshot for the dashboard
	// "Utilisation Actuelle" panel — plan envelope + used CPU/RAM +
	// the list of sessions occupying the budget. Optionally scoped to an
	// organization via ?organization_id=<uuid>.
	MyTerminalUsage(ctx *gin.Context)

	// Exposed ports (opt-in public URL publication via Traefik).
	CreateExposedPort(ctx *gin.Context)
	ListExposedPorts(ctx *gin.Context)
	DeleteExposedPort(ctx *gin.Context)
	AdminListExposedPorts(ctx *gin.Context)
	AdminDeleteExposedPort(ctx *gin.Context)
}

type terminalController struct {
	controller.GenericController
	db                 *gorm.DB
	terminalTrainerURL string
	apiVersion         string
	terminalType       string
	service            services.TerminalTrainerService
	participants       *services.ParticipantControlsService
}

func NewTerminalController(db *gorm.DB) TerminalController {
	return NewTerminalControllerWithService(db, services.NewTerminalTrainerService(db))
}

// NewTerminalControllerWithService creates a TerminalController with an injected service.
// Used in tests to mock the service layer.
func NewTerminalControllerWithService(db *gorm.DB, svc services.TerminalTrainerService) TerminalController {
	return &terminalController{
		GenericController:  controller.NewGenericController(db, casdoor.Enforcer),
		db:                 db,
		terminalTrainerURL: os.Getenv("TERMINAL_TRAINER_URL"),
		apiVersion:         cmp.Or(os.Getenv("TERMINAL_TRAINER_API_VERSION"), "1.0"),
		terminalType:       os.Getenv("TERMINAL_TRAINER_TYPE"),
		service:            svc,
		participants:       services.NewParticipantControlsService(db),
	}
}

// hasTerminalAccess vérifie si un utilisateur a accès à un terminal
func (tc *terminalController) hasTerminalAccess(ctx *gin.Context, terminalID, userID string) (bool, error) {
	// Vérifier d'abord si l'utilisateur est admin
	userRoles := ctx.GetStringSlice("userRoles")
	if access.IsAdmin(userRoles) {
		return true, nil
	}

	// Utiliser le service pour vérifier l'accès (propriétaire, ou manager d'une classe du propriétaire dans l'organisation du terminal)
	return tc.service.HasTerminalAccess(terminalID, userID)
}

var upgrader = websocket.Upgrader{
	Subprotocols: []string{casdoor.WebSocketAuthProtocol},
	CheckOrigin: func(r *http.Request) bool {
		origin := r.Header.Get("Origin")
		if origin == "" {
			return true // No origin header (e.g. non-browser clients)
		}
		if !config.IsOriginAllowed(origin) {
			// The browser only ever sees an opaque close (1006) when the
			// upgrade is refused — without this log the origin rejection is
			// indistinguishable from any other console failure, server-side
			// included.
			utils.Warn("console websocket upgrade refused: origin %q not in the frontend allowlist (url %s)", origin, r.URL.Path)
			return false
		}
		return true
	},
}

// DeleteEntity override pour gérer les sessions de terminal avec hard delete
func (tc *terminalController) DeleteEntity(ctx *gin.Context) {
	tc.GenericController.DeleteEntity(ctx, false)
}

// Connect Console godoc
//
//	@Summary		Connexion console WebSocket
//	@Description	Établit une connexion WebSocket vers la console du terminal
//	@Tags			terminals
//	@Accept			json
//	@Produce		json
//	@Param			id		path	string	true	"Session ID"
//	@Param			width	query	string	false	"Console width"
//	@Param			height	query	string	false	"Console height"
//	@Security		Bearer
//	@Success		101	{string}	string	"Switching Protocols (WebSocket)"
//	@Failure		400	{object}	errors.APIError	"Bad request"
//	@Failure		404	{object}	errors.APIError	"Session not found"
//	@Failure		403	{object}	errors.APIError	"Access denied"
//	@Router			/terminals/{id}/console [get]
func (tc *terminalController) ConnectConsole(ctx *gin.Context) {
	sessionID := ctx.Param("id")
	if sessionID == "" {
		errors.Respond(ctx, http.StatusBadRequest, "Session ID is required")
		return
	}

	userId := ctx.GetString("userId")

	terminal, err := tc.service.GetSessionInfo(sessionID)
	if err != nil {
		errors.Respond(ctx, http.StatusNotFound, "Session not found")
		return
	}

	// Vérifier les droits d'accès (propriétaire, ou manager d'une classe du propriétaire dans l'organisation du terminal)
	hasAccess, accessErr := tc.hasTerminalAccess(ctx, sessionID, userId)
	if accessErr != nil {
		errors.Respond(ctx, http.StatusInternalServerError, "Failed to check access")
		return
	}
	if !hasAccess {
		errors.Respond(ctx, http.StatusForbidden, "Access denied to this session")
		return
	}

	// NEW: Validate session state with API verification (critical operation)
	isValid, reason, err := tc.service.ValidateSessionAccess(sessionID, true) // Force API check
	if err != nil {
		errors.Respond(ctx, http.StatusInternalServerError, "Failed to validate session status: "+err.Error())
		return
	}

	if !isValid {
		if reason == "backend_offline" {
			errors.Respond(ctx, http.StatusServiceUnavailable, fmt.Sprintf("Session's backend '%s' is currently unavailable", terminal.Backend))
		} else if reason == "expired" {
			errors.Respond(ctx, http.StatusGone, "Terminal session has expired and is no longer accessible")
		} else if reason == string(models.StateStopped) {
			errors.Respond(ctx, http.StatusForbidden, "Terminal session has been stopped and is no longer accessible")
		} else {
			errors.Respond(ctx, http.StatusForbidden, fmt.Sprintf("Terminal session is not in an active state: %s", reason))
		}
		return
	}

	// Récupérer la clé API appropriée pour la connexion
	var userKey *models.UserTerminalKey
	var keyErr error

	if terminal.UserID == userId {
		// L'utilisateur est le propriétaire, utiliser sa propre clé
		userKey, keyErr = tc.service.GetUserKey(userId)
	} else {
		// L'utilisateur accède à un terminal partagé, utiliser la clé du propriétaire
		userKey, keyErr = tc.service.GetUserKey(terminal.UserID)
	}

	if keyErr != nil {
		errors.Respond(ctx, http.StatusInternalServerError, "Terminal owner's API key not found")
		return
	}

	// Construire l'URL WebSocket du Terminal Trainer. Un contexte supervisable
	// (propriétaire membre d'au moins un class-group) ouvre la console avec
	// control=1 pour que l'indicateur "sous supervision" du learner s'active.
	supervisable := SessionSupportsSupervision(tc.db, sessionID)
	instanceType := terminal.InstanceType
	if instanceType == "" {
		instanceType = tc.terminalType
	}
	baseURL, buildErr := BuildConsoleWSURL(tc.terminalTrainerURL, tc.apiVersion, instanceType, terminal.SessionID, supervisable)
	if buildErr != nil {
		errors.Respond(ctx, http.StatusInternalServerError, "Invalid terminal trainer URL")
		return
	}
	terminalTrainerWSURL, err := url.Parse(baseURL)
	if err != nil {
		errors.Respond(ctx, http.StatusInternalServerError, "Invalid terminal trainer URL")
		return
	}

	// The base URL already carries id (+ control when supervisable); append the
	// client-supplied width/height so the non-supervisable URL is unchanged.
	q := terminalTrainerWSURL.Query()
	if width := ctx.Query("width"); width != "" {
		q.Set("width", width)
	}
	if height := ctx.Query("height"); height != "" {
		q.Set("height", height)
	}
	terminalTrainerWSURL.RawQuery = q.Encode()

	// Upgrade la connexion cliente vers WebSocket. On failure gorilla has
	// ALREADY written its own HTTP response (403 for a rejected origin, 400
	// otherwise) — writing a second JSON body onto the hijacked connection
	// corrupts the response. Log and return.
	clientConn, err := upgrader.Upgrade(ctx.Writer, ctx.Request, nil)
	if err != nil {
		utils.Warn("console websocket upgrade failed for session %s: %v", sessionID, err)
		return
	}
	defer clientConn.Close()

	// Se connecter au Terminal Trainer
	headers := make(http.Header)
	headers.Set("X-API-Key", userKey.APIKey)

	terminalConn, _, err := websocket.DefaultDialer.Dial(terminalTrainerWSURL.String(), headers)
	if err != nil {
		clientConn.WriteMessage(websocket.CloseMessage,
			websocket.FormatCloseMessage(websocket.CloseInternalServerErr,
				"Failed to connect to terminal trainer"))
		return
	}
	defer terminalConn.Close()

	// Keepalive: send pings to browser every 30s to prevent idle timeout
	// from intermediate proxies (Traefik, load balancers)
	pingTicker := time.NewTicker(30 * time.Second)
	defer pingTicker.Stop()

	done := make(chan struct{})
	defer close(done)

	go func() {
		for {
			select {
			case <-pingTicker.C:
				if err := clientConn.WriteControl(
					websocket.PingMessage, nil,
					time.Now().Add(5*time.Second),
				); err != nil {
					return
				}
			case <-done:
				return
			}
		}
	}()

	// Proxy bidirectionnel
	go relayClientToTerminal(clientConn, terminalConn)

	reportLearnerAttach(ctx, terminal)
	relayTerminalToClient(terminalConn, clientConn, terminal.SessionID)
}

// relayClientToTerminal pumps the browser's keystrokes to tt-backend, then
// closes the tt-backend side as soon as the browser goes away.
//
// Without that close, tt-backend keeps the learner attached until its next
// keepalive write fails (up to 30 s). A learner who reloads or reopens the
// console inside that window gets their new attachment torn down when the
// stale one finally detaches.
func relayClientToTerminal(clientConn consoleRelayConn, terminalConn consoleRelayCloser) {
	defer terminalConn.Close()
	for {
		messageType, data, err := clientConn.ReadMessage()
		if err != nil {
			return
		}
		if err := terminalConn.WriteMessage(messageType, data); err != nil {
			return
		}
	}
}

// reportLearnerAttach publishes the console attach when the user opening it
// owns the terminal. A teacher or an admin may open a learner's console through
// this same route, and an admin impersonating the learner opens it as them;
// neither is the learner sitting down at their shell.
//
// The observer runs off the relay: typing a pending foreground script is a
// round trip to tt-backend, and the learner's output must not wait for it. A
// panic there is logged rather than taking the whole server down with it.
func reportLearnerAttach(ctx *gin.Context, terminal *models.Terminal) {
	if terminal.UserID != ctx.GetString("userId") || ctx.GetString("impersonatorId") != "" {
		return
	}
	go func() {
		defer func() {
			if r := recover(); r != nil {
				slog.Error("console attach observer panic",
					"terminal_session_id", terminal.SessionID, "panic", r, "stack", string(debug.Stack()))
			}
		}()
		services.ReportConsoleAttach(terminal.SessionID)
	}()
}

// consoleRelayConn is the narrow part of *websocket.Conn the console relay
// needs, so the relay can be exercised without a live tt-backend.
type consoleRelayConn interface {
	ReadMessage() (messageType int, data []byte, err error)
	WriteMessage(messageType int, data []byte) error
}

type consoleRelayCloser interface {
	consoleRelayConn
	Close() error
}

// relayTerminalToClient pumps tt-backend's console output to the browser until
// either side goes away, then relays tt-backend's close frame.
//
// Relaying the close frame is what lets the browser tell "your shell died with
// exit code N" from "the network dropped": without it, breaking out of the
// loop leaves gorilla to close the socket silently and the browser sees 1006
// (abnormal closure), which the terminal component renders as a recoverable
// "still running — Reconnect" overlay even when the run is over.
func relayTerminalToClient(terminalConn, clientConn consoleRelayConn, terminalSessionID string) {
	for {
		messageType, data, err := terminalConn.ReadMessage()
		if err != nil {
			if closeErr, ok := stderrors.AsType[*websocket.CloseError](err); ok {
				services.ReportConsoleClose(terminalSessionID, closeErr.Code)
				forwardConsoleCloseFrame(clientConn, closeErr)
			}
			return
		}
		if err := clientConn.WriteMessage(messageType, data); err != nil {
			return
		}
	}
}

// forwardConsoleCloseFrame passes tt-backend's close code and reason through to
// the browser unchanged.
//
// 1005 and 1006 are synthesised by gorilla when the peer sent no close frame
// at all; RFC 6455 forbids putting them on the wire, so those closures stay
// silent and the browser keeps its own abnormal-closure handling.
func forwardConsoleCloseFrame(clientConn consoleRelayConn, closeErr *websocket.CloseError) {
	if closeErr.Code == websocket.CloseNoStatusReceived || closeErr.Code == websocket.CloseAbnormalClosure {
		return
	}
	_ = clientConn.WriteMessage(websocket.CloseMessage,
		websocket.FormatCloseMessage(closeErr.Code, closeErr.Text))
}

// Stop Session godoc
//
//	@Summary		Arrêter une session terminal
//	@Description	Arrête une session de terminal active et la termine côté Terminal Trainer
//	@Tags			terminals
//	@Accept			json
//	@Produce		json
//	@Param			id	path	string	true	"Terminal ID"
//	@Security		Bearer
//	@Success		200	{object}	string
//	@Failure		400	{object}	errors.APIError	"Bad request"
//	@Failure		404	{object}	errors.APIError	"Session not found"
//	@Failure		403	{object}	errors.APIError	"Access denied"
//	@Router			/terminals/{id}/stop [post]
func (tc *terminalController) StopSession(ctx *gin.Context) {
	terminalID := ctx.Param("id")
	userId := ctx.GetString("userId")

	terminal, err := tc.service.GetSessionInfo(terminalID)
	if err != nil {
		errors.Respond(ctx, http.StatusNotFound, "Session not found")
		return
	}

	// Vérifier les droits d'accès (propriétaire, ou manager d'une classe du propriétaire dans l'organisation du terminal)
	hasAccess, err := tc.hasTerminalAccess(ctx, terminalID, userId)
	if err != nil {
		errors.Respond(ctx, http.StatusInternalServerError, "Failed to check access")
		return
	}
	if !hasAccess {
		errors.Respond(ctx, http.StatusForbidden, "Access denied to this session")
		return
	}

	// Arrêter la session (maintenant ça appelle aussi l'API externe)
	if err := tc.service.StopSession(terminal.SessionID); err != nil {
		errors.Respond(ctx, http.StatusInternalServerError, err.Error())
		return
	}

	ctx.JSON(http.StatusOK, gin.H{"message": "Session stopped successfully"})
}

// Start Session godoc
//
//	@Summary		Reprendre une session terminal arrêtée
//	@Description	Redémarre une session de terminal précédemment arrêtée. Le disque est restauré côté tt-backend.
//	@Tags			terminals
//	@Accept			json
//	@Produce		json
//	@Param			id	path	string	true	"Terminal ID"
//	@Security		Bearer
//	@Success		200	{object}	string
//	@Failure		400	{object}	errors.APIError	"Bad request"
//	@Failure		404	{object}	errors.APIError	"Session not found"
//	@Failure		403	{object}	errors.APIError	"Access denied, or budget exhausted (source=budget, reason=budget_exhausted)"
//	@Router			/terminals/{id}/start [post]
func (tc *terminalController) StartSession(ctx *gin.Context) {
	terminalID := ctx.Param("id")
	userId := ctx.GetString("userId")

	// Dunning gate (MANDATORY on every new session-creation route): resuming a
	// session is a new-session-creation path.
	if tc.gatePastDueBeyondGrace(ctx) {
		return
	}

	terminal, err := tc.service.GetSessionInfo(terminalID)
	if err != nil {
		errors.Respond(ctx, http.StatusNotFound, "Session not found")
		return
	}

	hasAccess, err := tc.hasTerminalAccess(ctx, terminalID, userId)
	if err != nil {
		errors.Respond(ctx, http.StatusInternalServerError, "Failed to check access")
		return
	}
	if !hasAccess {
		errors.Respond(ctx, http.StatusForbidden, "Access denied to this session")
		return
	}

	// Resume re-allocates host RAM (Incus stop frees pages; Incus start
	// reserves them again). Check capacity against the session's persisted
	// MachineSize — NOT the request body, which the resume flow leaves
	// empty. Going through EnforceLaunchCapacity guarantees the gate
	// produces the same answer the create path does, and avoids the
	// body-less fallback to LargestSize that previously 503'd every Resume
	// on a well-utilised host.
	//
	// The resume is charged to the plan the machine runs under — its owner's,
	// in its organization — not to the caller's global plan: the request names
	// no organization, and a learner's role plan only resolves inside it.
	planResult, ok := paymentMiddleware.ResolveTerminalPlan(ctx, tc.db, terminal.UserID, terminal.OrganizationID)
	if !ok {
		return
	}
	plan := planResult.Plan
	if services.EnforceLaunchCapacity(ctx, plan, terminal.MachineSize, terminal.Backend, tc.service) {
		return
	}

	// A stopped machine holds no budget, so the resume is charged against the
	// plan and refused with the creation path's 403 when it does not fit.
	if err := tc.service.StartSession(terminal.SessionID, plan); err != nil {
		if httperrors.WriteSessionStartBlocked(ctx, err) {
			return
		}
		if httperrors.WriteBudgetRejection(ctx, err, userId) {
			return
		}
		errors.Respond(ctx, http.StatusInternalServerError, err.Error())
		return
	}

	ctx.JSON(http.StatusOK, gin.H{"message": "Session started successfully"})
}

// Delete Session godoc
//
//	@Summary		Supprimer définitivement une session terminal
//	@Description	Supprime définitivement une session de terminal et libère le slot de quota. L'opération est irréversible.
//	@Tags			terminals
//	@Accept			json
//	@Produce		json
//	@Param			id	path	string	true	"Terminal ID"
//	@Security		Bearer
//	@Success		200	{object}	string
//	@Failure		400	{object}	errors.APIError	"Bad request"
//	@Failure		404	{object}	errors.APIError	"Session not found"
//	@Failure		403	{object}	errors.APIError	"Access denied"
//	@Router			/terminals/{id} [delete]
func (tc *terminalController) DeleteSession(ctx *gin.Context) {
	terminalID := ctx.Param("id")
	userId := ctx.GetString("userId")

	terminal, err := tc.service.GetSessionInfo(terminalID)
	if err != nil {
		errors.Respond(ctx, http.StatusNotFound, "Session not found")
		return
	}

	hasAccess, err := tc.hasTerminalAccess(ctx, terminalID, userId)
	if err != nil {
		errors.Respond(ctx, http.StatusInternalServerError, "Failed to check access")
		return
	}
	if !hasAccess {
		errors.Respond(ctx, http.StatusForbidden, "Access denied to this session")
		return
	}

	if err := tc.service.DeleteSession(terminal.SessionID); err != nil {
		errors.Respond(ctx, http.StatusInternalServerError, err.Error())
		return
	}

	ctx.JSON(http.StatusOK, gin.H{"message": "Session deleted successfully"})
}

// Get User Sessions godoc
//
//	@Summary		Sessions utilisateur
//	@Description	Récupère toutes les sessions actives d'un utilisateur
//	@Tags			terminals
//	@Accept			json
//	@Produce		json
//	@Param			user_id				query	string	false	"Filter sessions for a specific user (administrators only)"
//	@Param			organization_id		query	string	false	"Filter sessions by organization UUID"
//	@Param			group_id			query	string	false	"Widen the listing to a class-group's members (manager+ of that group, or administrator). Supersedes user_id and organization_id, which the group itself determines."
//	@Security		Bearer
//	@Success		200	{array}		dto.TerminalOutput
//	@Failure		400	{object}	errors.APIError	"Bad request"
//	@Failure		403	{object}	errors.APIError	"Not a manager of the requested group"
//	@Failure		500	{object}	errors.APIError	"Internal server error"
//	@Router			/terminals/user-sessions [get]
func (tc *terminalController) GetUserSessions(ctx *gin.Context) {
	// group_id widens the listing beyond the caller; without it (or with it
	// empty, which is how a UI spells "all groups") nothing changes.
	if groupID := ctx.Query("group_id"); groupID != "" {
		tc.listGroupMemberSessions(ctx, groupID)
		return
	}
	tc.listOwnSessions(ctx)
}

// listGroupMemberSessions serves GET /terminals/user-sessions?group_id=… — the
// teacher's view of a class-group's sessions. Authorization is NOT decided here:
// it delegates to ListGroupMemberSessions, which shares its predicate with the
// supervision wall, and refuses with the same 403 that wall returns.
//
// No pre-list tt-backend sync runs on this path: syncing would mean one upstream
// round-trip per member, and the teacher's read must not pay for that.
func (tc *terminalController) listGroupMemberSessions(ctx *gin.Context, groupID string) {
	terminals, allowed := ListGroupMemberSessions(
		tc.db, groupID, ctx.GetString("userId"), access.IsAdmin(ctx.GetStringSlice("userRoles")))
	if !allowed {
		errors.Respond(ctx, http.StatusForbidden, GroupManagerRefusal(tc.db, groupID, ctx.GetString("userId")))
		return
	}
	ctx.JSON(http.StatusOK, toTerminalOutputs(tc.db, terminals))
}

// listOwnSessions serves the self-scoped GET /terminals/user-sessions: the
// caller's own sessions, optionally narrowed to an organization, or another
// user's sessions when a platform administrator passes user_id.
func (tc *terminalController) listOwnSessions(ctx *gin.Context) {
	userId := ctx.GetString("userId")
	organizationID := ctx.Query("organization_id")

	var terminals *[]models.Terminal
	var err error

	// Pour les admins, permettre de voir les sessions d'autres utilisateurs
	targetUserID := ctx.Query("user_id")
	if targetUserID != "" {
		if !access.IsAdmin(ctx.GetStringSlice("userRoles")) {
			errors.Respond(ctx, http.StatusForbidden, "Only administrators can view other users' sessions")
			return
		}
		userId = targetUserID
	}

	// Refresh local cache from tt-backend so auto-stopped sessions show the
	// right state, not their last user-initiated value. tt-backend is the
	// source of truth for State/PersistenceMode/IdleUntil; a temporary
	// reachability hiccup must not break the list view, so we log and continue.
	if _, syncErr := tc.service.SyncUserSessions(userId); syncErr != nil {
		utils.Warn("GetUserSessions: pre-list sync failed for user %s (continuing with cached rows): %v", userId, syncErr)
	}

	// If organization_id provided, filter by org
	if organizationID != "" {
		orgUUID, parseErr := uuid.Parse(organizationID)
		if parseErr != nil {
			errors.Respond(ctx, http.StatusBadRequest, fmt.Sprintf("Invalid organization_id: %v", parseErr))
			return
		}
		terminals, err = tc.service.GetRepository().GetTerminalSessionsByUserIDAndOrg(userId, &orgUUID, false)
	} else {
		// Récupérer toutes les sessions de l'utilisateur (pas seulement les actives)
		terminals, err = tc.service.GetRepository().GetTerminalSessionsByUserID(userId, false)
	}
	if err != nil {
		errors.Respond(ctx, http.StatusInternalServerError, err.Error())
		return
	}

	ctx.JSON(http.StatusOK, toTerminalOutputs(tc.db, *terminals))
}

// toTerminalOutputs maps terminal rows onto the session-list wire shape shared by
// every GET /terminals/user-sessions variant, so the self-scoped and group-scoped
// listings can never expose different fields.
func toTerminalOutputs(db *gorm.DB, terminals []models.Terminal) []dto.TerminalOutput {
	titles, err := models.LabRunTitles(db, terminals)
	if err != nil {
		slog.Warn("could not read the titles of the lab runs listed", "err", err)
	}
	var outputs []dto.TerminalOutput
	for i := range terminals {
		output := dto.TerminalModelToTerminalOutput(&terminals[i])
		output.LabTitle = titles[terminals[i].LabRunID]
		outputs = append(outputs, output)
	}
	return outputs
}

// Sync Session godoc
//
//	@Summary		Synchroniser une session
//	@Description	Synchronise l'état d'une session avec l'API Terminal Trainer
//	@Tags			terminals
//	@Accept			json
//	@Produce		json
//	@Param			id	path	string	true	"Session ID"
//	@Security		Bearer
//	@Success		200	{object}	dto.SyncSessionResponse
//	@Failure		400	{object}	errors.APIError	"Bad request"
//	@Failure		404	{object}	errors.APIError	"Session not found"
//	@Failure		500	{object}	errors.APIError	"Sync error"
//	@Router			/terminals/{id}/sync [post]
func (tc *terminalController) SyncSession(ctx *gin.Context) {
	sessionID := ctx.Param("id")
	userId := ctx.GetString("userId")

	// Vérifier que la session appartient à l'utilisateur
	terminal, err := tc.service.GetSessionInfo(sessionID)
	if err != nil {
		errors.Respond(ctx, http.StatusNotFound, "Session not found")
		return
	}

	// Vérifier les droits d'accès (propriétaire, ou manager d'une classe du propriétaire dans l'organisation du terminal)
	hasAccess, err := tc.hasTerminalAccess(ctx, sessionID, userId)
	if err != nil {
		errors.Respond(ctx, http.StatusInternalServerError, "Failed to check access")
		return
	}
	if !hasAccess {
		errors.Respond(ctx, http.StatusForbidden, "Access denied to this session")
		return
	}

	// Synchroniser via la méthode complète de synchronisation utilisateur
	syncResponse, err := tc.service.SyncUserSessions(terminal.UserID)
	if err != nil {
		errors.Respond(ctx, http.StatusInternalServerError, fmt.Sprintf("Sync failed: %v", err))
		return
	}

	// Trouver le résultat pour cette session spécifique
	var sessionResult *dto.SyncSessionResponse
	for _, result := range syncResponse.SessionResults {
		if result.SessionID == sessionID {
			sessionResult = &result
			break
		}
	}

	if sessionResult == nil {
		// Session non trouvée dans les résultats, créer une réponse par défaut
		sessionResult = &dto.SyncSessionResponse{
			SessionID:     sessionID,
			PreviousState: string(terminal.State),
			CurrentState:  string(terminal.State),
			Updated:       false,
			LastSyncAt:    time.Now(),
		}
	}

	ctx.JSON(http.StatusOK, sessionResult)
}

// Sync All Sessions godoc
//
//	@Summary		Synchroniser toutes les sessions avec l'API comme source de vérité
//	@Description	Synchronise l'état de toutes les sessions en utilisant l'API Terminal Trainer comme référence
//	@Tags			terminals
//	@Accept			json
//	@Produce		json
//	@Security		Bearer
//	@Success		200	{object}	dto.SyncAllSessionsResponse
//	@Failure		500	{object}	errors.APIError	"Sync error"
//	@Router			/terminals/sync-all [post]
func (tc *terminalController) SyncAllSessions(ctx *gin.Context) {
	userId := ctx.GetString("userId")
	userRoles := ctx.GetStringSlice("userRoles")
	globalSync := ctx.Param("admin")

	// Vérifier si l'utilisateur est admin
	isAdmin := access.IsAdmin(userRoles)

	var response *dto.SyncAllSessionsResponse
	var err error

	if globalSync != "" && isAdmin {
		// Admin peut synchroniser toutes les sessions de tous les utilisateurs
		err = tc.service.SyncAllActiveSessions()
		if err != nil {
			errors.Respond(ctx, http.StatusInternalServerError, fmt.Sprintf("Global sync failed: %v", err))
			return
		}

		// Pour les admins, créer une réponse générique
		response = &dto.SyncAllSessionsResponse{
			TotalSessions:   -1, // Non compté pour éviter la complexité
			SyncedSessions:  -1,
			UpdatedSessions: -1,
			ErrorCount:      0,
			Errors:          nil,
			SessionResults:  nil,
			LastSyncAt:      time.Now(),
		}
	} else {
		// Utilisateur normal synchronise seulement ses sessions
		response, err = tc.service.SyncUserSessions(userId)
		if err != nil {
			errors.Respond(ctx, http.StatusInternalServerError, fmt.Sprintf("User sync failed: %v", err))
			return
		}
	}

	ctx.JSON(http.StatusOK, response)
}

// Sync User Sessions godoc
//
//	@Summary		Synchronisation complète d'un utilisateur
//	@Description	Synchronise toutes les sessions d'un utilisateur en utilisant l'API comme source de vérité
//	@Tags			terminals
//	@Accept			json
//	@Produce		json
//	@Param			user_id	query	string	false	"User ID (admin only)"
//	@Security		Bearer
//	@Success		200	{object}	dto.SyncAllSessionsResponse
//	@Failure		403	{object}	errors.APIError	"Access denied"
//	@Failure		500	{object}	errors.APIError	"Sync error"
//	@Router			/terminals/sync-user [post]
func (tc *terminalController) SyncUserSessions(ctx *gin.Context) {
	currentUserId := ctx.GetString("userId")
	targetUserId := ctx.Query("user_id")

	// Si pas de user_id spécifié, utiliser l'utilisateur actuel
	if targetUserId == "" {
		targetUserId = currentUserId
	}

	// Vérifier les permissions si ce n'est pas l'utilisateur lui-même
	if targetUserId != currentUserId {
		userRoles := ctx.GetStringSlice("userRoles")
		isAdmin := access.IsAdmin(userRoles)

		if !isAdmin {
			errors.Respond(ctx, http.StatusForbidden, "Only administrators can sync other users' sessions")
			return
		}
	}

	// Effectuer la synchronisation complète
	response, err := tc.service.SyncUserSessions(targetUserId)
	if err != nil {
		errors.Respond(ctx, http.StatusInternalServerError, fmt.Sprintf("User sync failed: %v", err))
		return
	}

	ctx.JSON(http.StatusOK, response)
}

// Get Session Status godoc
//
//	@Summary		Obtenir le statut détaillé d'une session
//	@Description	Compare le statut local et celui de l'API Terminal Trainer avec informations étendues
//	@Tags			terminals
//	@Accept			json
//	@Produce		json
//	@Param			id	path	string	true	"Session ID"
//	@Security		Bearer
//	@Success		200	{object}	dto.ExtendedSessionStatusResponse
//	@Failure		400	{object}	errors.APIError	"Bad request"
//	@Failure		404	{object}	errors.APIError	"Session not found"
//	@Failure		500	{object}	errors.APIError	"Status check error"
//	@Router			/terminals/{id}/status [get]
func (tc *terminalController) GetSessionStatus(ctx *gin.Context) {
	sessionID := ctx.Param("id")
	userId := ctx.GetString("userId")

	// Récupérer la session locale
	terminal, err := tc.service.GetSessionInfo(sessionID)
	if err != nil {
		errors.Respond(ctx, http.StatusNotFound, "Session not found")
		return
	}

	// Vérifier les droits d'accès
	if terminal.UserID != userId {
		userRoles := ctx.GetStringSlice("userRoles")
		isAdmin := access.IsAdmin(userRoles)

		if !isAdmin {
			errors.Respond(ctx, http.StatusForbidden, "Access denied to this session")
			return
		}
	}

	// A machine in the learner's browser is not tt-backend's: its row is all
	// there is, and nothing to sync.
	if !models.SessionCapabilities(sessionID).ServerRecord {
		ctx.JSON(http.StatusOK, dto.ExtendedSessionStatusResponse{
			SessionID: sessionID, Status: string(terminal.State), ExpiresAt: terminal.ExpiresAt,
			LastChecked: time.Now(), LocalStatus: string(terminal.State), ExistsLocally: true,
		})
		return
	}

	// Récupérer TOUTES les sessions depuis l'API pour ce user
	userKey, err := tc.service.GetUserKey(terminal.UserID)
	if err != nil {
		errors.Respond(ctx, http.StatusInternalServerError, "Failed to get user API key")
		return
	}

	apiSessions, err := tc.service.GetAllSessionsFromAPI(userKey.APIKey)

	response := dto.ExtendedSessionStatusResponse{
		SessionID:       sessionID,
		Status:          string(terminal.State),
		ExpiresAt:       terminal.ExpiresAt,
		LastChecked:     time.Now(),
		LocalStatus:     string(terminal.State),
		ExistsInAPI:     false,
		ExistsLocally:   true,
		SyncRecommended: false,
	}

	if err != nil {
		response.APIStatus = "api_error"
		response.APIError = err.Error()
		response.SyncRecommended = true
	} else {
		// Chercher la session dans la réponse API
		var foundInAPI *dto.TerminalTrainerSession
		for _, apiSession := range apiSessions.Sessions {
			if apiSession.SessionID == sessionID {
				foundInAPI = &apiSession
				break
			}
		}

		if foundInAPI != nil {
			// Map SessionStatus from /sessions endpoint to terminal lifecycle state.
			// SessionStatus: 0=active, 1=expired, 2+=other. Translate to State-space
			// so the comparison below is namespace-consistent with terminal.State.
			apiStateName := models.StateDeleted
			if foundInAPI.Status == 0 {
				apiStateName = models.StateRunning
			}

			response.ExistsInAPI = true
			response.APIStatus = string(apiStateName)
			response.APIExpiresAt = time.Unix(foundInAPI.ExpiresAt, 0)
			response.SyncRecommended = terminal.State != apiStateName
			response.StatusMatch = terminal.State == apiStateName
		} else {
			response.APIStatus = "not_found"
			response.SyncRecommended = true
			response.StatusMatch = false
		}
	}

	ctx.JSON(http.StatusOK, response)
}

// Get Sync Statistics godoc
//
//	@Summary		Obtenir des statistiques de synchronisation
//	@Description	Retourne des statistiques sur les sessions et la synchronisation
//	@Tags			terminals
//	@Accept			json
//	@Produce		json
//	@Param			user_id	query	string	false	"User ID (admin only)"
//	@Security		Bearer
//	@Success		200	{object}	map[string]any
//	@Failure		403	{object}	errors.APIError	"Access denied"
//	@Failure		500	{object}	errors.APIError	"Error getting statistics"
//	@Router			/terminals/sync-stats [get]
func (tc *terminalController) GetSyncStatistics(ctx *gin.Context) {
	currentUserId := ctx.GetString("userId")
	targetUserId := ctx.Query("user_id")
	userRoles := ctx.GetStringSlice("userRoles")

	// Vérifier les permissions
	isAdmin := access.IsAdmin(userRoles)

	// Si pas admin et demande stats d'un autre user, refuser
	if targetUserId != "" && targetUserId != currentUserId && !isAdmin {
		errors.Respond(ctx, http.StatusForbidden, "Access denied")
		return
	}

	// Si pas admin, forcer à ses propres stats
	if !isAdmin {
		targetUserId = currentUserId
	}

	// Récupérer les statistiques
	stats, err := tc.service.GetRepository().GetSyncStatistics(targetUserId)
	if err != nil {
		errors.Respond(ctx, http.StatusInternalServerError, fmt.Sprintf("Failed to get statistics: %v", err))
		return
	}

	response := map[string]any{
		"user_id":      targetUserId,
		"statistics":   stats,
		"generated_at": time.Now(),
	}

	ctx.JSON(http.StatusOK, response)
}

// Get Server Metrics godoc
//
//	@Summary		Récupérer les métriques du serveur Terminal Trainer
//	@Description	Récupère les métriques de CPU, RAM et disponibilité du serveur Terminal Trainer
//	@Tags			terminals
//	@Security		Bearer
//	@Accept			json
//	@Produce		json
//	@Param			nocache	query		bool	false	"Bypass cache for real-time data"
//	@Success		200		{object}	dto.ServerMetricsResponse
//	@Failure		500		{object}	errors.APIError	"Erreur interne du serveur"
//	@Router			/terminals/metrics [get]
func (tc *terminalController) GetServerMetrics(ctx *gin.Context) {
	nocache := ctx.Query("nocache") == "true" || ctx.Query("nocache") == "1"
	backend := ctx.Query("backend")

	metrics, err := tc.service.GetServerMetrics(nocache, backend)
	if err != nil {
		utils.Debug("GetServerMetrics failed: %v", err)
		errors.Respond(ctx, http.StatusInternalServerError, "Failed to get server metrics")
		return
	}

	ctx.JSON(http.StatusOK, metrics)
}

// Bulk Create Terminals For Group godoc
//
//	@Summary		Créer des terminaux pour tous les membres d'un groupe
//	@Description	Crée des sessions de terminal pour tous les membres actifs d'un groupe en une seule requête
//	@Tags			terminals
//	@Accept			json
//	@Produce		json
//	@Param			id		path	string							true	"Group ID"
//	@Param			request	body	dto.BulkCreateTerminalsRequest	true	"Bulk creation request"
//	@Security		Bearer
//	@Success		200	{object}	dto.BulkCreateTerminalsResponse	"Bulk creation results"
//	@Failure		400	{object}	errors.APIError					"Bad request"
//	@Failure		403	{object}	errors.APIError					"Access denied"
//	@Failure		404	{object}	errors.APIError					"Group not found"
//	@Failure		500	{object}	errors.APIError					"Internal server error"
//	@Router			/class-groups/{id}/bulk-create-terminals [post]
func (tc *terminalController) BulkCreateTerminalsForGroup(ctx *gin.Context) {
	groupID := ctx.Param("id")
	requestingUserID := ctx.GetString("userId")

	// Dunning gate (MANDATORY on every new session-creation route): bulk terminal
	// creation is a new-session-creation path.
	if tc.gatePastDueBeyondGrace(ctx) {
		return
	}

	var request dto.BulkCreateTerminalsRequest
	if err := ctx.ShouldBindJSON(&request); err != nil {
		errors.Respond(ctx, http.StatusBadRequest, fmt.Sprintf("Invalid request: %v", err))
		return
	}
	// InstanceType names the distribution here (see the composer).
	if paymentMiddleware.GateServerMachines(ctx, request.InstanceType) {
		return
	}

	// Get subscription plan from middleware context
	planInterface, exists := ctx.Get("subscription_plan")
	if !exists {
		errors.Respond(ctx, http.StatusForbidden, "Active subscription required to bulk create terminals")
		return
	}

	// Get user roles for system admin check
	userRoles := ctx.GetStringSlice("userRoles")

	// Call service to create terminals
	response, err := tc.service.BulkCreateTerminalsForGroup(groupID, requestingUserID, userRoles, request, planInterface)
	if err != nil {
		// Determine appropriate status code based on error
		statusCode := http.StatusInternalServerError
		if stderrors.Is(err, services.ErrBulkInsufficientRAM) {
			statusCode = http.StatusServiceUnavailable
		} else if err.Error() == "group not found" {
			statusCode = http.StatusNotFound
		} else if err.Error() == "only group owner or admin can create bulk terminals" {
			statusCode = http.StatusForbidden
		} else if len(err.Error()) >= len("invalid group ID") && err.Error()[:len("invalid group ID")] == "invalid group ID" {
			statusCode = http.StatusBadRequest
		}

		errors.Respond(ctx, statusCode, err.Error())
		return
	}

	ctx.JSON(http.StatusOK, response)
}

// GetEnumStatus returns the current status of the enum service (admin only)
func (tc *terminalController) GetEnumStatus(ctx *gin.Context) {
	enumService := tc.service.GetEnumService()
	status := enumService.GetStatus()

	ctx.JSON(http.StatusOK, status)
}

// RefreshEnums forces a refresh of enums from the Terminal Trainer API (admin only)
func (tc *terminalController) RefreshEnums(ctx *gin.Context) {
	enumService := tc.service.GetEnumService()

	err := enumService.RefreshEnums()
	if err != nil {
		errors.Respond(ctx, http.StatusInternalServerError, fmt.Sprintf("Failed to refresh enums: %v", err))
		return
	}

	// Return updated status
	status := enumService.GetStatus()
	ctx.JSON(http.StatusOK, status)
}

// Get Backends godoc
//
//	@Summary		Get available backends
//	@Description	Returns available Terminal Trainer backends, optionally filtered by organization
//	@Tags			terminals
//	@Security		Bearer
//	@Accept			json
//	@Produce		json
//	@Param			organization_id	query		string	false	"Organization ID to filter backends"
//	@Success		200				{array}		dto.BackendInfo
//	@Failure		400				{object}	errors.APIError	"Bad request"
//	@Failure		500				{object}	errors.APIError	"Internal server error"
//	@Router			/terminals/backends [get]
func (tc *terminalController) GetBackends(ctx *gin.Context) {
	organizationID := ctx.Query("organization_id")

	var backends []dto.BackendInfo
	var err error

	if organizationID != "" {
		orgUUID, parseErr := uuid.Parse(organizationID)
		if parseErr != nil {
			errors.Respond(ctx, http.StatusBadRequest, "Invalid organization_id")
			return
		}
		// Use plan-aware backend filtering (org config > plan config > system default)
		userID := ctx.GetString("userId")
		backends, err = tc.service.GetBackendsForContext(orgUUID, userID)
	} else {
		// Unfiltered backend list requires admin role
		userRoles := ctx.GetStringSlice("userRoles")
		isAdmin := access.IsAdmin(userRoles)
		if !isAdmin {
			errors.Respond(ctx, http.StatusForbidden, "Admin access required to list all backends. Use ?organization_id= to filter.")
			return
		}
		backends, err = tc.service.GetBackends()
	}

	if err != nil {
		utils.Debug("GetBackends failed: %v", err)
		errors.Respond(ctx, http.StatusInternalServerError, "Failed to get backends")
		return
	}

	ctx.JSON(http.StatusOK, backends)
}

// Set Default Backend godoc
//
//	@Summary		Set system default backend
//	@Description	Sets the system-wide default backend (admin only)
//	@Tags			terminals
//	@Security		Bearer
//	@Accept			json
//	@Produce		json
//	@Param			backendId	path		string	true	"Backend ID"
//	@Success		200			{object}	dto.BackendInfo
//	@Failure		400			{object}	errors.APIError	"Backend is offline"
//	@Failure		403			{object}	errors.APIError	"Admin access required"
//	@Failure		404			{object}	errors.APIError	"Backend not found"
//	@Failure		500			{object}	errors.APIError	"Internal server error"
//	@Router			/terminals/backends/{backendId}/set-default [patch]
func (tc *terminalController) SetDefaultBackend(ctx *gin.Context) {
	userRoles := ctx.GetStringSlice("userRoles")
	isAdmin := access.IsAdmin(userRoles)
	if !isAdmin {
		errors.Respond(ctx, http.StatusForbidden, "Admin access required")
		return
	}

	backendID := ctx.Param("backendId")
	backend, err := tc.service.SetSystemDefaultBackend(backendID)
	if err != nil {
		if strings.Contains(err.Error(), "not found") {
			errors.Respond(ctx, http.StatusNotFound, err.Error())
			return
		}
		if strings.Contains(err.Error(), "offline") {
			errors.Respond(ctx, http.StatusBadRequest, err.Error())
			return
		}
		errors.Respond(ctx, http.StatusInternalServerError, err.Error())
		return
	}

	ctx.JSON(http.StatusOK, backend)
}

// Get Access Status godoc
//
//	@Summary		Check console accessibility
//	@Description	Check if a terminal session is accessible for console operations
//	@Tags			terminals
//	@Accept			json
//	@Produce		json
//	@Param			id	path	string	true	"Terminal ID"
//	@Security		Bearer
//	@Success		200	{object}	map[string]any	"Access status information"
//	@Failure		400	{object}	errors.APIError	"Bad request"
//	@Failure		404	{object}	errors.APIError	"Terminal not found"
//	@Failure		500	{object}	errors.APIError	"Internal server error"
//	@Router			/terminals/{id}/access-status [get]
func (tc *terminalController) GetAccessStatus(ctx *gin.Context) {
	sessionID := ctx.Param("id")
	userId := ctx.GetString("userId")

	// Check if user has access
	hasAccess, err := tc.service.HasTerminalAccess(sessionID, userId)
	if err != nil {
		if err.Error() == "terminal not found" {
			errors.Respond(ctx, http.StatusNotFound, "Terminal not found")
			return
		}
		errors.Respond(ctx, http.StatusInternalServerError, fmt.Sprintf("Failed to check access: %v", err))
		return
	}

	// Validate session state with API verification
	// If API call fails, fall back to local validation
	isValid, reason, validationErr := tc.service.ValidateSessionAccess(sessionID, true)
	if validationErr != nil {
		// API unavailable, try local validation
		isValid, reason, _ = tc.service.ValidateSessionAccess(sessionID, false)
	}

	// Determine denial reason
	var denialReason string
	if !hasAccess {
		denialReason = "no_permission"
	} else if !isValid {
		denialReason = reason
	}

	response := gin.H{
		"session_id":         sessionID,
		"has_permission":     hasAccess,
		"can_access_console": isValid && hasAccess,
		"session_status":     reason,
	}

	if denialReason != "" {
		response["denial_reason"] = denialReason
	}

	if validationErr != nil {
		response["validation_warning"] = validationErr.Error()
	}

	ctx.JSON(http.StatusOK, response)
}

// isSessionOwnerOrAdmin checks whether the current user owns the session, is an admin,
// or is an owner/manager of the organization associated with the terminal session.
func (tc *terminalController) isSessionOwnerOrAdmin(ctx *gin.Context, terminal *models.Terminal) bool {
	userId := ctx.GetString("userId")
	userRoles := ctx.GetStringSlice("userRoles")
	isAdmin := access.IsAdmin(userRoles)
	return tc.service.IsUserAuthorizedForSession(userId, terminal, isAdmin)
}

// GetSessionHistory returns command history for a terminal session
//
//	@Summary		Get command history for a terminal session
//	@Description	Retrieves the command history recorded during a terminal session. Works for active, stopped, and expired sessions.
//	@Tags			terminal
//	@Accept			json
//	@Produce		json
//	@Param			id		path	string	true	"Terminal session ID"
//	@Param			since	query	integer	false	"Unix timestamp to filter commands since"
//	@Param			format	query	string	false	"Response format: json or csv"
//	@Param			limit	query	integer	false	"Maximum number of commands to return"
//	@Param			offset	query	integer	false	"Number of commands to skip"
//	@Security		BearerAuth
//	@Success		200	{object}	dto.CommandHistoryResponse
//	@Failure		403	{object}	errors.APIError	"Access denied"
//	@Failure		404	{object}	errors.APIError	"Session not found"
//	@Failure		500	{object}	errors.APIError	"Internal server error"
//	@Router			/terminals/{id}/history [get]
func (tc *terminalController) GetSessionHistory(ctx *gin.Context) {
	sessionID := ctx.Param("id")

	// Command history is accessible to the session owner, an admin, or a manager of
	// the owner's class in the session's organization (HasTerminalAccess).
	terminal, err := tc.service.GetSessionInfo(sessionID)
	if err != nil {
		errors.Respond(ctx, http.StatusNotFound, "Session not found")
		return
	}
	if !tc.isSessionOwnerOrAdmin(ctx, terminal) {
		// Check if the user has access as a manager of the owner's class
		userId := ctx.GetString("userId")
		hasAccess, accessErr := tc.service.HasTerminalAccess(sessionID, userId)
		if accessErr != nil || !hasAccess {
			errors.Respond(ctx, http.StatusForbidden, "Only the session owner, an admin, or a manager of the learner's class can access command history")
			return
		}
	}

	var since *int64
	if sinceStr := ctx.Query("since"); sinceStr != "" {
		if sinceVal, err := strconv.ParseInt(sinceStr, 10, 64); err == nil {
			if sinceVal < 0 {
				sinceVal = 0
			}
			since = &sinceVal
		}
	}
	format := ctx.Query("format")

	var limit, offset int
	if limitStr := ctx.Query("limit"); limitStr != "" {
		if v, err := strconv.Atoi(limitStr); err == nil && v > 0 {
			limit = v
		}
	}
	limit = services.ClampHistoryLimit(limit, format)
	if offsetStr := ctx.Query("offset"); offsetStr != "" {
		if v, err := strconv.Atoi(offsetStr); err == nil && v >= 0 {
			offset = v
		}
	}

	body, contentType, err := tc.service.GetSessionCommandHistory(sessionID, since, format, limit, offset)
	if err != nil {
		if strings.Contains(err.Error(), "not found") {
			errors.Respond(ctx, http.StatusNotFound, "Session not found")
			return
		}
		if strings.Contains(err.Error(), "returned 403") || strings.Contains(err.Error(), "Recording not enabled") {
			errors.Respond(ctx, http.StatusForbidden, "Recording not enabled for this session")
			return
		}
		if strings.Contains(err.Error(), "returned 429") || strings.Contains(err.Error(), "Rate limit") {
			errors.Respond(ctx, http.StatusTooManyRequests, "Too many requests, please try again later")
			return
		}
		utils.Debug("GetSessionHistory failed for session %s: %v", sessionID, err)
		errors.Respond(ctx, http.StatusInternalServerError, "Failed to get command history")
		return
	}

	ctx.Data(http.StatusOK, contentType, body)
}

// DeleteSessionHistory deletes command history (RGPD right to erasure)
//
//	@Summary		Delete command history for a terminal session
//	@Description	Deletes the command history for a terminal session. Supports RGPD right to erasure. Only the session owner or an admin can delete history.
//	@Tags			terminal
//	@Accept			json
//	@Produce		json
//	@Param			id	path	string	true	"Terminal session ID"
//	@Security		BearerAuth
//	@Success		200	{object}	map[string]string	"Command history deleted successfully"
//	@Failure		403	{object}	errors.APIError		"Access denied"
//	@Failure		404	{object}	errors.APIError		"Session not found"
//	@Failure		500	{object}	errors.APIError		"Internal server error"
//	@Router			/terminals/{id}/history [delete]
func (tc *terminalController) DeleteSessionHistory(ctx *gin.Context) {
	sessionID := ctx.Param("id")

	terminal, err := tc.service.GetSessionInfo(sessionID)
	if err != nil {
		errors.Respond(ctx, http.StatusNotFound, "Session not found")
		return
	}

	if !tc.isSessionOwnerOrAdmin(ctx, terminal) {
		errors.Respond(ctx, http.StatusForbidden, "Only session owner or admin can delete command history")
		return
	}

	if err := tc.service.DeleteSessionCommandHistory(sessionID); err != nil {
		utils.Debug("DeleteSessionHistory failed for session %s: %v", sessionID, err)
		errors.Respond(ctx, http.StatusInternalServerError, "Failed to delete command history")
		return
	}

	ctx.JSON(http.StatusOK, gin.H{"message": "Command history deleted successfully"})
}

// DeleteAllUserHistory deletes all command history for the current user
//
//	@Summary		Delete all user command history
//	@Description	Deletes all recorded command history across all terminal sessions for the current user
//	@Tags			terminal
//	@Accept			json
//	@Produce		json
//	@Security		BearerAuth
//	@Success		200	{object}	map[string]interface{}
//	@Failure		500	{object}	errors.APIError
//	@Router			/terminals/my-history [delete]
func (tc *terminalController) DeleteAllUserHistory(ctx *gin.Context) {
	userId := ctx.GetString("userId")

	userKey, err := tc.service.GetUserKey(userId)
	if err != nil {
		errors.Respond(ctx, http.StatusInternalServerError, "Failed to get user API key")
		return
	}

	sessionsCleared, err := tc.service.DeleteAllUserCommandHistory(userKey.APIKey)
	if err != nil {
		utils.Debug("DeleteAllUserHistory failed for user %s: %v", userId, err)
		errors.Respond(ctx, http.StatusInternalServerError, "Failed to delete command history")
		return
	}

	ctx.JSON(http.StatusOK, gin.H{
		"message":          "All command history deleted successfully",
		"sessions_cleared": sessionsCleared,
	})
}

// GetOrganizationTerminalSessions lists all terminal sessions for an organization
//
//	@Summary		Get terminal sessions for an organization
//	@Description	Lists all terminal sessions belonging to an organization. Only accessible by organization owners and managers.
//	@Tags			terminal
//	@Accept			json
//	@Produce		json
//	@Param			id	path	string	true	"Organization ID"
//	@Security		BearerAuth
//	@Success		200	{object}	map[string]interface{}
//	@Failure		403	{object}	errors.APIError	"Access denied"
//	@Failure		500	{object}	errors.APIError	"Internal server error"
//	@Router			/organizations/{id}/terminal-sessions [get]
func (tc *terminalController) GetOrganizationTerminalSessions(ctx *gin.Context) {
	orgIDStr := ctx.Param("id")
	orgID, err := uuid.Parse(orgIDStr)
	if err != nil {
		errors.Respond(ctx, http.StatusBadRequest, "Invalid organization ID")
		return
	}

	// Check if user is org owner/manager or admin
	userId := ctx.GetString("userId")
	userRoles := ctx.GetStringSlice("userRoles")
	isAdmin := access.IsAdmin(userRoles)
	if !tc.service.IsUserOrgManagerOrAdmin(userId, orgID, isAdmin) {
		errors.Respond(ctx, http.StatusForbidden, "Only organization owners, managers, or admins can access this resource")
		return
	}

	sessions, err := tc.service.GetOrganizationTerminalSessions(orgID)
	if err != nil {
		errors.Respond(ctx, http.StatusInternalServerError, "Failed to get organization sessions")
		return
	}

	if sessions == nil {
		empty := make([]models.Terminal, 0)
		sessions = &empty
	}

	ctx.JSON(http.StatusOK, gin.H{
		"sessions": withLabTitles(tc.db, *sessions),
		"count":    len(*sessions),
	})
}

// labTitledTerminal is a terminal row as the organization's list sends it,
// with the title of the lab a machine of a lab run plays.
type labTitledTerminal struct {
	models.Terminal
	LabTitle string `json:"lab_title,omitempty"`
}

// withLabTitles gives each terminal the title of its lab run's lab
// (models.LabRunTitles), "" for a session of no lab run.
func withLabTitles(db *gorm.DB, terminals []models.Terminal) []labTitledTerminal {
	titles, err := models.LabRunTitles(db, terminals)
	if err != nil {
		slog.Warn("could not read the titles of the lab runs listed", "err", err)
	}
	titled := make([]labTitledTerminal, 0, len(terminals))
	for _, terminal := range terminals {
		titled = append(titled, labTitledTerminal{Terminal: terminal, LabTitle: titles[terminal.LabRunID]})
	}
	return titled
}

// GetOrgTerminalUsage returns org-wide active terminal usage for managers/owners.
//
//	@Summary		Get org-wide terminal usage
//	@Description	Returns the org's active terminal count, plan limits, and a per-user breakdown. Only accessible by organization managers, owners, or platform admins.
//	@Tags			terminal
//	@Accept			json
//	@Produce		json
//	@Param			id	path	string	true	"Organization ID"
//	@Security		BearerAuth
//	@Success		200	{object}	dto.OrgTerminalUsageResponse
//	@Failure		400	{object}	errors.APIError	"Invalid organization ID"
//	@Failure		403	{object}	errors.APIError	"Access denied"
//	@Failure		500	{object}	errors.APIError	"Internal server error"
//	@Router			/organizations/{id}/terminal-usage [get]
func (tc *terminalController) GetOrgTerminalUsage(ctx *gin.Context) {
	orgIDStr := ctx.Param("id")
	orgID, err := uuid.Parse(orgIDStr)
	if err != nil {
		errors.Respond(ctx, http.StatusBadRequest, "Invalid organization ID")
		return
	}

	userID := ctx.GetString("userId")
	userRoles := ctx.GetStringSlice("userRoles")
	isAdmin := access.IsAdmin(userRoles)
	if !tc.service.IsUserOrgManagerOrAdmin(userID, orgID, isAdmin) {
		errors.Respond(ctx, http.StatusForbidden, "Only organization owners, managers, or admins can access this resource")
		return
	}

	usage, err := tc.service.GetOrgTerminalUsage(orgID)
	if err != nil {
		errors.Respond(ctx, http.StatusInternalServerError, "Failed to get organization terminal usage")
		return
	}

	ctx.JSON(http.StatusOK, usage)
}

// GetOrgDiskQuota tells a teacher how much of the organization's extra-disk
// quota its runs hold now, by the reading a launch is judged on
// (models.ExtraDiskUsage). Layer 2 lets teachers and above through.
//
//	@Summary		Get the organization's extra-disk quota and use
//	@Description	GB of extra disks (machine templates' disks) the organization's runs may hold at once, and hold now. Teachers, managers, owners and platform admins.
//	@Tags			terminal
//	@Produce		json
//	@Param			id	path	string	true	"Organization ID"
//	@Security		BearerAuth
//	@Success		200	{object}	dto.OrgDiskQuotaResponse
//	@Failure		400	{object}	errors.APIError	"Invalid organization ID"
//	@Failure		403	{object}	errors.APIError	"Access denied"
//	@Failure		500	{object}	errors.APIError	"Internal server error"
//	@Router			/organizations/{id}/disk-quota [get]
func (tc *terminalController) GetOrgDiskQuota(ctx *gin.Context) {
	orgID, err := uuid.Parse(ctx.Param("id"))
	if err != nil {
		errors.Respond(ctx, http.StatusBadRequest, "Invalid organization ID")
		return
	}
	quotaGB, usedGB, err := models.ExtraDiskUsage(tc.db, ctx.GetString("userId"), &orgID)
	if err != nil {
		errors.Respond(ctx, http.StatusInternalServerError, "Failed to read the organization's disk quota")
		return
	}
	ctx.JSON(http.StatusOK, dto.OrgDiskQuotaResponse{DiskQuotaGB: quotaGB, DiskUsedGB: usedGB})
}

// GetOrgUsageExport streams the org's terminal usage over a billing window as a
// CSV, one row per session, so managers can re-invoice consumption (e.g. to an
// OPCO). Only organization managers, owners, or platform admins may export.
//
// duration_hours is the ALLOCATED window (expires_at - created_at), NOT
// wall-clock-consumed time: the Terminal model keeps no stop timestamp
// (finished sessions become deleted tombstones), so the provisioned span is the
// only server-derivable factual bound. group and cost columns are deliberately
// absent — the Terminal row carries no group dimension and there is no
// per-session price model, so either would be fabricated data.
//
//	@Summary		Export org terminal usage as CSV
//	@Description	Streams one CSV row per terminal session the organization's budget paid for in the [from, to] window (to inclusive). Only accessible by organization managers, owners, or platform admins.
//	@Tags			terminal
//	@Produce		text/csv
//	@Param			id		path	string	true	"Organization ID"
//	@Param			from	query	string	true	"Start date (inclusive), YYYY-MM-DD"
//	@Param			to		query	string	true	"End date (inclusive), YYYY-MM-DD"
//	@Security		BearerAuth
//	@Success		200	{string}	string	"CSV file"
//	@Failure		400	{object}	errors.APIError	"Invalid organization ID or missing/unparseable from/to"
//	@Failure		403	{object}	errors.APIError	"Access denied"
//	@Failure		500	{object}	errors.APIError	"Internal server error"
//	@Router			/organizations/{id}/usage-export [get]
func (tc *terminalController) GetOrgUsageExport(ctx *gin.Context) {
	orgID, err := uuid.Parse(ctx.Param("id"))
	if err != nil {
		errors.Respond(ctx, http.StatusBadRequest, "Invalid organization ID")
		return
	}

	userID := ctx.GetString("userId")
	isAdmin := access.IsAdmin(ctx.GetStringSlice("userRoles"))
	if !tc.service.IsUserOrgManagerOrAdmin(userID, orgID, isAdmin) {
		errors.Respond(ctx, http.StatusForbidden, "Only organization owners, managers, or admins can access this resource")
		return
	}

	// from/to are REQUIRED — an OPCO export always names its billing window, so
	// there is no default period. `to` is inclusive of the whole day, so the
	// query upper bound is to+1day (exclusive) to catch sessions started at any
	// time on the `to` date.
	const dayLayout = "2006-01-02"
	fromStr := ctx.Query("from")
	toStr := ctx.Query("to")
	from, err := time.Parse(dayLayout, fromStr)
	if err != nil {
		errors.Respond(ctx, http.StatusBadRequest, "Invalid or missing 'from' date (expected YYYY-MM-DD)")
		return
	}
	to, err := time.Parse(dayLayout, toStr)
	if err != nil {
		errors.Respond(ctx, http.StatusBadRequest, "Invalid or missing 'to' date (expected YYYY-MM-DD)")
		return
	}
	toExclusive := to.AddDate(0, 0, 1)

	// Scope by the row's organization_id (direct billing attribution — the
	// budget the session actually consumed), which deliberately differs from
	// GetOrgTerminalUsage's organization_members join: a member who has since
	// left the org still consumed its budget during the period.
	terminals, err := tc.service.GetRepository().GetTerminalSessionsForOrgUsageExport(orgID, from, toExclusive)
	if err != nil {
		errors.Respond(ctx, http.StatusInternalServerError, "Failed to export organization usage")
		return
	}

	// Resolve member_email once per distinct user (the Casdoor SDK has no bulk
	// endpoint) via the same swappable seam GetOrgTerminalUsage uses. Graceful
	// degradation: an empty email on lookup failure, never a hard error —
	// member_id (always present) stays the stable identifier.
	emailByUser := make(map[string]string)
	emailFor := func(userID string) string {
		if email, resolved := emailByUser[userID]; resolved {
			return email
		}
		email := ""
		if user, lookupErr := services.LookupCasdoorUserForOrgUsage(userID); lookupErr == nil && user != nil {
			email = user.Email
		}
		emailByUser[userID] = email
		return email
	}

	filename := fmt.Sprintf("org-usage-export_%s_%s.csv", fromStr, toStr)
	ctx.Header("Content-Type", "text/csv; charset=utf-8")
	ctx.Header("Content-Disposition", "attachment; filename=\""+filename+"\"")
	ctx.Status(http.StatusOK)

	w := csv.NewWriter(ctx.Writer)
	defer w.Flush()
	// duration_hours = expires_at - created_at, the ALLOCATED window (see the
	// method doc for why this is not wall-clock-consumed time).
	_ = w.Write([]string{
		"member_id", "member_email", "session_id", "machine_size",
		"cpu_millicores", "memory_mb", "started_at", "expires_at", "duration_hours",
	})
	for _, t := range *terminals {
		durationHours := t.ExpiresAt.Sub(t.CreatedAt).Hours()
		_ = w.Write([]string{
			t.UserID,
			emailFor(t.UserID),
			t.SessionID,
			t.MachineSize,
			strconv.Itoa(t.SizeCPU),
			strconv.Itoa(t.SizeMemoryMB),
			t.CreatedAt.Format(time.RFC3339),
			t.ExpiresAt.Format(time.RFC3339),
			strconv.FormatFloat(durationHours, 'f', 2, 64),
		})
	}
}

// MyTerminalUsage returns the calling user's live budget snapshot.
//
//	@Summary		Get current user's terminal usage snapshot
//	@Description	Returns the live budget snapshot powering the dashboard "Utilisation Actuelle" panel: plan envelope (limits + source), used CPU/RAM, and the list of sessions occupying the budget. Optionally scoped to an organization via ?organization_id=<uuid>.
//	@Tags			terminal
//	@Accept			json
//	@Produce		json
//	@Param			organization_id	query	string	false	"Optional organization ID to scope the snapshot to an org plan + org-aggregated usage"
//	@Security		BearerAuth
//	@Success		200	{object}	dto.MyTerminalUsageResponse
//	@Failure		401	{object}	errors.APIError	"Unauthorized"
//	@Failure		500	{object}	errors.APIError	"Internal server error"
//	@Router			/terminals/my-usage [get]
func (tc *terminalController) MyTerminalUsage(ctx *gin.Context) {
	userID := ctx.GetString("userId")
	if userID == "" {
		errors.Respond(ctx, http.StatusUnauthorized, "Unauthorized")
		return
	}

	// Org context is set by InjectOrgContext middleware when ?organization_id
	// is present. Passed as the RESOLUTION input; GetUserTerminalUsage derives the
	// budget pool from the plan that resolves, not from this (#457).
	usage, err := tc.service.GetUserTerminalUsage(userID, paymentMiddleware.OrgContextID(ctx))
	if err != nil {
		errors.Respond(ctx, http.StatusInternalServerError, "Failed to get terminal usage")
		return
	}

	ctx.JSON(http.StatusOK, usage)
}

// GetGroupCommandHistory returns aggregated command history for all members of a group
func (tc *terminalController) GetGroupCommandHistory(ctx *gin.Context) {
	groupID := ctx.Param("id")
	userID := ctx.GetString("userId")

	// Parse query params
	var since *int64
	if sinceStr := ctx.Query("since"); sinceStr != "" {
		if sinceVal, err := strconv.ParseInt(sinceStr, 10, 64); err == nil {
			if sinceVal < 0 {
				sinceVal = 0
			}
			since = &sinceVal
		}
	}
	format := ctx.Query("format")

	limit := 0 // 0 means "use default" — ClampHistoryLimit handles defaulting
	if limitStr := ctx.Query("limit"); limitStr != "" {
		if v, err := strconv.Atoi(limitStr); err == nil && v > 0 {
			limit = v
		}
	}
	limit = services.ClampHistoryLimit(limit, format)

	offset := 0
	if offsetStr := ctx.Query("offset"); offsetStr != "" {
		if v, err := strconv.Atoi(offsetStr); err == nil && v >= 0 {
			offset = v
		}
	}

	includeStopped := ctx.Query("include_stopped") == "true"
	search := ctx.Query("search")

	body, contentType, err := tc.service.GetGroupCommandHistory(groupID, userID, since, format, limit, offset, includeStopped, search)
	if err != nil {
		if strings.Contains(err.Error(), "not found") {
			errors.Respond(ctx, http.StatusNotFound, "Group not found")
			return
		}
		if strings.Contains(err.Error(), "unauthorized") || strings.Contains(err.Error(), "returned 403") || strings.Contains(err.Error(), "Recording not enabled") {
			errors.Respond(ctx, http.StatusForbidden, err.Error())
			return
		}
		if strings.Contains(err.Error(), "returned 429") || strings.Contains(err.Error(), "Rate limit") {
			errors.Respond(ctx, http.StatusTooManyRequests, "Too many requests, please try again later")
			return
		}
		utils.Debug("GetGroupCommandHistory failed: %v", err)
		errors.Respond(ctx, http.StatusInternalServerError, "Failed to get group command history")
		return
	}

	// For CSV, add Content-Disposition header
	if format == "csv" {
		ctx.Header("Content-Disposition", `attachment; filename="group-history.csv"`)
	}

	ctx.Data(http.StatusOK, contentType, body)
}

// GetGroupCommandHistoryStats returns aggregate command history statistics for all members of a group
func (tc *terminalController) GetGroupCommandHistoryStats(ctx *gin.Context) {
	groupID := ctx.Param("id")
	userID := ctx.GetString("userId")
	includeStopped := ctx.Query("include_stopped") == "true"

	body, contentType, err := tc.service.GetGroupCommandHistoryStats(groupID, userID, includeStopped)
	if err != nil {
		if strings.Contains(err.Error(), "not found") {
			errors.Respond(ctx, http.StatusNotFound, "Group not found")
			return
		}
		if strings.Contains(err.Error(), "unauthorized") || strings.Contains(err.Error(), "returned 403") || strings.Contains(err.Error(), "Recording not enabled") {
			errors.Respond(ctx, http.StatusForbidden, err.Error())
			return
		}
		if strings.Contains(err.Error(), "returned 429") || strings.Contains(err.Error(), "Rate limit") {
			errors.Respond(ctx, http.StatusTooManyRequests, "Too many requests, please try again later")
			return
		}
		utils.Debug("GetGroupCommandHistoryStats failed: %v", err)
		errors.Respond(ctx, http.StatusInternalServerError, "Failed to get group command history stats")
		return
	}

	ctx.Data(http.StatusOK, contentType, body)
}

// GetConsentStatus returns whether the current user's recording consent is handled
// at the organization or group level (i.e., enrollment contract covers it).
func (tc *terminalController) GetConsentStatus(ctx *gin.Context) {
	userID := ctx.GetString("userId")

	consentHandled, source, err := tc.service.GetUserConsentStatus(userID)
	if err != nil {
		ctx.JSON(http.StatusInternalServerError, gin.H{
			"error": "Failed to check consent status",
		})
		return
	}

	ctx.JSON(http.StatusOK, gin.H{
		"consent_handled": consentHandled,
		"source":          source,
	})
}

// GetDistributions godoc
//
//	@Summary		List available distributions
//	@Description	Returns the list of distributions from the terminal backend
//	@Tags			terminals
//	@Produce		json
//	@Param			backend	query		string	false	"Backend ID"
//	@Security		Bearer
//	@Success		200	{array}		dto.TTDistribution
//	@Failure		500	{object}	errors.APIError	"Internal server error"
//	@Router			/terminals/distributions [get]
func (tc *terminalController) GetDistributions(ctx *gin.Context) {
	backend := ctx.Query("backend")
	distributions, err := tc.service.GetOfferedDistributions(backend)
	if err != nil {
		errors.Respond(ctx, http.StatusInternalServerError, fmt.Sprintf("Failed to get distributions: %v", err))
		return
	}
	ctx.JSON(http.StatusOK, distributions)
}

// GetCatalogSizes godoc
//
//	@Summary		List available resource sizes
//	@Description	Returns the catalog of resource sizes from the terminal backend
//	@Tags			terminals
//	@Produce		json
//	@Security		Bearer
//	@Success		200	{array}		dto.TTSize
//	@Failure		500	{object}	errors.APIError	"Internal server error"
//	@Router			/terminals/catalog-sizes [get]
func (tc *terminalController) GetCatalogSizes(ctx *gin.Context) {
	sizes, err := tc.service.GetCatalogSizes()
	if err != nil {
		errors.Respond(ctx, http.StatusInternalServerError, fmt.Sprintf("Failed to get catalog sizes: %v", err))
		return
	}
	ctx.JSON(http.StatusOK, sizes)
}

// GetSizes godoc
//
//	@Summary		List available machine sizes catalog
//	@Description	Returns the catalog of resource sizes (CPU/RAM/disk tiers). Member-accessible for scenario editing UI. Backed by the same 60s service-layer cache as the admin catalog endpoint.
//	@Tags			terminals
//	@Produce		json
//	@Security		Bearer
//	@Success		200	{array}		dto.TTSize
//	@Failure		500	{object}	errors.APIError	"Internal server error"
//	@Router			/terminals/sizes [get]
func (tc *terminalController) GetSizes(ctx *gin.Context) {
	sizes, err := tc.service.GetCatalogSizes()
	if err != nil {
		errors.Respond(ctx, http.StatusInternalServerError, fmt.Sprintf("Failed to get sizes catalog: %v", err))
		return
	}
	ctx.JSON(http.StatusOK, sizes)
}

// GetCatalogFeatures godoc
//
//	@Summary		List available feature options
//	@Description	Returns the catalog of available features from the terminal backend
//	@Tags			terminals
//	@Produce		json
//	@Security		Bearer
//	@Success		200	{array}		dto.TTFeature
//	@Failure		500	{object}	errors.APIError	"Internal server error"
//	@Router			/terminals/catalog-features [get]
func (tc *terminalController) GetCatalogFeatures(ctx *gin.Context) {
	features, err := tc.service.GetCatalogFeatures()
	if err != nil {
		errors.Respond(ctx, http.StatusInternalServerError, fmt.Sprintf("Failed to get catalog features: %v", err))
		return
	}
	ctx.JSON(http.StatusOK, features)
}

// GetSessionOptions godoc
//
//	@Summary		Get session composition options
//	@Description	Returns sizes and features allowed by the user's plan for a given distribution
//	@Tags			terminals
//	@Produce		json
//	@Param			distribution	query		string	true	"Distribution name or prefix"
//	@Param			backend			query		string	false	"Backend ID"
//	@Security		Bearer
//	@Success		200	{object}	dto.SessionOptionsResponse
//	@Failure		400	{object}	errors.APIError	"Missing distribution"
//	@Failure		500	{object}	errors.APIError	"Internal server error"
//	@Router			/terminals/session-options [get]
func (tc *terminalController) GetSessionOptions(ctx *gin.Context) {
	distribution := ctx.Query("distribution")
	if distribution == "" {
		errors.Respond(ctx, http.StatusBadRequest, "distribution query parameter is required")
		return
	}

	backend := ctx.Query("backend")

	planInterface, exists := ctx.Get("subscription_plan")
	if !exists {
		errors.Respond(ctx, http.StatusInternalServerError, "Subscription plan not found in context")
		return
	}

	plan, ok := planInterface.(*paymentModels.SubscriptionPlan)
	if !ok {
		errors.Respond(ctx, http.StatusInternalServerError, "Invalid subscription plan type")
		return
	}

	options, err := tc.service.GetSessionOptions(plan, distribution, backend)
	if err != nil {
		errors.Respond(ctx, http.StatusInternalServerError, fmt.Sprintf("Failed to get session options: %v", err))
		return
	}

	// Budget enrichment (MR-CORE-6). Stamps the per-size RemainingCount +
	// top-level Quota block. Mutates options in place; controller stays a thin
	// shell.
	//
	// The pool comes from the plan InjectEffectivePlan already resolved, not from
	// the request's org context. Those differ whenever the request omits
	// organization_id while the user's plan comes from an organization, and using
	// the request's would show a personal budget for a shared pool the gate then
	// charges collectively (#457).
	userID := ctx.GetString("userId")
	tc.service.EnrichSessionOptionsBudget(options, plan, userID)
	if !plan.GivesServerMachineFor(distribution) {
		options = services.NeedingPaidPlan(options)
	}

	ctx.JSON(http.StatusOK, options)
}

// StartComposedSession godoc
//
//	@Summary		Start a composed terminal session
//	@Description	Starts a terminal session with specific distribution, size, and features
//	@Tags			terminals
//	@Accept			json
//	@Produce		json
//	@Param			session	body	dto.CreateComposedSessionInput	true	"Composed session input"
//	@Security		Bearer
//	@Success		200	{object}	dto.TerminalSessionResponse
//	@Failure		400	{object}	errors.APIError	"Bad request"
//	@Failure		403	{object}	errors.APIError	"Access denied"
//	@Failure		422	{object}	map[string]interface{}	"reason needs_paid_plan: the plan gives no machine on the servers"
//	@Failure		500	{object}	errors.APIError	"Terminal trainer error"
//	@Router			/terminals/start-composed-session [post]
//
// gatePastDueBeyondGrace delegates to the shared dunning gate — the logic
// moved to paymentMiddleware.GatePastDueBeyondGrace so the scenario
// launch/preview routes enforce the exact same rule (it living here as a
// private method is how they shipped without it).
func (tc *terminalController) gatePastDueBeyondGrace(ctx *gin.Context) bool {
	return paymentMiddleware.GatePastDueBeyondGrace(ctx)
}

// sameOrganization compares two organization IDs as written by clients.
func sameOrganization(a, b string) bool {
	return strings.EqualFold(strings.TrimSpace(a), strings.TrimSpace(b))
}

func (tc *terminalController) StartComposedSession(ctx *gin.Context) {
	userID := ctx.GetString("userId")

	// Dunning gate (MANDATORY on every new session-creation route): block new
	// sessions for a past_due sub beyond its grace window.
	if tc.gatePastDueBeyondGrace(ctx) {
		return
	}

	var input dto.CreateComposedSessionInput
	if err := ctx.ShouldBindBodyWith(&input, binding.JSON); err != nil {
		errors.Respond(ctx, http.StatusBadRequest, err.Error())
		return
	}
	if paymentMiddleware.GateServerMachines(ctx, input.Distribution) {
		return
	}

	// The plan chain resolved the organization (query string first, then
	// body): the session runs in that same organization, so its blocks and
	// its plan apply together.
	if orgCtx := ctx.GetString("org_context_id"); orgCtx != "" {
		if input.OrganizationID != "" && !sameOrganization(input.OrganizationID, orgCtx) {
			errors.Respond(ctx, http.StatusBadRequest, "Organization mismatch between the query and the body")
			return
		}
		input.OrganizationID = orgCtx
	}

	planInterface, exists := ctx.Get("subscription_plan")
	if !exists {
		errors.Respond(ctx, http.StatusInternalServerError, "Subscription plan not found in context")
		return
	}

	sessionResponse, err := tc.service.StartComposedSession(userID, input, planInterface)
	if err != nil {
		// Structured budget rejection — shared writer (see
		// httperrors.WriteBudgetRejection) so terminal create and scenario
		// launch/preview answer the identical 403 shape.
		if httperrors.WriteSessionStartBlocked(ctx, err) {
			return
		}
		if httperrors.WriteBudgetRejection(ctx, err, userID) {
			return
		}
		if httperrors.WriteHostUnavailable(ctx, err) {
			return
		}

		errMsg := err.Error()
		statusCode := http.StatusInternalServerError

		// Plan limit / authorization errors → 403
		if httperrors.IsPlanRefusal(err) {
			statusCode = http.StatusForbidden
			// Validation / input errors → 400
		} else if strings.Contains(errMsg, "invalid") || strings.Contains(errMsg, "missing") || strings.Contains(errMsg, "not found") || strings.Contains(errMsg, "required") {
			statusCode = http.StatusBadRequest
		}

		errors.Respond(ctx, statusCode, errMsg)
		return
	}

	ctx.JSON(http.StatusOK, sessionResponse)
}

// CapacityCheck godoc
//
//	@Summary		Check whether a session of the given size can be launched right now
//	@Description	Answers for the host a launch would land on: the allowed, connected host with the most free RAM, or the requested backend. Nothing is provisioned. Frontend uses this as its single source of truth for the launch indicator.
//	@Tags			terminals
//	@Produce		json
//	@Param			distribution	query		string	false	"Distribution name or prefix"
//	@Param			size			query		string	false	"Machine size key (XS/S/M/L/XL)"
//	@Param			backend			query		string	false	"Backend the launch will request; omitted, any allowed backend"
//	@Param			organization_id	query		string	false	"Organization the launch is made in"
//	@Security		Bearer
//	@Success		200	{object}	services.CapacityResult
//	@Router			/terminals/capacity-check [get]
func (tc *terminalController) CapacityCheck(ctx *gin.Context) {
	// Always 200 because this endpoint is a query, not an action; the launch
	// itself gives the real refusal.
	planInterface, exists := ctx.Get("subscription_plan")
	if !exists {
		ctx.JSON(http.StatusOK, services.CapacityResult{
			Status: services.CapacityStatusUnknown,
			Reason: "no_plan",
		})
		return
	}
	plan, _ := planInterface.(*paymentModels.SubscriptionPlan)

	policy, err := tc.service.BackendPolicyFor(paymentMiddleware.OrgContextID(ctx), plan)
	if err != nil {
		ctx.JSON(http.StatusOK, services.CapacityResult{Status: services.CapacityStatusUnknown, Reason: "policy_unavailable"})
		return
	}
	candidates, err := policy.Candidates(ctx.Query("backend"))
	if err != nil {
		ctx.JSON(http.StatusOK, services.CapacityResult{Status: services.CapacityStatusUnknown, Reason: "backend_not_allowed"})
		return
	}

	ctx.JSON(http.StatusOK, tc.service.LaunchCapacity(candidates, ctx.Query("distribution"), plan, ctx.Query("size")))
}

