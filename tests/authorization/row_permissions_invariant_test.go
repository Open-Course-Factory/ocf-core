package authorization_tests

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/lib/pq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"

	"soli/formations/src/auth/access"
	configModels "soli/formations/src/configuration/models"
	sqldb "soli/formations/src/db"
	ems "soli/formations/src/entityManagement/entityManagementService"
	controller "soli/formations/src/entityManagement/routes"
	groupModels "soli/formations/src/groups/models"
	orgModels "soli/formations/src/organizations/models"
	paymentModels "soli/formations/src/payment/models"
	scenarioModels "soli/formations/src/scenarios/models"
	terminalModels "soli/formations/src/terminalTrainer/models"
)

// For every entity of the real registry whose output embeds
// access.WithPermissions, each listed row's flags equal what the entity's
// update and delete rules answer for that caller and row. A new entity that
// opts in is covered without a test of its own.
func TestRowPermissions_RealRegistry_EqualTheUpdateAndDeleteRules(t *testing.T) {
	t.Setenv("FIELD_ENCRYPTION_SECRET", "test-secret-for-row-permissions") // SshKey encrypts on save
	bootProductionEntitiesAndHooks(t)
	service := ems.GlobalEntityRegistrationService
	opted := 0

	for entity, declared := range service.GetAllDeclaredAccess() {
		ops, _ := service.GetEntityOps(entity)
		if _, ok := reflect.New(reflect.TypeOf(ops.NewOutputDto())).Interface().(interface {
			SetPermissions(access.RowPermissions)
		}); !ok {
			continue
		}
		opted++
		db := seedOwnedRows(t, ops.NewModelInstance, rowPermissionsTables[entity]...)
		useAsGlobalDB(t, db)
		for _, caller := range []access.Caller{
			{UserID: "user-A", Roles: []string{"member"}},
			{UserID: "user-C", Roles: []string{"member"}},
			{UserID: "admin-1", Roles: []string{"administrator"}},
		} {
			for id, got := range listedRowPermissions(t, db, entity, caller) {
				row := ops.NewModelInstance()
				require.NoError(t, db.First(row, "id = ?", id).Error)
				want := access.RowPermissions{
					Update: ruleAdmits(t, declared.RuleFor("PATCH"), caller, row),
					Delete: ruleAdmits(t, declared.RuleFor("DELETE"), caller, row),
				}
				assert.Equal(t, want, got, "%s row %s for %s", entity, id, caller.UserID)
			}
		}
	}
	assert.NotZero(t, opted, "no entity opts into row permissions: this test checks nothing")
}

// rowPermissionsTables are the tables an entity's rules and reads query
// besides its own: memberships, the switch and plans, labs and runs.
var rowPermissionsTables = map[string][]any{
	"ClassGroup": {&orgModels.Organization{}, &orgModels.OrganizationMember{}, &groupModels.GroupMember{}},
	"MachineTemplate": {
		&orgModels.Organization{}, &orgModels.OrganizationMember{}, &configModels.Feature{},
		&scenarioModels.MachineTemplateCategory{}, &scenarioModels.ScenarioInstanceType{},
		&scenarioModels.Scenario{}, &scenarioModels.ScenarioMachine{}, &scenarioModels.ScenarioSession{},
		&scenarioModels.TemplateBuild{}, &terminalModels.Terminal{},
	},
	"LearningPath": {
		&orgModels.Organization{}, &orgModels.OrganizationMember{}, &groupModels.ClassGroup{}, &groupModels.GroupMember{},
		&paymentModels.SubscriptionPlan{}, &paymentModels.UserSubscription{}, &paymentModels.OrganizationSubscription{},
		&scenarioModels.Scenario{}, &scenarioModels.ScenarioAssignment{},
	},
}

// useAsGlobalDB points sqldb.DB, which the rules and computed fields read, at
// db for the test.
func useAsGlobalDB(t *testing.T, db *gorm.DB) {
	t.Helper()
	previous := sqldb.DB
	sqldb.DB = db
	t.Cleanup(func() { sqldb.DB = previous })
}

// seedOwnedRows stores two rows of a model, owned by user-A and user-B through
// whichever owner fields the model has (OwnerIDs, UserID).
func seedOwnedRows(t *testing.T, newModel func() any, tables ...any) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(append([]any{newModel()}, tables...)...))
	for _, owner := range []string{"user-A", "user-B"} {
		row := newModel()
		value := reflect.ValueOf(row).Elem()
		if field := value.FieldByName("OwnerIDs"); field.CanSet() {
			field.Set(reflect.ValueOf(pq.StringArray{owner}))
		}
		if field := value.FieldByName("UserID"); field.CanSet() && field.Kind() == reflect.String {
			field.SetString(owner)
		}
		create := db
		if value.FieldByName("Metadata").IsValid() {
			create = db.Omit("Metadata") // a jsonb map SQLite cannot bind
		}
		require.NoError(t, create.Create(row).Error)
	}
	return db
}

func listedRowPermissions(t *testing.T, db *gorm.DB, entity string, caller access.Caller) map[string]access.RowPermissions {
	t.Helper()
	gin.SetMode(gin.TestMode)
	path := "/api/v1" + ems.ResourceBasePath(entity)
	gc := controller.NewGenericController(db, nil)
	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set("userId", caller.UserID)
		c.Set("userRoles", caller.Roles)
	})
	r.GET(path, gc.GetEntities)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
	require.Equal(t, http.StatusOK, w.Code, "%s list: %s", entity, w.Body.String())

	var page struct {
		Data []struct {
			ID          string                `json:"id"`
			Permissions access.RowPermissions `json:"permissions"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &page))
	byID := map[string]access.RowPermissions{}
	for _, item := range page.Data {
		require.NotEmpty(t, item.ID, "%s output needs an id to be checked", entity)
		byID[item.ID] = item.Permissions
	}
	return byID
}

func ruleAdmits(t *testing.T, rule access.Rule, caller access.Caller, row any) bool {
	t.Helper()
	if rule == nil {
		return false
	}
	allowed, err := access.Admits(rule, caller, []any{row})
	require.NoError(t, err)
	return allowed[0]
}
