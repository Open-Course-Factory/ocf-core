package hooks

import (
	"fmt"

	access "soli/formations/src/auth/access"
	entityErrors "soli/formations/src/entityManagement/errors"
)

// ruleHook enforces an entity's declared write rules (EntityAccess) on the
// row the operation touches: the loaded row for update, delete, archive and
// unarchive, the new row for create. It is the Access twin of ownershipHook.
type ruleHook struct {
	entityName string
	rules      map[HookType]access.Rule
}

// writeHookMethods names the declared rule each Before hook enforces. Archive
// and unarchive follow the update rule, through this hook rather than a second
// copy of the rule at Layer 2.
var writeHookMethods = map[HookType]string{
	BeforeCreate: "POST", BeforeUpdate: "PATCH", BeforeDelete: "DELETE",
	BeforeArchive: "PATCH", BeforeUnarchive: "PATCH",
}

// NewRuleHook guards each declared write whose rule narrows who passes. Only a
// rule that says it admits every member (access.AdmitsEveryMember: AnyMember,
// Public) gets no hook: it would refuse no member, and
// MemberWritesWithoutBeforeHook must keep reporting such a write as
// unguarded. Any other rule, custom ones included, is guarded.
func NewRuleHook(entityName string, declared access.EntityAccess) Hook {
	rules := map[HookType]access.Rule{}
	for hookType, method := range writeHookMethods {
		if rule := declared.RuleFor(method); rule != nil && !access.AdmitsEveryMember(rule) {
			rules[hookType] = rule
		}
	}
	return &ruleHook{entityName: entityName, rules: rules}
}

func (h *ruleHook) GetName() string { return RuleHookName(h.entityName) }

func (h *ruleHook) GetEntityName() string { return h.entityName }

func (h *ruleHook) GetHookTypes() []HookType {
	types := make([]HookType, 0, len(h.rules))
	for hookType := range h.rules {
		types = append(types, hookType)
	}
	return types
}

func (h *ruleHook) IsEnabled() bool { return true }

func (h *ruleHook) GetPriority() int { return RightsHookPriority }

func (h *ruleHook) Execute(ctx *HookContext) error {
	rule := h.rules[ctx.HookType]
	if rule == nil {
		return nil
	}
	caller := ruleCaller(ctx)
	row := ctx.NewEntity
	if ctx.HookType == BeforeUpdate {
		row = ctx.OldEntity // NewEntity is the patch
	}
	if stamp, ok := rule.(access.CreatorStamp); ok && ctx.HookType == BeforeCreate {
		stamp.StampCreator(row, caller)
	}
	allowed, err := access.Admits(rule, caller, []any{row})
	if err != nil {
		return err
	}
	if len(allowed) != 1 || !allowed[0] { // a rule answering for no row refuses
		return h.refusal(rule, caller, row)
	}
	return nil
}

// refusal is the rule's own wording when it gives one (access.Refusal), else
// the generic 403.
func (h *ruleHook) refusal(rule access.Rule, caller access.Caller, row any) error {
	if worded, ok := rule.(access.Refusal); ok {
		if err := worded.RefusalFor(caller, row); err != nil {
			return err
		}
	}
	return entityErrors.NewForbiddenError(fmt.Sprintf("permission denied on this %s, allowed: %s", h.entityName, rule.Describe().Description))
}

// ruleCaller is who the rule judges. The system caller is judged as an
// administrator with no user id: it passes every rule but a closed
// AdministratorGate, and a create keeps the owner it names. The role is set
// here only, never on the HookContext other hooks read.
func ruleCaller(ctx *HookContext) access.Caller {
	if ctx.System {
		return access.Caller{Roles: []string{access.RoleAdministrator}}
	}
	return access.Caller{UserID: ctx.UserID, Roles: ctx.UserRoles}
}
