package services

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strings"

	access "soli/formations/src/auth/access"
	"soli/formations/src/entityManagement/hooks"
	entityManagementInterfaces "soli/formations/src/entityManagement/interfaces"
	"soli/formations/src/entityManagement/utils"
)

// rolesOrAccess returns the roles an entity's Casbin policies are built from:
// its Roles, or the ones derived from its Access declaration.
func rolesOrAccess(entityName string, roles entityManagementInterfaces.EntityRoles, declared *access.EntityAccess) entityManagementInterfaces.EntityRoles {
	if declared == nil {
		return roles
	}
	if len(roles.Roles) > 0 {
		panic(fmt.Sprintf("entity %q declares both Access and Roles: Roles is derived from Access, drop it", entityName))
	}
	for _, method := range []string{"POST", "PATCH", "DELETE"} {
		if rule := declared.RuleFor(method); rule != nil && rule.AdmitsAnonymous() {
			panic(fmt.Sprintf("entity %q: its %s rule admits anonymous callers; a write needs at least a logged-in member", entityName, method))
		}
	}
	return rolesFromAccess(*declared)
}

// refuseMembershipReadScopeOnAccess: a declared Access replaces
// MembershipConfig in the read scope (ReadScopeFor). An Access entity keeping
// one must say in a Read rule who reads it, and may keep only the fields
// /users/me/permissions reads (table, columns, FeatureProvider): a field only
// the read scope reads would stop applying in silence, such as the GDPR
// narrowing of MemberRowsReadable.
func refuseMembershipReadScopeOnAccess(entityName string, declared *access.EntityAccess, membership *entityManagementInterfaces.MembershipConfig) {
	if declared == nil || membership == nil {
		return
	}
	if declared.Read == nil {
		panic(fmt.Sprintf("entity %q declares Access and a MembershipConfig but no Read rule: Access replaces membership in the read scope, declare who reads in Read", entityName))
	}
	if field := membershipReadScopeField(*membership); field != "" {
		panic(fmt.Sprintf("entity %q declares Access and a MembershipConfig that sets %s: only the membership read scope reads it, and Access replaces that scope, so its Read rule must say it", entityName, field))
	}
}

// membershipReadScopeField names a field of membership that only the
// membership read scope reads, or "" when it sets none.
func membershipReadScopeField(membership entityManagementInterfaces.MembershipConfig) string {
	set := map[string]bool{
		"ReadableAlso":       membership.ReadableAlso != nil,
		"MemberRowsReadable": membership.MemberRowsReadable != nil,
		"OrgAccessEnabled":   membership.OrgAccessEnabled,
		"ManagerRoles":       len(membership.ManagerRoles) > 0,
		"OrgIDViaParent":     membership.OrgIDViaParent != nil,
	}
	for _, field := range slices.Sorted(maps.Keys(set)) {
		if set[field] {
			return field
		}
	}
	return ""
}

// crudMethods is in the order today's Roles strings list them, so derived
// policies are byte-identical to hand-written ones.
var crudMethods = []string{"GET", "POST", "PATCH", "DELETE"}

// rolesFromAccess grants administrators every operation that has a rule, and
// members those whose rule admits them. A role granted nothing gets no key.
func rolesFromAccess(declared access.EntityAccess) entityManagementInterfaces.EntityRoles {
	var memberMethods, adminMethods []string
	for _, method := range crudMethods {
		rule := declared.RuleFor(method)
		if rule == nil {
			continue
		}
		adminMethods = append(adminMethods, method)
		if rule.AdmitsMembers() {
			memberMethods = append(memberMethods, method)
		}
	}
	roles := map[string]string{}
	for role, methods := range map[string][]string{access.RoleMember: memberMethods, access.RoleAdministrator: adminMethods} {
		if len(methods) > 0 {
			roles[role] = "(" + strings.Join(methods, "|") + ")"
		}
	}
	return entityManagementInterfaces.EntityRoles{Roles: roles}
}

var notOffered = access.AccessRule{Type: access.AdminOnly, Description: "No one: the operation is not offered"}

// describeOperation states who may call a CRUD operation: from its declared
// rule when the entity has Access, else derived from Roles and ownership.
func describeOperation(entityName, method string, roles entityManagementInterfaces.EntityRoles, ownership *access.OwnershipConfig, declared *access.EntityAccess) access.AccessRule {
	if declared == nil {
		return deriveAccessRule(roles, method, entityName, ownership)
	}
	rule := declared.RuleFor(method)
	if rule == nil {
		return notOffered
	}
	if _, stamps := rule.(access.CreatorStamp); stamps && method == "POST" {
		// Create forces the owner to the caller, so any member may create.
		return access.AccessRule{Type: access.SelfScoped, Description: "Any logged-in user, recorded as the row's owner"}
	}
	description := rule.Describe()
	if description.Type == access.EntityOwner {
		// A rule does not know the entity it guards; Layer 2's owner check
		// loads the row through this name when an archive action reuses it.
		description.Entity = entityName
	}
	return description
}

// offersArchive reports whether an archivable entity gets its archive and
// unarchive actions: they follow the update rule, so an entity that declares
// Access without one offers no archiving to anyone.
func offersArchive(declared *access.EntityAccess) bool {
	return declared == nil || declared.RuleFor("PATCH") != nil
}

// GetDeclaredAccess returns an entity's Access declaration, or nil.
func (s *EntityRegistrationService) GetDeclaredAccess(name string) *access.EntityAccess {
	return s.declaredAccess[name]
}

// GetAllDeclaredAccess returns the Access declaration of every entity that has
// one, keyed by entity name.
func (s *EntityRegistrationService) GetAllDeclaredAccess() map[string]*access.EntityAccess {
	return maps.Clone(s.declaredAccess)
}

// declaredMemberWritesWithoutBeforeHook lists the mounted writes of an Access
// entity a member may call while no Before hook guards them.
func declaredMemberWritesWithoutBeforeHook(entityName string, declared access.EntityAccess) []string {
	var unguarded []string
	create := declared.RuleFor("POST")
	memberCreates := create != nil && create.AdmitsMembers()
	for _, route := range memberWriteRoutes {
		rule := declared.RuleFor(route.method)
		if rule == nil || !memberMayCall(route.method, rule.AdmitsMembers(), memberCreates) {
			continue
		}
		if !writeIsGuarded(entityName, route.hookType, rule) {
			unguarded = append(unguarded, entityName+" "+route.method)
		}
	}
	return unguarded
}

// writeIsGuarded: a write whose rule narrows who may pass is guarded only by
// the entity's rule hook, which enforces that rule; a write open to every
// member needs some Before hook, as for entities without Access.
func writeIsGuarded(entityName string, hookType hooks.HookType, rule access.Rule) bool {
	registered := hooks.GlobalHookRegistry.GetHooks(entityName, hookType)
	if access.AdmitsEveryMember(rule) {
		return len(registered) > 0
	}
	return slices.ContainsFunc(registered, func(hook hooks.Hook) bool {
		return hook.GetName() == hooks.RuleHookName(entityName)
	})
}

// documentDeclaredAccess writes an Access entity's Swagger from its
// declaration, so it tells what the rules enforce: an operation without a rule
// is not mounted, so it is not documented, and an operation needs a token
// unless its rule admits anonymous callers. Each description is the entity's
// doc, who may call the operation, as the permissions page states it, then the
// operation's note. A text or tag the entity's SwaggerConfig writes wins over
// the generated one.
func documentDeclaredAccess(entityName string, written *entityManagementInterfaces.EntitySwaggerConfig, declared access.EntityAccess, doc string, notes entityManagementInterfaces.OperationNotes) *entityManagementInterfaces.EntitySwaggerConfig {
	if written == nil {
		written = &entityManagementInterfaces.EntitySwaggerConfig{}
	}
	config := &entityManagementInterfaces.EntitySwaggerConfig{
		Tag: cmp.Or(written.Tag, strings.TrimPrefix(ResourceBasePath(entityName), "/")),
	}
	one := withArticle(inWords(entityName))
	document := func(method, summary, note string, writtenOperation *entityManagementInterfaces.SwaggerOperation) *entityManagementInterfaces.SwaggerOperation {
		rule := declared.RuleFor(method)
		if rule == nil {
			return nil
		}
		if writtenOperation == nil {
			writtenOperation = &entityManagementInterfaces.SwaggerOperation{}
		}
		who := describeOperation(entityName, method, entityManagementInterfaces.EntityRoles{}, nil, &declared).Description
		return &entityManagementInterfaces.SwaggerOperation{
			Summary:     cmp.Or(writtenOperation.Summary, summary),
			Description: cmp.Or(writtenOperation.Description, describeForSwagger(doc, whoMayCallLabel(method)+who, note)),
			Tags:        []string{config.Tag},
			Security:    !rule.AdmitsAnonymous(),
		}
	}
	config.GetAll = document("GET", "List "+inWords(Pluralize(entityName)), notes.Read, written.GetAll)
	config.GetOne = document("GET", "Get "+one, notes.Read, written.GetOne)
	config.Create = document("POST", "Create "+one, notes.Create, written.Create)
	config.Update = document("PATCH", "Edit "+one, notes.Update, written.Update)
	config.Delete = document("DELETE", "Delete "+one, notes.Delete, written.Delete)
	return config
}

// describeForSwagger joins the paragraphs of an operation's description,
// skipping the doc and the note when the entity gives none.
func describeForSwagger(doc, whoMayCall, note string) string {
	paragraphs := []string{doc, whoMayCall + ".", note}
	return strings.Join(slices.DeleteFunc(paragraphs, func(p string) bool { return p == "" }), "\n\n")
}

// whoMayCallLabel introduces the rule: on a read, it says which rows the
// caller gets back.
func whoMayCallLabel(method string) string {
	if method == "GET" {
		return "Who may read a row: "
	}
	return "Who may call: "
}

// inWords turns an entity name into lower-case words: "MachineTemplate" →
// "machine template".
func inWords(name string) string {
	return strings.ReplaceAll(utils.PascalToKebab(name), "-", " ")
}

// ponytail: a vowel letter is not a vowel sound ("a ssh key"; "u" is left
// out for "a user setting", at the cost of "a umbrella"); an entity whose
// summaries read wrong writes them in SwaggerConfig.
func withArticle(noun string) string {
	if noun != "" && strings.ContainsAny(noun[:1], "aeio") {
		return "an " + noun
	}
	return "a " + noun
}

// checkRulesAgainstModel lets each declared rule that reads the model's fields
// refuse the boot when they do not fit (access.ModelChecker).
func checkRulesAgainstModel(entityName string, declared *access.EntityAccess, model any) {
	if declared == nil {
		return
	}
	for _, rule := range []access.Rule{declared.Read, declared.Create, declared.Update, declared.Delete, declared.Write} {
		checker, ok := rule.(access.ModelChecker)
		if !ok {
			continue
		}
		if err := checker.CheckModel(model); err != nil {
			panic(fmt.Sprintf("entity %q: %v", entityName, err))
		}
	}
}

// declaredArchivesWithoutBeforeHook lists the archive actions of an archivable
// Access entity a member may call while no Before hook guards them. They
// follow the update rule: a narrowing one needs the rule hook, one that
// admits every member needs some business hook.
func (s *EntityRegistrationService) declaredArchivesWithoutBeforeHook(entityName string, declared access.EntityAccess) []string {
	update := declared.RuleFor("PATCH")
	if !s.IsArchivable(entityName) || update == nil || !update.AdmitsMembers() {
		return nil
	}
	var unguarded []string
	for action, hookType := range map[string]hooks.HookType{"archive": hooks.BeforeArchive, "unarchive": hooks.BeforeUnarchive} {
		if !writeIsGuarded(entityName, hookType, update) {
			unguarded = append(unguarded, entityName+" "+action)
		}
	}
	return unguarded
}
