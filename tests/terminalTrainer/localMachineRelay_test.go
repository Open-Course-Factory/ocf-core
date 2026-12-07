package terminalTrainer_tests

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"soli/formations/src/auth/casdoor"
	authMocks "soli/formations/src/auth/mocks"
	configModels "soli/formations/src/configuration/models"
	ems "soli/formations/src/entityManagement/entityManagementService"
	entityManagementController "soli/formations/src/entityManagement/routes"
	terminalRegistration "soli/formations/src/terminalTrainer/entityRegistration"
	"soli/formations/src/terminalTrainer/models"
	terminalController "soli/formations/src/terminalTrainer/routes"
	"soli/formations/src/terminalTrainer/services"
	testTools "soli/formations/tests/testTools"

	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func relayTestDB() *gorm.DB {
	return testTools.MemoryDB(&models.LocalMachineRelayPool{}, &models.LocalMachineRelay{},
		&models.LocalMachineRelayConnection{}, &models.Terminal{}, &configModels.Feature{})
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

// useRelaySigningKey configures core's signing key for the test and gives
// back the public key a relay would verify with.
func useRelaySigningKey(t *testing.T) ed25519.PublicKey {
	t.Helper()
	public, private, err := ed25519.GenerateKey(nil)
	require.NoError(t, err)
	t.Setenv(services.LocalMachineRelaySigningKeyEnv, base64.StdEncoding.EncodeToString(private.Seed()))
	return public
}

// onlineLocalTerminal is a live machine in a learner's browser that its plan
// gave the network.
func onlineLocalTerminal(t *testing.T, db *gorm.DB, orgID *uuid.UUID) models.Terminal {
	t.Helper()
	terminal := models.Terminal{
		SessionID: models.LocalSessionIDPrefix + uuid.NewString(), UserID: "learner-" + uuid.NewString(),
		Name: "local", State: models.StateRunning, ExpiresAt: time.Now().Add(time.Hour).Truncate(time.Second),
		Backend: models.LocalBackend, ComposedFeatures: `{"network":true}`, OrganizationID: orgID,
		UserTerminalKeyID: uuid.New(),
	}
	require.NoError(t, db.Create(&terminal).Error)
	return terminal
}

func createRelay(t *testing.T, db *gorm.DB, poolID uuid.UUID, url string, enabled bool) models.LocalMachineRelay {
	t.Helper()
	relay := models.LocalMachineRelay{PoolID: poolID, URL: url, Enabled: enabled}
	models.NewLocalMachineRelayKey(&relay)
	require.NoError(t, db.Create(&relay).Error)
	return relay
}

func TestLocalMachineRelayFor_OnlineMachine_GetsEveryEnabledRelayAndASignedToken(t *testing.T) {
	db := relayTestDB()
	verifyKey := useRelaySigningKey(t)
	pool := models.LocalMachineRelayPool{Name: "ours", IsDefault: true}
	require.NoError(t, db.Create(&pool).Error)
	createRelay(t, db, pool.ID, "wss://relay-a.example.org/", true)
	createRelay(t, db, pool.ID, "wss://relay-b.example.org/", true)
	orgID := uuid.New()
	terminal := onlineLocalTerminal(t, db, &orgID)

	access := services.LocalMachineRelayFor(db, terminal.SessionID)
	require.NotNil(t, access)
	assert.ElementsMatch(t, []string{"wss://relay-a.example.org/", "wss://relay-b.example.org/"}, access.URLs)

	claims := jwt.MapClaims{}
	_, err := jwt.ParseWithClaims(access.Token, claims, func(*jwt.Token) (any, error) { return verifyKey, nil },
		jwt.WithValidMethods([]string{"EdDSA"}), jwt.WithIssuer("ocf-core"), jwt.WithAudience(pool.ID.String()))
	require.NoError(t, err)
	assert.Equal(t, pool.ID.String(), claims["aud"], "aud is a plain string")
	assert.Equal(t, terminal.SessionID, claims["sub"])
	assert.Equal(t, terminal.UserID, claims["uid"])
	assert.Equal(t, orgID.String(), claims["org"])
	assert.Equal(t, float64(terminal.ExpiresAt.Unix()), claims["exp"], "the token dies with the terminal")
	assert.Equal(t, map[string]any{"streams": float64(64), "kbps": float64(20000), "idle_s": float64(600)}, claims["caps"])
}

func TestLocalMachineRelayFor_CapsComeFromPlatformSettings(t *testing.T) {
	db := relayTestDB()
	verifyKey := useRelaySigningKey(t)
	pool := models.LocalMachineRelayPool{Name: "ours", IsDefault: true}
	require.NoError(t, db.Create(&pool).Error)
	createRelay(t, db, pool.ID, "wss://relay-a.example.org/", true)
	for key, value := range map[string]string{
		services.LocalMachineRelayStreamsKey: "8", services.LocalMachineRelayKbpsKey: " 1000 ", services.LocalMachineRelayIdleKey: "soon",
	} {
		require.NoError(t, db.Create(&configModels.Feature{Key: key, Name: key, Enabled: true, Value: value}).Error)
	}

	access := services.LocalMachineRelayFor(db, onlineLocalTerminal(t, db, nil).SessionID)
	require.NotNil(t, access)
	claims := jwt.MapClaims{}
	_, err := jwt.ParseWithClaims(access.Token, claims, func(*jwt.Token) (any, error) { return verifyKey, nil })
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"streams": float64(8), "kbps": float64(1000), "idle_s": float64(600)}, claims["caps"],
		"an unreadable setting keeps its default")
	assert.Equal(t, "", claims["org"], "a machine outside any organization")
}

func TestLocalMachineRelayFor_MachineStaysOffline(t *testing.T) {
	for name, arrange := range map[string]func(t *testing.T, db *gorm.DB, terminal *models.Terminal){
		"no signing key": func(t *testing.T, _ *gorm.DB, _ *models.Terminal) {
			t.Setenv(services.LocalMachineRelaySigningKeyEnv, "")
		},
		"unreadable key": func(t *testing.T, _ *gorm.DB, _ *models.Terminal) {
			t.Setenv(services.LocalMachineRelaySigningKeyEnv, "c2hvcnQ=")
		},
		"plan gives no network": func(t *testing.T, db *gorm.DB, terminal *models.Terminal) {
			require.NoError(t, db.Model(terminal).Update("composed_features", "").Error)
		},
		"trainer cut the network": func(t *testing.T, db *gorm.DB, terminal *models.Terminal) {
			require.NoError(t, db.Model(terminal).Update("network_disabled", true).Error)
		},
		"terminal over": func(t *testing.T, db *gorm.DB, terminal *models.Terminal) {
			require.NoError(t, db.Model(terminal).Update("expires_at", time.Now().Add(-time.Minute)).Error)
		},
		"no default pool": func(t *testing.T, db *gorm.DB, _ *models.Terminal) {
			require.NoError(t, db.Model(&models.LocalMachineRelayPool{}).Where("1 = 1").Update("is_default", false).Error)
		},
		"every relay disabled": func(t *testing.T, db *gorm.DB, _ *models.Terminal) {
			require.NoError(t, db.Model(&models.LocalMachineRelay{}).Where("1 = 1").Update("enabled", false).Error)
		},
		"the organization's own pool has no enabled relay": func(t *testing.T, db *gorm.DB, terminal *models.Terminal) {
			own := models.LocalMachineRelayPool{Name: "client", OrganizationIDs: []string{terminal.OrganizationID.String()}}
			require.NoError(t, db.Create(&own).Error)
			createRelay(t, db, own.ID, "wss://client.example.org/", false)
		},
	} {
		t.Run(name, func(t *testing.T) {
			db := relayTestDB()
			useRelaySigningKey(t)
			pool := models.LocalMachineRelayPool{Name: "ours", IsDefault: true}
			require.NoError(t, db.Create(&pool).Error)
			createRelay(t, db, pool.ID, "wss://relay-a.example.org/", true)
			orgID := uuid.New()
			terminal := onlineLocalTerminal(t, db, &orgID)

			arrange(t, db, &terminal)
			assert.Nil(t, services.LocalMachineRelayFor(db, terminal.SessionID))
		})
	}
}

func TestLocalMachineRelayFor_ContainerTerminal_GetsNoRelay(t *testing.T) {
	db := relayTestDB()
	useRelaySigningKey(t)
	pool := models.LocalMachineRelayPool{Name: "ours", IsDefault: true}
	require.NoError(t, db.Create(&pool).Error)
	createRelay(t, db, pool.ID, "wss://relay-a.example.org/", true)
	terminal := onlineLocalTerminal(t, db, nil)
	require.NoError(t, db.Model(&terminal).Update("session_id", "incus-"+uuid.NewString()).Error)

	assert.Nil(t, services.LocalMachineRelayFor(db, terminal.SessionID))
}

func TestLocalMachineRelayFor_OrganizationWithItsOwnPool_GetsOnlyItsRelays(t *testing.T) {
	db := relayTestDB()
	verifyKey := useRelaySigningKey(t)
	ours := models.LocalMachineRelayPool{Name: "ours", IsDefault: true}
	require.NoError(t, db.Create(&ours).Error)
	createRelay(t, db, ours.ID, "wss://relay-a.example.org/", true)
	orgID := uuid.New()
	client := models.LocalMachineRelayPool{Name: "client", OrganizationIDs: []string{uuid.NewString(), orgID.String()}}
	require.NoError(t, db.Create(&client).Error)
	createRelay(t, db, client.ID, "wss://client.example.org/", true)
	createRelay(t, db, client.ID, "wss://client-off.example.org/", false)

	access := services.LocalMachineRelayFor(db, onlineLocalTerminal(t, db, &orgID).SessionID)
	require.NotNil(t, access)
	assert.Equal(t, []string{"wss://client.example.org/"}, access.URLs)
	_, err := jwt.Parse(access.Token, func(*jwt.Token) (any, error) { return verifyKey, nil }, jwt.WithAudience(client.ID.String()))
	assert.NoError(t, err, "the token names the pool the relays belong to")
}

// relayRoutesRouter serves the relay routes without the user authentication
// in front of the public key, which the gateway tests cover.
func relayRoutesRouter(db *gorm.DB) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	controller := terminalController.NewLocalMachineRelayController(db)
	r.GET("/api/v1/local-machine-relays/public-key", controller.PublicKey)
	return r
}

func TestLocalMachineRelayPublicKey_GivesTheKeyRelaysVerifyWith(t *testing.T) {
	verifyKey := useRelaySigningKey(t)
	w := relayRequest(t, relayRoutesRouter(relayTestDB()), http.MethodGet, "/api/v1/local-machine-relays/public-key", nil)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var body struct {
		PublicKey string `json:"public_key"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	assert.Equal(t, base64.StdEncoding.EncodeToString(verifyKey), body.PublicKey)
}

func TestLocalMachineRelayPublicKey_NoSigningKey_NotFound(t *testing.T) {
	t.Setenv(services.LocalMachineRelaySigningKeyEnv, "")
	w := relayRequest(t, relayRoutesRouter(relayTestDB()), http.MethodGet, "/api/v1/local-machine-relays/public-key", nil)
	assert.Equal(t, http.StatusNotFound, w.Code)
}
