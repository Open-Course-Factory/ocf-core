package scenarios_test

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"soli/formations/src/scenarios/services"
	terminalModels "soli/formations/src/terminalTrainer/models"

	"github.com/google/uuid"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Several ocf-core replicas serve one platform: a tab's socket lands on one
// pod, the engine's call or nginx's mirror check on any other. Each pod here
// is a hub and an HTTP server over the same database.

const relaySecret = "relay-secret"

func (f agentFixture) terminalRow(t *testing.T) terminalModels.Terminal {
	t.Helper()
	var row terminalModels.Terminal
	require.NoError(t, f.db.Unscoped().Where("session_id = ?", f.terminal).First(&row).Error)
	return row
}

// heldBy waits until the terminal's row names pod as the holder of its tab.
func (f agentFixture) heldBy(t *testing.T, pod agentFixture) {
	t.Helper()
	require.Eventually(t, func() bool {
		row := f.terminalRow(t)
		return row.LocalAgentHolder(time.Now()) == pod.server.Listener.Addr().String()
	}, 2*time.Second, 10*time.Millisecond)
}

func TestLocalAgentReplicas_AnEngineCallOnAnotherPodReachesTheMachine(t *testing.T) {
	f := newAgentFixture(t)
	a, b := f.onPod(t, relaySecret, time.Minute), f.onPod(t, relaySecret, time.Minute)
	conn, _ := a.dial(t, f.run.ID, f.learner, "member")
	require.NotNil(t, conn)
	serveAgent(conn, func(req agentRequest) any {
		return map[string]any{"id": req.ID, "exit_code": 0, "stdout": "from the tab on A: " + strings.Join(req.Command, " ")}
	})
	f.heldBy(t, a)

	code, stdout, _, err := b.machines().ExecInContainer(f.terminal, []string{"echo", "hi"}, nil, 5)
	require.NoError(t, err)
	assert.Equal(t, 0, code)
	assert.Equal(t, "from the tab on A: echo hi", stdout)
}

func TestLocalAgentReplicas_TheMirrorTrustsAKeyAnnouncedOnAnotherPod(t *testing.T) {
	f := newAgentFixture(t)
	f.setTerminal(t, map[string]any{"composed_features": `{"network":true}`})
	switchLocalMachines(t, f.db, true)
	a, b := f.onPod(t, relaySecret, time.Minute), f.onPod(t, relaySecret, time.Minute)
	conn, _ := a.dial(t, f.run.ID, f.learner, "member")
	require.NotNil(t, conn)
	key := uuid.NewString()
	require.NoError(t, conn.WriteJSON(map[string]string{"event": "mirror_key", "key": key}))

	require.Eventually(t, func() bool { return b.mirrorAccess(t, f.terminal, key) == http.StatusNoContent }, 2*time.Second, 10*time.Millisecond)
	assert.Equal(t, http.StatusForbidden, b.mirrorAccess(t, f.terminal, uuid.NewString()), "another key")
	assert.NotContains(t, f.terminalRow(t).LocalMirrorKeyHash, key, "the row keeps a hash, never the key")
}

// A pod that dies takes no tab's grace with it: once its heartbeat is stale,
// another pod's sweep counts the tab away from its last heartbeat.
func TestLocalAgentReplicas_ASweepOnAnotherPodEndsTheTabOfADeadPod(t *testing.T) {
	f := newAgentFixture(t)
	a, b := f.onPod(t, relaySecret, time.Minute), f.onPod(t, relaySecret, time.Minute)
	conn, _ := a.dial(t, f.run.ID, f.learner, "member")
	require.NotNil(t, conn)
	f.heldBy(t, a)

	sweepLocalMachines(f.db, b.agents, time.Hour, endTerminal(f.db))
	assert.Equal(t, terminalModels.StateRunning, f.terminalState(t), "a tab held by a live pod is not away")

	// A dies: its heartbeat stops.
	require.NoError(t, f.db.Model(&terminalModels.Terminal{}).Where("session_id = ?", f.terminal).
		Update("local_agent_seen_at", time.Now().Add(-2*terminalModels.LocalAgentStale)).Error)
	sweepLocalMachines(f.db, b.agents, time.Hour, endTerminal(f.db))
	assert.Equal(t, terminalModels.StateRunning, f.terminalState(t), "within the grace delay")

	sweepLocalMachines(f.db, b.agents, terminalModels.LocalAgentStale, endTerminal(f.db))
	assert.Equal(t, terminalModels.StateDeleted, f.terminalState(t))
}

func TestLocalAgentReplicas_ASecondTabOnAnotherPodIsToldTheRunIsOpenElsewhere(t *testing.T) {
	f := newAgentFixture(t)
	a, b := f.onPod(t, relaySecret, time.Minute), f.onPod(t, relaySecret, time.Minute)
	first, _ := a.dialBoot(t, f.run.ID, f.learner, "member", "boot-1")
	require.NotNil(t, first)
	f.heldBy(t, a)

	second, _ := b.dialBoot(t, f.run.ID, f.learner, "member", "boot-2")
	assert.Equal(t, services.AgentCloseOtherTab, closeCode(t, second))
	assert.Equal(t, terminalModels.StateRunning, f.terminalState(t))
	f.heldBy(t, a)
}

// The same machine reconnecting through another pod (a network change, the
// load balancer's choice) takes its run there; the old pod sees the row taken
// at its next heartbeat and closes its stale socket.
func TestLocalAgentReplicas_TheSameMachineMovesToAnotherPod(t *testing.T) {
	f := newAgentFixture(t)
	a, b := f.onPod(t, relaySecret, 50*time.Millisecond), f.onPod(t, relaySecret, time.Minute)
	stale, _ := a.dialBoot(t, f.run.ID, f.learner, "member", "boot-1")
	require.NotNil(t, stale)
	f.heldBy(t, a)

	fresh, _ := b.dialBoot(t, f.run.ID, f.learner, "member", "boot-1")
	require.NotNil(t, fresh)
	serveAgent(fresh, func(req agentRequest) any { return map[string]any{"id": req.ID, "exit_code": 0, "stdout": "fresh"} })
	f.heldBy(t, b)

	assert.Equal(t, websocket.CloseNormalClosure, closeCode(t, stale), "A closes its stale socket")
	require.Eventually(t, func() bool { return !a.agents.Connected(f.terminal) }, 2*time.Second, 10*time.Millisecond)
	f.heldBy(t, b)
	_, out, _, err := a.machines().ExecInContainer(f.terminal, []string{"true"}, nil, 5)
	require.NoError(t, err)
	assert.Equal(t, "fresh", out, "A relays to the socket on B")
}

func TestLocalAgentReplicas_AnUnreachableHolderIsNoMachine(t *testing.T) {
	f := newAgentFixture(t)
	b := f.onPod(t, relaySecret, time.Minute)
	f.holdRowAt(t, "127.0.0.1:1", "boot-1")

	_, _, _, err := b.machines().ExecInContainer(f.terminal, []string{"true"}, nil, 1)
	require.ErrorIs(t, err, services.ErrNoMachineAgent)
}

// One replica, relaying off: a row held by another address is not reachable,
// at once, as when the tab has left.
func TestLocalAgentReplicas_WithoutRelayAnotherHolderIsNoMachine(t *testing.T) {
	f := newAgentFixture(t)
	f.holdRowAt(t, "10.0.0.9:8080", "boot-1")

	start := time.Now()
	_, _, _, err := services.NewLocalMachineService(f.agents, time.Minute, time.Second).ExecInContainer(f.terminal, []string{"true"}, nil, 1)
	require.ErrorIs(t, err, services.ErrNoMachineAgent)
	assert.Less(t, time.Since(start), time.Second)
}

func (f agentFixture) holdRowAt(t *testing.T, addr, boot string) {
	t.Helper()
	require.NoError(t, f.db.Model(&terminalModels.Terminal{}).Where("session_id = ?", f.terminal).
		Updates(map[string]any{"local_agent_addr": addr, "local_agent_seen_at": time.Now(), "local_boot": boot}).Error)
}

// The relay route is reachable inside the cluster: only a peer knowing the
// shared secret may drive a learner's machine through it.
func TestLocalAgentRelay_RefusesAMissingOrWrongSecret(t *testing.T) {
	f := newAgentFixture(t)
	a := f.onPod(t, relaySecret, time.Minute)
	url := a.server.URL + "/internal/local-agents/call"
	body := `{"terminal_id":"` + f.terminal + `","request":{"op":"exec","command":["id"]},"wait_ms":1000}`

	for name, secret := range map[string]string{"missing": "", "wrong": "not-" + relaySecret} {
		req, err := http.NewRequest(http.MethodPost, url, strings.NewReader(body))
		require.NoError(t, err)
		if secret != "" {
			req.Header.Set("X-Local-Agent-Relay-Secret", secret)
		}
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		_ = resp.Body.Close()
		assert.Equal(t, http.StatusUnauthorized, resp.StatusCode, name)
	}
}

// Relaying off (no secret configured), the route refuses even an empty secret.
func TestLocalAgentRelay_OffRefusesEverything(t *testing.T) {
	f := newAgentFixture(t)
	req, err := http.NewRequest(http.MethodPost, f.server.URL+"/internal/local-agents/call", strings.NewReader(`{}`))
	require.NoError(t, err)
	req.Header.Set("X-Local-Agent-Relay-Secret", "")
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	_ = resp.Body.Close()
	assert.Equal(t, http.StatusUnauthorized, resp.StatusCode)
}

func TestLocalAgentHolder_NamesAFreshHolderOnly(t *testing.T) {
	now := time.Now()
	fresh := now.Add(-terminalModels.LocalAgentStale / 2)
	stale := now.Add(-terminalModels.LocalAgentStale)
	cases := map[string]struct {
		row  *terminalModels.Terminal
		want string
	}{
		"no row":            {nil, ""},
		"no holder":         {&terminalModels.Terminal{LocalAgentSeenAt: &fresh}, ""},
		"never seen":        {&terminalModels.Terminal{LocalAgentAddr: "pod-a"}, ""},
		"stale heartbeat":   {&terminalModels.Terminal{LocalAgentAddr: "pod-a", LocalAgentSeenAt: &stale}, ""},
		"fresh heartbeat":   {&terminalModels.Terminal{LocalAgentAddr: "pod-a", LocalAgentSeenAt: &fresh}, "pod-a"},
		"heartbeat just in": {&terminalModels.Terminal{LocalAgentAddr: "pod-a", LocalAgentSeenAt: &now}, "pod-a"},
	}
	for name, c := range cases {
		assert.Equal(t, c.want, c.row.LocalAgentHolder(now), name)
	}
}
