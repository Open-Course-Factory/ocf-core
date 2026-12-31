package authorization_tests

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"runtime"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"

	"soli/formations/src/auth/access"
	"soli/formations/src/auth/casdoor"
	"soli/formations/src/auth/mocks"
	ems "soli/formations/src/entityManagement/entityManagementService"
	"soli/formations/src/entityManagement/hooks"
	controller "soli/formations/src/entityManagement/routes"
	"soli/formations/src/entityManagement/swagger"
)

// The golden file records, for every registered entity, what its registration
// produces: Casbin policies, mounted routes and whether they need a login, the
// permissions page entry, and the Swagger operations. A change to how entities
// declare their rights must leave it unchanged, or show the change as a diff.
//
// Regenerate with: UPDATE_ENTITY_RIGHTS_SNAPSHOT=1 go test ./tests/authorization/ -run TestEntityRightsSnapshot
const entityRightsGolden = "testdata/entity_rights.golden"

func snapshotLoginMiddleware(c *gin.Context)    { c.Next() }
func snapshotIdentifyMiddleware(c *gin.Context) { c.Next() }

func TestEntityRightsSnapshot_RealRegistry_MatchesGolden(t *testing.T) {
	got := renderEntityRightsSnapshot(t)

	if os.Getenv("UPDATE_ENTITY_RIGHTS_SNAPSHOT") != "" {
		require.NoError(t, os.MkdirAll("testdata", 0o755))
		require.NoError(t, os.WriteFile(entityRightsGolden, []byte(got), 0o644))
		return
	}
	want, err := os.ReadFile(entityRightsGolden)
	require.NoError(t, err, "golden file missing: run with UPDATE_ENTITY_RIGHTS_SNAPSHOT=1")
	assert.Equal(t, string(want), got, "entity rights changed: review the diff, then regenerate with UPDATE_ENTITY_RIGHTS_SNAPSHOT=1")
}

func renderEntityRightsSnapshot(t *testing.T) string {
	t.Helper()
	access.RouteRegistry.Reset()
	t.Cleanup(access.RouteRegistry.Reset)
	bootProductionEntitiesAndHooks(t)
	enforcer := casdoor.Enforcer.(*mocks.MockEnforcer)

	lines := map[string][]string{}
	add := func(entity, line string) {
		if !slices.Contains(lines[entity], line) {
			lines[entity] = append(lines[entity], line)
		}
	}
	entityOf := entityByPath()

	for _, call := range enforcer.AddPolicyCalls {
		path := fmt.Sprint(call[1])
		if entity := entityOf(strings.TrimPrefix(path, "/api/v1")); entity != "" {
			add(entity, fmt.Sprintf("casbin %v %v %v", call[0], path, call[2]))
		}
	}
	for route, login := range mountedEntityRoutes(t) {
		method, path, _ := strings.Cut(route, " ")
		if entity := entityOf(path); entity != "" {
			add(entity, fmt.Sprintf("route %s %s %s", method, path, login))
		}
	}
	reference := access.RouteRegistry.GetReference()
	for _, e := range reference.Entities {
		add(e.Entity, fmt.Sprintf("page create=%s read=%s update=%s delete=%s",
			describeRule(e.Create), describeRule(e.Read), describeRule(e.Update), describeRule(e.Delete)))
	}
	for _, category := range reference.Categories {
		for _, r := range category.Routes {
			if entity := entityOf(strings.TrimPrefix(r.Path, "/api/v1")); entity != "" {
				add(entity, fmt.Sprintf("action %s %s role=%s access=%s", r.Method, r.Path, r.Role, describeRule(r.Access)))
			}
		}
	}
	for path, item := range swagger.NewDocumentationGenerator().GenerateOpenAPISpec()["paths"].(map[string]any) {
		entity := entityOf(strings.ReplaceAll(path, "{id}", ":id"))
		for method, op := range item.(map[string]any) {
			security := "open"
			if _, ok := op.(map[string]any)["security"]; ok {
				security = "bearer"
			}
			add(entity, fmt.Sprintf("swagger %s %s %s", strings.ToUpper(method), path, security))
			add(entity, "swagger "+strings.ToUpper(method)+" "+path+" "+describeSwaggerOperation(op.(map[string]any)))
		}
	}

	for relation := range controller.IncludesReadWhole {
		model, field, _ := strings.Cut(relation, ".")
		add(model, "include-read-whole "+field)
	}
	for entity := range ems.GlobalEntityRegistrationService.GetAllEntityRoles() {
		add(entity, "read-scope "+readScopeMechanism(entity))
		add(entity, "redactor "+dtoRedactorName(entity))
		if _, ok := ems.GlobalEntityRegistrationService.GetComputed(entity); ok {
			// Computed may hide fields too (ScenarioStepQuestion's answer keys).
			add(entity, "computed declared")
		}
		for param := range ems.GlobalEntityRegistrationService.GetFilters(entity) {
			add(entity, "filter "+param)
		}
		for _, hookType := range allHookTypes {
			for _, hook := range hooks.GlobalHookRegistry.GetHooks(entity, hookType) {
				add(entity, fmt.Sprintf("hook %s %s", hookType, hook.GetName()))
			}
		}
	}

	var out strings.Builder
	for _, entity := range sortedKeys(lines) {
		sort.Strings(lines[entity])
		fmt.Fprintf(&out, "== %s\n%s\n", entity, strings.Join(lines[entity], "\n"))
	}
	return out.String()
}

var allHookTypes = []hooks.HookType{
	hooks.BeforeCreate, hooks.AfterCreate, hooks.BeforeUpdate, hooks.AfterUpdate,
	hooks.BeforeDelete, hooks.AfterDelete, hooks.BeforeArchive, hooks.AfterArchive,
	hooks.BeforeUnarchive, hooks.AfterUnarchive,
}

// readScopeMechanism names what narrows an entity's generic reads for a
// member, so a change of enforcement shows in the golden file and not only a
// change of declaration.
func readScopeMechanism(entity string) string {
	service := ems.GlobalEntityRegistrationService
	var mechanisms []string
	if config := controller.MembershipScopingReads(entity); config != nil {
		membership := "membership"
		if config.MemberRowsReadable != nil {
			// It narrows which member rows a member reads (GDPR).
			membership += "(member-rows-narrowed)"
		}
		mechanisms = append(mechanisms, membership)
	}
	if config := service.GetOwnershipConfig(entity); config != nil && slices.Contains(config.Operations, "read") {
		mechanisms = append(mechanisms, fmt.Sprintf("owner:%s(array=%v)", config.OwnerField, config.ArrayOwner))
	}
	if config := service.GetVisibilityScope(entity); config != nil {
		mechanisms = append(mechanisms, "visibility:"+config.Field)
	}
	if declared := service.GetDeclaredAccess(entity); declared != nil && declared.Read != nil {
		mechanisms = append(mechanisms, "rule:"+describeRule(declared.Read.Describe()))
	}
	if _, ok := service.GetListScope(entity); ok {
		mechanisms = append(mechanisms, "list-scope")
	}
	// RegisterReadScope also holds GET /:id to the list scope: losing that
	// opens every row to a direct read, so it must show here.
	if _, ok := service.ItemReadScope(entity); ok {
		mechanisms = append(mechanisms, "item-scope")
	}
	if len(mechanisms) == 0 {
		return "none"
	}
	return strings.Join(mechanisms, "+")
}

// dtoRedactorName names the function that redacts an entity's output DTOs, so
// removing or swapping a redactor shows in the golden file.
func dtoRedactorName(entity string) string {
	redactor, ok := ems.GlobalEntityRegistrationService.GetDtoRedactor(entity)
	if !ok {
		return "none"
	}
	return runtime.FuncForPC(reflect.ValueOf(redactor).Pointer()).Name()
}

// entityByPath maps a route path (without /api/v1) to the entity whose base
// path it starts with, the longest base path winning.
func entityByPath() func(path string) string {
	bases := map[string]string{}
	for name := range ems.GlobalEntityRegistrationService.GetAllEntityRoles() {
		bases[ems.ResourceBasePath(name)] = name
	}
	return func(path string) string {
		best := ""
		for base := range bases {
			if (path == base || strings.HasPrefix(path, base+"/")) && len(base) > len(best) {
				best = base
			}
		}
		return bases[best]
	}
}

// mountedEntityRoutes mounts the generic routes the way production does and
// reports, per "METHOD path", which middleware guards it: login, identify
// (anonymous allowed, caller recognised when a token is sent) or none.
func mountedEntityRoutes(t *testing.T) map[string]string {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)

	gin.SetMode(gin.TestMode)
	engine := gin.New()
	guards := map[string]string{}
	engine.Use(func(c *gin.Context) {
		guard := "none"
		for _, name := range c.HandlerNames() {
			switch {
			case strings.HasSuffix(name, "snapshotLoginMiddleware"):
				guard = "login"
			case strings.HasSuffix(name, "snapshotIdentifyMiddleware"):
				guard = "identify"
			}
		}
		guards[c.Request.Method+" "+strings.TrimPrefix(c.FullPath(), "/api/v1")] = guard
		c.AbortWithStatus(http.StatusNoContent)
	})
	swagger.NewSwaggerRouteGenerator(db).RegisterDocumentedRoutes(engine.Group("/api/v1"), snapshotLoginMiddleware, snapshotIdentifyMiddleware)

	for _, route := range engine.Routes() {
		engine.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(route.Method, strings.ReplaceAll(route.Path, ":id", "x"), nil))
	}
	require.Len(t, guards, len(engine.Routes()))
	return guards
}

// describeSwaggerOperation renders what a reader of the spec learns about an
// operation: its texts, tags, parameters and the answers it may give.
func describeSwaggerOperation(op map[string]any) string {
	var params []string
	if list, ok := op["parameters"].([]map[string]any); ok {
		for _, p := range list {
			params = append(params, fmt.Sprintf("%v:%v", p["in"], p["name"]))
		}
	}
	var codes []string
	if responses, ok := op["responses"].(map[string]any); ok {
		codes = slices.Sorted(maps.Keys(responses))
	}
	return fmt.Sprintf("tags=%v params=%v responses=%v summary=%q description=%q",
		op["tags"], params, codes, op["summary"], op["description"])
}

// describeRule renders the whole rule, so a field added to AccessRule shows up
// in the golden file.
func describeRule(r access.AccessRule) string {
	out, _ := json.Marshal(r)
	return string(out)
}

func sortedKeys(m map[string][]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
