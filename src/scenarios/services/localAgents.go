package services

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"sync"
	"time"

	config "soli/formations/src/configuration"
	terminalModels "soli/formations/src/terminalTrainer/models"
	terminalServices "soli/formations/src/terminalTrainer/services"
	"soli/formations/src/utils"

	"github.com/gorilla/websocket"
	"gorm.io/gorm"
)

// The agent of a local machine is the learner's tab, connected over a
// WebSocket: it runs in the machine it booted what the engine asks, and
// answers. The protocol is two requests, each answered by its id:
//
//	{"id":1,"op":"exec","command":[...],"env":{...},"timeout":10}
//	  -> {"id":1,"exit_code":0,"stdout":"...","stderr":"..."}
//	{"id":2,"op":"console","data":"text\n"}
//	  -> {"id":2} or {"id":2,"error":"no_console"}
//
// and two events from the tab: when the learner's shell opens, and the key
// its machine asks the Debian mirror with (nginx.conf /local-machine/apt):
//
//	{"event":"console_attached"}
//	{"event":"mirror_key","key":"..."}
//
// Everything an agent sends is untrusted input: the learner owns the tab.

// ErrNoMachineAgent: the learner's tab is not connected, so nothing can run in
// their machine. Never read as a pass.
var ErrNoMachineAgent = errors.New("the machine in the learner's browser is not connected")

// ErrAgentAlreadyConnected: a run's machine is open in one tab at a time.
var ErrAgentAlreadyConnected = errors.New("this run's machine is already open in another tab")

// ErrMachineLost: the tab booted a new machine (a reload), so the run's
// machine and everything built in it are gone.
var ErrMachineLost = errors.New("the machine of this run was lost")

// Close codes the tab acts on.
const (
	// AgentCloseEnded: the run's terminal has ended; the machine stops.
	AgentCloseEnded = 4000
	// AgentCloseOtherTab: the run's machine is open in another tab.
	AgentCloseOtherTab = 4409
	// AgentCloseMachineLost: the run's terminal was ended because its
	// machine was lost; the tab rebuilds the run.
	AgentCloseMachineLost = 4410
)

const (
	// MaxAgentOutput bounds each of stdout and stderr kept from an answer.
	MaxAgentOutput = 64 << 10
	// MaxAgentMessage bounds one message from an agent; a larger one ends
	// the connection. An answer carries two outputs of MaxAgentOutput, with
	// room for JSON escaping.
	MaxAgentMessage = 256 << 10
	// An agent may send agentMessageBurst messages at once, then
	// agentMessagesPerSecond: far above what answering the engine takes, so
	// only a flood ends the connection.
	agentMessageBurst      = 64
	agentMessagesPerSecond = 16
	// consoleAttachEvery: the console opening costs a database query, so a
	// tab repeating it is heard at most this often.
	consoleAttachEvery = time.Second
	agentPingEvery     = 30 * time.Second
	agentSilence       = 75 * time.Second // no message nor pong for this long: gone
	agentWriteWait     = 10 * time.Second
)

type agentRequest struct {
	ID      int               `json:"id"`
	Op      string            `json:"op"`
	Command []string          `json:"command,omitempty"`
	Env     map[string]string `json:"env,omitempty"`
	Timeout int               `json:"timeout,omitempty"`
	Data    string            `json:"data,omitempty"`
}

type agentReply struct {
	ID       int    `json:"id"`
	ExitCode int    `json:"exit_code"`
	Stdout   string `json:"stdout"`
	Stderr   string `json:"stderr"`
	Error    string `json:"error"`
	Event    string `json:"event"`
	Key      string `json:"key"`
}

// maxMirrorKey bounds the key an agent announces; the tab sends a UUID.
const maxMirrorKey = 128

// agentCall sends a request to a terminal's agent and waits up to wait for
// its answer: on this replica's socket, or relayed to the replica holding it.
type agentCall func(req agentRequest, wait time.Duration) (agentReply, error)

// LocalAgentsConfig is how one ocf-core replica reaches its peers.
type LocalAgentsConfig struct {
	// Self is this replica's relay address (host:port), RelaySecret what its
	// peers present. Without both, relaying is off: the platform runs one
	// replica, and a tab held elsewhere is not reachable.
	Self, RelaySecret string
	// Heartbeat is how often the row of each held tab is refreshed;
	// agentPingEvery when zero.
	Heartbeat time.Duration
}

// soleReplica is the holder address of the only replica, relaying off.
const soleReplica = "local"

// LocalAgents holds the sockets of the tabs connected to this replica. What
// every replica must know of a tab (who holds it, since when it is away, its
// machine, its mirror key, its build) lives on its terminal row, so any
// replica answers for any tab, and a call for a tab held elsewhere is relayed
// to its holder (localAgentRelay.go).
type LocalAgents struct {
	db             *gorm.DB
	self           string
	relaySecret    string // "" when relaying is off
	heartbeatEvery time.Duration

	// mu guards the maps, and is held across the row writes that must agree
	// with them (claim, detach, build marks).
	mu       sync.Mutex
	agents   map[string]*localAgent
	arrivals map[string]chan struct{} // closed when the terminal's agent connects here
	building map[string]int           // builds of each terminal running on this replica
}

func NewLocalAgents(db *gorm.DB, cfg LocalAgentsConfig) *LocalAgents {
	h := &LocalAgents{
		db:             db,
		self:           soleReplica,
		heartbeatEvery: cfg.Heartbeat,
		agents:         map[string]*localAgent{},
		arrivals:       map[string]chan struct{}{},
		building:       map[string]int{},
	}
	if cfg.Self != "" && cfg.RelaySecret != "" {
		h.self, h.relaySecret = cfg.Self, cfg.RelaySecret
	}
	if h.heartbeatEvery <= 0 {
		h.heartbeatEvery = agentPingEvery
	}
	return h
}

func (h *LocalAgents) relaying() bool { return h.relaySecret != "" }

var platformAgents struct {
	once sync.Once
	hub  *LocalAgents
}

// Agents is the hub the platform serves agents from, over the platform's
// database (the first db given; there is one).
func Agents(db *gorm.DB) *LocalAgents {
	platformAgents.once.Do(func() { platformAgents.hub = NewLocalAgents(db, localAgentsConfigFromEnv()) })
	return platformAgents.hub
}

// ocfCoreListenPort is the port main.go serves on, so a peer's relay too.
const ocfCoreListenPort = "8080"

// localAgentsConfigFromEnv: POD_IP comes from the Kubernetes downward API,
// LOCAL_AGENT_RELAY_SECRET is shared by the replicas.
func localAgentsConfigFromEnv() LocalAgentsConfig {
	podIP, secret := config.GetEnv("POD_IP", ""), config.GetEnv("LOCAL_AGENT_RELAY_SECRET", "")
	if podIP == "" || secret == "" {
		if podIP != "" || secret != "" {
			utils.Warn("local machines: POD_IP and LOCAL_AGENT_RELAY_SECRET must both be set to relay between replicas; relaying is off")
		}
		return LocalAgentsConfig{}
	}
	return LocalAgentsConfig{Self: net.JoinHostPort(podIP, ocfCoreListenPort), RelaySecret: secret}
}

// MirrorKeyMatches reports whether terminal's tab is connected and announced
// key as its machine's key for the Debian mirror. No key matches an empty one.
func MirrorKeyMatches(terminal *terminalModels.Terminal, key string) bool {
	if key == "" || terminal.LocalAgentHolder(time.Now()) == "" || terminal.LocalMirrorKeyHash == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(mirrorKeyHash(key)), []byte(terminal.LocalMirrorKeyHash)) == 1
}

func mirrorKeyHash(key string) string {
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:])
}

// Connected reports whether terminalID's agent is connected to this replica.
func (h *LocalAgents) Connected(terminalID string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.agents[terminalID] != nil
}

// AdmitsMachine reports whether the machine boot may serve terminal: not
// while another tab serves it, and not when the terminal ran on another
// machine. The same machine is admitted while its old connection is still
// held, here or on another replica: after a network change the server may not
// have seen that socket die yet.
func AdmitsMachine(terminal *terminalModels.Terminal, boot string) error {
	if terminal.LocalAgentHolder(time.Now()) != "" && terminal.LocalBoot != boot {
		return ErrAgentAlreadyConnected
	}
	if terminal.LocalBoot != "" && terminal.LocalBoot != boot {
		return ErrMachineLost
	}
	return nil
}

// maxLocalBuild bounds how long a terminal counts as being built.
//
// ponytail: a replica that dies mid-build leaves the mark set until this
// ceiling; a build heartbeat if a reload in that window ever matters.
const maxLocalBuild = 30 * time.Minute

// Building reports whether terminal's world is being built: a machine lost
// meanwhile (a reload) is taken in its place, and the build starts over on it.
func Building(terminal *terminalModels.Terminal) bool {
	return terminal.LocalBuildingSince != nil && time.Since(*terminal.LocalBuildingSince) < maxLocalBuild
}

// ReplaceMachine makes the next machine to connect terminalID's own.
func (h *LocalAgents) ReplaceMachine(terminalID string) {
	if err := h.terminalRow(terminalID).UpdateColumn("local_boot", "").Error; err != nil {
		utils.Error("forgetting the lost machine of %s: %v", terminalID, err)
	}
}

// startBuild marks terminalID as being built until the returned func is
// called. Overlapping builds on this replica keep the mark until the last ends.
func (h *LocalAgents) startBuild(terminalID string) func() {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.building[terminalID]++; h.building[terminalID] == 1 {
		h.markBuilding(terminalID, time.Now())
	}
	return func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		if h.building[terminalID]--; h.building[terminalID] <= 0 {
			delete(h.building, terminalID)
			h.markBuilding(terminalID, nil)
		}
	}
}

// markBuilding sets terminalID's build mark to since, a time or nil.
func (h *LocalAgents) markBuilding(terminalID string, since any) {
	if err := h.terminalRow(terminalID).UpdateColumn("local_building_since", since).Error; err != nil {
		utils.Error("marking the build of %s: %v", terminalID, err)
	}
}

// terminalRow scopes a query to terminalID's row.
func (h *LocalAgents) terminalRow(terminalID string) *gorm.DB {
	return h.db.Model(&terminalModels.Terminal{}).Where("session_id = ?", terminalID)
}

// heldRow scopes a query to terminalID's row while this replica holds it.
func (h *LocalAgents) heldRow(terminalID string) *gorm.DB {
	return h.terminalRow(terminalID).Where("local_agent_addr = ?", h.self)
}

// reach returns how to call terminalID's agent now, nil when no reachable
// replica holds it. row is the terminal's when it was read: always when call
// is nil, unless there is no such terminal.
func (h *LocalAgents) reach(terminalID string) (call agentCall, row *terminalModels.Terminal) {
	h.mu.Lock()
	agent := h.agents[terminalID]
	h.mu.Unlock()
	if agent != nil {
		return agent.call, nil
	}
	var terminal terminalModels.Terminal
	if err := h.db.Where("session_id = ?", terminalID).First(&terminal).Error; err != nil {
		return nil, nil
	}
	holder := terminal.LocalAgentHolder(time.Now())
	if holder == "" || holder == h.self || !h.relaying() {
		return nil, &terminal
	}
	return h.relayTo(holder, terminalID), &terminal
}

// await returns how to call terminalID's agent. One that never connected is
// waited for up to bootWait — the tab is booting its machine; one that
// connected and left is not: the learner closed or reloaded the tab.
func (h *LocalAgents) await(terminalID string, bootWait time.Duration) (agentCall, error) {
	call, row := h.reach(terminalID)
	if call != nil {
		return call, nil
	}
	if row == nil || row.LocalBoot != "" {
		return nil, ErrNoMachineAgent
	}
	if call := h.waitToReach(terminalID, bootWait); call != nil {
		return call, nil
	}
	return nil, ErrNoMachineAgent
}

// awaitReturn waits up to wait for terminalID to have an agent, one that
// connected before included.
func (h *LocalAgents) awaitReturn(terminalID string, wait time.Duration) bool {
	return h.waitToReach(terminalID, wait) != nil
}

// agentPollEvery: how often a wait for a tab reads the row, for a tab that
// connects to another replica.
const agentPollEvery = 500 * time.Millisecond

// waitToReach waits up to wait for terminalID's agent to be reachable: woken
// at once by a tab connecting here, polling the row for one connecting
// elsewhere. A wait released by the sweep (its terminal ended) finds none.
func (h *LocalAgents) waitToReach(terminalID string, wait time.Duration) agentCall {
	arrived := h.arrival(terminalID)
	deadline := time.After(wait)
	poll := time.NewTicker(agentPollEvery)
	defer poll.Stop()
	for {
		if call, _ := h.reach(terminalID); call != nil {
			return call
		}
		select {
		case <-arrived:
			call, _ := h.reach(terminalID)
			return call
		case <-poll.C:
		case <-deadline:
			return nil
		}
	}
}

// arrival returns the channel closed when terminalID's agent connects here.
func (h *LocalAgents) arrival(terminalID string) <-chan struct{} {
	h.mu.Lock()
	defer h.mu.Unlock()
	arrived, ok := h.arrivals[terminalID]
	if !ok {
		arrived = make(chan struct{})
		h.arrivals[terminalID] = arrived
	}
	return arrived
}

// replacedReason is what a socket replaced by its own machine's new one is told.
const replacedReason = "replaced by a new connection of the same machine"

// Attach takes conn, from the machine boot, as terminalID's agent, closing
// that machine's stale connection if this replica still holds one (a peer
// closes its own at its next heartbeat). Serve it next.
func (h *LocalAgents) Attach(terminalID, boot string, conn *websocket.Conn) (*localAgent, error) {
	agent, stale, err := h.attach(terminalID, boot, conn)
	if stale != nil {
		stale.close(websocket.CloseNormalClosure, replacedReason)
	}
	return agent, err
}

func (h *LocalAgents) attach(terminalID, boot string, conn *websocket.Conn) (agent, stale *localAgent, err error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	claimed, err := h.claimRow(terminalID, boot)
	if err != nil {
		utils.Error("claiming the machine of %s: %v", terminalID, err)
		return nil, nil, errors.New("the machine's connection could not be recorded")
	}
	if !claimed {
		return nil, nil, ErrAgentAlreadyConnected
	}
	stale = h.agents[terminalID]
	agent = &localAgent{
		hub: h, terminalID: terminalID, conn: conn,
		pending: map[int]chan agentReply{}, done: make(chan struct{}),
	}
	h.agents[terminalID] = agent
	if arrived, ok := h.arrivals[terminalID]; ok {
		close(arrived)
		delete(h.arrivals, terminalID)
	}
	return agent, stale, nil
}

// claimRow takes terminalID's row for a socket of this replica from the
// machine boot, in one conditional write: when it is bound to boot (the same
// machine replaces its stale socket, wherever held), or bound to no machine
// and held by no live replica but this one. The holder test is
// Terminal.LocalAgentHolder's rule, in SQL. The mirror key is the tab's to
// announce again.
func (h *LocalAgents) claimRow(terminalID, boot string) (bool, error) {
	now := time.Now()
	result := h.terminalRow(terminalID).
		Where("local_boot = ? OR (local_boot = '' AND (local_agent_addr = '' OR local_agent_addr = ? OR local_agent_seen_at IS NULL OR local_agent_seen_at <= ?))",
			boot, h.self, now.Add(-terminalModels.LocalAgentStale)).
		UpdateColumns(map[string]any{
			"local_agent_addr": h.self, "local_agent_seen_at": now, "local_away_since": nil,
			"local_boot": boot, "local_mirror_key_hash": "",
		})
	return result.RowsAffected > 0, result.Error
}

func (h *LocalAgents) detach(agent *localAgent) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.agents[agent.terminalID] != agent {
		return
	}
	delete(h.agents, agent.terminalID)
	if err := h.heldRow(agent.terminalID).
		UpdateColumns(map[string]any{"local_agent_addr": "", "local_away_since": time.Now()}).Error; err != nil {
		utils.Error("recording the tab of %s gone: %v", agent.terminalID, err)
	}
}

// heartbeat refreshes the row of terminalID's tab, false once another
// replica has taken it (the same machine reconnected there).
func (h *LocalAgents) heartbeat(terminalID string) bool {
	result := h.heldRow(terminalID).UpdateColumn("local_agent_seen_at", time.Now())
	if result.Error != nil {
		// A database hiccup is no reason to drop the learner's machine.
		utils.Error("heartbeat of the tab of %s: %v", terminalID, result.Error)
		return true
	}
	return result.RowsAffected > 0
}

// recordMirrorKey keeps the hash of the key agent's machine announced, while
// agent is its terminal's.
func (h *LocalAgents) recordMirrorKey(agent *localAgent, key string) {
	h.mu.Lock()
	current := h.agents[agent.terminalID] == agent
	h.mu.Unlock()
	if !current {
		return
	}
	hash := ""
	if key != "" {
		hash = mirrorKeyHash(key)
	}
	if err := h.heldRow(agent.terminalID).UpdateColumn("local_mirror_key_hash", hash).Error; err != nil {
		utils.Error("recording the mirror key of %s: %v", agent.terminalID, err)
	}
}

// localTerminals lists the terminals this replica holds a tab or a wait for.
func (h *LocalAgents) localTerminals() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	ids := make([]string, 0, len(h.agents)+len(h.arrivals))
	for id := range h.agents {
		ids = append(ids, id)
	}
	for id := range h.arrivals {
		if h.agents[id] == nil {
			ids = append(ids, id)
		}
	}
	return ids
}

// releaseWaitsBut releases the waits for every terminal not in live with no
// build running here: a terminal ended here or elsewhere (an abandon, a
// trainer's stop, a lost machine). A build is spared because its terminal may
// have become live after live was read. The wait finds no agent.
func (h *LocalAgents) releaseWaitsBut(live map[string]bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for terminalID, arrived := range h.arrivals {
		if !live[terminalID] && h.agents[terminalID] == nil && h.building[terminalID] == 0 {
			close(arrived)
			delete(h.arrivals, terminalID)
		}
	}
}

// Close tells terminalID's agent, if connected here, why it is closed, and closes it.
func (h *LocalAgents) Close(terminalID string, code int, reason string) {
	h.mu.Lock()
	agent := h.agents[terminalID]
	h.mu.Unlock()
	if agent != nil {
		agent.close(code, reason)
	}
}

// CloseConn closes a connection that was never taken as an agent.
func CloseConn(conn *websocket.Conn, code int, reason string) {
	_ = conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(code, reason), time.Now().Add(agentWriteWait))
	_ = conn.Close()
}

type localAgent struct {
	hub        *LocalAgents
	terminalID string
	conn       *websocket.Conn
	writeMu    sync.Mutex

	mu      sync.Mutex
	nextID  int
	pending map[int]chan agentReply
	done    chan struct{}
}

// Serve reads the agent's answers until it goes, keeping it alive with pings
// and its row with heartbeats, then detaches it. It blocks for the connection's life.
func (a *localAgent) Serve() {
	defer func() {
		close(a.done)
		a.hub.detach(a)
		_ = a.conn.Close()
	}()

	a.conn.SetReadLimit(MaxAgentMessage)
	alive := func() { _ = a.conn.SetReadDeadline(time.Now().Add(agentSilence)) }
	alive()
	a.conn.SetPongHandler(func(string) error { alive(); return nil })

	stopPings := make(chan struct{})
	defer close(stopPings)
	go a.ping(stopPings)

	allowance := newMessageAllowance(agentMessageBurst, agentMessagesPerSecond)
	var consoleReported time.Time
	for {
		var reply agentReply
		if err := a.conn.ReadJSON(&reply); err != nil {
			return
		}
		if !allowance.take(time.Now()) {
			a.close(websocket.ClosePolicyViolation, "too many messages")
			return
		}
		alive()
		if reply.Event == "console_attached" {
			// What tt-backend reports for a container's console: a foreground
			// script left pending by the build is typed now. In its own
			// goroutine, because typing it is a request this loop must answer;
			// the throttle bounds those goroutines to one a second.
			if time.Since(consoleReported) >= consoleAttachEvery {
				consoleReported = time.Now()
				go terminalServices.ReportConsoleAttach(a.terminalID)
			}
			continue
		}
		if reply.Event == "mirror_key" {
			if len(reply.Key) <= maxMirrorKey {
				a.hub.recordMirrorKey(a, reply.Key)
			}
			continue
		}
		a.mu.Lock()
		waiting := a.pending[reply.ID]
		a.mu.Unlock()
		if waiting != nil {
			select {
			case waiting <- reply:
			default: // answered twice: the first answer stands
			}
		}
	}
}

func (a *localAgent) close(code int, reason string) {
	a.writeMu.Lock()
	defer a.writeMu.Unlock()
	CloseConn(a.conn, code, reason)
}

// ping pings the tab and beats its row's heartbeat each tick, and closes the
// socket once another replica has taken the row.
func (a *localAgent) ping(stop <-chan struct{}) {
	ticker := time.NewTicker(a.hub.heartbeatEvery)
	defer ticker.Stop()
	for {
		select {
		case <-stop:
			return
		case <-ticker.C:
			a.writeMu.Lock()
			err := a.conn.WriteControl(websocket.PingMessage, nil, time.Now().Add(agentWriteWait))
			a.writeMu.Unlock()
			if err != nil {
				return
			}
			if !a.hub.heartbeat(a.terminalID) {
				a.close(websocket.CloseNormalClosure, replacedReason)
				return
			}
		}
	}
}

// call sends req and waits up to wait for its answer.
func (a *localAgent) call(req agentRequest, wait time.Duration) (agentReply, error) {
	answer := make(chan agentReply, 1)
	a.mu.Lock()
	a.nextID++
	req.ID = a.nextID
	a.pending[req.ID] = answer
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		delete(a.pending, req.ID)
		a.mu.Unlock()
	}()

	a.writeMu.Lock()
	_ = a.conn.SetWriteDeadline(time.Now().Add(agentWriteWait))
	err := a.conn.WriteJSON(req)
	a.writeMu.Unlock()
	if err != nil {
		return agentReply{}, fmt.Errorf("%w: %v", ErrNoMachineAgent, err)
	}

	select {
	case reply := <-answer:
		return reply, nil
	case <-a.done:
		return agentReply{}, ErrNoMachineAgent
	case <-time.After(wait):
		return agentReply{}, fmt.Errorf("the machine in the learner's browser did not answer within %s", wait)
	}
}

// messageAllowance is a token bucket: burst messages at once, refilled at
// perSecond.
type messageAllowance struct {
	tokens, burst, perSecond float64
	last                     time.Time
}

func newMessageAllowance(burst, perSecond float64) *messageAllowance {
	return &messageAllowance{tokens: burst, burst: burst, perSecond: perSecond, last: time.Now()}
}

// take spends one message at now, false when none is left.
func (m *messageAllowance) take(now time.Time) bool {
	m.tokens = min(m.burst, m.tokens+now.Sub(m.last).Seconds()*m.perSecond)
	m.last = now
	if m.tokens < 1 {
		return false
	}
	m.tokens--
	return true
}
