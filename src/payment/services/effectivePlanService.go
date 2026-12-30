package services

import (
	"errors"
	"fmt"

	groupModels "soli/formations/src/groups/models"
	orgModels "soli/formations/src/organizations/models"
	"soli/formations/src/payment/models"
	"soli/formations/src/payment/repositories"
	"soli/formations/src/utils"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// EffectivePlanSource indicates where the user's effective plan comes from.
type EffectivePlanSource string

// Inside a team organization each rung of the resolution has its own source,
// so a screen can say who provides the machines (resolveForTeamOrg):
// role_plan > organization > own_plan > seat > free. "personal" is the
// personal organization, and the no-org resolution's personal winner.
const (
	PlanSourcePersonal     EffectivePlanSource = "personal"
	PlanSourceRolePlan     EffectivePlanSource = "role_plan"
	PlanSourceOrganization EffectivePlanSource = "organization"
	PlanSourceOwnPlan      EffectivePlanSource = "own_plan"
	PlanSourceSeat         EffectivePlanSource = "seat"
	PlanSourceFree         EffectivePlanSource = "free"
)

// withoutOrganizationPlan reports the rungs a team organization reaches when it
// holds no subscription of its own: what EffectivePlanResult.IsFallback says.
func (s EffectivePlanSource) withoutOrganizationPlan() bool {
	return s == PlanSourceOwnPlan || s == PlanSourceSeat || s == PlanSourceFree
}

// ErrActiveSubscriptionRequired is the refusal every gate answers with when no
// entitling plan resolves for the user. RequirePlan on the composed path and
// the Terminal budget hook on the generic POST both surface its text, so a
// learner sees one message whichever door refused them.
var ErrActiveSubscriptionRequired = errors.New("Active subscription required")

// EffectivePlanResult holds the resolved plan for a user, along with its source.
type EffectivePlanResult struct {
	Plan                     *models.SubscriptionPlan
	Source                   EffectivePlanSource
	UserSubscription         *models.UserSubscription         // non-nil if source is personal, own_plan or seat
	OrganizationSubscription *models.OrganizationSubscription // non-nil if source=organization
	IsFallback               bool                             // set from Source by resolveForOrg: own_plan, seat or free
	OrganizationName         string                           // the team organization the plan was resolved in, "" otherwise

	// There is deliberately no budget scope here. Every plan a user holds,
	// personally, through an organization's subscription or through a role
	// mapping, is that user's own cap: the quota engine counts the user's own
	// sessions against it. Organization plans used to be a pool shared by every
	// member, which is how six students consumed a class's budget and locked the
	// other five out (2026-09-04), and how a seat plan mapped to the member role
	// allowed one XL for a whole class. What an organization shares is the
	// capacity of its backend, and that is tt-backend's admission to enforce.
}

// EffectivePlanService is the single source of truth for "what plan does this user have?"
//
// Resolution is org-context-aware: callers that know which organization the
// user is currently acting in MUST pass that org's ID. Only callers that
// genuinely have no org context (e.g. feature-availability gates at request
// entry, or utilities running outside any HTTP request) may pass nil, which
// resolves the user's globally highest-priority plan.
//
// Historical context: this interface previously exposed TWO resolvers —
// GetUserEffectivePlan (no-org, global highest priority) and
// GetUserEffectivePlanForOrg (org-aware). They returned DIFFERENT plans for
// the same user, so the "display" path (org-aware) and the "gate" path
// (global) silently disagreed. See MR !239 / issue #334 for the launcher-vs-
// gate mismatch this caused. The methods were merged into a single
// org-aware resolver to prevent the same SSOT drift from recurring.
type EffectivePlanService interface {
	// GetUserEffectivePlan resolves the user's effective plan.
	//
	// orgID != nil → returns the plan that applies in THAT org. In a team org:
	// role plan > org subscription > the member's own classroom plan (teacher+)
	// > a seat the org pays for > the free plan; IsFallback marks the last three.
	//
	// orgID == nil → returns the globally highest-priority plan across personal +
	// every org the user is in. Only callers that truly have no org context
	// should pass nil.
	GetUserEffectivePlan(userID string, orgID *uuid.UUID) (*EffectivePlanResult, error)

	// CanRunClassrooms is the single owner of "may this user run classrooms?" —
	// create class groups, convert an organization to a team, buy seats for
	// learners. It lives here because the hard part of the question is plan
	// resolution, which this service already owns.
	//
	// orgID has the same semantics as GetUserEffectivePlan: pass the org when the
	// caller is acting inside one, nil only when there is genuinely no org context.
	//
	// Every gate on classroom capability MUST call this rather than reading
	// GroupManagementEnabled off a plan it resolved itself. Five call sites did the
	// latter and returned three different answers for the same user (#453).
	CanRunClassrooms(userID string, orgID *uuid.UUID) ClassroomEntitlement

	// ClassroomEntitlementInOrg is CanRunClassrooms(userID, &orgID) for a caller
	// that has ALREADY resolved the plan applying in that organization — the
	// features endpoint, which needs the plan for its response anyway and would
	// otherwise resolve it twice per request.
	//
	// It exists because the alternative that endpoint reached for —
	// ClassroomEntitlementFor(resolvedPlan) — silently drops the organization half
	// of the rule. A personal organization then reported classrooms available on the
	// strength of the buyer's own plan, while the ClassGroup placement hook refused
	// the create (#475).
	ClassroomEntitlementInOrg(userID string, orgID uuid.UUID, plan *models.SubscriptionPlan) ClassroomEntitlement

	// CanPurchaseSeats reports whether this user may buy licences for other people.
	//
	// It applies the same rule as CanRunClassrooms but over a narrower resolution:
	// ONLY the plan the user holds themselves, bought or assigned as a seat. A plan
	// inherited from an organization does not travel — a teacher does not buy seats
	// on the strength of their school's subscription, because the school's
	// subscription is what decides for the school (#461).
	//
	// CanRunClassrooms(userID, nil) returns this same verdict: a plan inherited
	// through an organization does not follow the user into one of their own
	// either (#721).
	CanPurchaseSeats(userID string) ClassroomEntitlement

	// GetUserBudgetCeiling returns the largest CPU/RAM entitlement the user
	// holds across every context they can act in — their personal
	// subscription plus each organization they belong to, with role-based
	// plan overrides honoured.
	//
	// It exists because a user's Terminal Trainer API key is GLOBAL to the
	// user, while plan resolution is per-org. Capping the key at any single
	// org's plan would wrongly block the user in every other context, so the
	// key carries their maximum entitlement and the per-org gate
	// (QuotaService) remains the finer control.
	//
	// The role override is the point: an organization holding a large pool
	// plan can map role 'member' to a small learner plan, and that mapping —
	// not the org's own plan — is what must reach the learner's key.
	// Otherwise a single learner can consume the whole class budget.
	GetUserBudgetCeiling(userID string) (UserBudgetCeiling, error)

	// GetOrganizationPlan resolves the plan an organization's own entitling
	// subscription grants, with no membership check and no role override.
	//
	// It exists for the one caller that legitimately acts in an organization
	// without belonging to it: a platform administrator. The middleware used
	// to answer that case with its own query of "the org's entitling
	// subscription" — a fourth resolver, which had to relearn the dangling
	// plan rule on its own (#481). Members keep resolving through
	// GetUserEffectivePlan, which consults the role plans first.
	GetOrganizationPlan(orgID uuid.UUID) (*EffectivePlanResult, error)
}

// UserBudgetCeiling is the per-user resource ceiling derived from plans.
//
// MaxCPU is in mCPU (1000 = 1 vCPU), matching SubscriptionPlan.MaxCPU. A
// zero on an axis is a user who holds no budget on it, in any context:
// nothing distinguishes "no plan" from "no capacity", and neither grants
// anything.
type UserBudgetCeiling struct {
	MaxCPU      int
	MaxMemoryMB int
}

type effectivePlanService struct {
	paymentRepo repositories.PaymentRepository
	orgSubRepo  *repositories.OrganizationSubscriptionRepository
	db          *gorm.DB
}

// NewEffectivePlanService creates an EffectivePlanService with its own repository instances.
func NewEffectivePlanService(db *gorm.DB) EffectivePlanService {
	return &effectivePlanService{
		paymentRepo: repositories.NewPaymentRepository(db),
		orgSubRepo:  repositories.NewOrganizationSubscriptionRepository(db),
		db:          db,
	}
}

// GetUserEffectivePlan resolves which subscription plan applies to a user.
//
// orgID != nil → resolves the plan that applies in THAT org (resolveForOrg).
// Membership is verified for team orgs; non-members are rejected.
//
// orgID == nil → returns the globally highest-priority plan across personal +
// every org the user is in. Reserved for callers that genuinely have no org
// context (feature-availability middleware at request entry, background-job
// helpers in featureAccess). Production gates that DO know the org context
// MUST pass it — passing nil instead silently drifts the gate away from the
// display path (see issue #334 / MR !239).
func (s *effectivePlanService) GetUserEffectivePlan(userID string, orgID *uuid.UUID) (*EffectivePlanResult, error) {
	if orgID != nil {
		return s.resolveForOrg(userID, *orgID)
	}
	return s.resolveGlobal(userID)
}

// resolveGlobal returns the globally highest-priority plan across personal +
// every org the user is in. This is the nil-orgID branch of GetUserEffectivePlan.
func (s *effectivePlanService) resolveGlobal(userID string) (*EffectivePlanResult, error) {
	var personalSub *models.UserSubscription
	var personalPlan *models.SubscriptionPlan

	// 1. Try to get the user's personal subscription
	sub, err := s.paymentRepo.GetActiveUserSubscription(userID)
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		utils.Warn("Failed to get personal subscription for user %s: %v", userID, err)
	}
	if err == nil && sub != nil {
		// A dangling reference is skipped rather than fatal here: this branch has
		// other candidates to consider, and refusing the user outright when one of
		// their plans is broken would be closing more than the hole (#481).
		if EnsurePlanLoaded(&sub.SubscriptionPlan,
			fmt.Sprintf("user subscription %s", sub.ID)) == nil {
			personalSub = sub
			personalPlan = &sub.SubscriptionPlan
		}
	}

	// 2. Get organization subscriptions
	orgSubs, err := s.orgSubRepo.GetUserOrganizationSubscriptions(userID)
	if err != nil {
		utils.Warn("Failed to get organization subscriptions for user %s: %v", userID, err)
	}

	// 3. Find highest-priority org plan (same logic as GetUserEffectiveFeatures)
	var bestOrgSub *models.OrganizationSubscription
	var bestOrgPlan *models.SubscriptionPlan
	highestOrgPriority := -1

	for i := range orgSubs {
		plan := orgSubs[i].SubscriptionPlan
		if EnsurePlanLoaded(&plan,
			fmt.Sprintf("organization subscription %s", orgSubs[i].ID)) != nil {
			continue
		}
		if plan.Priority > highestOrgPriority {
			highestOrgPriority = plan.Priority
			bestOrgSub = &orgSubs[i]
			bestOrgPlan = &orgSubs[i].SubscriptionPlan
		}
	}

	// 4. Compare personal plan priority vs best org plan priority
	hasPersonal := personalPlan != nil
	hasOrg := bestOrgPlan != nil

	if hasPersonal && hasOrg {
		if personalPlan.Priority >= bestOrgPlan.Priority {
			return &EffectivePlanResult{
				Plan:             personalPlan,
				Source:           PlanSourcePersonal,
				UserSubscription: personalSub,
			}, nil
		}
		return &EffectivePlanResult{
			Plan:                     bestOrgPlan,
			Source:                   PlanSourceOrganization,
			OrganizationSubscription: bestOrgSub,
		}, nil
	}

	if hasPersonal {
		return &EffectivePlanResult{
			Plan:             personalPlan,
			Source:           PlanSourcePersonal,
			UserSubscription: personalSub,
		}, nil
	}

	if hasOrg {
		return &EffectivePlanResult{
			Plan:                     bestOrgPlan,
			Source:                   PlanSourceOrganization,
			OrganizationSubscription: bestOrgSub,
		}, nil
	}

	// 5. No subscription found
	return nil, fmt.Errorf("no active subscription found for user %s", userID)
}

// resolveForOrg returns the plan for the user in the context of a specific
// organization. Personal orgs short-circuit to the user's personal sub; team
// orgs verify membership and walk resolveForTeamOrg.
func (s *effectivePlanService) resolveForOrg(userID string, orgID uuid.UUID) (*EffectivePlanResult, error) {
	// Load the organization to check its type
	var org orgModels.Organization
	if err := s.db.First(&org, "id = ?", orgID).Error; err != nil {
		return nil, fmt.Errorf("failed to load organization %s: %w", orgID.String(), err)
	}

	if org.IsPersonalOrg() {
		// Personal org → return user's personal subscription (not assigned org plans)
		var sub models.UserSubscription
		err := s.db.Preload("SubscriptionPlan").
			Scopes(models.ScopeEntitling).
			Where("user_id = ? AND subscription_type = ?", userID, "personal").
			Order("created_at DESC").
			First(&sub).Error
		if err != nil {
			return nil, fmt.Errorf("no active personal subscription for user %s: %w", userID, err)
		}
		if planErr := EnsurePlanLoaded(&sub.SubscriptionPlan,
			fmt.Sprintf("user subscription %s", sub.ID)); planErr != nil {
			return nil, planErr
		}
		return &EffectivePlanResult{
			Plan:             &sub.SubscriptionPlan,
			Source:           PlanSourcePersonal,
			UserSubscription: &sub,
		}, nil
	}

	// Team org → check that the user is actually a member of this org and
	// capture their role (used for role-based plan entitlements).
	var member orgModels.OrganizationMember
	err := s.db.
		Where("organization_id = ? AND user_id = ? AND is_active = ?", orgID, userID, true).
		First(&member).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, fmt.Errorf("user %s is not a member of organization %s", userID, orgID.String())
	}
	if err != nil {
		return nil, fmt.Errorf("failed to check org membership: %w", err)
	}

	result, err := s.resolveForTeamOrg(member)
	if err != nil {
		return nil, err
	}
	result.OrganizationName = org.Name
	result.IsFallback = result.Source.withoutOrganizationPlan()
	return result, nil
}

// resolveForTeamOrg walks the team-organization ladder for one active member.
// The organization decides first: its role plan and its subscription. Without
// a subscription, the member's own plan counts only for staff who run classes,
// then a seat the organization pays for, then the free plan. A learner's own
// personal plan never applies here; it applies in their personal organization.
func (s *effectivePlanService) resolveForTeamOrg(member orgModels.OrganizationMember) (*EffectivePlanResult, error) {
	orgID := member.OrganizationID
	orgSub, err := s.orgSubRepo.GetActiveOrganizationSubscription(orgID)
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, fmt.Errorf("failed to read the subscription of organization %s: %w", orgID.String(), err)
	}
	if orgSub != nil {
		return s.resolveWithOrgSubscription(member, orgSub)
	}

	if ownPlan := s.staffOwnClassroomPlan(member); ownPlan != nil {
		return &EffectivePlanResult{Plan: &ownPlan.SubscriptionPlan, Source: PlanSourceOwnPlan, UserSubscription: ownPlan}, nil
	}
	seat, err := s.seatPaidByOrganization(member.UserID, orgID)
	if err != nil {
		return nil, err
	}
	if seat != nil {
		return &EffectivePlanResult{Plan: &seat.SubscriptionPlan, Source: PlanSourceSeat, UserSubscription: seat}, nil
	}
	free, err := FindFreePlan(s.db)
	if err != nil {
		return nil, fmt.Errorf("no plan applies in organization %s: %w", orgID.String(), err)
	}
	return &EffectivePlanResult{Plan: free, Source: PlanSourceFree}, nil
}

// resolveWithOrgSubscription answers for an organization that has an entitling
// subscription: the role plan mapped to the member's role, else the
// subscription's plan. A role plan applies only beside a live subscription, so
// a lapsed contract cannot keep handing out the seats it mapped.
func (s *effectivePlanService) resolveWithOrgSubscription(member orgModels.OrganizationMember, orgSub *models.OrganizationSubscription) (*EffectivePlanResult, error) {
	orgID := member.OrganizationID
	rolePlan, err := s.orgSubRepo.GetOrganizationRolePlan(orgID, string(member.Role))
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, fmt.Errorf("failed to resolve role plan for organization %s: %w", orgID.String(), err)
	}
	if rolePlan == nil {
		return organizationPlanResult(orgID, orgSub)
	}
	if planErr := EnsurePlanLoaded(&rolePlan.SubscriptionPlan,
		fmt.Sprintf("role plan %s", rolePlan.ID)); planErr != nil {
		return nil, planErr
	}
	// The mapping is not a subscription row, so there is none to carry.
	return &EffectivePlanResult{Plan: &rolePlan.SubscriptionPlan, Source: PlanSourceRolePlan}, nil
}

// staffOwnClassroomPlan returns the plan the member holds themselves when it
// may stand in for the organization's: the member is staff here
// (groupModels.CanTeachInOrg: teacher and above, the owner included, or
// manager of one of its classes) and the plan grants classes. Read through
// heldSubscription, never an inherited plan: a member of a school who creates
// his own organization brings only what he holds (#461).
func (s *effectivePlanService) staffOwnClassroomPlan(member orgModels.OrganizationMember) *models.UserSubscription {
	staff, err := groupModels.CanTeachInOrg(s.db, member.OrganizationID, member.UserID)
	if err != nil || !staff {
		return nil
	}
	held := s.heldSubscription(member.UserID)
	if held == nil || !held.SubscriptionPlan.GroupManagementEnabled {
		return nil
	}
	return held
}

// heldSubscription reads "the plan this user holds themselves", for the
// own-plan rung and CanPurchaseSeats: bought, or assigned directly by an
// administrator. A seat from a batch is not held: it applies only where its
// batch belongs (seatPaidByOrganization). Of several, the highest-priority
// plan wins, the newest one on a tie. resolveGlobal, GetUserBudgetCeiling and
// the personal-organization branch still read the newest row (#744).
func (s *effectivePlanService) heldSubscription(userID string) *models.UserSubscription {
	subs, err := s.paymentRepo.GetAllActiveUserSubscriptions(userID)
	if err != nil {
		return nil
	}
	var held *models.UserSubscription
	for i := range subs {
		if subs[i].SubscriptionBatchID != nil {
			continue
		}
		if held == nil || subs[i].SubscriptionPlan.Priority > held.SubscriptionPlan.Priority {
			held = &subs[i]
		}
	}
	if held == nil || EnsurePlanLoaded(&held.SubscriptionPlan, fmt.Sprintf("user subscription %s", held.ID)) != nil {
		return nil
	}
	return held
}

// seatPaidByOrganization returns the member's seat whose batch belongs to this
// organization (batchesOfOrganizations): linked to one of its classes, or
// bought by its owner for no class. A batch a manager bought for no class,
// or the owner's batch for another organization's class, does not count.
func (s *effectivePlanService) seatPaidByOrganization(userID string, orgID uuid.UUID) (*models.UserSubscription, error) {
	var seats []models.UserSubscription
	err := s.db.Preload("SubscriptionPlan").
		Scopes(models.ScopeEntitling).
		Where("user_id = ? AND subscription_batch_id IN (?)", userID, batchesOfOrganizations(s.db, orgID)).
		Order("created_at DESC").
		Find(&seats).Error
	if err != nil {
		return nil, fmt.Errorf("failed to read the seats of user %s: %w", userID, err)
	}
	if len(seats) == 0 {
		return nil, nil
	}
	// The highest plan wins, as for the plan a user holds (heldSubscription);
	// the newest one breaks a tie.
	seat := &seats[0]
	for i := range seats {
		if seats[i].SubscriptionPlan.Priority > seat.SubscriptionPlan.Priority {
			seat = &seats[i]
		}
	}
	if planErr := EnsurePlanLoaded(&seat.SubscriptionPlan, fmt.Sprintf("seat %s", seat.ID)); planErr != nil {
		return nil, planErr
	}
	return seat, nil
}

// GetOrganizationPlan — see interface doc.
func (s *effectivePlanService) GetOrganizationPlan(orgID uuid.UUID) (*EffectivePlanResult, error) {
	orgSub, err := s.orgSubRepo.GetActiveOrganizationSubscription(orgID)
	if err != nil {
		return nil, fmt.Errorf("no active subscription for organization %s: %w", orgID.String(), err)
	}
	return organizationPlanResult(orgID, orgSub)
}

// organizationPlanResult turns an organization's entitling subscription into
// the result every caller of it shares. No skipping here, unlike
// resolveGlobal: this organization HAS a subscription, so answering with
// anything else would hand out someone else's plan and count its budget
// against the wrong pool. A broken reference is an operator problem, not an
// entitlement (#481).
func organizationPlanResult(orgID uuid.UUID, orgSub *models.OrganizationSubscription) (*EffectivePlanResult, error) {
	if planErr := EnsurePlanLoaded(&orgSub.SubscriptionPlan,
		fmt.Sprintf("organization subscription %s", orgSub.ID)); planErr != nil {
		return nil, planErr
	}
	return &EffectivePlanResult{
		Plan:                     &orgSub.SubscriptionPlan,
		Source:                   PlanSourceOrganization,
		OrganizationSubscription: orgSub,
	}, nil
}

// GetUserBudgetCeiling — see interface doc.
//
// Resolution walks every context the user can act in and keeps the most
// generous budget on each axis independently. It deliberately reuses
// resolveForOrg per organization rather than resolveGlobal: resolveGlobal
// picks a winner by plan Priority and never consults organization_role_plans,
// so a learner mapped to a small role plan would come back holding their
// school's large plan — the exact inversion this ceiling exists to prevent.
func (s *effectivePlanService) GetUserBudgetCeiling(userID string) (UserBudgetCeiling, error) {
	var ceiling UserBudgetCeiling

	// Personal subscription, if any. A missing one is not an error — most
	// learners have none. A dangling one contributes nothing, like everywhere
	// else a plan association is read. The personal organization below folds
	// the same subscription again through resolveForOrg, which is harmless:
	// widenCeiling keeps the larger value per axis.
	sub, err := s.paymentRepo.GetActiveUserSubscription(userID)
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		utils.Warn("budget ceiling: failed to read personal subscription for %s: %v", userID, err)
	}
	if err == nil && sub != nil && EnsurePlanLoaded(&sub.SubscriptionPlan,
		fmt.Sprintf("user subscription %s", sub.ID)) == nil {
		ceiling = widenCeiling(ceiling, &sub.SubscriptionPlan)
	}

	// Every active org membership, resolved through the role-aware path.
	var memberships []orgModels.OrganizationMember
	if err := s.db.
		Where("user_id = ? AND is_active = ?", userID, true).
		Find(&memberships).Error; err != nil {
		return ceiling, fmt.Errorf("failed to list organizations for user %s: %w", userID, err)
	}

	for i := range memberships {
		orgID := memberships[i].OrganizationID
		result, err := s.resolveForOrg(userID, orgID)
		if err != nil {
			// An org where nothing applies, not even the free plan, resolves
			// to an error. That context simply grants nothing; it must not
			// sink the whole ceiling.
			utils.Debug("budget ceiling: no plan for user %s in org %s: %v", userID, orgID.String(), err)
			continue
		}
		if result != nil {
			ceiling = widenCeiling(ceiling, result.Plan)
		}
	}

	return ceiling, nil
}

// widenCeiling folds one plan into the running ceiling, keeping the larger
// value per axis.
func widenCeiling(current UserBudgetCeiling, plan *models.SubscriptionPlan) UserBudgetCeiling {
	if plan == nil {
		return current
	}
	current.MaxCPU = max(current.MaxCPU, plan.MaxCPU)
	current.MaxMemoryMB = max(current.MaxMemoryMB, plan.MaxMemoryMB)
	return current
}
