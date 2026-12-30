package middleware

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"

	"soli/formations/src/auth/access"
	"soli/formations/src/auth/errors"
	"soli/formations/src/payment/services"
	"soli/formations/src/utils"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

// InjectOrgContext peeks at the request body to extract organization_id and
// stores it in the Gin context as "org_context_id". The body is reset so
// downstream handlers can still read it.
//
// An optional MembershipChecker may be passed to validate that the
// authenticated user is actually a member of the requested organization.
// When a checker is provided:
//   - Unauthenticated requests (no userId) pass through — auth middleware handles them.
//   - Requests without organization_id pass through unchanged.
//   - Non-members and DB errors are rejected with 403 (fail-closed).
//
// When no checker is provided the middleware behaves as before (backward
// compatible for callers that do not yet supply a checker).
func InjectOrgContext(checkers ...access.MembershipChecker) gin.HandlerFunc {
	var checker access.MembershipChecker
	if len(checkers) > 0 {
		checker = checkers[0]
	}

	return func(ctx *gin.Context) {
		// Resolve organization_id from query param or request body.
		orgID, bodyBytes := resolveOrgID(ctx)

		// Reset body so downstream handlers can read it (body may have been consumed).
		if bodyBytes != nil {
			ctx.Request.Body = io.NopCloser(bytes.NewBuffer(bodyBytes))
		}

		if orgID == "" {
			// No org context requested — pass through.
			ctx.Next()
			return
		}

		// If a membership checker is configured, validate the user's membership
		// before injecting the org context.
		if checker != nil {
			userID := ctx.GetString("userId")
			if userID == "" {
				// Unauthenticated — defer to auth middleware, do NOT inject org context.
				ctx.Next()
				return
			}

			allowed, err := checker.CheckOrgRole(orgID, userID, "member")
			if err != nil || !allowed {
				utils.Warn("InjectOrgContext: user %s denied org context %s (allowed=%v err=%v)", userID, orgID, allowed, err)
				errors.Respond(ctx, http.StatusForbidden, "You are not a member of the requested organization")
				ctx.Abort()
				return
			}
		}

		ctx.Set("org_context_id", orgID)
		ctx.Next()
	}
}

// OrgContextID is the organization InjectOrgContext put in the context, or
// nil when there is none.
func OrgContextID(ctx *gin.Context) *uuid.UUID {
	orgID, err := uuid.Parse(ctx.GetString("org_context_id"))
	if err != nil {
		return nil
	}
	return &orgID
}

// resolveOrgID extracts the organization_id from the request. It first checks
// the query parameter, then falls back to the JSON request body. It returns
// the orgID string (empty if not found) and the raw body bytes (nil if the
// body was not read).
func resolveOrgID(ctx *gin.Context) (string, []byte) {
	if orgID := ctx.Query("organization_id"); orgID != "" {
		return orgID, nil
	}

	if ctx.Request.Body == nil {
		return "", nil
	}

	bodyBytes, err := io.ReadAll(ctx.Request.Body)
	if err != nil {
		return "", nil
	}

	var partial struct {
		OrganizationID string `json:"organization_id"`
	}
	if json.Unmarshal(bodyBytes, &partial) == nil && partial.OrganizationID != "" {
		return partial.OrganizationID, bodyBytes
	}

	return "", bodyBytes
}

// InjectEffectivePlan resolves the user's effective subscription plan and stores
// it in the request context. Downstream middleware (RequirePlan) can
// then read it without repeating the resolution logic.
func InjectEffectivePlan(effectivePlanService services.EffectivePlanService) gin.HandlerFunc {
	return func(ctx *gin.Context) {
		userID := ctx.GetString("userId")
		if userID == "" {
			// No authenticated user — let auth middleware handle it
			ctx.Next()
			return
		}

		// Check for org context (set by InjectOrgContext middleware)
		var orgID *uuid.UUID
		if orgContextStr, exists := ctx.Get("org_context_id"); exists {
			if parsed, err := uuid.Parse(orgContextStr.(string)); err == nil {
				orgID = &parsed
			}
		}

		result, err := effectivePlanService.GetUserEffectivePlan(userID, orgID)
		if err != nil {
			// Admin bypass: plan resolution fails for an administrator who is
			// not a member of the organization, so answer with the plan the
			// organization itself holds.
			roles, _ := ctx.Get("userRoles")
			userRoles, _ := roles.([]string)
			if orgID != nil && access.IsAdmin(userRoles) {
				// The service answers the admin bypass too, so the organization's
				// plan — budget, scope, dangling-plan rule — is the one a member
				// would resolve; an error means no usable plan.
				result, _ = effectivePlanService.GetOrganizationPlan(*orgID)
			}

			if result == nil {
				ctx.Set("effective_plan_result", (*services.EffectivePlanResult)(nil))
				utils.Debug("No effective plan for user %s (org context: %v): %v", userID, orgID, err)
				ctx.Next()
				return
			}
		}

		// Store result, source, and backward-compatible plan reference
		ctx.Set("effective_plan_result", result)
		ctx.Set("subscription_plan", result.Plan)
		ctx.Set("planSource", string(result.Source))
		ctx.Next()
	}
}

// RequirePlan aborts the request with 403 if no effective plan was resolved
// by InjectEffectivePlan.
func RequirePlan() gin.HandlerFunc {
	return func(ctx *gin.Context) {
		val, exists := ctx.Get("effective_plan_result")
		if !exists || val == nil {
			errors.Respond(ctx, http.StatusForbidden, services.ErrActiveSubscriptionRequired.Error())
			ctx.Abort()
			return
		}

		result, ok := val.(*services.EffectivePlanResult)
		if !ok || result == nil {
			errors.Respond(ctx, http.StatusForbidden, services.ErrActiveSubscriptionRequired.Error())
			ctx.Abort()
			return
		}

		ctx.Next()
	}
}


// ResolveTerminalPlan resolves the plan that pays for a terminal — its owner's,
// in the organization the terminal is filed under — for routes where the
// request does not name that organization (a resume, a scenario relaunch), and
// applies the dunning gate. On refusal it has answered the request, and
// reports false.
func ResolveTerminalPlan(ctx *gin.Context, db *gorm.DB, userID string, orgID *uuid.UUID) (*services.EffectivePlanResult, bool) {
	planResult, err := services.NewEffectivePlanService(db).GetUserEffectivePlan(userID, orgID)
	if err != nil || planResult == nil || planResult.Plan == nil {
		errors.Respond(ctx, http.StatusForbidden, "No active subscription plan")
		return nil, false
	}
	if GatePastDueBeyondGraceForResult(ctx, planResult) {
		return nil, false
	}
	// Kept where InjectEffectivePlan keeps it, so a refusal written later on
	// this request can say where the plan comes from.
	ctx.Set("effective_plan_result", planResult)
	return planResult, true
}

// EffectivePlanResultOf returns the plan this request resolved, through
// InjectEffectivePlan or ResolveTerminalPlan; nil when none did.
func EffectivePlanResultOf(ctx *gin.Context) *services.EffectivePlanResult {
	result, _ := ctx.Value("effective_plan_result").(*services.EffectivePlanResult)
	return result
}
