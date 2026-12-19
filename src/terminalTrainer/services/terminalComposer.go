package services

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"strings"
	"time"

	access "soli/formations/src/auth/access"
	authModels "soli/formations/src/auth/models"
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

// terminalComposer owns composed-session orchestration: it validates a
// requested distribution/size/feature combination against the caller's
// plan, runs the budget gate, resolves the backend, and persists the
// resulting Terminal row by POSTing to tt-backend's /sessions endpoint.
// It also drives group bulk-creation, which fans the same composed-session
// flow across all active members of a group.
//
// It was carved out of terminalTrainerService to shrink that god object;
// terminalTrainerService holds a *terminalComposer and delegates the
// StartComposedSession and BulkCreateTerminalsForGroup interface methods
// to it.
//
// Collaborators: catalog supplies the session-options used for validation;
// proxy owns the tt-backend HTTP layer (server metrics, console path,
// system default backend); host runs the session's machine; repository persists the local Terminal row and
// reads user keys; quotaService backs the budget gate; enumService maps
// tt-backend status codes to messages; db is read for org-level backend
// and idle-window overrides. createUserKey is the facade's CreateUserKey,
// passed as a callback so bulk creation can auto-provision keys without the
// composer duplicating the key-management concern.
type terminalComposer struct {
	proxy         *terminalProxyClient
	server        serverHost
	catalog       *terminalCatalogService
	repository    repositories.TerminalRepository
	quotaService  paymentServices.QuotaService
	enumService   TerminalTrainerEnumService
	db            *gorm.DB
	baseURL       string
	createUserKey func(userID, keyName string) error
	syncKeyBudget func(userID string) error
}

// newTerminalComposer returns a composer wired to the supplied
// collaborators. createUserKey is the facade's CreateUserKey method,
// injected so the bulk flow can auto-provision missing keys without the
// composer owning key management; syncKeyBudget, the same way, so a launch can
// repair a key whose budget fell behind the plan.
func newTerminalComposer(
	proxy *terminalProxyClient,
	catalog *terminalCatalogService,
	repository repositories.TerminalRepository,
	quotaService paymentServices.QuotaService,
	enumService TerminalTrainerEnumService,
	db *gorm.DB,
	baseURL string,
	createUserKey func(userID, keyName string) error,
	syncKeyBudget func(userID string) error,
) *terminalComposer {
	return &terminalComposer{
		proxy:         proxy,
		server:        serverHost{proxy: proxy},
		catalog:       catalog,
		repository:    repository,
		quotaService:  quotaService,
		enumService:   enumService,
		db:            db,
		baseURL:       baseURL,
		createUserKey: createUserKey,
		syncKeyBudget: syncKeyBudget,
	}
}

// ApplyNameTemplate applies template placeholders to generate terminal names.
// Supported placeholders: {group_name}, {user_email}, {user_id}, {machine_size}.
// The machineSize is always rendered uppercase (e.g. "xs" -> "XS") so admins
// get a consistent display regardless of the catalog key casing. When the
// template is empty and a machineSize is provided, it is appended to the
// default template so the size is visible in auto-generated session names.
func ApplyNameTemplate(template, groupName, userEmail, userID, machineSize string) string {
	if template == "" {
		template = "{group_name} - {user_email}"
		if machineSize != "" {
			template += " - {machine_size}"
		}
	}

	result := template
	result = strings.ReplaceAll(result, "{group_name}", groupName)
	result = strings.ReplaceAll(result, "{user_email}", userEmail)
	result = strings.ReplaceAll(result, "{user_id}", userID)
	result = strings.ReplaceAll(result, "{machine_size}", strings.ToUpper(machineSize))

	return result
}

// ErrBulkInsufficientRAM is returned by BulkCreateTerminalsForGroup when the
// allowed hosts together lack the RAM for every active group member's
// terminal. Callers should map this to HTTP 503.
var ErrBulkInsufficientRAM = errors.New("server at capacity: insufficient RAM for bulk terminal creation")

// BulkCreateTerminalsForGroup creates terminals for all members of a group
func (c *terminalComposer) BulkCreateTerminalsForGroup(
	groupID string,
	requestingUserID string,
	userRoles []string,
	request dto.BulkCreateTerminalsRequest,
	planInterface any,
) (*dto.BulkCreateTerminalsResponse, error) {
	// Parse groupID
	groupUUID, err := uuid.Parse(groupID)
	if err != nil {
		return nil, fmt.Errorf("invalid group ID: %w", err)
	}

	// Get group details
	var group groupModels.ClassGroup
	if err := c.db.Preload("Members").Where("id = ?", groupUUID).First(&group).Error; err != nil {
		return nil, fmt.Errorf("group not found: %w", err)
	}

	// Check permissions - only group owner, group admin, or system administrator can bulk create terminals
	canManage := false
	if group.OwnerUserID == requestingUserID {
		canManage, err = access.NewGormMembershipChecker(c.db).CreatorKeepsAuthority(group.OrganizationID)
		if err != nil {
			return nil, fmt.Errorf("permission check failed: %w", err)
		}
	}
	if !canManage {
		// Check if user is a system administrator
		for _, role := range userRoles {
			if authModels.IsSystemAdmin(authModels.RoleName(role)) {
				canManage = true
				break
			}
		}
		// A manager of the group, on its roster or through its organization:
		// the same rule as the route's GroupRole gate.
		if !canManage {
			managed, err := access.NewGormMembershipChecker(c.db).CheckGroupRole(group.ID.String(), requestingUserID, access.RoleManager)
			if err != nil {
				return nil, fmt.Errorf("permission check failed: %w", err)
			}
			canManage = managed
		}
	}

	if !canManage {
		return nil, fmt.Errorf("only group owner or admin can create bulk terminals")
	}

	// Filter active members only
	activeMembers := make([]groupModels.GroupMember, 0, len(group.Members))
	for _, member := range group.Members {
		if member.IsActive {
			activeMembers = append(activeMembers, member)
		}
	}

	// Resolve the machine size once: an explicit size from the request wins,
	// otherwise we fall back to the historical default of "S" so existing
	// admin tooling keeps the same behaviour.
	bulkSize := request.Size
	if bulkSize == "" {
		bulkSize = "S"
	}

	// A class's bulk start runs in the class's own organization, whatever the
	// request names: its blocks, its network cuts and its hosts apply.
	if group.OrganizationID != nil {
		request.OrganizationID = group.OrganizationID.String()
	}

	// Members blocked in this class or in the organization it runs in are
	// skipped and reported, never started.
	bulkOrgID, err := parseOrgID(request.OrganizationID)
	if err != nil {
		return nil, err
	}
	memberIDs := make([]string, 0, len(activeMembers))
	for _, member := range activeMembers {
		memberIDs = append(memberIDs, member.UserID)
	}
	sessionBlocked, err := models.BlockedInClass(c.db, memberIDs, group.ID, bulkOrgID)
	if err != nil {
		return nil, fmt.Errorf("failed to check session blocks: %w", err)
	}

	// Only the members that will be started need room on the hosts.
	toStart := len(activeMembers) - len(sessionBlocked)
	plan, _ := planInterface.(*paymentModels.SubscriptionPlan)
	if toStart > 0 && !c.bulkFits(request, plan, bulkSize, toStart) {
		utils.Warn("bulk terminal creation blocked: %d terminals of size %s do not fit on the allowed hosts", toStart, bulkSize)
		return nil, fmt.Errorf("%w: %d terminals of size %s do not fit on the allowed hosts",
			ErrBulkInsufficientRAM, toStart, bulkSize)
	}

	// Initialize response
	response := &dto.BulkCreateTerminalsResponse{
		Success:      true,
		CreatedCount: 0,
		FailedCount:  0,
		TotalMembers: len(activeMembers),
		Terminals:    make([]dto.BulkTerminalCreationResult, 0, len(activeMembers)),
		Errors:       make([]string, 0, len(activeMembers)/4),
	}

	// Get user details from Casdoor for email addresses
	userEmails := make(map[string]string) // userID -> email
	for _, member := range activeMembers {
		user, err := casdoorsdk.GetUserByUserId(member.UserID)
		if err != nil || user == nil {
			utils.Warn("failed to get user details for %s: %v", member.UserID, err)
			userEmails[member.UserID] = member.UserID // Fallback to userID
		} else {
			userEmails[member.UserID] = user.Email
		}
	}

	blocked := c.provisionMissingKeys(activeMembers, userEmails)

	// Create terminals for each member
	for _, member := range activeMembers {
		userEmail := userEmails[member.UserID]

		if blocked[member.UserID] {
			response.FailedCount++
			response.Errors = append(response.Errors, fmt.Sprintf("Failed for user %s (%s): %v", userEmail, member.UserID, authModels.ErrAccountBlocked))
			response.Terminals = append(response.Terminals, dto.BulkTerminalCreationResult{
				UserID: member.UserID, UserEmail: userEmail, Error: authModels.ErrAccountBlocked.Error(),
			})
			continue
		}
		if sessionBlocked[member.UserID] {
			response.FailedCount++
			response.Errors = append(response.Errors, fmt.Sprintf("Failed for user %s (%s): %v", userEmail, member.UserID, models.ErrSessionStartBlocked))
			response.Terminals = append(response.Terminals, dto.BulkTerminalCreationResult{
				UserID: member.UserID, UserEmail: userEmail, Error: models.ErrSessionStartBlocked.Error(),
			})
			continue
		}

		// Generate terminal name using template
		terminalName := ApplyNameTemplate(request.NameTemplate, group.DisplayName, userEmail, member.UserID, bulkSize)

		// Create composed session input for this user
		composedInput := dto.CreateComposedSessionInput{
			Distribution:     request.InstanceType, // InstanceType now maps to distribution name
			Size:             bulkSize,
			Terms:            request.Terms,
			Name:             terminalName,
			Expiry:           request.Expiry,
			Backend:          request.Backend,
			OrganizationID:   request.OrganizationID,
			RecordingEnabled: request.RecordingEnabled,
			ExternalRef:      request.ExternalRef,
			Hostname:         request.Hostname,
		}

		// Try to create terminal via composed session
		sessionResp, err := c.StartComposedSession(member.UserID, composedInput, planInterface)

		result := dto.BulkTerminalCreationResult{
			UserID:    member.UserID,
			UserEmail: userEmail,
			Name:      terminalName,
			Success:   err == nil,
		}

		if err != nil {
			result.Error = err.Error()
			response.FailedCount++
			response.Errors = append(response.Errors, fmt.Sprintf("Failed for user %s (%s): %v", userEmail, member.UserID, err))
		} else {
			result.SessionID = &sessionResp.SessionID
			// Get the terminal record to get the UUID
			terminal, terr := c.repository.GetTerminalSessionByID(sessionResp.SessionID)
			if terr == nil {
				terminalID := terminal.ID.String()
				result.TerminalID = &terminalID
			}
			response.CreatedCount++
		}

		response.Terminals = append(response.Terminals, result)
	}

	// If all failed, mark as not successful
	if response.FailedCount > 0 && response.CreatedCount == 0 {
		response.Success = false
	}

	return response, nil
}

// bulkFits is the bulk pre-flight (#170): together, the hosts the members may
// land on must take every member's session before any starts. Each launch
// checks its own host too, but reads live usage, which lags behind the
// containers this loop has just started. A policy error is left to each
// member's launch, which reports it.
func (c *terminalComposer) bulkFits(request dto.BulkCreateTerminalsRequest, plan *paymentModels.SubscriptionPlan, size string, members int) bool {
	orgID, err := parseOrgID(request.OrganizationID)
	if err != nil {
		return true
	}
	policy, err := loadBackendPolicy(c.db, c.proxy, orgID, plan)
	if err != nil {
		return true
	}
	candidates, err := policy.Candidates(request.Backend)
	if err != nil {
		return true
	}
	return HostsFit(c.proxy.currentHostLoads(candidates), plan, size, members)
}

// parseOrgID reads an optional organization ID; "" is no organization.
func parseOrgID(s string) (*uuid.UUID, error) {
	if s == "" {
		return nil, nil
	}
	parsed, err := uuid.Parse(s)
	if err != nil {
		return nil, fmt.Errorf("invalid organization_id: %w", err)
	}
	return &parsed, nil
}

// provisionMissingKeys gives every member without a terminal key a new one,
// and returns the members refused one because their account is blocked: those
// must be reported, not started.
func (c *terminalComposer) provisionMissingKeys(members []groupModels.GroupMember, userEmails map[string]string) map[string]bool {
	blocked := make(map[string]bool)
	for _, member := range members {
		if _, err := c.repository.GetUserTerminalKeyByUserID(member.UserID, true); err == nil {
			continue
		}
		createErr := c.createUserKey(member.UserID, "auto-"+userEmails[member.UserID])
		switch {
		case errors.Is(createErr, authModels.ErrAccountBlocked):
			blocked[member.UserID] = true
		case createErr != nil:
			utils.Warn("failed to auto-provision terminal key for user %s: %v", member.UserID, createErr)
		}
	}
	return blocked
}

// StartComposedSession validates inputs against the plan and starts a composed session
func (c *terminalComposer) StartComposedSession(userID string, input dto.CreateComposedSessionInput, planInterface any) (*dto.TerminalSessionResponse, error) {
	plan, ok := planInterface.(*paymentModels.SubscriptionPlan)
	if !ok {
		return nil, fmt.Errorf("invalid subscription plan type")
	}
	input, orgID, err := c.prepareComposedSession(userID, input, plan)
	if err != nil {
		return nil, err
	}
	return c.startComposedSession(userID, orgID, plan, input)
}

// prepareComposedSession is everything a session goes through before its
// budget is reserved: the participant's blocks and network cut, the
// persistence the plan allows, the host, the size and features the plan
// allows there, and the plan's limits. It returns the input as it will be
// sent, and the organization it runs in.
func (c *terminalComposer) prepareComposedSession(userID string, input dto.CreateComposedSessionInput, plan *paymentModels.SubscriptionPlan) (dto.CreateComposedSessionInput, *uuid.UUID, error) {
	// A participant blocked in this context gets nothing: checked before any
	// budget is reserved or host is asked.
	orgID, err := parseOrgID(input.OrganizationID)
	if err != nil {
		return input, nil, err
	}
	if err := models.SessionStartRefusal(c.db, userID, orgID); err != nil {
		return input, nil, err
	}
	if input.NetworkDisabled, err = c.networkCutFor(userID, orgID, input.NetworkDisabled); err != nil {
		return input, nil, err
	}

	// Resolve effective persistence mode (free tier hard-fails; empty defaults to ephemeral).
	// Done up-front so we never hit tt-backend with a request the plan forbids.
	effectiveMode, persistErr := resolvePersistenceMode(input.PersistenceMode, plan)
	if persistErr != nil {
		return input, nil, persistErr
	}
	input.PersistenceMode = effectiveMode

	// The host is settled first: the options below are read from its catalog,
	// a host outside the policy is never asked, and one without the RAM for
	// this size is skipped for the next.
	policy, err := loadBackendPolicy(c.db, c.proxy, orgID, plan)
	if err != nil {
		return input, nil, err
	}
	candidates, err := policy.Candidates(input.Backend)
	if err != nil {
		return input, nil, err
	}
	if input.Backend, err = c.proxy.pickHost(c.proxy.offering(candidates, input.Distribution), plan, input.Size); err != nil {
		return input, nil, err
	}

	// Compute session options to validate the request
	options, err := c.catalog.GetSessionOptions(plan, input.Distribution, input.Backend)
	if err != nil {
		return input, nil, err
	}

	// Store the distribution prefix for console URL and InstanceType
	input.DistributionPrefix = options.Distribution.Prefix

	if err := CheckCompositionAllowed(options, input.Size, input.Features); err != nil {
		return input, nil, err
	}
	// After the plan check, which refuses inbound to every request: only a
	// server-trial run asks for it (InboundOnly).
	if input.InboundOnly {
		input.Features = maps.Clone(input.Features)
		if input.Features == nil {
			input.Features = map[string]bool{}
		}
		input.Features[inboundFeatureKey] = true
	}

	// Custom startup packages install at container boot via cloud-init, which
	// needs egress — so they are only allowed when network is enabled for this
	// session: the plan must permit network AND the request must enable the
	// network feature. Reject before touching tt-backend so no container boots
	// with a package install that would silently fail.
	if len(input.Packages) > 0 && !(plan.NetworkAccessEnabled && input.Features["network"]) {
		return input, nil, fmt.Errorf("custom packages require network access, which is not enabled for this session")
	}

	// Budget enforcement happens reserve-first inside startComposedSession:
	// the row is inserted in StateStarting within a locked transaction
	// (QuotaService.EnforceBudgetTx) BEFORE the container is provisioned,
	// so concurrent starts serialise on the scope and cannot overshoot.
	// The TerminalBudgetHook stays a no-op on this path — the composed flow
	// persists directly via the repository, bypassing the generic Create
	// hook chain.
	applyPlanLimits(&input, plan)

	// Resolve effective idle window from the org override (if any). nil means
	// "let tt-backend fall back to its global default".
	input.IdleWindowSeconds = c.resolveIdleWindowSeconds(orgID, input.PersistenceMode)

	return input, orgID, nil
}

// CheckCompositionAllowed refuses a size or a feature the session options
// (GetSessionOptions, computed for a plan) do not allow, with a
// *CompositionRefusal. Sessions, template builds and the scenario launch gate
// all go through it, so a build never gets what its author's session would be
// refused, and catalogues read its Reason, so they never offer what a start
// refuses.
func CheckCompositionAllowed(options *dto.SessionOptionsResponse, size string, features map[string]bool) error {
	if err := checkSizeAllowed(options.AllowedSizes, size); err != nil {
		return err
	}
	allowed := make(map[string]dto.SessionOptionFeature, len(options.AllowedFeatures))
	for _, feature := range options.AllowedFeatures {
		allowed[feature.Key] = feature
	}
	for key, enabled := range features {
		if !enabled {
			continue
		}
		feature, exists := allowed[key]
		if !exists {
			return &CompositionRefusal{Reason: CompositionUnknownFeature, message: fmt.Sprintf("feature '%s' not found in catalog", key)}
		}
		if !feature.Allowed {
			return &CompositionRefusal{Reason: feature.Reason, message: fmt.Sprintf("feature '%s' is not allowed: %s", key, feature.Reason)}
		}
	}
	return nil
}

// CompositionRefusal is why the session options refuse a composition: Reason
// is a size's or feature's own reason from ComputeSessionOptions, or one of
// the Composition* codes below.
type CompositionRefusal struct {
	Reason  string
	message string
}

func (r *CompositionRefusal) Error() string { return r.message }

const (
	// CompositionMinSize: the size is not among the distribution's options,
	// which start at its minimum size.
	CompositionMinSize = "min_size"
	// CompositionUnknownFeature: the catalog has no such feature.
	CompositionUnknownFeature = "unknown_feature"
)

func checkSizeAllowed(sizes []dto.SessionOptionSize, size string) error {
	for _, s := range sizes {
		if catalog.NormalizeSizeKey(s.Key) != catalog.NormalizeSizeKey(size) {
			continue
		}
		if !s.Allowed {
			return &CompositionRefusal{Reason: s.Reason, message: fmt.Sprintf("size '%s' is not allowed: %s", size, s.Reason)}
		}
		return nil
	}
	return &CompositionRefusal{Reason: CompositionMinSize, message: fmt.Sprintf("size '%s' not found in catalog", size)}
}

// applyPlanLimits stamps on a session about to start what its plan decides:
// the size's footprint the budget counts, the duration cap, the command
// history retention and the plan itself.
func applyPlanLimits(input *dto.CreateComposedSessionInput, plan *paymentModels.SubscriptionPlan) {
	// Snapshot the size catalog footprint onto the input so the persisted
	// Terminal row carries SizeCPU / SizeMemoryMB even in count-mode. The
	// budget sum query reads from these columns, so leaving them at zero
	// would let post-rollout count-mode rows escape budget accounting if
	// the deployment later flips to budget mode mid-session. Mirrors the
	// snapshot step the TerminalBudgetHook performs on the generic path.
	if cataSize, found := catalog.LookupSize(input.Size); found {
		input.SizeCPU = cataSize.CPU
		input.SizeMemoryMB = cataSize.MemoryMB
	}

	// Enforce max session duration. resolvePlanExpirySeconds is the SSOT
	// for this conversion — the resume path (StartSession) reads from it too,
	// so a single plan-cap rule covers both create and resume.
	maxDurationSeconds := resolvePlanExpirySeconds(plan)
	if maxDurationSeconds > 0 && (input.Expiry == 0 || input.Expiry > maxDurationSeconds) {
		input.Expiry = maxDurationSeconds
	}

	input.HistoryRetentionDays = plan.CommandHistoryRetentionDays
	input.SubscriptionPlanID = &plan.ID
}

// ErrLocalMachineBusy refuses a learner a second machine in the browser
// while one is live: one at a time, as a browser tab can hold only one.
var ErrLocalMachineBusy = errors.New("you already have a machine running in your browser: end it before starting another")

// StartLocalSession starts a session whose machine runs in the learner's
// browser tab. The platform decides what it decides for a container — blocks,
// the plan's duration cap — but no server is asked for anything and no
// CPU/RAM budget is reserved, since none is used (plan rule 8): the row is the
// whole session. The machine keeps no files and has no build features (plan
// rules 8 and 11); it has the network only when the run asks for it and the
// plan grants it.
func (c *terminalComposer) StartLocalSession(userID string, input dto.CreateComposedSessionInput, plan *paymentModels.SubscriptionPlan) (*dto.TerminalSessionResponse, error) {
	// Only a plan allows a local machine, so there is always one here.
	if plan == nil {
		return nil, fmt.Errorf("a local machine needs a subscription plan")
	}
	orgID, err := parseOrgID(input.OrganizationID)
	if err != nil {
		return nil, err
	}
	if err := models.SessionStartRefusal(c.db, userID, orgID); err != nil {
		return nil, err
	}
	userKey, err := c.activeUserKey(userID)
	if err != nil {
		return nil, err
	}
	if input.NetworkDisabled, err = c.networkCutFor(userID, orgID, input.NetworkDisabled); err != nil {
		return nil, err
	}
	session, err := localSessionRow(userID, orgID, userKey, input, plan)
	if err != nil {
		return nil, err
	}
	if err := c.createLocalSessions(session); err != nil {
		return nil, err
	}
	return dto.StartedSessionResponse(session, ""), nil
}

// networkCutFor is whether userID's session in orgID starts without the
// internet: the request already says so (cut), or a trainer cut the
// participant in this organization, whatever the request composes.
func (c *terminalComposer) networkCutFor(userID string, orgID *uuid.UUID, cut bool) (bool, error) {
	if cut {
		return true, nil
	}
	cut, err := models.IsNetworkCutIn(c.db, userID, orgID)
	if err != nil {
		return false, fmt.Errorf("failed to check network cuts: %w", err)
	}
	return cut, nil
}

// StartLocalLabRun starts a lab run whose machines all run in the learner's
// browser tab: each machine gets the row StartLocalSession gives a lone one,
// linked to the others as a lab run (Terminal.LabRunID, LabMachine), with its
// ports plugged in (Terminal.LabPorts), which core alone keeps. No server is
// asked anything. The learner may have one run in the browser at a time,
// whatever its number of machines. It answers the main machine's session,
// the first of run.
func (c *terminalComposer) StartLocalLabRun(userID string, run dto.LabRunInput, plan *paymentModels.SubscriptionPlan) (*dto.TerminalSessionResponse, error) {
	if len(run.Machines) == 0 {
		return nil, fmt.Errorf("a lab run needs at least one machine")
	}
	if plan == nil {
		return nil, fmt.Errorf("a local machine needs a subscription plan")
	}
	orgID, err := parseOrgID(run.Machines[0].Session.OrganizationID)
	if err != nil {
		return nil, err
	}
	if err := models.SessionStartRefusal(c.db, userID, orgID); err != nil {
		return nil, err
	}
	userKey, err := c.activeUserKey(userID)
	if err != nil {
		return nil, err
	}
	cut, err := c.networkCutFor(userID, orgID, false)
	if err != nil {
		return nil, err
	}
	labRunID := uuid.NewString()
	sessions := make([]*models.Terminal, 0, len(run.Machines))
	for _, machine := range run.Machines {
		machine.Session.NetworkDisabled = machine.Session.NetworkDisabled || cut
		session, err := localSessionRow(userID, orgID, userKey, machine.Session, plan)
		if err != nil {
			return nil, fmt.Errorf("machine %s: %w", machine.Name, err)
		}
		session.LabRunID, session.LabMachine = labRunID, machine.Name
		session.LabPorts = pluggedLabPorts(machine.NICs)
		sessions = append(sessions, session)
	}
	if err := c.createLocalSessions(sessions...); err != nil {
		return nil, err
	}
	return dto.StartedSessionResponse(sessions[0], ""), nil
}

// pluggedLabPorts are nics as ports whose cables are plugged in.
func pluggedLabPorts(nics []dto.LabRunNIC) []models.LabPort {
	ports := make([]models.LabPort, 0, len(nics))
	for _, nic := range nics {
		ports = append(ports, models.LabPort{Port: nic.Port, Switch: nic.Switch, Vlan: nic.Vlan, TaggedVlans: nic.TaggedVlans, Connected: true})
	}
	return ports
}

// localSessionRow is the row of a machine in the browser, running, before it
// is stored. The only feature such a machine has is the network, as the Debian
// mirror (MirrorOpen), when the plan grants it.
func localSessionRow(userID string, orgID *uuid.UUID, userKey *models.UserTerminalKey, input dto.CreateComposedSessionInput, plan *paymentModels.SubscriptionPlan) (*models.Terminal, error) {
	input.Backend = models.LocalBackend
	input.PersistenceMode = PersistenceModeEphemeral
	network := input.Features["network"] && plan.NetworkAccessEnabled
	input.Features, input.BuildFeatures, input.Packages = nil, nil, nil
	if network {
		input.Features = map[string]bool{"network": true}
	}
	applyPlanLimits(&input, plan)

	created, err := browserHost{}.createSession(input.Backend, map[string]any{"expiry": input.Expiry}, userKey.APIKey)
	if err != nil {
		return nil, err
	}
	session := newTerminalRow(userID, orgID, userKey, input)
	session.SessionID = created.SessionID
	session.State = models.StateRunning
	session.ExpiresAt = time.Unix(created.ExpiresAt, 0)
	session.Backend = created.Backend
	// Offered to the page: the engine asks the machine whether it has it.
	session.TemplateBuild = input.TemplateBuild
	return session, nil
}

// createLocalSessions stores sessions, the machines of one run, unless their
// learner already has a live machine in the browser (ErrLocalMachineBusy).
//
// ponytail: check and insert share a transaction, which SQLite serialises but
// PostgreSQL does not: two launches in the same instant can both pass. Take
// the user's advisory lock (as EnforceBudgetTx does) if that ever matters.
func (c *terminalComposer) createLocalSessions(sessions ...*models.Terminal) error {
	session := sessions[0]
	return c.db.Transaction(func(tx *gorm.DB) error {
		var live int64
		if err := tx.Model(&models.Terminal{}).Scopes(models.RunningDisplayScope).
			Where("terminals.user_id = ? AND terminals.session_id LIKE ?", session.UserID, models.LocalSessionIDPrefix+"%").
			Count(&live).Error; err != nil {
			return fmt.Errorf("count live local sessions: %w", err)
		}
		if live > 0 {
			return ErrLocalMachineBusy
		}
		return tx.Create(sessions).Error
	})
}

// resolveIdleWindowSeconds returns the org-level idle window override for the
// requested persistence mode, or nil if the org has no override (in which case
// tt-backend falls back to its globally-configured default).
func (c *terminalComposer) resolveIdleWindowSeconds(orgID *uuid.UUID, mode string) *int {
	if orgID == nil {
		return nil
	}
	var org orgModels.Organization
	if err := c.db.First(&org, "id = ?", *orgID).Error; err != nil {
		return nil
	}
	return computeIdleWindowSeconds(&org, mode)
}

// composedFeaturesJSON serializes the enabled features of a composed
// session as a JSON object ({"docker":true,...}). Returns "" when no
// feature is enabled so the column stays empty rather than "{}".
func composedFeaturesJSON(features map[string]bool) string {
	if features == nil {
		return ""
	}
	enabled := make(map[string]bool)
	for k, v := range features {
		if v {
			enabled[k] = true
		}
	}
	if len(enabled) == 0 {
		return ""
	}
	b, err := json.Marshal(enabled)
	if err != nil {
		return ""
	}
	return string(b)
}

// reserveBudget runs the race-safe budget gate and, if the request fits,
// inserts a StateStarting reservation row — both inside ONE locked
// transaction so the sum and the insert serialise against concurrent
// starts for the same scope (QuotaService.EnforceBudgetTx takes the scope
// advisory lock + row locks on PostgreSQL; SQLite serialises writers
// itself). The lock is released when the transaction commits, before any
// container is provisioned.
//
// It returns exactly one of: a committed reservation (rejection nil), a
// *BudgetRejection (reservation nil) when the budget is exhausted, or an
// error for an infrastructure failure.
//
// The sessions of one lab run are reserved together: their summed size passes
// one budget check, and every row is inserted, or none.
func (c *terminalComposer) reserveBudget(
	userID string,
	orgID *uuid.UUID,
	plan *paymentModels.SubscriptionPlan,
	userKey *models.UserTerminalKey,
	inputs []dto.CreateComposedSessionInput,
) ([]*models.Terminal, *BudgetRejection, error) {
	if len(inputs) == 0 {
		return nil, nil, errors.New("no session to reserve")
	}
	// Unique placeholder ids: Terminal.SessionID is uniquely indexed, so a
	// shared or empty placeholder would collide between concurrent
	// reservations and fail on the index instead of the budget gate. The
	// real tt-backend id replaces each on finalize.
	reservations := make([]*models.Terminal, 0, len(inputs))
	cpu, memoryMB, diskGB := 0, 0, 0
	for _, input := range inputs {
		reservation := newTerminalRow(userID, orgID, userKey, input)
		reservation.SessionID = models.TerminalReservationSessionIDPrefix + uuid.NewString()
		reservation.State = models.StateStarting
		reservation.ExpiresAt = time.Now().Add(reservationTTL + extraLabCreateTime(len(inputs)))
		reservation.ExtraDiskGB = input.ExtraDiskGB()
		reservations = append(reservations, reservation)
		cpu += input.SizeCPU
		memoryMB += input.SizeMemoryMB
		diskGB += reservation.ExtraDiskGB
	}

	// The budget is the user's own, whatever plan resolved for them. The
	// reservation row keeps orgID: that records where the session was launched,
	// which is a different question from which budget it consumes.
	var rejection *BudgetRejection
	err := c.db.Transaction(func(tx *gorm.DB) error {
		enforcement, enforceErr := c.quotaService.EnforceBudgetTx(tx, userID, nil, plan, cpu, memoryMB)
		if enforceErr != nil {
			return fmt.Errorf("budget check failed: %w", enforceErr)
		}
		if !enforcement.Allowed {
			rejection = rejectionFromBudgetCheck(enforcement.BudgetCheck)
			return nil
		}
		// The organization's disks are shared by all its members' runs: checked
		// here, in the transaction that inserts the rows that will count.
		if err := models.ExtraDiskQuotaRefusal(tx, userID, orgID, diskGB); err != nil {
			return err
		}
		for _, reservation := range reservations {
			if err := c.repository.CreateReservation(tx, reservation); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	if rejection != nil {
		return nil, rejection, nil
	}
	return reservations, nil, nil
}

// newTerminalRow is the row of a session input composes for userID, less
// what its host decides: id, state, expiry and backend.
func newTerminalRow(userID string, orgID *uuid.UUID, userKey *models.UserTerminalKey, input dto.CreateComposedSessionInput) *models.Terminal {
	return &models.Terminal{
		UserID:               userID,
		Name:                 input.Name,
		PersistenceMode:      input.PersistenceMode,
		InstanceType:         input.DistributionPrefix,
		MachineSize:          strings.ToUpper(input.Size),
		OrganizationID:       orgID,
		SubscriptionPlanID:   input.SubscriptionPlanID,
		UserTerminalKeyID:    userKey.ID,
		ComposedDistribution: input.Distribution,
		ComposedSize:         input.Size,
		ComposedFeatures:     composedFeaturesJSON(input.Features),
		SizeCPU:              input.SizeCPU,
		SizeMemoryMB:         input.SizeMemoryMB,
		MachineTemplateID:    input.MachineTemplateID,
		// Which version of that template: an edit keeps its id, not its recipe.
		MachineTemplateRecipeHash: input.MachineTemplateRecipeHash,
		// Only a session composed with the network feature has internet to
		// cut; tt-backend ignores the flag on the others.
		NetworkDisabled: input.NetworkDisabled && input.Features["network"],
	}
}

// composedSessionBody is the request tt-backend's POST /1.0/sessions takes for
// input, and each machine of a lab run carries.
func composedSessionBody(input dto.CreateComposedSessionInput, plan *paymentModels.SubscriptionPlan) map[string]any {
	// Compute terms hash
	hash := sha256.New()
	_, _ = io.WriteString(hash, input.Terms) // a hash never fails a write
	termsHash := fmt.Sprintf("%x", hash.Sum(nil))

	// Clamp recording_enabled
	if input.RecordingEnabled > 1 {
		input.RecordingEnabled = 1
	}
	if input.RecordingEnabled < 0 {
		input.RecordingEnabled = 0
	}

	// Build POST body for tt-backend
	body := map[string]any{
		"distribution":           input.Distribution,
		"size":                   catalog.NormalizeSizeKey(input.Size),
		"features":               input.Features,
		"terms":                  termsHash,
		"expiry":                 input.Expiry,
		"hostname":               input.Hostname,
		"packages":               input.Packages,
		"history_retention_days": input.HistoryRetentionDays,
		"recording_enabled":      input.RecordingEnabled,
		"external_ref":           input.ExternalRef,
	}
	if input.Name != "" {
		body["name"] = input.Name
	}
	if input.PersistenceMode != "" {
		body["persistence_mode"] = input.PersistenceMode
	}
	// Sent only when asked for. Build features are not plan-gated — the plan
	// governs what the learner may reach, and this window belongs to the
	// scenario's own setup scripts, which the platform authored. Omitting the
	// key entirely keeps the request identical for every session that does not
	// use them.
	if len(input.BuildFeatures) > 0 {
		body["build_features"] = input.BuildFeatures
	}
	if input.IdleWindowSeconds != nil {
		body["idle_window_seconds"] = *input.IdleWindowSeconds
	}
	// A scenario whose subject is file permissions cannot be played as root:
	// root reads a mode-000 file and enters a mode-000 directory, so the
	// missions teach nothing. Sent only when the scenario asked, so every other
	// session's request is byte-for-byte what it was.
	if input.SessionUser != nil {
		body["session_user"] = *input.SessionUser
	}
	// Sent only for a cut participant, so every other request is unchanged.
	if input.NetworkDisabled {
		body["network_disabled"] = true
	}
	// Sent only for a machine that is not a plain container, for the same
	// reason. A tt-backend older than template builds ignores both keys.
	if input.InstanceKind != "" {
		body["instance_kind"] = input.InstanceKind
	}
	if len(input.Disks) > 0 {
		body["disks"] = input.Disks
	}
	if input.TemplateBuild != "" {
		body["template_build"] = input.TemplateBuild
	}
	// Forward the plan's storage quota so tt-backend sizes the persistent
	// volume. Only meaningful for a persistent session; a zero/absent quota
	// keeps tt-backend's unsized default, so the key is omitted then (same
	// "add only when meaningful" convention as idle_window_seconds above).
	if input.PersistenceMode == PersistenceModePersistent && plan != nil && plan.DataPersistenceGB > 0 {
		body["persistence_size_gb"] = plan.DataPersistenceGB
	}

	return body
}

// releaseReservation hard-deletes a reservation row, returning its budget
// to the scope. Best-effort: a failure here only leaves a starting row
// that OccupiesSlotScope reaps once its reservationTTL expires, so the
// caller's original error is the one worth surfacing — this logs and
// moves on.
func (c *terminalComposer) releaseReservation(reservationID uuid.UUID) {
	if err := c.repository.DeleteReservation(reservationID); err != nil {
		utils.Warn("failed to release terminal budget reservation %s: %v", reservationID, err)
	}
}

// reservationTTL bounds how long a budget reservation row may hold its
// slice of the CPU/RAM budget before OccupiesSlotScope's `expires_at >
// NOW()` clause stops counting it. It must exceed the worst-case
// tt-backend provisioning latency (so a slow-but-successful start is never
// double-charged when the row is finalized) yet stay short enough that an
// abandoned reservation — process crash between commit and finalize —
// frees the budget quickly without a background sweeper.
const reservationTTL = 3 * time.Minute

// extraLabCreateTime is the time a lab run of machines machines takes beyond
// a lone session's: tt-backend builds them labBuildBatch at a time, and each
// batch past the first takes up to labBatchTime more. Its reservations live
// as much longer.
func extraLabCreateTime(machines int) time.Duration {
	if machines <= labBuildBatch {
		return 0
	}
	extraBatches := (machines - 1) / labBuildBatch
	return time.Duration(extraBatches) * labBatchTime
}

const (
	labBuildBatch = 4
	labBatchTime  = 30 * time.Second
)

// warnIfFinalizedAfterTTL logs a reservation finalized after its TTL lapsed.
// OccupiesSlotScope's `expires_at > NOW()` clause stopped counting the row
// meanwhile, so a concurrent start may have claimed the freed budget —
// finalizing now can transiently overshoot the cap until one session ends.
// This is rare (provisioning slower than the TTL) and self-corrects, so it is
// only logged for monitoring rather than failing the start.
func warnIfFinalizedAfterTTL(reservation *models.Terminal) {
	if time.Now().After(reservation.ExpiresAt) {
		utils.Warn(
			"composed session reservation %s (user %s) finalized after its TTL (expired at %s); concurrent starts may have caused a transient budget overshoot",
			reservation.ID, reservation.UserID, reservation.ExpiresAt.Format(time.RFC3339),
		)
	}
}

// createSession asks the host for the session. ocf-core has already approved
// the budget by now, so a refusal from tt-backend means the key's own budget
// fell behind the plan: not every plan change reaches the key (#496, #531).
// The key is refreshed and the request tried once more. A second refusal is a
// budget refusal for the caller, not a server error.
func (c *terminalComposer) createSession(userID, backend string, body map[string]any, userAPIKey string) (*dto.TerminalTrainerSessionResponse, error) {
	return withKeyBudgetRetry(c.syncKeyBudget, userID, func() (*dto.TerminalTrainerSessionResponse, error) {
		return c.server.createSession(backend, body, userAPIKey)
	})
}

// withKeyBudgetRetry runs create, and once more after refreshing userID's key
// budget when tt-backend refused it for that budget. A second refusal is the
// caller's budget refusal.
func withKeyBudgetRetry[T any](syncKeyBudget func(userID string) error, userID string, create func() (T, error)) (T, error) {
	created, err := create()
	var refusal *BudgetRejection
	if !errors.As(err, &refusal) {
		return created, err
	}
	if syncErr := syncKeyBudget(userID); syncErr != nil {
		utils.Warn("terminal key budget refresh failed after a tt-backend refusal: user %s: %v", userID, syncErr)
		var none T
		return none, refusal
	}
	return create()
}

// activeUserKey is userID's terminal key, which every session row belongs to.
func (c *terminalComposer) activeUserKey(userID string) (*models.UserTerminalKey, error) {
	userKey, err := c.repository.GetUserTerminalKeyByUserID(userID, true)
	if err != nil {
		return nil, fmt.Errorf("no terminal trainer key found for user: %w", err)
	}
	if !userKey.IsActive {
		return nil, fmt.Errorf("user terminal trainer key is disabled")
	}
	return userKey, nil
}

// startComposedSession reserves budget atomically, then provisions the
// container. It inserts a StateStarting row inside a locked transaction
// (so the reservation counts under OccupiesSlotScope before any container
// boots and concurrent starts cannot overshoot), POSTs to tt-backend's
// /sessions endpoint OUTSIDE the lock, then finalizes the reservation to a
// running session on success or deletes it on failure.
func (c *terminalComposer) startComposedSession(
	userID string,
	orgID *uuid.UUID,
	plan *paymentModels.SubscriptionPlan,
	input dto.CreateComposedSessionInput,
) (*dto.TerminalSessionResponse, error) {
	userKey, err := c.activeUserKey(userID)
	if err != nil {
		return nil, err
	}

	// Reserve budget before provisioning. The reservation row is inserted
	// in StateStarting inside a locked transaction so the budget sum and
	// the insert serialise against concurrent starts for the same scope;
	// the lock is released at commit, well before the tt-backend HTTP call.
	reservations, rejection, err := c.reserveBudget(userID, orgID, plan, userKey, []dto.CreateComposedSessionInput{input})
	if err != nil {
		return nil, err
	}
	if rejection != nil {
		return nil, rejection
	}
	reservation := reservations[0]

	ttReqBody := composedSessionBody(input, plan)

	// Any failure from here on releases the reservation so its budget is
	// returned to the scope (the placeholder row never backed a container).
	created, err := c.createSession(userID, input.Backend, ttReqBody, userKey.APIKey)
	if err != nil {
		c.releaseReservation(reservation.ID)
		return nil, err
	}
	sessionResp := *created

	if sessionResp.Status != 0 {
		c.releaseReservation(reservation.ID)
		errorMsg := c.enumService.FormatError("session_status", int(sessionResp.Status), "Failed to start composed session")
		return nil, fmt.Errorf("%s", errorMsg)
	}

	// Provisioning succeeded: promote the reservation to a live session.
	// SessionID comes from tt-backend's "id" field (dto json:"id"); the
	// finalize overwrites the placeholder id, flips state to running, and
	// stamps the real expiry + backend. The composed fields and size
	// snapshot were already set when the reservation was built, so the same
	// row carries them through unchanged.
	expiresAt := time.Unix(sessionResp.ExpiresAt, 0)

	warnIfFinalizedAfterTTL(reservation)

	reservation.SessionID = sessionResp.SessionID
	reservation.State = models.StateRunning
	reservation.ExpiresAt = expiresAt
	reservation.Backend = sessionResp.Backend
	// tt-backend's answer, not the request: one that does not know template
	// builds builds the machine from its distribution, and the run must then
	// run the setup script.
	reservation.TemplateBuild = sessionResp.AppliedConfig.TemplateBuild

	if err := c.repository.FinalizeReservation(reservation); err != nil {
		c.releaseReservation(reservation.ID)
		return nil, fmt.Errorf("failed to finalize terminal session: %w", err)
	}

	return c.startedSessionResponse(reservation, input.DistributionPrefix), nil
}

// startedSessionResponse is what starting a session answers, from its
// finalized row.
func (c *terminalComposer) startedSessionResponse(session *models.Terminal, distributionPrefix string) *dto.TerminalSessionResponse {
	consolePath := c.proxy.buildAPIPath("/console", distributionPrefix)
	return dto.StartedSessionResponse(session, fmt.Sprintf("%s%s?id=%s", c.baseURL, consolePath, session.SessionID))
}
