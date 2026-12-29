package entityManagement_tests

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/casdoor/casdoor-go-sdk/casdoorsdk"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	auditModels "soli/formations/src/audit/models"
	authController "soli/formations/src/auth"
	access "soli/formations/src/auth/access"
	"soli/formations/src/auth/access/rules"
	"soli/formations/src/auth/casdoor"
	authModels "soli/formations/src/auth/models"
	sqldb "soli/formations/src/db"
	"soli/formations/src/entityManagement/hooks"
	controller "soli/formations/src/entityManagement/routes"
	testTools "soli/formations/tests/testTools"
)

// systemFlagProbe records whether each write reached its hooks as the system.
// It runs before the rule hook, so it sees refused writes too.
type systemFlagProbe struct{ seen []bool }

func (p *systemFlagProbe) GetName() string       { return "ReadRuleNoteSystemFlagProbe" }
func (p *systemFlagProbe) GetEntityName() string { return "ReadRuleNote" }
func (p *systemFlagProbe) GetHookTypes() []hooks.HookType {
	return []hooks.HookType{hooks.BeforeCreate, hooks.BeforeUpdate, hooks.BeforeDelete}
}
func (p *systemFlagProbe) IsEnabled() bool  { return true }
func (p *systemFlagProbe) GetPriority() int { return hooks.RightsHookPriority - 1 }
func (p *systemFlagProbe) Execute(ctx *hooks.HookContext) error {
	p.seen = append(p.seen, ctx.System)
	return nil
}

// ruleNoteBehindRealAuth mounts ReadRuleNote's writes behind the real
// AuthManagement, the bearer token taken verbatim as the user id. members get
// the Member binding; extraRoles binds a user to any other role string.
func ruleNoteBehindRealAuth(t *testing.T, members []string, extraRoles map[string]string) (*gorm.DB, *gin.Engine) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	_, thisFile, _, _ := runtime.Caller(0)
	enforcer, err := casdoor.NewEnforcer(filepath.Join(filepath.Dir(thisFile), "../../src/configuration/keymatch_model.conf"))
	require.NoError(t, err)
	authDB := testTools.MemoryDB(&authModels.TokenBlacklist{}, &authModels.BlockedAccount{}, &auditModels.AuditLog{})
	prevDB, prevParser, prevEnforcer := sqldb.DB, casdoor.JwtTokenParser, casdoor.Enforcer
	sqldb.DB, casdoor.Enforcer = authDB, enforcer
	casdoor.JwtTokenParser = func(token string) (*casdoorsdk.Claims, error) {
		return &casdoorsdk.Claims{User: casdoorsdk.User{Id: token}}, nil
	}
	t.Cleanup(func() { sqldb.DB, casdoor.JwtTokenParser, casdoor.Enforcer = prevDB, prevParser, prevEnforcer })

	db := registerRuleNote(t, access.EntityAccess{Read: rules.AnyMember(), Write: rules.Owner("AuthorID")}, readRuleNoteOutput)
	for _, user := range members {
		_, err := enforcer.AddGroupingPolicy(user, string(authModels.Member))
		require.NoError(t, err)
	}
	for user, role := range extraRoles {
		_, err := enforcer.AddGroupingPolicy(user, role)
		require.NoError(t, err)
	}

	gc := controller.NewGenericController(db, nil)
	auth := authController.NewAuthMiddleware(authDB).AuthManagement()
	r := gin.New()
	r.PATCH("/api/v1/read-rule-notes/:id", auth, gc.EditEntity)
	r.DELETE("/api/v1/read-rule-notes/:id", auth, func(c *gin.Context) { gc.DeleteEntity(c, true) })
	return db, r
}

// Nothing a request carries makes its write a system write: no token, a user
// id or a role named after the system, or a header claiming it. Each such
// write reaches its hooks as a plain caller and the owner rule refuses it.
func TestSystemCaller_FromAnyRequest_IsNeverProduced(t *testing.T) {
	db, r := ruleNoteBehindRealAuth(t, []string{"system", "user-A"}, map[string]string{"user-A": "system"})
	probe := &systemFlagProbe{}
	require.NoError(t, hooks.GlobalHookRegistry.RegisterHook(probe))
	theirs := seedReadRuleNote(t, db, "user-B", "B one")
	path := "/api/v1/read-rule-notes/" + theirs.ID.String()

	for _, token := range []string{"", "system", "user-A"} {
		for _, write := range []struct{ method, body string }{
			{"PATCH", `{"label":"hijacked"}`},
			{"DELETE", ""},
		} {
			req := httptest.NewRequest(write.method, path, strings.NewReader(write.body))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("X-System", "true")
			req.Header.Set("X-User-Roles", access.RoleAdministrator)
			if token != "" {
				req.Header.Set("Authorization", "Bearer "+token)
			}
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)

			assert.Contains(t, []int{http.StatusUnauthorized, http.StatusForbidden}, w.Code, "%s %q: %s", write.method, token, w.Body.String())
		}
	}

	got, kept := reloadRuleNote(t, db, theirs)
	assert.True(t, kept)
	assert.Equal(t, "B one", got.Label)
	assert.NotEmpty(t, probe.seen, "no write reached the hooks: the test proves nothing")
	assert.NotContains(t, probe.seen, true, "a request produced the system caller")
}
