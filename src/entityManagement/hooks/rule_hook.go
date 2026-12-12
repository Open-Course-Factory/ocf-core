package hooks

import (
	"fmt"

	access "soli/formations/src/auth/access"
	entityErrors "soli/formations/src/entityManagement/errors"
)

// ruleHook enforces an entity's declared write rules (EntityAccess) on the
// row the operation touches: the loaded row for update and delete, the new
// row for create. It is the Access twin of ownershipHook.
type ruleHook struct {
	entityName string
	rules      map[HookType]access.Rule
}

var writeHookMethods = map[HookType]string{BeforeCreate: "POST", BeforeUpdate: "PATCH", BeforeDelete: "DELETE"}

// NewRuleHook guards each declared write whose rule narrows who passes. A rule
// of the "public" type (any member, or anyone) gets no hook: it would refuse
// no member, and MemberWritesWithoutBeforeHook must keep reporting such a
// write as unguarded.
func NewRuleHook(entityName string, declared access.EntityAccess) Hook {
	rules := map[HookType]access.Rule{}
	for hookType, method := range writeHookMethods {
		if rule := declared.RuleFor(method); rule != nil && rule.Describe().Type != access.Public {
			rules[hookType] = rule
		}
	}
	return &ruleHook{entityName: entityName, rules: rules}
}

func (h *ruleHook) GetName() string { return h.entityName + "RuleHook" }

func (h *ruleHook) GetEntityName() string { return h.entityName }

func (h *ruleHook) GetHookTypes() []HookType {
	types := make([]HookType, 0, len(h.rules))
	for hookType := range h.rules {
		types = append(types, hookType)
	}
	return types
}

func (h *ruleHook) IsEnabled() bool { return true }

func (h *ruleHook) GetPriority() int { return 10 }

func (h *ruleHook) Execute(ctx *HookContext) error {
	rule := h.rules[ctx.HookType]
	if rule == nil {
		return nil
	}
	row := ctx.NewEntity
	if ctx.HookType == BeforeUpdate {
		row = ctx.OldEntity // NewEntity is the patch
	}
	allowed, err := access.Admits(rule, access.Caller{UserID: ctx.UserID, Roles: ctx.UserRoles}, []any{row})
	if err != nil {
		return err
	}
	if len(allowed) != 1 || !allowed[0] { // a rule answering for no row refuses
		return entityErrors.NewForbiddenError(fmt.Sprintf("permission denied: %s on this %s", rule.Describe().Description, h.entityName))
	}
	return nil
}
