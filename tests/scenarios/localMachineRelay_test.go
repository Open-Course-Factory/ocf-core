package scenarios_test

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"soli/formations/src/scenarios/models"
	"soli/formations/src/scenarios/services"
	terminalModels "soli/formations/src/terminalTrainer/models"
	terminalServices "soli/formations/src/terminalTrainer/services"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A lab that gives its machine the internet asks for the network like one
// whose setup needs the mirror, so the plan decides at launch, as it does for
// a container (StartLocalSession).
func TestLocalProvisioning_LabWithInternet_AsksForTheNetwork(t *testing.T) {
	provisioning := services.LocalProvisioning(models.Scenario{Machines: models.MainMachineOn(&models.MachineTemplate{InstanceType: "s"}), MachineNetwork: true})
	assert.Equal(t, map[string]bool{"network": true}, provisioning.Features)
}

// The page that starts a machine in the browser reads the run from
// by-terminal: the relays come with it, or not at all.
func TestGetSessionByTerminal_LocalRun_CarriesTheRelaysOnlyWhenTheLabGivesTheInternet(t *testing.T) {
	_, private, err := ed25519.GenerateKey(nil)
	require.NoError(t, err)
	t.Setenv(terminalServices.LocalMachineRelaySigningKeyEnv, base64.StdEncoding.EncodeToString(private.Seed()))

	for labGivesInternet, wantRelay := range map[bool]bool{true: true, false: false} {
		db := freshTestDB(t)
		pool := terminalModels.LocalMachineRelayPool{Name: "ours", IsDefault: true}
		require.NoError(t, db.Create(&pool).Error)
		relay := terminalModels.LocalMachineRelay{PoolID: pool.ID, URL: "wss://relay-a.example.org/", Enabled: true}
		terminalModels.NewLocalMachineRelayKey(&relay)
		require.NoError(t, db.Create(&relay).Error)
		scenario := models.Scenario{Name: "relay-" + uuid.NewString(), Title: "Relay", Machines: models.MainMachineOn(&models.MachineTemplate{InstanceType: "s"}), CreatedByID: "creator-1",
			Machine: models.ScenarioMachineLocal, MachineNetwork: labGivesInternet}
		require.NoError(t, db.Create(&scenario).Error)
		terminalID := terminalModels.LocalSessionIDPrefix + uuid.NewString()
		require.NoError(t, db.Create(&terminalModels.Terminal{SessionID: terminalID, UserID: "test-user-123", Name: "local",
			State: terminalModels.StateRunning, ExpiresAt: time.Now().Add(time.Hour), Backend: terminalModels.LocalBackend,
			ComposedFeatures: `{"network":true}`, UserTerminalKeyID: uuid.New()}).Error)
		require.NoError(t, db.Create(&models.ScenarioSession{ScenarioID: scenario.ID, UserID: "test-user-123", Machine: models.ScenarioMachineLocal,
			TerminalSessionID: &terminalID, Status: "active", StartedAt: time.Now()}).Error)

		w := httptest.NewRecorder()
		req, _ := http.NewRequest("GET", "/api/v1/scenario-sessions/by-terminal/"+terminalID, nil)
		setupTestRouter(db).ServeHTTP(w, req)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())

		var response struct {
			Relay *struct {
				URLs  []string `json:"urls"`
				Token string   `json:"token"`
			} `json:"relay"`
		}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &response))
		if !wantRelay {
			assert.Nil(t, response.Relay, "a lab without the internet leaves the machine offline")
			continue
		}
		require.NotNil(t, response.Relay)
		assert.Equal(t, []string{"wss://relay-a.example.org/"}, response.Relay.URLs)
		assert.NotEmpty(t, response.Relay.Token)
	}
}

// The token lets its holder reach the internet as the learner, in the
// learner's log. A platform administrator may read the run, not borrow it.
func TestGetSessionInfo_AdminReadingALearnersRun_GetsNoRelay(t *testing.T) {
	_, private, err := ed25519.GenerateKey(nil)
	require.NoError(t, err)
	t.Setenv(terminalServices.LocalMachineRelaySigningKeyEnv, base64.StdEncoding.EncodeToString(private.Seed()))

	db := freshTestDB(t)
	pool := terminalModels.LocalMachineRelayPool{Name: "ours", IsDefault: true}
	require.NoError(t, db.Create(&pool).Error)
	relay := terminalModels.LocalMachineRelay{PoolID: pool.ID, URL: "wss://relay-a.example.org/", Enabled: true}
	terminalModels.NewLocalMachineRelayKey(&relay)
	require.NoError(t, db.Create(&relay).Error)
	scenario := models.Scenario{Name: "relay-" + uuid.NewString(), Title: "Relay", Machines: models.MainMachineOn(&models.MachineTemplate{InstanceType: "s"}), CreatedByID: "creator-1",
		Machine: models.ScenarioMachineLocal, MachineNetwork: true}
	require.NoError(t, db.Create(&scenario).Error)
	terminalID := terminalModels.LocalSessionIDPrefix + uuid.NewString()
	require.NoError(t, db.Create(&terminalModels.Terminal{SessionID: terminalID, UserID: "learner-1", Name: "local",
		State: terminalModels.StateRunning, ExpiresAt: time.Now().Add(time.Hour), Backend: terminalModels.LocalBackend,
		ComposedFeatures: `{"network":true}`, UserTerminalKeyID: uuid.New()}).Error)
	session := models.ScenarioSession{ScenarioID: scenario.ID, UserID: "learner-1", Machine: models.ScenarioMachineLocal,
		TerminalSessionID: &terminalID, Status: "active", StartedAt: time.Now()}
	require.NoError(t, db.Create(&session).Error)

	// setupTestRouter acts as an administrator who does not own the run.
	w := httptest.NewRecorder()
	req, _ := http.NewRequest("GET", "/api/v1/scenario-sessions/"+session.ID.String()+"/info", nil)
	setupTestRouter(db).ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	var response struct {
		Relay *json.RawMessage `json:"relay"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &response))
	assert.Nil(t, response.Relay)
}
