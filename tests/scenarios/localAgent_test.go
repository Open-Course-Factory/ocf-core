package scenarios_test

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"soli/formations/src/auth/casdoor"
	configModels "soli/formations/src/configuration/models"
	entityManagementModels "soli/formations/src/entityManagement/models"
	paymentModels "soli/formations/src/payment/models"
	"soli/formations/src/scenarios/models"
	scenarioController "soli/formations/src/scenarios/routes"
	"soli/formations/src/scenarios/services"
	terminalDto "soli/formations/src/terminalTrainer/dto"
	terminalModels "soli/formations/src/terminalTrainer/models"
	terminalServices "soli/formations/src/terminalTrainer/services"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// The agent is the learner's tab: it runs what the engine asks in the machine
// it booted and answers. Everything it answers is untrusted input.

type agentRequest struct {
	ID      int               `json:"id"`
	Op      string            `json:"op"`
	Command []string          `json:"command"`
	Env     map[string]string `json:"env"`
	Data    string            `json:"data"`
}

type agentFixture struct {
	db       *gorm.DB
	learner  string
	run      models.ScenarioSession
	terminal string
	agents   *services.LocalAgents
	server   *httptest.Server
}

func newAgentFixture(t *testing.T) agentFixture {
	t.Helper()
	db := freshTestDB(t)
	learner := "agent-learner-" + uuid.NewString()
	terminal := terminalModels.LocalSessionIDPrefix + uuid.NewString()
	scenario := models.Scenario{Name: "agent-" + uuid.NewString(), Title: "Agent", CreatedByID: "author", Machine: models.ScenarioMachineLocal}
	require.NoError(t, db.Create(&scenario).Error)
	run := models.ScenarioSession{ScenarioID: scenario.ID, UserID: learner, TerminalSessionID: &terminal,
		Machine: models.ScenarioMachineLocal, Status: "active", StartedAt: time.Now()}
	require.NoError(t, db.Create(&run).Error)
	key := terminalModels.UserTerminalKey{UserID: learner, APIKey: "key-" + terminal, KeyName: "k-" + terminal, IsActive: true}
	require.NoError(t, db.Create(&key).Error)
	require.NoError(t, db.Create(&terminalModels.Terminal{SessionID: terminal, UserID: learner, State: terminalModels.StateRunning,
		ExpiresAt: time.Now().Add(time.Hour), InstanceType: "debian", UserTerminalKeyID: key.ID, Backend: terminalModels.LocalBackend}).Error)

	f := agentFixture{db: db, learner: learner, run: run, terminal: terminal}
	return f.restarted(t)
}

// restarted is f served by a new ocf-core, the only replica: same database,
// an empty hub, relaying off.
func (f agentFixture) restarted(t *testing.T) agentFixture {
	t.Helper()
	return f.onPod(t, "", 0)
}

// onPod is f served by one more ocf-core replica over the same database. With
// a relay secret, the pod relays to its peers, its address being its server's,
// and refreshes the rows of its tabs every heartbeat.
func (f agentFixture) onPod(t *testing.T, secret string, heartbeat time.Duration) agentFixture {
	t.Helper()
	db := f.db
	gin.SetMode(gin.TestMode)
	router := gin.New()
	server := httptest.NewUnstartedServer(router)
	config := services.LocalAgentsConfig{Heartbeat: heartbeat}
	if secret != "" {
		config.Self, config.RelaySecret = server.Listener.Addr().String(), secret
	}
	agents := services.NewLocalAgents(db, config)
	router.POST(services.LocalAgentRelayPath, gin.WrapF(agents.RelayHandler()))
	api := router.Group("/api/v1", func(c *gin.Context) {
		c.Set("userId", c.GetHeader("X-Test-User"))
		c.Set("userRoles", strings.Split(c.GetHeader("X-Test-Roles"), ","))
		c.Next()
	})
	api.GET("/scenario-sessions/:id/agent", scenarioController.NewLocalAgentController(db, agents, endTerminal(db)).ConnectAgent)
	server.Start()
	t.Cleanup(server.Close)
	f.agents, f.server = agents, server
	return f
}

// endTerminal ends a terminal the way the platform does.
func endTerminal(db *gorm.DB) func(string) error {
	return terminalServices.NewTerminalTrainerService(db).DeleteSession
}

// dial opens the agent connection of runID as userID, from the tab's first
// machine; the response carries the refusal when there is one.
func (f agentFixture) dial(t *testing.T, runID uuid.UUID, userID string, roles string) (*websocket.Conn, *http.Response) {
	t.Helper()
	return f.dialBoot(t, runID, userID, roles, "boot-1")
}

// dialBoot is dial from the machine the tab booted as boot.
func (f agentFixture) dialBoot(t *testing.T, runID uuid.UUID, userID string, roles string, boot string) (*websocket.Conn, *http.Response) {
	t.Helper()
	url := "ws" + strings.TrimPrefix(f.server.URL, "http") + "/api/v1/scenario-sessions/" + runID.String() + "/agent?boot=" + boot
	conn, resp, _ := websocket.DefaultDialer.Dial(url, http.Header{"X-Test-User": {userID}, "X-Test-Roles": {roles}})
	if conn != nil {
		t.Cleanup(func() { _ = conn.Close() })
	}
	return conn, resp
}

// serveAgent answers every request on conn with answer, until the connection ends.
func serveAgent(conn *websocket.Conn, answer func(agentRequest) any) {
	go func() {
		for {
			var req agentRequest
			if err := conn.ReadJSON(&req); err != nil {
				return
			}
			if reply := answer(req); reply != nil {
				_ = conn.WriteJSON(reply)
			}
		}
	}()
}

func (f agentFixture) machines() *services.LocalMachineService {
	return services.NewLocalMachineService(f.agents, 200*time.Millisecond, time.Second)
}

func TestLocalAgent_RunsWhatTheEngineAsks(t *testing.T) {
	f := newAgentFixture(t)
	conn, resp := f.dial(t, f.run.ID, f.learner, "member")
	require.NotNil(t, conn, "status %v", resp.StatusCode)
	serveAgent(conn, func(req agentRequest) any {
		return map[string]any{"id": req.ID, "exit_code": 3, "stdout": strings.Join(req.Command, " "), "stderr": req.Env["K"]}
	})

	code, stdout, stderr, err := f.machines().ExecInContainer(f.terminal, []string{"echo", "hi"}, map[string]string{"K": "v"}, 5)
	require.NoError(t, err)
	assert.Equal(t, 3, code)
	assert.Equal(t, "echo hi", stdout)
	assert.Equal(t, "v", stderr)
}

func TestLocalAgent_VerifyPassesOnlyOnExitZero(t *testing.T) {
	f := newAgentFixture(t)
	conn, _ := f.dial(t, f.run.ID, f.learner, "member")
	exit := 1
	serveAgent(conn, func(req agentRequest) any {
		return map[string]any{"id": req.ID, "exit_code": exit, "stdout": "checked"}
	})
	step := &models.ScenarioStep{Order: 1, VerifyScript: "test -f /tmp/done"}

	passed, output, err := f.machines().VerifyStep(f.terminal, step)
	require.NoError(t, err)
	assert.False(t, passed)
	assert.Equal(t, "checked", output)

	exit = 0
	passed, _, err = f.machines().VerifyStep(f.terminal, step)
	require.NoError(t, err)
	assert.True(t, passed)
}

// A tab that attaches while the engine checks for it is found, not taken for
// one that connected and left: its claim on the terminal row and its socket
// are recorded together, so a claim read after an empty socket check means
// the socket is there now. The tab attaches here inside the engine's read of
// the terminal row, the moment that read used to misjudge.
func TestLocalAgent_ATabAttachingDuringTheCheckIsFound(t *testing.T) {
	f := newAgentFixture(t)
	var armed atomic.Bool
	require.NoError(t, f.db.Callback().Query().Before("gorm:query").Register("attach_during_check", func(tx *gorm.DB) {
		if tx.Statement.Table != "terminals" || !armed.CompareAndSwap(true, false) {
			return
		}
		conn, _ := f.dial(t, f.run.ID, f.learner, "member")
		serveAgent(conn, func(req agentRequest) any { return map[string]any{"id": req.ID, "exit_code": 0} })
		require.Eventually(t, func() bool { return f.agents.Connected(f.terminal) }, time.Second, 10*time.Millisecond)
	}))
	// The database is the package's shared one.
	t.Cleanup(func() { _ = f.db.Callback().Query().Remove("attach_during_check") })

	armed.Store(true)
	code, _, _, err := f.machines().ExecInContainer(f.terminal, []string{"true"}, nil, 5)
	require.NoError(t, err)
	assert.Equal(t, 0, code)
}

// A missing or dead agent is a clear error, never a pass.
func TestLocalAgent_NoAgentIsAnErrorNeverAPass(t *testing.T) {
	f := newAgentFixture(t)
	start := time.Now()
	passed, _, err := f.machines().VerifyStep(f.terminal, &models.ScenarioStep{Order: 1, VerifyScript: "true"})
	require.ErrorIs(t, err, services.ErrNoMachineAgent)
	assert.False(t, passed)
	assert.Less(t, time.Since(start), 2*time.Second, "waits for a booting machine, not forever")
}

func TestLocalAgent_GoneAgentFailsAtOnce(t *testing.T) {
	f := newAgentFixture(t)
	conn, _ := f.dial(t, f.run.ID, f.learner, "member")
	require.Eventually(t, func() bool { return f.agents.Connected(f.terminal) }, time.Second, 10*time.Millisecond)
	require.NoError(t, conn.Close())
	require.Eventually(t, func() bool { return !f.agents.Connected(f.terminal) }, time.Second, 10*time.Millisecond)

	slow := services.NewLocalMachineService(f.agents, time.Minute, time.Second)
	start := time.Now()
	_, _, _, err := slow.ExecInContainer(f.terminal, []string{"true"}, nil, 5)
	require.ErrorIs(t, err, services.ErrNoMachineAgent)
	assert.Less(t, time.Since(start), time.Second, "an agent that was there and left is not waited for")
}

// buildingSince marks the run's terminal as being built for that long.
func (f agentFixture) buildingSince(t *testing.T, ago time.Duration) {
	t.Helper()
	require.NoError(t, f.db.Model(&terminalModels.Terminal{}).Where("session_id = ?", f.terminal).
		Update("local_building_since", time.Now().Add(-ago)).Error)
}

// A build waits once for a machine that never connects, not once for each
// thing it runs there, nor once more for its return.
func TestLocalAgent_ABuildWaitsOnceForTheMachineToStart(t *testing.T) {
	f := newAgentFixture(t)
	f.buildingSince(t, 2*time.Minute)
	machines := services.NewLocalMachineService(f.agents, time.Minute, time.Second)

	start := time.Now()
	_, _, _, err := machines.ExecInContainer(f.terminal, []string{"true"}, nil, 5)
	require.ErrorIs(t, err, services.ErrNoMachineAgent)
	assert.False(t, machines.AwaitMachine(f.terminal))
	assert.Less(t, time.Since(start), 30*time.Second, "the build has waited its minute already")
}

// Only a build waits as long as a slow computer takes: a learner's request
// ("Vérifier") on a machine that never connected gives up sooner.
func TestLocalAgent_ARequestWaitsLessThanABuild(t *testing.T) {
	f := newAgentFixture(t)
	wait := services.LocalRequestWait
	services.LocalRequestWait = 10 * time.Millisecond
	t.Cleanup(func() { services.LocalRequestWait = wait })
	machines := services.NewLocalMachineService(f.agents, time.Minute, time.Second)

	start := time.Now()
	_, _, err := machines.VerifyStep(f.terminal, &models.ScenarioStep{Order: 1, VerifyScript: "true"})
	require.ErrorIs(t, err, services.ErrNoMachineAgent)
	assert.Less(t, time.Since(start), 30*time.Second)

	f.buildingSince(t, 0)
	ran := make(chan error, 1)
	go func() {
		_, _, _, err := machines.ExecInContainer(f.terminal, []string{"true"}, nil, 5)
		ran <- err
	}()
	select {
	case err := <-ran:
		t.Fatalf("the build gave up on a machine still starting: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	conn, _ := f.dial(t, f.run.ID, f.learner, "member")
	serveAgent(conn, func(req agentRequest) any { return map[string]any{"id": req.ID, "exit_code": 0} })
	require.NoError(t, <-ran)
}

// A machine lost late in a build (a reload) gets the whole wait to come back.
func TestLocalAgent_AMachineLostLateInABuildIsWaitedFor(t *testing.T) {
	f := newAgentFixture(t)
	conn, _ := f.dial(t, f.run.ID, f.learner, "member")
	require.Eventually(t, func() bool { return f.agents.Connected(f.terminal) }, time.Second, 10*time.Millisecond)
	f.buildingSince(t, 10*time.Minute)
	require.NoError(t, conn.Close())
	require.Eventually(t, func() bool { return !f.agents.Connected(f.terminal) }, time.Second, 10*time.Millisecond)

	back := make(chan bool, 1)
	go func() {
		back <- services.NewLocalMachineService(f.agents, time.Minute, time.Second).AwaitMachine(f.terminal)
	}()
	select {
	case <-back:
		t.Fatal("gave up before the tab could come back")
	case <-time.After(50 * time.Millisecond):
	}
	conn, _ = f.dialBoot(t, f.run.ID, f.learner, "member", "boot-2")
	require.NotNil(t, conn)
	assert.True(t, <-back)
}

func TestLocalAgent_UnansweredRequestTimesOut(t *testing.T) {
	f := newAgentFixture(t)
	conn, _ := f.dial(t, f.run.ID, f.learner, "member")
	serveAgent(conn, func(agentRequest) any { return nil })

	_, _, _, err := f.machines().ExecInContainer(f.terminal, []string{"sleep", "100"}, nil, 0)
	require.Error(t, err)
}

func TestLocalAgent_ConsoleWithoutTerminalIsNoLiveConsole(t *testing.T) {
	f := newAgentFixture(t)
	conn, _ := f.dial(t, f.run.ID, f.learner, "member")
	var typed string
	serveAgent(conn, func(req agentRequest) any {
		if req.Op != "console" {
			return map[string]any{"id": req.ID, "error": "unexpected"}
		}
		typed = req.Data
		return map[string]any{"id": req.ID, "error": "no_console"}
	})

	err := f.machines().WriteToConsole(f.terminal, "cd /srv")
	require.ErrorIs(t, err, services.ErrNoLiveConsole)
	assert.Equal(t, "cd /srv\n", typed, "typed as a line, as tt-backend's append_newline")
}

// Untrusted output is bounded: a tab cannot make the server hold megabytes.
func TestLocalAgent_OutputIsCapped(t *testing.T) {
	f := newAgentFixture(t)
	conn, _ := f.dial(t, f.run.ID, f.learner, "member")
	serveAgent(conn, func(req agentRequest) any {
		return map[string]any{"id": req.ID, "exit_code": 0, "stdout": strings.Repeat("x", 200_000)}
	})
	_, stdout, _, err := f.machines().ExecInContainer(f.terminal, []string{"yes"}, nil, 5)
	require.NoError(t, err)
	assert.LessOrEqual(t, len(stdout), services.MaxAgentOutput)

	conn2, _ := f.dialBoot(t, f.run.ID, f.learner, "member", "boot-2")
	assert.Equal(t, services.AgentCloseOtherTab, closeCode(t, conn2), "still one agent per run")
}

// The machine's terminal link refuses a command of more than 65535 bytes: a
// large file arrives in several, and whole.
func TestLocalAgent_PushFileSendsALargeFileInSeveralCommands(t *testing.T) {
	f := newAgentFixture(t)
	conn, _ := f.dial(t, f.run.ID, f.learner, "member")
	require.NotNil(t, conn)
	largest := make(chan int, 100)
	serveAgent(conn, func(req agentRequest) any {
		largest <- len(strings.Join(req.Command, " "))
		out, err := exec.Command(req.Command[0], req.Command[1:]...).CombinedOutput()
		if err != nil {
			return map[string]any{"id": req.ID, "exit_code": 1, "stderr": string(out)}
		}
		return map[string]any{"id": req.ID, "exit_code": 0}
	})
	target := filepath.Join(t.TempDir(), "setup.sh")
	require.NoError(t, os.WriteFile(target, []byte("left by an earlier push"), 0600))
	content := strings.Repeat("echo 'été' # a line of a long setup\n", 4000)

	require.NoError(t, f.machines().PushFile(f.terminal, target, content, "0700"))
	close(largest)
	for size := range largest {
		assert.Less(t, size, 65000)
	}
	pushed, err := os.ReadFile(target)
	require.NoError(t, err)
	assert.True(t, content == string(pushed), "the file arrives whole")
	info, err := os.Stat(target)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0700), info.Mode().Perm())
}

func TestLocalAgent_PushFileGoesThroughExec(t *testing.T) {
	f := newAgentFixture(t)
	conn, _ := f.dial(t, f.run.ID, f.learner, "member")
	var got []string
	serveAgent(conn, func(req agentRequest) any {
		got = req.Command
		return map[string]any{"id": req.ID, "exit_code": 0}
	})
	require.NoError(t, f.machines().PushFile(f.terminal, "/root/.ocf_verify.sh", "#!/bin/sh\ntrue\n", "0700"))
	require.GreaterOrEqual(t, len(got), 3)
	assert.Equal(t, "sh", got[0])
	assert.Contains(t, got, "/root/.ocf_verify.sh")
	assert.Contains(t, got, "0700")
	assert.NotContains(t, strings.Join(got, " "), "true\n", "the content travels encoded, never as shell text")
}

func TestLocalAgentRoute_OwnerOfALocalRunOnly(t *testing.T) {
	f := newAgentFixture(t)

	_, resp := f.dial(t, f.run.ID, "someone-else", "member")
	require.NotNil(t, resp)
	assert.Equal(t, http.StatusForbidden, resp.StatusCode)

	_, resp = f.dial(t, f.run.ID, "an-admin", "administrator")
	require.NotNil(t, resp)
	assert.Equal(t, http.StatusForbidden, resp.StatusCode, "no administrator bypass: the agent is the learner's machine")

	incusTerminal := "incus-" + uuid.NewString()
	incusRun := models.ScenarioSession{ScenarioID: f.run.ScenarioID, UserID: f.learner, TerminalSessionID: &incusTerminal,
		Machine: models.ScenarioMachineIncus, Status: "completed", StartedAt: time.Now()}
	require.NoError(t, f.db.Create(&incusRun).Error)
	_, resp = f.dial(t, incusRun.ID, f.learner, "member")
	require.NotNil(t, resp)
	assert.Equal(t, http.StatusConflict, resp.StatusCode, "a container's run has no agent")

	_, resp = f.dial(t, uuid.New(), f.learner, "member")
	require.NotNil(t, resp)
	assert.Equal(t, http.StatusNotFound, resp.StatusCode)
}

// The engine talks to one machine per run: a dispatcher sends a local
// terminal to the agent and every other one to tt-backend.
func TestRunMachines_DispatchesByTerminal(t *testing.T) {
	f := newAgentFixture(t)
	conn, _ := f.dial(t, f.run.ID, f.learner, "member")
	serveAgent(conn, func(req agentRequest) any {
		return map[string]any{"id": req.ID, "exit_code": 0, "stdout": "from-agent"}
	})

	tt := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"exit_code": 0, "stdout": "from-tt"})
	}))
	t.Cleanup(tt.Close)
	machines := services.NewRunMachines(services.NewVerificationServiceWithConfig(tt.URL, "k"), f.machines())

	_, out, _, err := machines.ExecInContainer(f.terminal, []string{"x"}, nil, 5)
	require.NoError(t, err)
	assert.Equal(t, "from-agent", out)
	_, out, _, err = machines.ExecInContainer("incus-sess", []string{"x"}, nil, 5)
	require.NoError(t, err)
	assert.Equal(t, "from-tt", out)
}

// A foreground script staged while the console was held is typed when the
// learner's shell opens. tt-backend reports that for a container; for a local
// machine the agent does, and the same observer delivers the script.
func TestLocalAgent_ReportsTheLearnersConsoleOpening(t *testing.T) {
	f := newAgentFixture(t)
	attached := make(chan string, 1)
	terminalServices.SetConsoleAttachedObserver(func(terminalID string) { attached <- terminalID })
	t.Cleanup(func() { terminalServices.SetConsoleAttachedObserver(nil) })

	conn, _ := f.dial(t, f.run.ID, f.learner, "member")
	require.NotNil(t, conn)
	require.NoError(t, conn.WriteJSON(map[string]any{"event": "console_attached"}))

	select {
	case got := <-attached:
		assert.Equal(t, f.terminal, got)
	case <-time.After(2 * time.Second):
		t.Fatal("the console opening was not reported")
	}
}

// closeCode waits for the server to close conn and returns its close code.
func closeCode(t *testing.T, conn *websocket.Conn) int {
	t.Helper()
	require.NotNil(t, conn)
	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	for {
		if _, _, err := conn.ReadMessage(); err != nil {
			var closeErr *websocket.CloseError
			if errors.As(err, &closeErr) {
				return closeErr.Code
			}
			t.Fatalf("connection ended without a close code: %v", err)
		}
	}
}

func (f agentFixture) terminalState(t *testing.T) terminalModels.TerminalState {
	t.Helper()
	var row terminalModels.Terminal
	require.NoError(t, f.db.Unscoped().Where("session_id = ?", f.terminal).First(&row).Error)
	return row.State
}

func (f agentFixture) connectAndLeave(t *testing.T, boot string) {
	t.Helper()
	conn, _ := f.dialBoot(t, f.run.ID, f.learner, "member", boot)
	require.NotNil(t, conn)
	require.Eventually(t, func() bool { return f.agents.Connected(f.terminal) }, time.Second, 10*time.Millisecond)
	require.NoError(t, conn.Close())
	require.Eventually(t, func() bool { return !f.agents.Connected(f.terminal) }, time.Second, 10*time.Millisecond)
}

// A reload boots a new machine, empty: the run's machine is lost. Its
// terminal ends, so the run is rebuilt at its step, and the tab is told so.
func TestLocalAgent_ANewMachineEndsTheLostOne(t *testing.T) {
	f := newAgentFixture(t)
	f.connectAndLeave(t, "boot-1")

	conn, _ := f.dialBoot(t, f.run.ID, f.learner, "member", "boot-2")
	assert.Equal(t, services.AgentCloseMachineLost, closeCode(t, conn))
	assert.Equal(t, terminalModels.StateDeleted, f.terminalState(t))
	assert.False(t, f.agents.Connected(f.terminal))
}

// The same machine coming back (a network blip, the learner back on the page)
// takes its run up again.
func TestLocalAgent_TheSameMachineReconnects(t *testing.T) {
	f := newAgentFixture(t)
	f.connectAndLeave(t, "boot-1")

	conn, _ := f.dialBoot(t, f.run.ID, f.learner, "member", "boot-1")
	require.NotNil(t, conn)
	require.Eventually(t, func() bool { return f.agents.Connected(f.terminal) }, time.Second, 10*time.Millisecond)
	assert.Equal(t, terminalModels.StateRunning, f.terminalState(t))
}

// A second tab is told the run is open elsewhere, and the first keeps it.
func TestLocalAgent_ASecondTabIsToldTheRunIsOpenElsewhere(t *testing.T) {
	f := newAgentFixture(t)
	first, _ := f.dialBoot(t, f.run.ID, f.learner, "member", "boot-1")
	require.NotNil(t, first)
	require.Eventually(t, func() bool { return f.agents.Connected(f.terminal) }, time.Second, 10*time.Millisecond)

	second, _ := f.dialBoot(t, f.run.ID, f.learner, "member", "boot-2")
	assert.Equal(t, services.AgentCloseOtherTab, closeCode(t, second))
	assert.True(t, f.agents.Connected(f.terminal))
	assert.Equal(t, terminalModels.StateRunning, f.terminalState(t))
}

// A run whose terminal has ended has no machine to serve: the tab is told.
func TestLocalAgent_AnEndedTerminalIsToldSo(t *testing.T) {
	f := newAgentFixture(t)
	require.NoError(t, endTerminal(f.db)(f.terminal))

	conn, _ := f.dialBoot(t, f.run.ID, f.learner, "member", "boot-1")
	assert.Equal(t, services.AgentCloseEnded, closeCode(t, conn))
}

// sweepLocalMachines is one tick of the local machine sweep on the replica
// serving agents: what cron runs, without its one-replica guard (SQLite).
func sweepLocalMachines(db *gorm.DB, agents *services.LocalAgents, grace time.Duration, end func(string) error) {
	services.EndAbandonedLocalMachines(db, grace, end)
	agents.CloseEndedTabs()
}

// Rule 9: a tab gone for the grace delay ends its run's terminal; reopening
// the run rebuilds it.
func TestSweepLocalMachines_EndsAMachineGoneForTheGraceDelay(t *testing.T) {
	f := newAgentFixture(t)
	f.connectAndLeave(t, "boot-1")
	grace := 200 * time.Millisecond

	sweepLocalMachines(f.db, f.agents, grace, endTerminal(f.db))
	assert.Equal(t, terminalModels.StateRunning, f.terminalState(t), "within the grace delay")

	time.Sleep(grace)
	sweepLocalMachines(f.db, f.agents, grace, endTerminal(f.db))
	assert.Equal(t, terminalModels.StateDeleted, f.terminalState(t))
}

// A tab never opened, or one lost while ocf-core restarted, has its grace
// delay counted from the first sweep that sees it gone.
func TestSweepLocalMachines_CountsAnUnseenTabFromTheFirstSweep(t *testing.T) {
	f := newAgentFixture(t)
	grace := 200 * time.Millisecond

	sweepLocalMachines(f.db, f.agents, grace, endTerminal(f.db))
	assert.Equal(t, terminalModels.StateRunning, f.terminalState(t))

	time.Sleep(grace)
	sweepLocalMachines(f.db, f.agents, grace, endTerminal(f.db))
	assert.Equal(t, terminalModels.StateDeleted, f.terminalState(t))
}

// A connected tab is never ended for being away.
func TestSweepLocalMachines_KeepsAConnectedMachine(t *testing.T) {
	f := newAgentFixture(t)
	conn, _ := f.dial(t, f.run.ID, f.learner, "member")
	require.NotNil(t, conn)
	require.Eventually(t, func() bool { return f.agents.Connected(f.terminal) }, time.Second, 10*time.Millisecond)

	sweepLocalMachines(f.db, f.agents, 0, endTerminal(f.db))
	assert.Equal(t, terminalModels.StateRunning, f.terminalState(t))
	assert.True(t, f.agents.Connected(f.terminal))
}

// A run ended on the server (expiry, a trainer's stop, a block, an erasure)
// reaches the tab: its agent is closed, so the machine stops answering.
func TestSweepLocalMachines_ClosesTheTabOfAnEndedTerminal(t *testing.T) {
	f := newAgentFixture(t)
	conn, _ := f.dial(t, f.run.ID, f.learner, "member")
	require.NotNil(t, conn)
	require.Eventually(t, func() bool { return f.agents.Connected(f.terminal) }, time.Second, 10*time.Millisecond)
	require.NoError(t, endTerminal(f.db)(f.terminal))

	sweepLocalMachines(f.db, f.agents, time.Hour, endTerminal(f.db))
	assert.Equal(t, services.AgentCloseEnded, closeCode(t, conn))
}

// An expired local terminal ends, and its tab is told.
func TestSweepLocalMachines_EndsAnExpiredMachine(t *testing.T) {
	f := newAgentFixture(t)
	conn, _ := f.dial(t, f.run.ID, f.learner, "member")
	require.NotNil(t, conn)
	require.Eventually(t, func() bool { return f.agents.Connected(f.terminal) }, time.Second, 10*time.Millisecond)
	require.NoError(t, f.db.Model(&terminalModels.Terminal{}).Where("session_id = ?", f.terminal).
		Update("expires_at", time.Now().Add(-time.Minute)).Error)

	sweepLocalMachines(f.db, f.agents, time.Hour, endTerminal(f.db))
	assert.Equal(t, services.AgentCloseEnded, closeCode(t, conn))
	assert.Equal(t, terminalModels.StateDeleted, f.terminalState(t))
}

// A reload while the run is first being built boots an empty machine: the
// build starts over on it, and the run comes up there, instead of failing
// its setup.
func TestLocalBuild_StartsOverOnTheMachineOfAReloadedTab(t *testing.T) {
	f := newAgentFixture(t)
	scenario := models.Scenario{Name: "rebuilt-" + uuid.NewString(), Title: "Rebuilt", CreatedByID: "author",
		Machine: models.ScenarioMachineLocal, Machines: models.MainMachineOn(&models.MachineTemplate{SetupScript: "echo setting-up"})}
	require.NoError(t, f.db.Create(&scenario).Error)
	require.NoError(t, f.db.Create(&models.ScenarioStep{ScenarioID: scenario.ID, Order: 0, Title: "Do", StepType: "terminal"}).Error)
	require.NoError(t, f.db.Unscoped().Delete(&f.run).Error) // this run binds its own terminal

	machines := services.NewRunMachines(&mockVerificationService{}, services.NewLocalMachineService(f.agents, 5*time.Second, time.Second))
	run, err := services.NewScenarioSessionService(f.db, &mockFlagService{}, machines).StartScenario(f.learner, scenario.ID, f.terminal, "")
	require.NoError(t, err)
	require.NoError(t, f.db.Model(&models.ScenarioSession{}).Where("id = ?", run.ID).Update("machine", models.ScenarioMachineLocal).Error)

	// The first machine is lost while it runs the setup: the tab reloads.
	first, _ := f.dialBoot(t, run.ID, f.learner, "member", "boot-1")
	require.NotNil(t, first)
	var req agentRequest
	require.NoError(t, first.ReadJSON(&req))
	require.NoError(t, first.Close())
	// The reloaded tab connects once the old connection is seen gone; before,
	// it is told the run is open elsewhere and tries again (localMachine.ts).
	require.Eventually(t, func() bool { return !f.agents.Connected(f.terminal) }, time.Second, 10*time.Millisecond)

	second, _ := f.dialBoot(t, run.ID, f.learner, "member", "boot-2")
	require.NotNil(t, second)
	ran := make(chan string, 16)
	serveAgent(second, func(req agentRequest) any {
		ran <- strings.Join(req.Command, " ")
		return map[string]any{"id": req.ID, "exit_code": 0}
	})

	require.Eventually(t, func() bool {
		var got models.ScenarioSession
		return f.db.First(&got, "id = ?", run.ID).Error == nil && got.Status == "active"
	}, 10*time.Second, 50*time.Millisecond, "the run comes up on the new machine")
	assert.Equal(t, terminalModels.StateRunning, f.terminalState(t), "the terminal is kept")
	assert.NotEmpty(t, ran, "the build ran again on the new machine")
}

// mirrorAccess asks what nginx asks before serving the Debian mirror to a
// machine in a browser.
func (f agentFixture) mirrorAccess(t *testing.T, terminalID, key string) int {
	t.Helper()
	router := gin.New()
	router.GET("/api/v1/local-machines/mirror-access", scenarioController.NewLocalAgentController(f.db, f.agents, endTerminal(f.db)).MirrorAccess)
	w := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/api/v1/local-machines/mirror-access", nil)
	req.Header.Set("X-Local-Machine", terminalID)
	req.Header.Set("X-Local-Machine-Key", key)
	router.ServeHTTP(w, req)
	return w.Code
}

// setTerminal changes columns of the fixture's terminal row.
func (f agentFixture) setTerminal(t *testing.T, columns map[string]any) {
	t.Helper()
	require.NoError(t, f.db.Model(&terminalModels.Terminal{}).Where("session_id = ?", f.terminal).UpdateColumns(columns).Error)
}

func switchLocalMachines(t *testing.T, db *gorm.DB, on bool) {
	t.Helper()
	feature := configModels.Feature{Key: terminalServices.LocalMachinesFeatureKey, Name: "x"}
	require.NoError(t, db.Where("key = ?", feature.Key).FirstOrCreate(&feature).Error)
	require.NoError(t, db.Model(&feature).Update("enabled", on).Error)
}

// Plan rule 11: the Debian mirror serves a machine in a browser while its
// run's tab is connected, the switch on; anything else is refused at once.
func TestMirrorAccess_OnlyAConnectedLocalMachineWhileTheSwitchIsOn(t *testing.T) {
	f := newAgentFixture(t)
	f.setTerminal(t, map[string]any{"composed_features": `{"network":true}`})
	switchLocalMachines(t, f.db, true)
	key := uuid.NewString()
	assert.Equal(t, http.StatusForbidden, f.mirrorAccess(t, f.terminal, key), "no tab connected")

	conn, _ := f.dial(t, f.run.ID, f.learner, "member")
	require.NotNil(t, conn)
	require.NoError(t, conn.WriteJSON(map[string]string{"event": "mirror_key", "key": key}))
	require.Eventually(t, func() bool { return f.mirrorAccess(t, f.terminal, key) == http.StatusNoContent }, time.Second, 10*time.Millisecond)

	assert.Equal(t, http.StatusForbidden, f.mirrorAccess(t, "local-"+uuid.NewString(), key), "an unknown machine")
	assert.Equal(t, http.StatusForbidden, f.mirrorAccess(t, "incus-session", key), "not a machine in a browser")
	assert.Equal(t, http.StatusForbidden, f.mirrorAccess(t, "", key), "no machine named")

	switchLocalMachines(t, f.db, false)
	assert.Equal(t, http.StatusForbidden, f.mirrorAccess(t, f.terminal, key), "the switch off refuses at once, even an open run")

	switchLocalMachines(t, f.db, true)
	require.NoError(t, endTerminal(f.db)(f.terminal))
	assert.Equal(t, http.StatusForbidden, f.mirrorAccess(t, f.terminal, key), "an ended run")
}

// The terminal id is no secret (it shows in URLs and logs): the mirror also
// wants the key the machine's tab chose and told core over its agent, which
// only that tab knows, and which a reload replaces.
func TestMirrorAccess_WantsTheKeyTheConnectedTabAnnounced(t *testing.T) {
	f := newAgentFixture(t)
	f.setTerminal(t, map[string]any{"composed_features": `{"network":true}`})
	switchLocalMachines(t, f.db, true)
	conn, _ := f.dial(t, f.run.ID, f.learner, "member")
	require.NotNil(t, conn)
	require.Eventually(t, func() bool { return f.agents.Connected(f.terminal) }, time.Second, 10*time.Millisecond)
	assert.Equal(t, http.StatusForbidden, f.mirrorAccess(t, f.terminal, ""), "a tab that announced no key")
	assert.Equal(t, http.StatusForbidden, f.mirrorAccess(t, f.terminal, uuid.NewString()), "a key nobody announced")

	key := uuid.NewString()
	require.NoError(t, conn.WriteJSON(map[string]string{"event": "mirror_key", "key": key}))
	require.Eventually(t, func() bool { return f.mirrorAccess(t, f.terminal, key) == http.StatusNoContent }, time.Second, 10*time.Millisecond)
	assert.Equal(t, http.StatusForbidden, f.mirrorAccess(t, f.terminal, uuid.NewString()), "another key")
	assert.Equal(t, http.StatusForbidden, f.mirrorAccess(t, f.terminal, ""), "no key")

	require.NoError(t, conn.Close())
	require.Eventually(t, func() bool { return !f.agents.Connected(f.terminal) }, time.Second, 10*time.Millisecond)
	assert.Equal(t, http.StatusForbidden, f.mirrorAccess(t, f.terminal, key), "the tab is gone, its key with it")
}

// The mirror is a machine in a browser's only way out, so it follows the
// internet a container would have: a scenario that needs the network only to
// build (build_features) has it while its world is built and not after, a run
// with the network keeps it, and a trainer's cut closes it.
func TestMirrorAccess_OnlyWhileTheRunHasTheNetwork(t *testing.T) {
	f := newAgentFixture(t)
	switchLocalMachines(t, f.db, true)
	conn, _ := f.dial(t, f.run.ID, f.learner, "member")
	require.NotNil(t, conn)
	key := uuid.NewString()
	require.NoError(t, conn.WriteJSON(map[string]string{"event": "mirror_key", "key": key}))
	require.Eventually(t, func() bool {
		var row terminalModels.Terminal
		return f.db.Where("session_id = ?", f.terminal).First(&row).Error == nil && services.MirrorKeyMatches(&row, key)
	}, time.Second, 10*time.Millisecond)
	assert.Equal(t, http.StatusForbidden, f.mirrorAccess(t, f.terminal, key), "a run without the network, its world built")

	f.setTerminal(t, map[string]any{"local_building_since": time.Now()})
	assert.Equal(t, http.StatusNoContent, f.mirrorAccess(t, f.terminal, key), "while its world is built")
	f.setTerminal(t, map[string]any{"local_building_since": time.Now().Add(-time.Hour)})
	assert.Equal(t, http.StatusForbidden, f.mirrorAccess(t, f.terminal, key), "a build mark past its ceiling")

	f.setTerminal(t, map[string]any{"local_building_since": nil, "composed_features": `{"network":true}`})
	assert.Equal(t, http.StatusNoContent, f.mirrorAccess(t, f.terminal, key), "a run with the network")
	f.setTerminal(t, map[string]any{"network_disabled": true})
	assert.Equal(t, http.StatusForbidden, f.mirrorAccess(t, f.terminal, key), "a trainer cut its internet")
}

// A lab that offers apps to install from the launcher keeps the mirror for its
// run, since the installs come from it, without the network: an empty or
// unreadable list leaves the run offline.
func TestMirrorAccess_ALabOfferingAppsKeepsTheMirror(t *testing.T) {
	f := newAgentFixture(t)
	switchLocalMachines(t, f.db, true)
	conn, _ := f.dial(t, f.run.ID, f.learner, "member")
	require.NotNil(t, conn)
	key := uuid.NewString()
	require.NoError(t, conn.WriteJSON(map[string]string{"event": "mirror_key", "key": key}))
	require.Eventually(t, func() bool {
		var row terminalModels.Terminal
		return f.db.Where("session_id = ?", f.terminal).First(&row).Error == nil && services.MirrorKeyMatches(&row, key)
	}, time.Second, 10*time.Millisecond)
	setMachineApps := func(apps string) {
		require.NoError(t, f.db.Model(&models.MachineTemplate{}).
			Where("id = (?)", f.db.Model(&models.ScenarioMachine{}).Select("machine_template_id").
				Where("scenario_id = ? AND \"order\" = ?", f.run.ScenarioID, models.MainMachineOrder)).
			Update("machine_apps", apps).Error)
	}

	setMachineApps(`["nvim"]`)
	assert.Equal(t, http.StatusNoContent, f.mirrorAccess(t, f.terminal, key), "a lab offering apps, without the network")

	setMachineApps(`[]`)
	assert.Equal(t, http.StatusForbidden, f.mirrorAccess(t, f.terminal, key), "an empty apps list")
	setMachineApps(`not json`)
	assert.Equal(t, http.StatusForbidden, f.mirrorAccess(t, f.terminal, key), "an unreadable apps list")
}

// A network change can leave the server holding a half-open socket while the
// tab's machine reconnects: the same machine takes its run back at once, and
// the stale connection is closed, instead of being told "another tab".
func TestLocalAgent_TheSameMachineReplacesItsStaleConnection(t *testing.T) {
	f := newAgentFixture(t)
	stale, _ := f.dialBoot(t, f.run.ID, f.learner, "member", "boot-1")
	require.NotNil(t, stale)
	require.Eventually(t, func() bool { return f.agents.Connected(f.terminal) }, time.Second, 10*time.Millisecond)

	fresh, _ := f.dialBoot(t, f.run.ID, f.learner, "member", "boot-1")
	require.NotNil(t, fresh)
	serveAgent(fresh, func(req agentRequest) any { return map[string]any{"id": req.ID, "exit_code": 0, "stdout": "fresh"} })

	assert.Equal(t, websocket.CloseNormalClosure, closeCode(t, stale), "the stale connection is closed")
	_, out, _, err := f.machines().ExecInContainer(f.terminal, []string{"true"}, nil, 5)
	require.NoError(t, err)
	assert.Equal(t, "fresh", out, "the run is served by the new connection")
	assert.True(t, f.agents.Connected(f.terminal))
	assert.Equal(t, terminalModels.StateRunning, f.terminalState(t))
}

// The tab is the learner's: a flood of messages ends its connection instead
// of keeping the server busy.
func TestLocalAgent_AFloodOfMessagesEndsTheConnection(t *testing.T) {
	f := newAgentFixture(t)
	conn, _ := f.dial(t, f.run.ID, f.learner, "member")
	require.NotNil(t, conn)
	for i := 0; i < 500; i++ {
		if conn.WriteJSON(map[string]any{"id": 999999, "exit_code": 0}) != nil {
			break
		}
	}
	assert.Equal(t, websocket.ClosePolicyViolation, closeCode(t, conn))
	require.Eventually(t, func() bool { return !f.agents.Connected(f.terminal) }, time.Second, 10*time.Millisecond)
}

// One message is bounded: an answer is two outputs of MaxAgentOutput at most.
func TestLocalAgent_AnOversizedMessageEndsTheConnection(t *testing.T) {
	f := newAgentFixture(t)
	conn, _ := f.dial(t, f.run.ID, f.learner, "member")
	require.NotNil(t, conn)
	_ = conn.WriteJSON(map[string]any{"id": 1, "stdout": strings.Repeat("x", services.MaxAgentMessage)})
	require.Eventually(t, func() bool { return !f.agents.Connected(f.terminal) }, 2*time.Second, 10*time.Millisecond)
}

// The console opening costs a database query: a tab repeating it is heard at
// most once a second.
func TestLocalAgent_RepeatedConsoleOpeningsAreReportedOnceASecond(t *testing.T) {
	f := newAgentFixture(t)
	attached := make(chan string, 100)
	terminalServices.SetConsoleAttachedObserver(func(terminalID string) { attached <- terminalID })
	t.Cleanup(func() { terminalServices.SetConsoleAttachedObserver(nil) })

	conn, _ := f.dial(t, f.run.ID, f.learner, "member")
	require.NotNil(t, conn)
	for i := 0; i < 20; i++ {
		require.NoError(t, conn.WriteJSON(map[string]any{"event": "console_attached"}))
	}
	time.Sleep(300 * time.Millisecond)
	assert.Len(t, attached, 1)
	assert.True(t, f.agents.Connected(f.terminal), "a few openings are normal use")
}

// The machine a run's tab booted outlives a restart of ocf-core: a fresh
// machine coming back after it is still seen as a lost one, and the run's own
// machine is still taken back.
func TestLocalAgent_ARestartRemembersTheRunsMachine(t *testing.T) {
	f := newAgentFixture(t)
	f.connectAndLeave(t, "boot-1")

	same := f.restarted(t)
	conn, _ := same.dialBoot(t, same.run.ID, same.learner, "member", "boot-1")
	require.NotNil(t, conn)
	require.Eventually(t, func() bool { return same.agents.Connected(same.terminal) }, time.Second, 10*time.Millisecond)
	require.NoError(t, conn.Close())
	require.Eventually(t, func() bool { return !same.agents.Connected(same.terminal) }, time.Second, 10*time.Millisecond)

	fresh := f.restarted(t)
	conn, _ = fresh.dialBoot(t, fresh.run.ID, fresh.learner, "member", "boot-2")
	assert.Equal(t, services.AgentCloseMachineLost, closeCode(t, conn))
	assert.Equal(t, terminalModels.StateDeleted, fresh.terminalState(t))
}

// completeRun finishes f's run through its last step, an info step.
func (f agentFixture) completeRun(t *testing.T) {
	t.Helper()
	require.NoError(t, f.db.Create(&models.ScenarioStep{ScenarioID: f.run.ScenarioID, Order: 0, Title: "Read", StepType: "info"}).Error)
	svc := services.NewScenarioSessionService(f.db, &mockFlagService{}, &mockVerificationService{})
	svc.SetTerminalDeleteFunc(endTerminal(f.db))
	_, err := svc.VerifyCurrentStep(f.run.ID)
	require.NoError(t, err)
	var run models.ScenarioSession
	require.NoError(t, f.db.First(&run, "id = ?", f.run.ID).Error)
	require.Equal(t, "completed", run.Status)
}

// A completed run in the browser ends its machine at once: the learner, who
// may have one live at a time, can launch the next lab right away.
func TestCompletingALocalRun_EndsItsMachine(t *testing.T) {
	f := newAgentFixture(t)
	f.completeRun(t)

	assert.Equal(t, terminalModels.StateDeleted, f.terminalState(t))
	plan := &paymentModels.SubscriptionPlan{BaseModel: entityManagementModels.BaseModel{ID: uuid.New()}, Name: "next",
		MaxCPU: 4000, MaxMemoryMB: 4096, MaxSessionDurationMinutes: 60}
	_, err := terminalServices.NewTerminalTrainerService(f.db).StartLocalSession(f.learner, terminalDto.CreateComposedSessionInput{Size: "S"}, plan)
	assert.NoError(t, err, "the next local launch is admitted")
}

// A completed run in a container keeps its terminal, as before.
func TestCompletingAnIncusRun_KeepsItsTerminal(t *testing.T) {
	f := newAgentFixture(t)
	incus := "incus-" + uuid.NewString()
	require.NoError(t, f.db.Model(&terminalModels.Terminal{}).Where("session_id = ?", f.terminal).Update("session_id", incus).Error)
	require.NoError(t, f.db.Model(&f.run).Updates(map[string]any{"terminal_session_id": incus, "machine": models.ScenarioMachineIncus}).Error)
	f.terminal = incus
	f.completeRun(t)

	assert.Equal(t, terminalModels.StateRunning, f.terminalState(t))
}

// Challenges get no Debian mirror in v1: a guest's machine is refused even
// with its tab connected and its key announced.
func TestMirrorAccess_RefusesAGuestsMachine(t *testing.T) {
	f := newAgentFixture(t)
	switchLocalMachines(t, f.db, true)
	conn, _ := f.dial(t, f.run.ID, f.learner, "member")
	require.NotNil(t, conn)
	key := uuid.NewString()
	require.NoError(t, conn.WriteJSON(map[string]string{"event": "mirror_key", "key": key}))
	f.setTerminal(t, map[string]any{"local_building_since": time.Now()})
	require.Eventually(t, func() bool { return f.mirrorAccess(t, f.terminal, key) == http.StatusNoContent }, time.Second, 10*time.Millisecond)

	f.setTerminal(t, map[string]any{"user_id": casdoor.GuestUserIDPrefix + uuid.NewString()})
	assert.Equal(t, http.StatusForbidden, f.mirrorAccess(t, f.terminal, key), "not even while its world is built")
	f.setTerminal(t, map[string]any{"local_building_since": nil, "composed_features": `{"network":true}`})
	assert.Equal(t, http.StatusForbidden, f.mirrorAccess(t, f.terminal, key), "nor with the network")
}

// A guest's machine stops holding the guest cap once its tab has been away
// for GuestAwayGrace: the challenge page never resumes a run, a reload starts
// a new one. A member's machine gets the whole LocalMachineGrace, as before.
func TestLocalMachineSweep_EndsAGuestMachineWhoseTabIsGone(t *testing.T) {
	f := newAgentFixture(t)
	setOwnerAndAge := func(userID string, age time.Duration) {
		require.NoError(t, f.db.Model(&terminalModels.Terminal{}).Where("session_id = ?", f.terminal).
			Updates(map[string]any{"user_id": userID, "created_at": time.Now().Add(-age)}).Error)
	}
	sweep := func() { sweepLocalMachines(f.db, f.agents, services.LocalMachineGrace, endTerminal(f.db)) }

	setOwnerAndAge(f.learner, services.GuestAwayGrace+time.Minute)
	sweep()
	assert.Equal(t, terminalModels.StateRunning, f.terminalState(t), "a member's machine is not hurried")

	guest := casdoor.GuestUserIDPrefix + uuid.NewString()
	setOwnerAndAge(guest, 30*time.Second)
	sweep()
	assert.Equal(t, terminalModels.StateRunning, f.terminalState(t), "a guest's tab may still be booting")

	seen := time.Now().Add(-services.GuestAwayGrace - time.Minute)
	require.NoError(t, f.db.Model(&terminalModels.Terminal{}).Where("session_id = ?", f.terminal).Update("local_agent_seen_at", seen).Error)
	setOwnerAndAge(guest, services.GuestAwayGrace+2*time.Minute)
	sweep()
	assert.Equal(t, terminalModels.StateDeleted, f.terminalState(t), "a guest's tab that left does not come back")
}

// A guest's tab that never connected may still be starting the machine: it
// gets the four minutes a build waits for it, then its place is freed.
func TestLocalMachineSweep_EndsAGuestMachineWhoseTabNeverConnected(t *testing.T) {
	f := newAgentFixture(t)
	stateAtAge := func(age time.Duration) terminalModels.TerminalState {
		f.setTerminal(t, map[string]any{"user_id": casdoor.GuestUserIDPrefix + uuid.NewString(), "created_at": time.Now().Add(-age)})
		sweepLocalMachines(f.db, f.agents, services.LocalMachineGrace, endTerminal(f.db))
		return f.terminalState(t)
	}

	assert.Equal(t, terminalModels.StateRunning, stateAtAge(3*time.Minute+30*time.Second), "a busy computer is still starting it")
	assert.Equal(t, terminalModels.StateDeleted, stateAtAge(4*time.Minute+30*time.Second))
}
