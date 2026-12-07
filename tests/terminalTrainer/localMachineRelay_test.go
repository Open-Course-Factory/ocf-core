package terminalTrainer_tests

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"soli/formations/src/auth/casdoor"
	authMocks "soli/formations/src/auth/mocks"
	ems "soli/formations/src/entityManagement/entityManagementService"
	entityManagementController "soli/formations/src/entityManagement/routes"
	terminalRegistration "soli/formations/src/terminalTrainer/entityRegistration"
	"soli/formations/src/terminalTrainer/models"
	testTools "soli/formations/tests/testTools"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func relayTestDB() *gorm.DB {
	return testTools.MemoryDB(&models.LocalMachineRelayPool{}, &models.LocalMachineRelay{},
		&models.LocalMachineRelayConnection{}, &models.Terminal{})
}

// relayAdminRouter serves the relay entities' generic routes to a platform
// administrator.
func relayAdminRouter(t *testing.T, db *gorm.DB) *gin.Engine {
	t.Helper()
	original := ems.GlobalEntityRegistrationService
	ems.GlobalEntityRegistrationService = ems.NewEntityRegistrationService()
	terminalRegistration.RegisterLocalMachineRelays(ems.GlobalEntityRegistrationService)
	t.Cleanup(func() { ems.GlobalEntityRegistrationService = original })

	enforcer := authMocks.NewMockEnforcer()
	enforcer.EnforceFunc = func(params ...any) (bool, error) { return true, nil }
	enforcer.AddPolicyFunc = func(params ...any) (bool, error) { return true, nil }
	enforcer.LoadPolicyFunc = func() error { return nil }
	originalEnforcer := casdoor.Enforcer
	casdoor.Enforcer = enforcer
	t.Cleanup(func() { casdoor.Enforcer = originalEnforcer })

	gen := entityManagementController.NewGenericController(db, nil)
	gin.SetMode(gin.TestMode)
	r := gin.New()
	api := r.Group("/api/v1")
	api.Use(func(c *gin.Context) {
		c.Set("userId", "operator")
		c.Set("userRoles", []string{"administrator"})
		c.Next()
	})
	api.POST("/local-machine-relays", gen.AddEntity)
	api.GET("/local-machine-relays/:id", gen.GetEntity)
	return r
}

func relayRequest(t *testing.T, r http.Handler, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	raw, err := json.Marshal(body)
	require.NoError(t, err)
	req := httptest.NewRequest(method, path, bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func TestLocalMachineRelay_Create_ShowsItsKeyOnceAndStoresOnlyItsHash(t *testing.T) {
	db := relayTestDB()
	pool := models.LocalMachineRelayPool{Name: "ours", IsDefault: true}
	require.NoError(t, db.Create(&pool).Error)
	r := relayAdminRouter(t, db)

	w := relayRequest(t, r, http.MethodPost, "/api/v1/local-machine-relays", map[string]any{
		"pool_id": pool.ID, "url": "wss://relay-a.example.org/", "egress_address": "198.51.100.4",
	})
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var created struct {
		ID      uuid.UUID `json:"id"`
		Key     string    `json:"key"`
		Enabled bool      `json:"enabled"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &created))
	require.NotEmpty(t, created.Key, "the key is shown when the relay is created")
	assert.True(t, created.Enabled, "a new relay serves unless the operator says otherwise")

	var stored models.LocalMachineRelay
	require.NoError(t, db.First(&stored, "id = ?", created.ID).Error)
	sum := sha256.Sum256([]byte(created.Key))
	assert.Equal(t, hex.EncodeToString(sum[:]), stored.KeyHash)
	assert.Equal(t, "wss://relay-a.example.org/", stored.URL)

	w = relayRequest(t, r, http.MethodGet, "/api/v1/local-machine-relays/"+created.ID.String(), nil)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.NotContains(t, w.Body.String(), `"key"`, "the key is never shown again")
	assert.NotContains(t, w.Body.String(), stored.KeyHash)
}
