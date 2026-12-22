package authorization_tests

// Guests of the public challenges: a visitor without an account holds a token
// ocf-core signed for ONE run. These tests pin that the token reaches the
// routes of scenarioController.GuestRoutes, on its own run, and nothing else,
// through the production chain of the role matrix (newMatrixStack).

import (
	"encoding/json"
	stderrors "errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/casdoor/casdoor-go-sdk/casdoorsdk"
	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v4"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	access "soli/formations/src/auth/access"
	"soli/formations/src/auth/casdoor"
	config "soli/formations/src/configuration"
	configModels "soli/formations/src/configuration/models"
	scenarioModels "soli/formations/src/scenarios/models"
	scenarioController "soli/formations/src/scenarios/routes"
	scenarioServices "soli/formations/src/scenarios/services"
	terminalModels "soli/formations/src/terminalTrainer/models"
	terminalServices "soli/formations/src/terminalTrainer/services"
)

const guestTestKey = "guest-test-key-of-at-least-32-bytes"

type seededGuestRun struct {
	id      uuid.UUID
	guestID string
	token   string
}

// seedGuestRun is an open run of scenarioID on a machine in a guest's browser.
func seedGuestRun(t *testing.T, db *gorm.DB, scenarioID uuid.UUID) seededGuestRun {
	t.Helper()
	guestID := casdoor.GuestUserIDPrefix + uuid.NewString()
	terminalID := terminalModels.LocalSessionIDPrefix + uuid.NewString()
	run := scenarioModels.ScenarioSession{
		ScenarioID: scenarioID, UserID: guestID, Status: "active", StartedAt: time.Now(),
		TerminalSessionID: &terminalID, Machine: scenarioModels.ScenarioMachineLocal,
	}
	require.NoError(t, db.Create(&run).Error)
	require.NoError(t, db.Create(&scenarioModels.ScenarioStepProgress{SessionID: run.ID, StepOrder: 0, Status: "active"}).Error)
	token, err := casdoor.IssueGuestToken(guestID, run.ID.String(), time.Now().Add(10*time.Minute))
	require.NoError(t, err)
	return seededGuestRun{id: run.ID, guestID: guestID, token: token}
}

// fillRoutePath gives every parameter of a gin route pattern a value, :id the run's.
func fillRoutePath(pattern string, runID uuid.UUID) string {
	segments := strings.Split(pattern, "/")
	for i, segment := range segments {
		switch {
		case segment == ":id":
			segments[i] = runID.String()
		case segment == ":stepOrder", segment == ":number":
			segments[i] = "0"
		case segment == ":level":
			segments[i] = "1"
		case strings.HasPrefix(segment, ":"):
			segments[i] = uuid.NewString()
		case strings.HasPrefix(segment, "*"):
			segments[i] = "x"
		}
	}
	return strings.Join(segments, "/")
}

func refused(code int) bool {
	return code == http.StatusUnauthorized || code == http.StatusForbidden
}

func TestGuestToken_EveryMountedRoute_OnlyGuestRoutesReachOwnRun(t *testing.T) {
	t.Setenv("GUEST_TOKEN_KEY", guestTestKey)
	stack := newMatrixStack(t)
	w := stack.freshWorld(t)
	otherGuest := seedGuestRun(t, stack.db, w.scenA)

	allowlisted := map[string]bool{}
	for _, route := range scenarioController.GuestRoutes {
		allowlisted[route.Method+" "+route.Path] = true
	}
	routes := stack.router.Routes()
	require.Greater(t, len(routes), 100, "the sweep must cover the mounted application, not a handful of routes")

	reached := map[string]bool{}
	for _, route := range routes {
		key := route.Method + " " + route.Path
		guest := seedGuestRun(t, stack.db, w.scenA)
		code, body := stack.do(t, guest.token, matrixRequest{method: route.Method, path: fillRoutePath(route.Path, guest.id)})
		if !allowlisted[key] {
			assert.Truef(t, refused(code), "%s: a guest must be refused, got %d %s", key, code, body)
			continue
		}
		reached[key] = true
		assert.Falsef(t, refused(code), "%s: a guest must reach its own run, got %d %s", key, code, body)
		code, body = stack.do(t, guest.token, matrixRequest{method: route.Method, path: fillRoutePath(route.Path, otherGuest.id)})
		assert.Equalf(t, http.StatusForbidden, code, "%s: a guest must not reach another guest's run: %s", key, body)
	}
	for key := range allowlisted {
		assert.Truef(t, reached[key], "%s is in GuestRoutes but not mounted", key)
	}
}

func TestGuestToken_UndeclaredRoute_Forbidden(t *testing.T) {
	t.Setenv("GUEST_TOKEN_KEY", guestTestKey)
	gin.SetMode(gin.TestMode)
	access.RouteRegistry.Reset()
	t.Cleanup(access.RouteRegistry.Reset)
	r := gin.New()
	api := r.Group("/api/v1")
	api.Use(access.Layer2Enforcement())
	api.GET("/undeclared/:id", func(c *gin.Context) { c.Status(http.StatusOK) })

	runID := uuid.NewString()
	token, err := casdoor.IssueGuestToken(casdoor.GuestUserIDPrefix+uuid.NewString(), runID, time.Now().Add(time.Minute))
	require.NoError(t, err)
	for bearer, want := range map[string]int{token: http.StatusForbidden, "a-member-token": http.StatusOK} {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/undeclared/"+runID, nil)
		req.Header.Set("Authorization", "Bearer "+bearer)
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		assert.Equal(t, want, rec.Code, bearer)
	}
}

func signGuestClaims(t *testing.T, method jwt.SigningMethod, key any, claims jwt.MapClaims) string {
	t.Helper()
	token, err := jwt.NewWithClaims(method, claims).SignedString(key)
	require.NoError(t, err)
	return token
}

func TestGuestToken_ForgedTokens_Unauthorized(t *testing.T) {
	t.Setenv("GUEST_TOKEN_KEY", guestTestKey)
	stack := newMatrixStack(t)
	w := stack.freshWorld(t)
	guest := seedGuestRun(t, stack.db, w.scenA)
	// What Casdoor answers for a token it did not sign.
	casdoor.JwtTokenParser = func(string) (*casdoorsdk.Claims, error) { return nil, stderrors.New("not a casdoor token") }

	claims := func(change func(jwt.MapClaims)) jwt.MapClaims {
		c := jwt.MapClaims{"iss": casdoor.GuestIssuer, "aud": casdoor.GuestAudience, "sub": guest.guestID,
			"run": guest.id.String(), "exp": time.Now().Add(time.Minute).Unix()}
		change(c)
		return c
	}
	key := []byte(guestTestKey)
	expired, err := casdoor.IssueGuestToken(guest.guestID, guest.id.String(), time.Now().Add(-time.Minute))
	require.NoError(t, err)
	forged := map[string]string{
		"wrong key":      signGuestClaims(t, jwt.SigningMethodHS256, []byte("another-key"), claims(func(jwt.MapClaims) {})),
		"expired":        expired,
		"alg none":       signGuestClaims(t, jwt.SigningMethodNone, jwt.UnsafeAllowNoneSignatureType, claims(func(jwt.MapClaims) {})),
		"wrong issuer":   signGuestClaims(t, jwt.SigningMethodHS256, key, claims(func(c jwt.MapClaims) { c["iss"] = "ocf-guests" })),
		"wrong audience": signGuestClaims(t, jwt.SigningMethodHS256, key, claims(func(c jwt.MapClaims) { c["aud"] = "elsewhere" })),
		"no expiry":      signGuestClaims(t, jwt.SigningMethodHS256, key, claims(func(c jwt.MapClaims) { delete(c, "exp") })),
		"member subject": signGuestClaims(t, jwt.SigningMethodHS256, key, claims(func(c jwt.MapClaims) { c["sub"] = mxLearner })),
		"no run":         signGuestClaims(t, jwt.SigningMethodHS256, key, claims(func(c jwt.MapClaims) { delete(c, "run") })),
	}
	path := "/api/v1/scenario-sessions/" + guest.id.String() + "/info"
	for name, token := range forged {
		code, body := stack.do(t, token, matrixRequest{method: http.MethodGet, path: path})
		assert.Equalf(t, http.StatusUnauthorized, code, "%s: %s", name, body)
	}
	code, body := stack.do(t, guest.token, matrixRequest{method: http.MethodGet, path: path})
	assert.Equal(t, http.StatusOK, code, body)
}

func TestGuestToken_MemberOnLearnerRoutes_Unchanged(t *testing.T) {
	t.Setenv("GUEST_TOKEN_KEY", guestTestKey)
	stack := newMatrixStack(t)
	w := stack.freshWorld(t)
	code, body := stack.do(t, mxLearner, matrixRequest{method: http.MethodGet, path: "/api/v1/scenario-sessions/" + w.learnerSession.String() + "/info"})
	assert.Equal(t, http.StatusOK, code, body)
	code, body = stack.do(t, mxLearner, matrixRequest{method: http.MethodGet, path: "/api/v1/scenario-sessions/" + w.peerSession.String() + "/flags"})
	assert.True(t, refused(code), "%d %s", code, body)
	guest := seedGuestRun(t, stack.db, w.scenA)
	code, body = stack.do(t, mxLearner, matrixRequest{method: http.MethodGet, path: "/api/v1/scenario-sessions/" + guest.id.String() + "/info"})
	assert.True(t, refused(code), "a member must not read a guest's run: %d %s", code, body)
}

// --- Starting a challenge -------------------------------------------------

// openGuestChallenges writes the switches a guest start reads.
func openGuestChallenges(t *testing.T, db *gorm.DB, enabled bool, settings string) {
	t.Helper()
	require.NoError(t, db.Unscoped().Where("key IN ?", []string{terminalServices.LocalMachinesFeatureKey, scenarioServices.GuestChallengesFeatureKey}).
		Delete(&configModels.Feature{}).Error)
	require.NoError(t, db.Create(&configModels.Feature{Key: terminalServices.LocalMachinesFeatureKey, Name: "local", Enabled: true}).Error)
	require.NoError(t, db.Create(&configModels.Feature{Key: scenarioServices.GuestChallengesFeatureKey, Name: "guests", Enabled: enabled, Value: settings}).Error)
}

// seedChallenge publishes challenge number on a fresh one-step scenario running on machine.
func seedChallenge(t *testing.T, db *gorm.DB, number int, machine string, publishAt time.Time) uuid.UUID {
	t.Helper()
	scenario := scenarioModels.Scenario{
		Name: "challenge-" + uuid.NewString(), Title: "Défi", Machines: scenarioModels.MainMachineOn(&scenarioModels.MachineTemplate{InstanceType: "s"}), SourceType: "seed", CreatedByID: mxAdmin,
		Machine: machine, IsPublic: true, Steps: []scenarioModels.ScenarioStep{{Order: 0, Title: "Step 1", TextContent: "Repair it"}},
	}
	require.NoError(t, db.Create(&scenario).Error)
	require.NoError(t, db.Create(&scenarioModels.Challenge{
		Number: number, ScenarioID: scenario.ID, PublishAt: publishAt, TitleFr: "Le serveur", TitleEn: "The server", EstimatedMinutes: 10,
	}).Error)
	return scenario.ID
}

func startChallenge(t *testing.T, stack *matrixStack, number int, address string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/public/challenges/"+strconv.Itoa(number)+"/start", nil)
	req.RemoteAddr = net.JoinHostPort(address, "4000")
	rec := httptest.NewRecorder()
	stack.router.ServeHTTP(rec, req)
	return rec
}

const roomySettings = `{"cap":5,"busy_ratio":0.8,"ttl_minutes":20,"per_ip_per_10min":100}`

func TestStartChallenge_Refusals(t *testing.T) {
	t.Setenv("GUEST_TOKEN_KEY", guestTestKey)
	stack := newMatrixStack(t)
	stack.freshWorld(t)
	past := time.Now().Add(-time.Hour)
	seedChallenge(t, stack.db, 1, scenarioModels.ScenarioMachineLocal, past)
	seedChallenge(t, stack.db, 2, scenarioModels.ScenarioMachineLocal, time.Now().Add(time.Hour))
	seedChallenge(t, stack.db, 3, scenarioModels.ScenarioMachineIncus, past)

	t.Run("closed feature", func(t *testing.T) {
		openGuestChallenges(t, stack.db, false, roomySettings)
		rec := startChallenge(t, stack, 1, "198.51.100.1")
		assert.Equal(t, http.StatusServiceUnavailable, rec.Code)
		assert.JSONEq(t, `{"state":"closed","retry_after":60}`, rec.Body.String())
	})
	t.Run("no signing key", func(t *testing.T) {
		openGuestChallenges(t, stack.db, true, roomySettings)
		t.Setenv("GUEST_TOKEN_KEY", "")
		assert.Equal(t, http.StatusServiceUnavailable, startChallenge(t, stack, 1, "198.51.100.2").Code)
	})
	t.Run("unknown or unpublished", func(t *testing.T) {
		openGuestChallenges(t, stack.db, true, roomySettings)
		assert.Equal(t, http.StatusNotFound, startChallenge(t, stack, 2, "198.51.100.3").Code)
		assert.Equal(t, http.StatusNotFound, startChallenge(t, stack, 99, "198.51.100.3").Code)
	})
	t.Run("scenario not in the browser", func(t *testing.T) {
		openGuestChallenges(t, stack.db, true, roomySettings)
		assert.Equal(t, http.StatusConflict, startChallenge(t, stack, 3, "198.51.100.4").Code)
	})
	t.Run("cap reached", func(t *testing.T) {
		openGuestChallenges(t, stack.db, true, `{"cap":1,"per_ip_per_10min":100}`)
		require.NoError(t, stack.db.Create(&terminalModels.Terminal{
			SessionID: terminalModels.LocalSessionIDPrefix + uuid.NewString(), UserID: casdoor.GuestUserIDPrefix + "busy",
			State: terminalModels.StateRunning, ExpiresAt: time.Now().Add(time.Minute), UserTerminalKeyID: uuid.New(),
		}).Error)
		rec := startChallenge(t, stack, 1, "198.51.100.5")
		assert.Equal(t, http.StatusServiceUnavailable, rec.Code)
		assert.Equal(t, "60", rec.Header().Get("Retry-After"))
		assert.JSONEq(t, `{"state":"full","retry_after":60}`, rec.Body.String())
	})
	t.Run("per-address limit counts started runs only", func(t *testing.T) {
		openGuestChallenges(t, stack.db, true, `{"cap":10,"per_ip_per_10min":1}`)
		assert.Equal(t, http.StatusNotFound, startChallenge(t, stack, 99, "198.51.100.6").Code)
		assert.Equal(t, http.StatusCreated, startChallenge(t, stack, 1, "198.51.100.6").Code, "a refused start is not charged")
		assert.Equal(t, http.StatusTooManyRequests, startChallenge(t, stack, 1, "198.51.100.6").Code)
	})
	t.Run("per-address limit counts closed and full refusals", func(t *testing.T) {
		openGuestChallenges(t, stack.db, false, `{"cap":10,"per_ip_per_10min":1}`)
		assert.Equal(t, http.StatusServiceUnavailable, startChallenge(t, stack, 1, "198.51.100.7").Code)
		assert.Equal(t, http.StatusTooManyRequests, startChallenge(t, stack, 1, "198.51.100.7").Code,
			"a script hammering a closed platform stops writing refused events")

		openGuestChallenges(t, stack.db, true, `{"cap":0,"per_ip_per_10min":1}`)
		assert.Equal(t, http.StatusServiceUnavailable, startChallenge(t, stack, 1, "198.51.100.8").Code)
		assert.Equal(t, http.StatusTooManyRequests, startChallenge(t, stack, 1, "198.51.100.8").Code,
			"nor on a full one")
	})
	t.Run("per-address limit counts IPv6 by /64", func(t *testing.T) {
		openGuestChallenges(t, stack.db, true, `{"cap":10,"per_ip_per_10min":1}`)
		assert.Equal(t, http.StatusCreated, startChallenge(t, stack, 1, "2001:db8:1:2::1").Code)
		assert.Equal(t, http.StatusTooManyRequests, startChallenge(t, stack, 1, "2001:db8:1:2::ffff").Code, "same /64")
		assert.Equal(t, http.StatusCreated, startChallenge(t, stack, 1, "2001:db8:1:3::1").Code, "another /64")
	})
	t.Run("another site's page", func(t *testing.T) {
		openGuestChallenges(t, stack.db, true, roomySettings)
		config.InitAllowedOrigins()
		start := func(origin string) int {
			req := httptest.NewRequest(http.MethodPost, "/api/v1/public/challenges/99/start", nil)
			req.Header.Set("Origin", origin)
			rec := httptest.NewRecorder()
			stack.router.ServeHTTP(rec, req)
			return rec.Code
		}
		assert.Equal(t, http.StatusForbidden, start("https://evil.example"))
		assert.Equal(t, http.StatusForbidden, start("https://www.labinux.com"), "the marketing site links to the player, it does not start runs")
		assert.Equal(t, http.StatusNotFound, start("http://localhost:4000"), "the platform's own front passes the gate")
	})
	t.Run("scenario left the public catalogue", func(t *testing.T) {
		openGuestChallenges(t, stack.db, true, roomySettings)
		scenarioID := seedChallenge(t, stack.db, 4, scenarioModels.ScenarioMachineLocal, past)
		require.NoError(t, stack.db.Model(&scenarioModels.Scenario{}).Where("id = ?", scenarioID).Update("is_public", false).Error)
		assert.Equal(t, http.StatusConflict, startChallenge(t, stack, 4, "198.51.100.8").Code)
	})
}

func TestGuestTokenKey_ShorterThan32Bytes_Disabled(t *testing.T) {
	t.Setenv("GUEST_TOKEN_KEY", "short-key")
	assert.False(t, casdoor.GuestTokensEnabled())
	_, err := casdoor.IssueGuestToken(casdoor.GuestUserIDPrefix+uuid.NewString(), uuid.NewString(), time.Now().Add(time.Minute))
	assert.ErrorIs(t, err, casdoor.ErrGuestTokensDisabled)
}

func TestStartChallenge_Success_TokenReachesTheRun(t *testing.T) {
	t.Setenv("GUEST_TOKEN_KEY", guestTestKey)
	stack := newMatrixStack(t)
	stack.freshWorld(t)
	scenarioID := seedChallenge(t, stack.db, 6, scenarioModels.ScenarioMachineLocal, time.Now().Add(-time.Hour))
	openGuestChallenges(t, stack.db, true, roomySettings)

	rec := startChallenge(t, stack, 6, "203.0.113.7")
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	var started struct {
		SessionID string    `json:"session_id"`
		Token     string    `json:"token"`
		ExpiresAt time.Time `json:"expires_at"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &started))
	assert.WithinDuration(t, time.Now().Add(20*time.Minute), started.ExpiresAt, time.Minute)

	var run scenarioModels.ScenarioSession
	require.NoError(t, stack.db.First(&run, "id = ?", started.SessionID).Error)
	assert.Equal(t, scenarioID, run.ScenarioID)
	assert.True(t, strings.HasPrefix(run.UserID, casdoor.GuestUserIDPrefix))
	assert.Equal(t, scenarioModels.ScenarioMachineLocal, run.Machine)
	var terminal terminalModels.Terminal
	require.NoError(t, stack.db.First(&terminal, "session_id = ?", *run.TerminalSessionID).Error)
	assert.Equal(t, run.UserID, terminal.UserID)
	assert.Empty(t, terminal.LabRunID, "a lone machine is no lab run")

	code, body := stack.do(t, started.Token, matrixRequest{method: http.MethodGet, path: "/api/v1/scenario-sessions/" + started.SessionID + "/info"})
	require.Equal(t, http.StatusOK, code, body)
	assert.Contains(t, body, run.UserID)
	assert.NotContains(t, body, "ready_at", "the clock starts when the console opens, not at the start")

	live, err := terminalServices.CountLiveGuestMachines(stack.db)
	require.NoError(t, err)
	assert.Equal(t, 1, live)
}

func TestReadyAt_SetOnceFromTheFirstConsoleAttach(t *testing.T) {
	t.Setenv("GUEST_TOKEN_KEY", guestTestKey)
	stack := newMatrixStack(t) // wires the console-attach observer, as main does
	w := stack.freshWorld(t)
	guest := seedGuestRun(t, stack.db, w.scenA)
	var run scenarioModels.ScenarioSession
	require.NoError(t, stack.db.First(&run, "id = ?", guest.id).Error)

	terminalServices.ReportConsoleAttach(*run.TerminalSessionID)
	require.NoError(t, stack.db.First(&run, "id = ?", guest.id).Error)
	require.NotNil(t, run.ReadyAt)
	first := *run.ReadyAt

	time.Sleep(10 * time.Millisecond)
	terminalServices.ReportConsoleAttach(*run.TerminalSessionID)
	require.NoError(t, stack.db.First(&run, "id = ?", guest.id).Error)
	assert.True(t, first.Equal(*run.ReadyAt), "ready_at is set once")
}

// A run's info carries the server's time, so a page whose computer clock is
// off still counts a challenge's clock from ready_at correctly.
func TestSessionInfo_CarriesTheServerTime(t *testing.T) {
	t.Setenv("GUEST_TOKEN_KEY", guestTestKey)
	stack := newMatrixStack(t)
	w := stack.freshWorld(t)
	guest := seedGuestRun(t, stack.db, w.scenA)

	code, body := stack.do(t, guest.token, matrixRequest{method: http.MethodGet, path: "/api/v1/scenario-sessions/" + guest.id.String() + "/info"})
	require.Equal(t, http.StatusOK, code, body)
	var info struct {
		ServerTime time.Time `json:"server_time"`
	}
	require.NoError(t, json.Unmarshal([]byte(body), &info))
	assert.WithinDuration(t, time.Now(), info.ServerTime, 5*time.Second)
}

func TestChallengeTiming_CompletedRun_DurationAndPlausible(t *testing.T) {
	t.Setenv("GUEST_TOKEN_KEY", guestTestKey)
	stack := newMatrixStack(t)
	stack.freshWorld(t)
	scenarioID := seedChallenge(t, stack.db, 7, scenarioModels.ScenarioMachineLocal, time.Now().Add(-time.Hour))
	guest := seedGuestRun(t, stack.db, scenarioID)
	ready := time.Now().Add(-10 * time.Minute)
	done := ready.Add(100 * time.Second)
	require.NoError(t, stack.db.Model(&scenarioModels.ScenarioSession{}).Where("id = ?", guest.id).
		Updates(map[string]any{"status": "completed", "ready_at": ready, "completed_at": done}).Error)
	require.NoError(t, stack.db.Model(&scenarioModels.ScenarioStepProgress{}).Where("session_id = ?", guest.id).
		Updates(map[string]any{"status": "completed", "completed_at": done, "hints_revealed": 2}).Error)

	timing := func(minStepSeconds int) map[string]any {
		require.NoError(t, stack.db.Model(&scenarioModels.Challenge{}).Where("number = 7").Update("min_step_seconds", minStepSeconds).Error)
		code, body := stack.do(t, guest.token, matrixRequest{method: http.MethodGet, path: "/api/v1/scenario-sessions/" + guest.id.String() + "/info"})
		require.Equal(t, http.StatusOK, code, body)
		var out map[string]any
		require.NoError(t, json.Unmarshal([]byte(body), &out))
		return out
	}
	out := timing(30)
	assert.EqualValues(t, 100+15+30, out["duration_seconds"], "100 s, plus the step's two hints")
	assert.Equal(t, true, out["plausible"])
	assert.NotEmpty(t, out["ready_at"])
	assert.EqualValues(t, 2, out["hints_used"])
	assert.Equal(t, false, timing(200)["plausible"], "a step faster than min_step_seconds is implausible")
}

// completeRun finishes run 100 seconds after its console opened, with each
// step's hints revealed as given, and returns what the run's info says.
func completeRun(t *testing.T, stack *matrixStack, run seededGuestRun, hintsPerStep ...int) map[string]any {
	t.Helper()
	ready := time.Now().Add(-10 * time.Minute)
	done := ready.Add(100 * time.Second)
	require.NoError(t, stack.db.Model(&scenarioModels.ScenarioSession{}).Where("id = ?", run.id).
		Updates(map[string]any{"status": "completed", "ready_at": ready, "completed_at": done}).Error)
	require.NoError(t, stack.db.Where("session_id = ?", run.id).Delete(&scenarioModels.ScenarioStepProgress{}).Error)
	for order, hints := range hintsPerStep {
		require.NoError(t, stack.db.Create(&scenarioModels.ScenarioStepProgress{SessionID: run.id, StepOrder: order,
			Status: "completed", CompletedAt: &done, HintsRevealed: hints}).Error)
	}
	code, body := stack.do(t, run.token, matrixRequest{method: http.MethodGet, path: "/api/v1/scenario-sessions/" + run.id.String() + "/info"})
	require.Equal(t, http.StatusOK, code, body)
	var out map[string]any
	require.NoError(t, json.Unmarshal([]byte(body), &out))
	return out
}

func TestChallengeTiming_HintsAddTheirPenaltyToTheTime(t *testing.T) {
	t.Setenv("GUEST_TOKEN_KEY", guestTestKey)
	stack := newMatrixStack(t)
	stack.freshWorld(t)
	scenarioID := seedChallenge(t, stack.db, 8, scenarioModels.ScenarioMachineLocal, time.Now().Add(-time.Hour))

	// A little help costs 15 s, a big help 30 s, the solution 60 s: one hint
	// on the first step, all three on the second.
	out := completeRun(t, stack, seedGuestRun(t, stack.db, scenarioID), 1, 3)
	assert.EqualValues(t, 15+105, out["penalty_seconds"])
	assert.EqualValues(t, 100+120, out["duration_seconds"])
	assert.EqualValues(t, 4, out["hints_used"])
}

func TestChallengePenalty_ShownWhileTheRunGoesOn(t *testing.T) {
	t.Setenv("GUEST_TOKEN_KEY", guestTestKey)
	stack := newMatrixStack(t)
	stack.freshWorld(t)
	run := seedGuestRun(t, stack.db, seedChallenge(t, stack.db, 9, scenarioModels.ScenarioMachineLocal, time.Now().Add(-time.Hour)))
	require.NoError(t, stack.db.Model(&scenarioModels.ScenarioStepProgress{}).Where("session_id = ?", run.id).
		Update("hints_revealed", 2).Error)

	code, body := stack.do(t, run.token, matrixRequest{method: http.MethodGet, path: "/api/v1/scenario-sessions/" + run.id.String() + "/info"})
	require.Equal(t, http.StatusOK, code, body)
	var out map[string]any
	require.NoError(t, json.Unmarshal([]byte(body), &out))
	assert.EqualValues(t, 15+30, out["penalty_seconds"], "the clock adds it before the run is over")
	assert.Nil(t, out["duration_seconds"])
}

func TestChallengeTiming_OrdinaryLab_HintsCostNothing(t *testing.T) {
	t.Setenv("GUEST_TOKEN_KEY", guestTestKey)
	stack := newMatrixStack(t)
	w := stack.freshWorld(t)

	out := completeRun(t, stack, seedGuestRun(t, stack.db, w.scenA), 2)
	assert.EqualValues(t, 0, out["penalty_seconds"])
	assert.EqualValues(t, 100, out["duration_seconds"])
}

func TestPurgeGuestRuns_DeletesOldGuestRunsOnly(t *testing.T) {
	t.Setenv("GUEST_TOKEN_KEY", guestTestKey)
	stack := newMatrixStack(t)
	w := stack.freshWorld(t)
	old := seedGuestRun(t, stack.db, w.scenA)
	recent := seedGuestRun(t, stack.db, w.scenA)
	longAgo := time.Now().Add(-31 * 24 * time.Hour)
	require.NoError(t, stack.db.Model(&scenarioModels.ScenarioSession{}).Where("id IN ?", []uuid.UUID{old.id, w.learnerSession}).
		Update("started_at", longAgo).Error)

	require.NoError(t, scenarioServices.PurgeGuestRuns(stack.db, time.Now().Add(-scenarioServices.GuestRunRetention)))

	count := func(id uuid.UUID) int64 {
		var n int64
		require.NoError(t, stack.db.Unscoped().Model(&scenarioModels.ScenarioSession{}).Where("id = ?", id).Count(&n).Error)
		return n
	}
	assert.Zero(t, count(old.id))
	var steps int64
	require.NoError(t, stack.db.Unscoped().Model(&scenarioModels.ScenarioStepProgress{}).Where("session_id = ?", old.id).Count(&steps).Error)
	assert.Zero(t, steps)
	assert.EqualValues(t, 1, count(recent.id))
	assert.EqualValues(t, 1, count(w.learnerSession), "a member's run is not a guest's")
}

func TestChallengeEntity_AdminCreates_MemberRefused(t *testing.T) {
	stack := newMatrixStack(t)
	w := stack.freshWorld(t)
	markChallengeLabs(t, stack.db, w.scenPub, w.scenA)
	body := map[string]any{
		"number": 12, "scenario_id": w.scenPub, "publish_at": "2026-11-29T08:00:00Z",
		"title_fr": "Le serveur", "title_en": "The server", "hook_fr": "Réparez-le", "hook_en": "Fix it",
		"estimated_minutes": 10, "og_image_url": "", "min_step_seconds": 5,
	}
	code, out := stack.do(t, mxLearner, matrixRequest{method: http.MethodPost, path: "/api/v1/challenges", body: body})
	assert.True(t, refused(code), "%d %s", code, out)
	body["scenario_id"] = w.scenA
	code, out = stack.do(t, mxAdmin, matrixRequest{method: http.MethodPost, path: "/api/v1/challenges", body: body})
	assert.Equal(t, http.StatusBadRequest, code, "an organization's scenario: %s", out)
	body["scenario_id"] = w.scenPub
	code, out = stack.do(t, mxAdmin, matrixRequest{method: http.MethodPost, path: "/api/v1/challenges", body: body})
	require.Equal(t, http.StatusCreated, code, out)
	var saved scenarioModels.Challenge
	require.NoError(t, stack.db.First(&saved, "number = 12").Error)
	assert.Equal(t, w.scenPub, saved.ScenarioID)
	assert.True(t, saved.PublishAt.Equal(time.Date(2026, 11, 29, 8, 0, 0, 0, time.UTC)))
	assert.Equal(t, 5, saved.MinStepSeconds)

	trap := scenarioModels.Scenario{Name: "trap", Title: "Trap", SourceType: "seed", CreatedByID: mxAdmin, IsPublic: true, CrashTraps: true, Kind: scenarioModels.ScenarioKindChallenge}
	require.NoError(t, stack.db.Create(&trap).Error)
	body["number"], body["scenario_id"] = 13, trap.ID
	code, out = stack.do(t, mxAdmin, matrixRequest{method: http.MethodPost, path: "/api/v1/challenges", body: body})
	assert.Equal(t, http.StatusBadRequest, code, "a crash-trap scenario: %s", out)
	code, out = stack.do(t, mxAdmin, matrixRequest{method: http.MethodPatch, path: "/api/v1/challenges/" + saved.ID.String(),
		body: map[string]any{"scenario_id": w.scenA}})
	assert.Equal(t, http.StatusBadRequest, code, "moving a challenge onto an organization's scenario: %s", out)
}

func TestPublicChallenges_ReadableFromTheMarketingSite(t *testing.T) {
	stack := newMatrixStack(t)
	stack.freshWorld(t)
	for _, path := range []string{"/api/v1/public/challenges", "/api/v1/public/availability"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Origin", "https://www.labinux.com")
		rec := httptest.NewRecorder()
		stack.router.ServeHTTP(rec, req)
		assert.Equal(t, http.StatusOK, rec.Code, path)
		assert.Equal(t, "https://www.labinux.com", rec.Header().Get("Access-Control-Allow-Origin"), path)
	}
}

func TestStartChallenge_RunsInTheVisitorsLanguage_WhenTheChallengeOffersIt(t *testing.T) {
	t.Setenv("GUEST_TOKEN_KEY", guestTestKey)
	stack := newMatrixStack(t)
	stack.freshWorld(t)
	scenarioID := seedChallenge(t, stack.db, 7, scenarioModels.ScenarioMachineLocal, time.Now().Add(-time.Hour))
	locales, err := scenarioServices.EncodeNameList([]string{"fr", "en"})
	require.NoError(t, err)
	require.NoError(t, stack.db.Model(&scenarioModels.Scenario{}).Where("id = ?", scenarioID).
		Updates(map[string]any{"default_locale": "fr", "locales": locales}).Error)
	openGuestChallenges(t, stack.db, true, roomySettings)

	runLocale := func(body string) string {
		rec := startChallengeFrom(t, stack, 7, body)
		require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
		var started struct {
			SessionID string `json:"session_id"`
		}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &started))
		var run scenarioModels.ScenarioSession
		require.NoError(t, stack.db.First(&run, "id = ?", started.SessionID).Error)
		return run.Locale
	}

	assert.Equal(t, "fr", runLocale(`{"locale":"fr"}`))
	assert.Equal(t, "", runLocale(`{"locale":"en"}`), "English is not translated yet: the run keeps the challenge's own language")
	assert.Equal(t, "", runLocale(`{"locale":"xx"}`))
	assert.Equal(t, "", runLocale(`{}`))
}
