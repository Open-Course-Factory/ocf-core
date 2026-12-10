package scenarios_test

import (
	"encoding/json"
	"net/http"
	"sync"
	"testing"
	"time"

	terminalModels "soli/formations/src/terminalTrainer/models"
	terminalServices "soli/formations/src/terminalTrainer/services"

	"github.com/google/uuid"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// browserLabFixture is an agent fixture whose run is a browser lab run: its
// terminal is the main machine "pc", and "router" has a terminal of its own.
func browserLabFixture(t *testing.T) (agentFixture, string) {
	t.Helper()
	f := newAgentFixture(t)
	f.setTerminal(t, map[string]any{"lab_run_id": "lab-run-1", "lab_machine": "pc"})
	var main terminalModels.Terminal
	require.NoError(t, f.db.First(&main, "session_id = ?", f.terminal).Error)
	router := terminalModels.LocalSessionIDPrefix + uuid.NewString()
	require.NoError(t, f.db.Create(&terminalModels.Terminal{SessionID: router, UserID: f.learner, State: terminalModels.StateRunning,
		ExpiresAt: time.Now().Add(time.Hour), UserTerminalKeyID: main.UserTerminalKeyID, Backend: terminalModels.LocalBackend,
		LabRunID: "lab-run-1", LabMachine: "router"}).Error)
	return f, router
}

// rawRequests answers every request on conn with exit 0, keeping each as sent.
func rawRequests(conn *websocket.Conn) func() []map[string]any {
	var mu sync.Mutex
	var seen []map[string]any
	go func() {
		for {
			var req map[string]any
			if err := conn.ReadJSON(&req); err != nil {
				return
			}
			mu.Lock()
			seen = append(seen, req)
			mu.Unlock()
			_ = conn.WriteJSON(map[string]any{"id": req["id"], "exit_code": 0})
		}
	}()
	return func() []map[string]any {
		mu.Lock()
		defer mu.Unlock()
		return append([]map[string]any(nil), seen...)
	}
}

// One tab runs every machine of a browser lab run: a request for another
// machine than the run's own names it; one for the run's own machine names
// none, as before lab runs.
func TestBrowserLabRun_TheRunsAgentRunsEveryMachine(t *testing.T) {
	f, router := browserLabFixture(t)
	conn, resp := f.dial(t, f.run.ID, f.learner, "member")
	require.NotNil(t, conn, "status %v", resp.StatusCode)
	requests := rawRequests(conn)

	_, _, _, err := f.machines().ExecInContainer(router, []string{"ip", "link"}, nil, 5)
	require.NoError(t, err)
	_, _, _, err = f.machines().ExecInContainer(f.terminal, []string{"true"}, nil, 5)
	require.NoError(t, err)

	seen := requests()
	require.Len(t, seen, 2)
	assert.Equal(t, "router", seen[0]["machine"])
	_, named := seen[1]["machine"]
	assert.False(t, named, "the run's own machine is named by no name: %s", mustJSON(t, seen[1]))
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	require.NoError(t, err)
	return string(b)
}

// A cable cut in a browser lab run reaches the run's tab as set_port, naming
// the machine, so the page's switch cuts it.
func TestBrowserLabRun_ACableCutIsToldToTheTab(t *testing.T) {
	f, router := browserLabFixture(t)
	require.NoError(t, f.db.Model(&terminalModels.Terminal{}).Where("session_id = ?", router).
		Update("lab_ports", `[{"port":"eth1","switch":"lan","connected":true}]`).Error)
	conn, resp := f.dial(t, f.run.ID, f.learner, "member")
	require.NotNil(t, conn, "status %v", resp.StatusCode)
	requests := rawRequests(conn)
	terminalServices.SetLabPortObserver(f.agents.TellLabPort)
	t.Cleanup(func() { terminalServices.SetLabPortObserver(nil) })
	require.Eventually(t, func() bool { return f.agents.Connected(f.terminal) }, time.Second, 10*time.Millisecond)

	require.NoError(t, terminalServices.NewTerminalTrainerService(f.db).SetLabPort(f.terminal, "router", "eth1", false))

	require.Eventually(t, func() bool { return len(requests()) == 1 }, 5*time.Second, 20*time.Millisecond)
	assert.Equal(t, map[string]any{"id": float64(1), "op": "set_port", "machine": "router", "port": "eth1", "connected": false}, requests()[0])
}

// A machine of a browser lab run has no tab of its own: the run's tab, held
// by the run's terminal, runs it. The sweep keeps the run while that tab is
// connected, however long its other machines' rows have gone unseen.
func TestSweepLocalMachines_KeepsABrowserLabRunWhoseTabIsConnected(t *testing.T) {
	f, router := browserLabFixture(t)
	conn, _ := f.dial(t, f.run.ID, f.learner, "member")
	require.NotNil(t, conn)
	require.Eventually(t, func() bool { return f.agents.Connected(f.terminal) }, time.Second, 10*time.Millisecond)

	sweepLocalMachines(f.db, f.agents, 0, endTerminal(f.db))

	assert.Equal(t, terminalModels.StateRunning, f.terminalState(t))
	var routerRow terminalModels.Terminal
	require.NoError(t, f.db.First(&routerRow, "session_id = ?", router).Error)
	assert.Equal(t, terminalModels.StateRunning, routerRow.State)
}

// A console opening on another machine of the run is that machine's: a
// foreground script waiting for its console is typed there.
func TestBrowserLabRun_AConsoleOpeningIsTheNamedMachines(t *testing.T) {
	f, router := browserLabFixture(t)
	attached := make(chan string, 2)
	terminalServices.SetConsoleAttachedObserver(func(terminalID string) { attached <- terminalID })
	t.Cleanup(func() { terminalServices.SetConsoleAttachedObserver(nil) })
	conn, _ := f.dial(t, f.run.ID, f.learner, "member")
	require.NotNil(t, conn)

	require.NoError(t, conn.WriteJSON(map[string]any{"event": "console_attached", "machine": "router"}))

	select {
	case got := <-attached:
		assert.Equal(t, router, got)
	case <-time.After(2 * time.Second):
		t.Fatal("the console opening was not reported")
	}
}

// Every machine of a browser lab run reaches the Debian mirror through its
// run's tab: the key that tab announced, while the run may use the mirror.
func TestMirrorAccess_AnotherMachineOfABrowserLabRunUsesItsRunsTab(t *testing.T) {
	f, router := browserLabFixture(t)
	f.setTerminal(t, map[string]any{"composed_features": `{"network":true}`})
	switchLocalMachines(t, f.db, true)
	conn, _ := f.dial(t, f.run.ID, f.learner, "member")
	require.NotNil(t, conn)
	key := uuid.NewString()
	require.NoError(t, conn.WriteJSON(map[string]string{"event": "mirror_key", "key": key}))

	require.Eventually(t, func() bool { return f.mirrorAccess(t, router, key) == http.StatusNoContent }, time.Second, 10*time.Millisecond)
	assert.Equal(t, http.StatusForbidden, f.mirrorAccess(t, router, uuid.NewString()), "another key")
}
