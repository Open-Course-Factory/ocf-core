// tests/entityManagement/archiveNoOpReadRule_test.go
//
// Archiving a row already in the requested state runs no hook, so nothing on
// that path checks the caller. The framework must then answer exactly as
// GET /:id would: the same 404 for a caller GET refuses, the same redacted
// DTO for a caller GET admits.
package entityManagement_tests

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	access "soli/formations/src/auth/access"
	"soli/formations/src/auth/casdoor"
	authMocks "soli/formations/src/auth/mocks"
	ems "soli/formations/src/entityManagement/entityManagementService"
	"soli/formations/src/entityManagement/hooks"
	entityManagementInterfaces "soli/formations/src/entityManagement/interfaces"
	entityManagementModels "soli/formations/src/entityManagement/models"
	"soli/formations/src/entityManagement/swagger"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

// OwnedArchivableThing is readable by its owner only, and its Secret is
// redacted on every read.
type OwnedArchivableThing struct {
	entityManagementModels.BaseModel
	entityManagementModels.Archivable
	UserID string `json:"user_id"`
	Name   string `json:"name"`
	Secret string `json:"secret"`
}

type OwnedArchivableThingOutput struct {
	ID         string     `json:"id"`
	UserID     string     `json:"user_id"`
	Name       string     `json:"name"`
	Secret     string     `json:"secret"`
	ArchivedAt *time.Time `json:"archived_at,omitempty"`
}

const (
	ownedArchivableEntityName = "OwnedArchivableThing"
	ownedArchivableBasePath   = "/api/v1/owned-archivable-things"
)

func redactOwnedArchivableSecret(_ *gin.Context, dtoPtr any, _ *gorm.DB) error {
	wrapper := dtoPtr.(*any)
	out := (*wrapper).(OwnedArchivableThingOutput)
	out.Secret = ""
	*wrapper = out
	return nil
}

// setupOwnedArchivableEnv mounts the generated routes of OwnedArchivableThing
// and returns the engine with a setter for the caller of the next request.
func setupOwnedArchivableEnv(t *testing.T) (*gorm.DB, *gin.Engine, func(userID string)) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	origEnforcer := casdoor.Enforcer
	casdoor.Enforcer = authMocks.NewMockEnforcer()
	access.RouteRegistry.Reset()
	hooks.GlobalHookRegistry.ClearAllHooks()
	t.Cleanup(func() {
		casdoor.Enforcer = origEnforcer
		hooks.GlobalHookRegistry.ClearAllHooks()
		access.RouteRegistry.Reset()
		ems.GlobalEntityRegistrationService.UnregisterEntity(ownedArchivableEntityName)
	})

	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&OwnedArchivableThing{}))

	swaggerCfg := entityManagementInterfaces.NewEntitySwaggerConfig(ownedArchivableEntityName, "owned-archivable-things")
	ems.RegisterTypedEntity(ems.GlobalEntityRegistrationService, ownedArchivableEntityName,
		entityManagementInterfaces.TypedEntityRegistration[OwnedArchivableThing, OwnedArchivableThingOutput, OwnedArchivableThingOutput, OwnedArchivableThingOutput]{
			Converters: entityManagementInterfaces.TypedEntityConverters[OwnedArchivableThing, OwnedArchivableThingOutput, OwnedArchivableThingOutput, OwnedArchivableThingOutput]{
				ModelToDto: func(e *OwnedArchivableThing) (OwnedArchivableThingOutput, error) {
					return OwnedArchivableThingOutput{ID: e.ID.String(), UserID: e.UserID, Name: e.Name, Secret: e.Secret, ArchivedAt: e.ArchivedAt}, nil
				},
				DtoToModel: func(d OwnedArchivableThingOutput) *OwnedArchivableThing {
					return &OwnedArchivableThing{UserID: d.UserID, Name: d.Name, Secret: d.Secret}
				},
			},
			Roles: entityManagementInterfaces.EntityRoles{Roles: map[string]string{
				access.RoleMember: "(GET|POST|PATCH|DELETE)",
			}},
			SwaggerConfig:   &swaggerCfg,
			OwnershipConfig: &access.OwnershipConfig{OwnerField: "UserID", Operations: []string{"read"}},
			Archivable:      true,
		})
	ems.GlobalEntityRegistrationService.RegisterDtoRedactor(ownedArchivableEntityName, redactOwnedArchivableSecret)

	caller := "nobody"
	engine := gin.New()
	engine.Use(func(c *gin.Context) {
		c.Set("userId", caller)
		c.Set("userRoles", []string{access.RoleMember})
		c.Next()
	})
	permissive := func(c *gin.Context) { c.Next() }
	swagger.NewSwaggerRouteGenerator(db).RegisterDocumentedRoutes(engine.Group("/api/v1"), permissive, permissive)

	return db, engine, func(userID string) { caller = userID }
}

func seedOwnedArchivableThing(t *testing.T, db *gorm.DB, name string, archived bool) OwnedArchivableThing {
	t.Helper()
	thing := OwnedArchivableThing{UserID: "owner-1", Name: name, Secret: "top-secret"}
	if archived {
		now := time.Now()
		thing.ArchivedAt = &now
	}
	require.NoError(t, db.Create(&thing).Error)
	return thing
}

func serve(engine *gin.Engine, method, path string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequest(method, path, nil))
	return rec
}

// requireNoOpAnswersAsGet checks the no-op archive and unarchive each give
// GET's status and body, byte for byte.
func requireNoOpAnswersAsGet(t *testing.T, engine *gin.Engine, archived, active OwnedArchivableThing) {
	t.Helper()
	for action, thing := range map[string]OwnedArchivableThing{"archive": archived, "unarchive": active} {
		itemPath := ownedArchivableBasePath + "/" + thing.ID.String()
		get := serve(engine, http.MethodGet, itemPath)
		noop := serve(engine, http.MethodPost, itemPath+"/"+action)

		assert.Equal(t, get.Code, noop.Code, action)
		assert.Equal(t, get.Body.String(), noop.Body.String(), action)
		assert.NotContains(t, noop.Body.String(), "top-secret", action)
	}
}

func TestArchiveNoOp_CallerGetRefuses_SameNotFoundAsGet(t *testing.T) {
	db, engine, actAs := setupOwnedArchivableEnv(t)
	archived := seedOwnedArchivableThing(t, db, "archived-thing", true)
	active := seedOwnedArchivableThing(t, db, "active-thing", false)

	actAs("outsider")
	requireNoOpAnswersAsGet(t, engine, archived, active)

	rec := serve(engine, http.MethodPost, ownedArchivableBasePath+"/"+archived.ID.String()+"/archive")
	assert.Equal(t, http.StatusNotFound, rec.Code)
	assert.NotContains(t, rec.Body.String(), "archived-thing")
}

func TestArchiveNoOp_CallerGetAdmits_SameRedactedBodyAsGet(t *testing.T) {
	db, engine, actAs := setupOwnedArchivableEnv(t)
	archived := seedOwnedArchivableThing(t, db, "archived-thing", true)
	active := seedOwnedArchivableThing(t, db, "active-thing", false)

	actAs("owner-1")
	requireNoOpAnswersAsGet(t, engine, archived, active)

	rec := serve(engine, http.MethodPost, ownedArchivableBasePath+"/"+archived.ID.String()+"/archive")
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), "archived-thing")
}

// A caller the write rule admits but the read rule refuses (here no hook
// guards archiving, the owner read scope refuses the outsider): the archive is
// done, and the answer is GET's, never the row.
func TestArchive_CallerMayWriteButNotRead_ArchivedAndAnsweredAsGet(t *testing.T) {
	db, engine, actAs := setupOwnedArchivableEnv(t)
	thing := seedOwnedArchivableThing(t, db, "active-thing", false)
	itemPath := ownedArchivableBasePath + "/" + thing.ID.String()

	actAs("outsider")
	archive := serve(engine, http.MethodPost, itemPath+"/archive")
	get := serve(engine, http.MethodGet, itemPath)

	assert.Equal(t, get.Code, archive.Code)
	assert.Equal(t, get.Body.String(), archive.Body.String())
	assert.NotContains(t, archive.Body.String(), "active-thing")
	var reloaded OwnedArchivableThing
	require.NoError(t, db.First(&reloaded, "id = ?", thing.ID).Error)
	assert.True(t, reloaded.IsArchived(), "the write rule admitted the caller: the archive must be done")
}
