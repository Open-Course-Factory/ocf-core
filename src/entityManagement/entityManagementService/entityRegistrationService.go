package services

import (
	"fmt"
	"maps"
	"reflect"
	"slices"
	access "soli/formations/src/auth/access"
	"soli/formations/src/auth/casdoor"
	"soli/formations/src/auth/interfaces"
	authModels "soli/formations/src/auth/models"
	"soli/formations/src/entityManagement/hooks"
	entityManagementInterfaces "soli/formations/src/entityManagement/interfaces"
	"soli/formations/src/entityManagement/models"
	"soli/formations/src/entityManagement/utils"
	appUtils "soli/formations/src/utils"
	"sort"
	"strings"

	"github.com/gertd/go-pluralize"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// DtoRedactor is invoked by the generic GET handlers AFTER the model has been
// converted to its output DTO, but BEFORE the response is written. It lets a
// module strip sensitive fields from the DTO based on the requesting user's
// authorization (typically read from the gin.Context — userId, userRoles) and
// authorization queries against the supplied database handle.
//
// The DTO is passed by pointer to a typed value (e.g. *dto.ScenarioOutput);
// implementations should do a type assertion. Mutating the DTO in place is
// the expected pattern. Returning an error aborts the request with 500.
//
// The db parameter is the controller's *gorm.DB, passed explicitly so the
// redactor does not depend on a stringly-typed gin.Context key.
type DtoRedactor func(c *gin.Context, dto any, db *gorm.DB) error

// ListScope narrows the generic list handlers to the rows the caller may see
// when the rule is neither one owner column (OwnershipConfig) nor one boolean
// flag (VisibilityScopeConfig). It returns the allowed row ids; nil means
// "unscoped" (typically a platform admin), an empty slice means "nothing".
type ListScope func(c *gin.Context, db *gorm.DB) ([]string, error)

type EntityRegistrationService struct {
	registry            map[string]any
	entityByBasePath    map[string]string
	subEntities         map[string][]any
	swaggerConfigs      map[string]*entityManagementInterfaces.EntitySwaggerConfig
	relationshipFilters map[string][]entityManagementInterfaces.RelationshipFilter
	membershipConfigs   map[string]*entityManagementInterfaces.MembershipConfig
	ownershipConfigs    map[string]*access.OwnershipConfig
	visibilityScopes    map[string]*access.VisibilityScopeConfig
	defaultIncludes     map[string][]string
	typedOps            map[string]entityManagementInterfaces.EntityOperations
	entityRoles         map[string]entityManagementInterfaces.EntityRoles
	dtoRedactors        map[string]DtoRedactor
	listScopes          map[string]ListScope
	itemReadScoped      map[string]bool
	entityActions       map[string][]entityManagementInterfaces.ActionConfig
	archivable          map[string]bool
	computed            map[string]ComputedFields
	filters             map[string]map[string]entityManagementInterfaces.Filter
	declaredAccess      map[string]*access.EntityAccess
}

func NewEntityRegistrationService() *EntityRegistrationService {
	return &EntityRegistrationService{
		registry:            make(map[string]any),
		entityByBasePath:    make(map[string]string),
		subEntities:         make(map[string][]any),
		swaggerConfigs:      make(map[string]*entityManagementInterfaces.EntitySwaggerConfig),
		relationshipFilters: make(map[string][]entityManagementInterfaces.RelationshipFilter),
		membershipConfigs:   make(map[string]*entityManagementInterfaces.MembershipConfig),
		ownershipConfigs:    make(map[string]*access.OwnershipConfig),
		visibilityScopes:    make(map[string]*access.VisibilityScopeConfig),
		defaultIncludes:     make(map[string][]string),
		typedOps:            make(map[string]entityManagementInterfaces.EntityOperations),
		entityRoles:         make(map[string]entityManagementInterfaces.EntityRoles),
		dtoRedactors:        make(map[string]DtoRedactor),
		listScopes:          make(map[string]ListScope),
		itemReadScoped:      make(map[string]bool),
		entityActions:       make(map[string][]entityManagementInterfaces.ActionConfig),
		archivable:          make(map[string]bool),
		computed:            make(map[string]ComputedFields),
		filters:             make(map[string]map[string]entityManagementInterfaces.Filter),
		declaredAccess:      make(map[string]*access.EntityAccess),
	}
}

// Reset clears all registered entities, functions, DTOs, and configurations
// This is primarily used for testing to ensure clean state between test runs
func (s *EntityRegistrationService) Reset() {
	s.registry = make(map[string]any)
	s.entityByBasePath = make(map[string]string)
	s.subEntities = make(map[string][]any)
	s.swaggerConfigs = make(map[string]*entityManagementInterfaces.EntitySwaggerConfig)
	s.relationshipFilters = make(map[string][]entityManagementInterfaces.RelationshipFilter)
	s.membershipConfigs = make(map[string]*entityManagementInterfaces.MembershipConfig)
	s.ownershipConfigs = make(map[string]*access.OwnershipConfig)
	s.visibilityScopes = make(map[string]*access.VisibilityScopeConfig)
	s.defaultIncludes = make(map[string][]string)
	s.typedOps = make(map[string]entityManagementInterfaces.EntityOperations)
	s.entityRoles = make(map[string]entityManagementInterfaces.EntityRoles)
	s.dtoRedactors = make(map[string]DtoRedactor)
	s.listScopes = make(map[string]ListScope)
	s.itemReadScoped = make(map[string]bool)
	s.entityActions = make(map[string][]entityManagementInterfaces.ActionConfig)
	s.archivable = make(map[string]bool)
	s.computed = make(map[string]ComputedFields)
	s.filters = make(map[string]map[string]entityManagementInterfaces.Filter)
	s.declaredAccess = make(map[string]*access.EntityAccess)
}

// UnregisterEntity removes all registrations for a specific entity
// This is primarily used for testing to clean up after individual tests
func (s *EntityRegistrationService) UnregisterEntity(name string) {
	delete(s.registry, name)
	delete(s.entityByBasePath, ResourceBasePath(name))
	delete(s.subEntities, name)
	delete(s.swaggerConfigs, name)
	delete(s.relationshipFilters, name)
	delete(s.membershipConfigs, name)
	delete(s.ownershipConfigs, name)
	delete(s.visibilityScopes, name)
	delete(s.defaultIncludes, name)
	delete(s.typedOps, name)
	delete(s.entityRoles, name)
	delete(s.dtoRedactors, name)
	delete(s.listScopes, name)
	delete(s.itemReadScoped, name)
	delete(s.entityActions, name)
	delete(s.archivable, name)
	delete(s.computed, name)
	delete(s.filters, name)
	delete(s.declaredAccess, name)
}

func (s *EntityRegistrationService) RegisterEntityInterface(name string, entityType any) {
	basePath := ResourceBasePath(name)
	if other, taken := s.entityByBasePath[basePath]; taken && other != name {
		panic(fmt.Sprintf("entity %q: base path %s is already registered as %q", name, basePath, other))
	}
	s.registry[name] = entityType
	s.entityByBasePath[basePath] = name
}

// EntityNameByBasePath is the inverse of ResourceBasePath over the registered
// entities, e.g. "/usage-metrics" → "UsageMetrics".
func (s *EntityRegistrationService) EntityNameByBasePath(basePath string) (string, bool) {
	name, ok := s.entityByBasePath[basePath]
	return name, ok
}

func (s *EntityRegistrationService) RegisterSubEntites(name string, subEntities []any) {
	s.subEntities[name] = subEntities
}

func (s *EntityRegistrationService) registerSwaggerConfig(name string, config *entityManagementInterfaces.EntitySwaggerConfig) {
	s.swaggerConfigs[name] = config
	appUtils.Debug("Swagger config registered for entity: %s (tag: %s)", name, config.Tag)
}

func (s *EntityRegistrationService) GetSwaggerConfig(name string) *entityManagementInterfaces.EntitySwaggerConfig {
	return s.swaggerConfigs[name]
}

func (s *EntityRegistrationService) GetAllSwaggerConfigs() map[string]*entityManagementInterfaces.EntitySwaggerConfig {
	// Retourner une copie pour éviter les modifications externes
	result := make(map[string]*entityManagementInterfaces.EntitySwaggerConfig)
	maps.Copy(result, s.swaggerConfigs)
	return result
}

func (s *EntityRegistrationService) GetEntityInterface(name string) (any, bool) {
	entityType, exists := s.registry[name]
	return entityType, exists
}

// EntityNameOfModel returns the name modelType is registered under, which
// need not be its Go type name (UserSettings is "UserSetting").
//
// ponytail: a scan of the registry per call, fine for the few dozen entities;
// keep a type index beside the registry if a profile ever shows it.
func (s *EntityRegistrationService) EntityNameOfModel(modelType reflect.Type) (string, bool) {
	for name, model := range s.registry {
		if reflect.Indirect(reflect.ValueOf(model)).Type() == modelType {
			return name, true
		}
	}
	return "", false
}

// EntityModels returns the model of every registered entity.
func (s *EntityRegistrationService) EntityModels() []any {
	return slices.Collect(maps.Values(s.registry))
}

func (s *EntityRegistrationService) GetSubEntites(entityName string) []any {
	return s.subEntities[entityName]
}

func (s *EntityRegistrationService) RegisterRelationshipFilters(name string, filters []entityManagementInterfaces.RelationshipFilter) {
	s.relationshipFilters[name] = filters
}

func (s *EntityRegistrationService) GetRelationshipFilters(name string) []entityManagementInterfaces.RelationshipFilter {
	return s.relationshipFilters[name]
}

// RegisterMembershipConfig registers a membership configuration for an entity
func (s *EntityRegistrationService) RegisterMembershipConfig(name string, config *entityManagementInterfaces.MembershipConfig) {
	if config != nil {
		s.membershipConfigs[name] = config
		appUtils.Debug("Membership config registered for entity: %s (table: %s)", name, config.MemberTable)
	}
}

// GetMembershipConfig retrieves the membership configuration for an entity
func (s *EntityRegistrationService) GetMembershipConfig(name string) *entityManagementInterfaces.MembershipConfig {
	return s.membershipConfigs[name]
}

// RegisterDefaultIncludes stores the default relations to preload for an entity
func (s *EntityRegistrationService) RegisterDefaultIncludes(name string, includes []string) {
	if includes != nil && len(includes) > 0 {
		s.defaultIncludes[name] = includes
		appUtils.Debug("Default includes registered for entity: %s -> %v", name, includes)
	}
}

// GetDefaultIncludes retrieves the default relations to preload for an entity
func (s *EntityRegistrationService) GetDefaultIncludes(name string) []string {
	return s.defaultIncludes[name]
}

// HasMembershipConfig checks if an entity has a membership configuration
func (s *EntityRegistrationService) HasMembershipConfig(name string) bool {
	return s.membershipConfigs[name] != nil
}

// RegisterOwnershipConfig stores an entity's ownership configuration so the
// generic read handlers can consult it (e.g. to scope list/get to the owner).
// The write-side ownership hooks are wired separately from this registry.
func (s *EntityRegistrationService) RegisterOwnershipConfig(name string, config *access.OwnershipConfig) {
	if config != nil {
		s.ownershipConfigs[name] = config
		appUtils.Debug("Ownership config registered for entity: %s (field: %s)", name, config.OwnerField)
	}
}

// GetOwnershipConfig retrieves the ownership configuration for an entity, or nil.
func (s *EntityRegistrationService) GetOwnershipConfig(name string) *access.OwnershipConfig {
	return s.ownershipConfigs[name]
}

// GetAllOwnershipConfigs returns a copy of the entityName→OwnershipConfig map for
// every entity that declared one. RegisterOwnershipHooks walks this at startup to
// wire the write-side ownership hooks from the declarative configs.
func (s *EntityRegistrationService) GetAllOwnershipConfigs() map[string]*access.OwnershipConfig {
	result := make(map[string]*access.OwnershipConfig, len(s.ownershipConfigs))
	maps.Copy(result, s.ownershipConfigs)
	return result
}

// RegisterVisibilityScope stores an entity's boolean-flag read scope so the
// generic GET handlers can hide rows whose flag is false from non-admin callers.
func (s *EntityRegistrationService) RegisterVisibilityScope(name string, config *access.VisibilityScopeConfig) {
	if config != nil {
		s.visibilityScopes[name] = config
		appUtils.Debug("Visibility scope registered for entity: %s (field: %s)", name, config.Field)
	}
}

// GetVisibilityScope retrieves the visibility-scope config for an entity, or nil.
func (s *EntityRegistrationService) GetVisibilityScope(name string) *access.VisibilityScopeConfig {
	return s.visibilityScopes[name]
}

// RegisterArchivable records whether an entity opted into archiving. The generic
// list handler and the swagger generator consult it.
func (s *EntityRegistrationService) RegisterArchivable(name string, on bool) {
	if on {
		s.archivable[name] = true
		return
	}
	delete(s.archivable, name)
}

// IsArchivable reports whether the named entity opted into archiving. Unknown
// entities are not archivable.
func (s *EntityRegistrationService) IsArchivable(name string) bool {
	return s.archivable[name]
}

// ArchivableEntitiesWithoutBeforeArchiveHook lists, sorted, the archivable
// entities that have no BeforeArchive hook. Archive access is derived from the
// PATCH rule, which for SelfScoped entities is open to every member at Layer 2;
// such an entity relies entirely on its hook to refuse callers who may not
// manage the row, so having none is almost certainly a mistake.
func (s *EntityRegistrationService) ArchivableEntitiesWithoutBeforeArchiveHook() []string {
	var unguarded []string
	for name := range s.archivable {
		if len(hooks.GlobalHookRegistry.GetHooks(name, hooks.BeforeArchive)) == 0 {
			unguarded = append(unguarded, name)
		}
	}
	sort.Strings(unguarded)
	return unguarded
}

// WarnArchivableEntitiesWithoutBeforeArchiveHook logs one warning per unguarded
// archivable entity. Call it once at startup, after every module has registered
// its hooks.
func (s *EntityRegistrationService) WarnArchivableEntitiesWithoutBeforeArchiveHook() {
	for _, name := range s.ArchivableEntitiesWithoutBeforeArchiveHook() {
		appUtils.Warn("Entity %s is archivable but registers no BeforeArchive hook: archive access is only as strict as its PATCH rule", name)
	}
}

// memberWriteRoutes pairs each generic write route with the SwaggerConfig
// operation that mounts it and the Before hook that runs on it. The generic
// router mounts no PUT, so PUT is absent.
var memberWriteRoutes = []struct {
	method    string
	hookType  hooks.HookType
	operation func(*entityManagementInterfaces.EntitySwaggerConfig) *entityManagementInterfaces.SwaggerOperation
}{
	{"POST", hooks.BeforeCreate, func(c *entityManagementInterfaces.EntitySwaggerConfig) *entityManagementInterfaces.SwaggerOperation {
		return c.Create
	}},
	{"PATCH", hooks.BeforeUpdate, func(c *entityManagementInterfaces.EntitySwaggerConfig) *entityManagementInterfaces.SwaggerOperation {
		return c.Update
	}},
	{"DELETE", hooks.BeforeDelete, func(c *entityManagementInterfaces.EntitySwaggerConfig) *entityManagementInterfaces.SwaggerOperation {
		return c.Delete
	}},
}

// MemberWritesWithoutBeforeHook lists, sorted as "Entity METHOD", every mounted
// generic write route that a member may call while no Before hook runs on it:
// its Casbin roles grant member the method, or it is mounted without auth at
// all (Security false). Layer 2 never enforces entity CRUD routes (#544), so
// such a route lets any user write any row. An OwnershipConfig counts once
// RegisterOwnershipHooks has turned it into hooks, so call this after it.
func (s *EntityRegistrationService) MemberWritesWithoutBeforeHook() []string {
	var unguarded []string
	for name, roles := range s.entityRoles {
		if declared := s.declaredAccess[name]; declared != nil {
			unguarded = append(unguarded, declaredMemberWritesWithoutBeforeHook(name, *declared)...)
			unguarded = append(unguarded, s.declaredArchivesWithoutBeforeHook(name, *declared)...)
			continue
		}
		config := s.swaggerConfigs[name]
		if config == nil {
			continue // no SwaggerConfig, no generic CRUD route mounted
		}
		memberCreates := config.Create != nil && (!config.Create.Security || memberHasMethod(roles, "POST"))
		for _, route := range memberWriteRoutes {
			op := route.operation(config)
			if op == nil || !memberMayCall(route.method, !op.Security || memberHasMethod(roles, route.method), memberCreates) {
				continue
			}
			if len(hooks.GlobalHookRegistry.GetHooks(name, route.hookType)) == 0 {
				unguarded = append(unguarded, name+" "+route.method)
			}
		}
	}
	sort.Strings(unguarded)
	return unguarded
}

// memberMayCall reports whether a member reaches a mounted write route: the
// method is granted to members, or they may create rows, since a member's
// generic create grants them PATCH and DELETE on that row
// (AddDefaultAccessesForEntity), whatever the declared roles or rules say.
func memberMayCall(method string, memberGranted, memberCreates bool) bool {
	return memberGranted || (memberCreates && method != "POST")
}

// WarnMemberWritesWithoutBeforeHook logs one warning per unguarded member write.
// Call it once at startup, after every module has registered its hooks.
func (s *EntityRegistrationService) WarnMemberWritesWithoutBeforeHook() {
	for _, write := range s.MemberWritesWithoutBeforeHook() {
		appUtils.Warn("%s is open to every member: no Before hook guards it and Layer 2 does not enforce entity CRUD routes", write)
	}
}

// SetDefaultEntityAccesses est une version publique pour les tests qui accepte un enforcer
func (s *EntityRegistrationService) SetDefaultEntityAccesses(entityName string, roles entityManagementInterfaces.EntityRoles, enforcer interfaces.EnforcerInterface) {
	s.setDefaultEntityAccesses(entityName, roles, enforcer)
}

func (s *EntityRegistrationService) setDefaultEntityAccesses(entityName string, roles entityManagementInterfaces.EntityRoles, enforcer interfaces.EnforcerInterface) {
	if enforcer == nil {
		appUtils.Warn("Enforcer is nil, skipping access setup")
		return
	}

	errLoadingPolicy := enforcer.LoadPolicy()
	if errLoadingPolicy != nil {
		appUtils.Error("Failed to load policy for entity %s: %v", entityName, errLoadingPolicy)
		return
	}
	rolesMap := roles.Roles

	basePath := "/api/v1" + ResourceBasePath(entityName)
	apiGroupPath := basePath + "/:id" // Match single resource by ID only (not sub-paths)
	apiListPath := basePath           // List endpoint without wildcard

	appUtils.Info("Setting up entity access for %s at %s and %s", entityName, apiListPath, apiGroupPath)

	for ocfRoleName, accessGiven := range rolesMap {
		// Reconcile OCF role policies: only update if DB differs from code
		reconcileEntityPolicy(enforcer, ocfRoleName, apiListPath, accessGiven)
		reconcileEntityPolicy(enforcer, ocfRoleName, apiGroupPath, accessGiven)

		// Reconcile corresponding Casdoor role policies
		casdoorRoles := authModels.GetCasdoorRolesForOCFRole(authModels.RoleName(ocfRoleName))
		for _, casdoorRole := range casdoorRoles {
			reconcileEntityPolicy(enforcer, casdoorRole, apiListPath, accessGiven)
			reconcileEntityPolicy(enforcer, casdoorRole, apiGroupPath, accessGiven)
		}
	}

	appUtils.Info("Completed entity access setup for %s", entityName)
}

// reconcileEntityPolicy idempotently registers the entity CRUD policy for the
// exact (role, path, method) triple. Delegates to access.ReconcilePolicy — the
// single reconciler — so the entity path shares the #297 wipe-safe behavior
// (never removes sibling methods; a code-removed method lingers as a harmless
// over-grant, detectable via ValidatePermissionSetup).
func reconcileEntityPolicy(enforcer interfaces.EnforcerInterface, role, path, method string) {
	access.ReconcilePolicy(enforcer, role, path, method)
}

func Pluralize(entityName string) string {
	client := pluralize.NewClient()
	plural := client.Plural(entityName)
	return plural
}

// ResourceBasePath derives an entity's REST base path (leading slash, no
// /api/v1 prefix) from its registration name, e.g. "EmailTemplate" →
// "/email-templates". This is the single source of truth shared by the Casbin
// policy setup (setDefaultEntityAccesses) and the route generator, so the two
// can never derive divergent paths for the same entity.
func ResourceBasePath(entityName string) string {
	return "/" + utils.PascalToKebab(Pluralize(entityName))
}

// ActionRelativePath returns an action's path relative to its entity base path.
// Item-scoped actions hang off a single instance (/:id/<name>); collection-scoped
// actions hang off the collection (/<name>).
func ActionRelativePath(a entityManagementInterfaces.ActionConfig) string {
	if a.Scope == entityManagementInterfaces.ActionScopeItem {
		return "/:id/" + a.Name
	}
	return "/" + a.Name
}

// ValidateActionConfig returns a descriptive error when a declared action is
// missing a required field (Name, Method, Role, Access.Type, or Handler). It is
// called at registration so a misdeclared action fails fast rather than booting
// silently as an unauthorized or unmountable route; the error names the entity
// and the offending field to keep the startup log actionable.
func ValidateActionConfig(entityName string, a entityManagementInterfaces.ActionConfig) error {
	switch {
	case a.Name == "":
		return fmt.Errorf("entity %q: action config is missing Name", entityName)
	case a.Method == "":
		return fmt.Errorf("entity %q: action %q is missing Method", entityName, a.Name)
	case a.Role == "":
		return fmt.Errorf("entity %q: action %q is missing Role", entityName, a.Name)
	case a.Access.Type == "":
		return fmt.Errorf("entity %q: action %q is missing Access.Type", entityName, a.Name)
	case a.Handler == nil:
		return fmt.Errorf("entity %q: action %q has a nil Handler", entityName, a.Name)
	}
	return nil
}

// normalizeActionConfig canonicalizes an action's HTTP method (trim + uppercase).
// It is the single source of truth for method normalization, shared by both
// registration entry points so the Casbin triple, the RouteRegistry key, and the
// gin mount can never derive divergent methods for the same action.
func normalizeActionConfig(a entityManagementInterfaces.ActionConfig) entityManagementInterfaces.ActionConfig {
	a.Method = strings.ToUpper(strings.TrimSpace(a.Method))
	return a
}

// RegisterEntityActions normalizes, validates, and stores the custom actions
// declared for an entity, returning the normalized slice so callers can wire the
// same values into access setup without a second copy of the normalization rule.
// A misdeclared action panics (startup fail-fast).
func (s *EntityRegistrationService) RegisterEntityActions(name string, actions []entityManagementInterfaces.ActionConfig) []entityManagementInterfaces.ActionConfig {
	if len(actions) == 0 {
		return nil
	}
	normalized := make([]entityManagementInterfaces.ActionConfig, len(actions))
	for i, a := range actions {
		a = normalizeActionConfig(a)
		if err := ValidateActionConfig(name, a); err != nil {
			panic(err)
		}
		normalized[i] = a
	}
	s.entityActions[name] = normalized
	return normalized
}

// GetActions returns the custom actions declared for an entity, or nil if none.
func (s *EntityRegistrationService) GetActions(name string) []entityManagementInterfaces.ActionConfig {
	return s.entityActions[name]
}

// GetAllActions returns a copy of the entityName→actions map for every entity
// that declared at least one action.
func (s *EntityRegistrationService) GetAllActions() map[string][]entityManagementInterfaces.ActionConfig {
	result := make(map[string][]entityManagementInterfaces.ActionConfig, len(s.entityActions))
	maps.Copy(result, s.entityActions)
	return result
}

// SetEntityActionAccesses registers, for each declared action, the Layer 1
// Casbin policy and Layer 2 RoutePermission (keyed under the entity name as its
// category) so custom actions are authorized exactly like CRUD routes.
func (s *EntityRegistrationService) SetEntityActionAccesses(entityName string, actions []entityManagementInterfaces.ActionConfig, enforcer interfaces.EnforcerInterface) {
	// Normalize + validate up front, ahead of the early-returns below: this entry
	// point is independently callable, and a misdeclared action must fail fast
	// (panic) even when the enforcer is nil — otherwise the nil-enforcer return
	// would let a bad declaration boot silently.
	normalized := make([]entityManagementInterfaces.ActionConfig, 0, len(actions))
	for _, a := range actions {
		a = normalizeActionConfig(a)
		if err := ValidateActionConfig(entityName, a); err != nil {
			panic(err)
		}
		normalized = append(normalized, a)
	}

	if len(normalized) == 0 {
		return
	}
	if enforcer == nil {
		appUtils.Warn("Enforcer is nil, skipping action access setup for %s", entityName)
		return
	}

	basePath := "/api/v1" + ResourceBasePath(entityName)
	perms := make([]access.RoutePermission, 0, len(normalized))
	for _, a := range normalized {
		perms = append(perms, access.RoutePermission{
			Path:        basePath + ActionRelativePath(a),
			Method:      a.Method,
			Role:        a.Role,
			Access:      a.Access,
			Description: a.Description,
		})
	}
	access.RegisterEnforced(enforcer, entityName, perms...)
}

// GetAllEntityRoles returns the roles configuration for all registered entities
func (s *EntityRegistrationService) GetAllEntityRoles() map[string]entityManagementInterfaces.EntityRoles {
	result := make(map[string]entityManagementInterfaces.EntityRoles)
	maps.Copy(result, s.entityRoles)
	return result
}

// GetEntityOps returns the typed operations for the named entity, if registered.
func (s *EntityRegistrationService) GetEntityOps(name string) (entityManagementInterfaces.EntityOperations, bool) {
	ops, ok := s.typedOps[name]
	return ops, ok
}

// RegisterDtoRedactor registers a redactor invoked by the generic GET handlers
// after model→DTO conversion. Use this to strip sensitive fields from the DTO
// based on the requesting user's authorization (e.g. hide step content from
// non-managers in scenarios).
func (s *EntityRegistrationService) RegisterDtoRedactor(name string, r DtoRedactor) {
	if r == nil {
		return
	}
	s.dtoRedactors[name] = r
	appUtils.Debug("DTO redactor registered for entity: %s", name)
}

// GetDtoRedactor returns the redactor for the named entity, if any.
func (s *EntityRegistrationService) GetDtoRedactor(name string) (DtoRedactor, bool) {
	r, ok := s.dtoRedactors[name]
	return r, ok
}

// RegisterListScope registers the id filter the generic list handlers apply
// before querying. Pair it with a DtoRedactor when single-row reads must also
// be narrowed: the scope decides which rows exist, the redactor what they show.
func (s *EntityRegistrationService) RegisterListScope(name string, scope ListScope) {
	if scope == nil {
		return
	}
	s.listScopes[name] = scope
	appUtils.Debug("List scope registered for entity: %s", name)
}

// RegisterReadScope registers scope as the list scope and also holds GET /:id
// to it: a row outside the scope reads as missing. For an entity whose rows
// are all-or-nothing, with nothing a redactor could strip down to.
func (s *EntityRegistrationService) RegisterReadScope(name string, scope ListScope) {
	if scope == nil {
		return
	}
	s.RegisterListScope(name, scope)
	s.itemReadScoped[name] = true
}

// ItemReadScope returns the scope GET /:id is held to, if any
// (RegisterReadScope).
func (s *EntityRegistrationService) ItemReadScope(name string) (ListScope, bool) {
	if !s.itemReadScoped[name] {
		return nil, false
	}
	return s.GetListScope(name)
}

// GetListScope returns the list scope for the named entity, if any.
func (s *EntityRegistrationService) GetListScope(name string) (ListScope, bool) {
	scope, ok := s.listScopes[name]
	return scope, ok
}

// RegisterTypedEntity registers an entity using type-safe generics.
func RegisterTypedEntity[M entityManagementInterfaces.EntityModel, C any, E any, O any](
	service *EntityRegistrationService,
	name string,
	reg entityManagementInterfaces.TypedEntityRegistration[M, C, E, O],
) {
	// Create typed operations bridge
	ops := entityManagementInterfaces.NewTypedEntityOps[M, C, E, O](reg.Converters)
	service.typedOps[name] = ops

	// Populate registry with a zero-value model instance. One model type names
	// one entity: includes find their entity through it (EntityNameOfModel).
	if other, taken := service.EntityNameOfModel(reflect.TypeFor[M]()); taken && other != name {
		panic(fmt.Sprintf("entity %q: model %s is already registered as %q", name, reflect.TypeFor[M](), other))
	}
	service.RegisterEntityInterface(name, *new(M))

	// Register optional configs
	service.RegisterSubEntites(name, reg.SubEntities)
	service.RegisterRelationshipFilters(name, reg.RelationshipFilters)
	service.RegisterMembershipConfig(name, reg.MembershipConfig)
	service.RegisterOwnershipConfig(name, reg.OwnershipConfig)
	service.RegisterVisibilityScope(name, reg.VisibilityScope)
	service.RegisterDefaultIncludes(name, reg.DefaultIncludes)
	registerPageExtensions(service, name, reg)

	reg.Roles = rolesOrAccess(name, reg.Roles, reg.Access)
	refuseMembershipReadScopeOnAccess(name, reg.Access, reg.MembershipConfig)
	checkRulesAgainstModel(name, reg.Access, *new(M))
	if reg.Access != nil {
		service.declaredAccess[name] = reg.Access
		reg.SwaggerConfig = documentDeclaredAccess(name, reg.SwaggerConfig, *reg.Access, reg.Doc, reg.Notes)
	}

	// Swagger config
	if reg.SwaggerConfig != nil {
		if reg.SwaggerConfig.EntityName == "" {
			reg.SwaggerConfig.EntityName = name
		}
		service.registerSwaggerConfig(name, reg.SwaggerConfig)
	} else {
		appUtils.Debug("Entity %s registered without Swagger documentation", name)
	}

	// Store entity roles for security admin panel
	service.entityRoles[name] = reg.Roles

	// Set up access policies
	service.setDefaultEntityAccesses(name, reg.Roles, casdoor.Enforcer)

	// Describe the CRUD rules on the permission reference page. Documentation
	// only: Layer 2 does not enforce them, the entity's hooks do.
	access.RouteRegistry.RegisterEntity(access.EntityCRUDPermissions{
		Entity: name,
		Create: describeOperation(name, "POST", reg.Roles, reg.OwnershipConfig, reg.Access),
		Read:   describeOperation(name, "GET", reg.Roles, reg.OwnershipConfig, reg.Access),
		Update: describeOperation(name, "PATCH", reg.Roles, reg.OwnershipConfig, reg.Access),
		Delete: describeOperation(name, "DELETE", reg.Roles, reg.OwnershipConfig, reg.Access),
	})

	if reg.Archivable {
		assertModelIsArchivable[M](name)
		service.RegisterArchivable(name, true)
		if offersArchive(reg.Access) {
			reg.Actions = append(reg.Actions, archiveActions(name, reg.Roles, reg.OwnershipConfig, reg.Access, *new(O))...)
		}
	}

	// Store custom actions and set up their Layer 1 / Layer 2 access policies.
	// Normalization/validation happens once in RegisterEntityActions; feed the
	// normalized slice into access setup so both see the same uppercase method.
	normalizedActions := service.RegisterEntityActions(name, reg.Actions)
	service.SetEntityActionAccesses(name, normalizedActions, casdoor.Enforcer)
}

// deriveAccessRule describes an entity CRUD operation for the permission
// reference page, from the RBAC role config and optional ownership config.
func deriveAccessRule(roles entityManagementInterfaces.EntityRoles, method string, entityName string, ownershipConfig *access.OwnershipConfig) access.AccessRule {
	if !memberHasMethod(roles, method) {
		return access.AccessRule{Type: access.AdminOnly}
	}

	// Member has access — check if an ownership hook protects this operation
	if ownershipConfig != nil {
		opMap := map[string]string{"GET": "read", "POST": "create", "PATCH": "update", "DELETE": "delete"}
		if op, ok := opMap[method]; ok {
			for _, configOp := range ownershipConfig.Operations {
				if configOp == op {
					if op == "create" {
						return access.AccessRule{Type: access.SelfScoped}
					}
					return access.AccessRule{
						Type:   access.EntityOwner,
						Entity: entityName,
						Field:  ownershipConfig.OwnerField,
					}
				}
			}
		}
	}

	return access.AccessRule{Type: access.Public}
}

// memberHasMethod reports whether the entity's Casbin role config grants the
// member role the given HTTP method.
func memberHasMethod(roles entityManagementInterfaces.EntityRoles, method string) bool {
	return strings.Contains(roles.Roles[access.RoleMember], method)
}

// assertModelIsArchivable fails at boot, not at first request, when an entity
// declares Archivable without embedding models.Archivable.
func assertModelIsArchivable[M any](entityName string) {
	if _, ok := any(*new(M)).(models.ArchivableModel); !ok {
		panic(fmt.Sprintf("entity %q is registered as Archivable but %T does not embed models.Archivable", entityName, *new(M)))
	}
}

// archiveActionHandlerFactory builds the handler behind the synthesized
// archive/unarchive actions. It is installed by the routes package (which owns
// the generic handlers and cannot be imported from here) and resolved lazily at
// mount time, so registering an archivable entity never needs the routes
// package linked — only mounting its routes does.
var archiveActionHandlerFactory func(entityName string, archive bool) entityManagementInterfaces.ActionHandlerFactory

// SetArchiveActionHandlerFactory installs the archive action handler builder.
func SetArchiveActionHandlerFactory(f func(entityName string, archive bool) entityManagementInterfaces.ActionHandlerFactory) {
	archiveActionHandlerFactory = f
}

// archiveActions synthesizes the two item actions an archivable entity gets.
// Role and Access are derived from the entity's PATCH permission: whoever may
// update the row may archive it, at both layers. Entity-specific refusals
// belong in a BeforeArchive hook.
func archiveActions(entityName string, roles entityManagementInterfaces.EntityRoles, ownership *access.OwnershipConfig, declared *access.EntityAccess, responseDto any) []entityManagementInterfaces.ActionConfig {
	role := access.RoleAdministrator
	if memberHasMethod(roles, "PATCH") {
		role = access.RoleMember
	}
	accessRule := describeOperation(entityName, "PATCH", roles, ownership, declared)
	if declared != nil {
		// The entity's rule hook enforces the update rule on BeforeArchive and
		// BeforeUnarchive; Layer 2 only documents it, so the rule is never
		// checked from a second copy that could disagree.
		accessRule = access.AccessRule{Type: access.Public, Description: accessRule.Description}
	}

	action := func(name, description string, archive bool) entityManagementInterfaces.ActionConfig {
		return entityManagementInterfaces.ActionConfig{
			Name:        name,
			Method:      "POST",
			Scope:       entityManagementInterfaces.ActionScopeItem,
			Handler:     lazyArchiveActionHandler(entityName, archive),
			Role:        role,
			Access:      accessRule,
			Description: description,
			ResponseDTO: responseDto,
		}
	}
	return []entityManagementInterfaces.ActionConfig{
		action("archive", "Archive the "+entityName+": it stays readable by id but leaves the default list", true),
		action("unarchive", "Put an archived "+entityName+" back in service", false),
	}
}

func lazyArchiveActionHandler(entityName string, archive bool) entityManagementInterfaces.ActionHandlerFactory {
	return func(db *gorm.DB) gin.HandlerFunc {
		if archiveActionHandlerFactory == nil {
			panic(fmt.Sprintf("entity %q is Archivable but no archive action handler is installed (the routes package must be linked before routes are mounted)", entityName))
		}
		return archiveActionHandlerFactory(entityName, archive)(db)
	}
}

var GlobalEntityRegistrationService = NewEntityRegistrationService()
