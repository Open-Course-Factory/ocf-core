package services

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"slices"
	"sync"
	"time"

	"soli/formations/src/auth/casdoor"
	config "soli/formations/src/configuration"
	sqldb "soli/formations/src/db"
	"soli/formations/src/scenarios/models"
	terminalModels "soli/formations/src/terminalTrainer/models"
	terminalServices "soli/formations/src/terminalTrainer/services"
	"soli/formations/src/utils"

	"github.com/gorilla/websocket"
	"gorm.io/gorm"
)

// The agent of a local machine is the learner's tab, connected over a
// WebSocket: it runs in the machines it booted what the engine asks, and
// answers. The protocol is three requests, each answered by its id:
//
//	{"id":1,"op":"exec","command":[...],"env":{...},"timeout":10}
//	  -> {"id":1,"exit_code":0,"stdout":"...","stderr":"..."}
//	{"id":2,"op":"console","data":"text\n"}
//	  -> {"id":2} or {"id":2,"error":"no_console"}
//	{"id":3,"op":"set_port","machine":"router","port":"eth1","connected":false}
//	  -> {"id":3} or {"id":3,"error":"..."}
//
// One tab runs every machine of a lab run in the browser. A request for
// another machine than the run's terminal's own names it ("machine"); one for
// the run's own machine names none, as before lab runs.
//
// and two events from the tab: when the learner's shell opens, and the key
// its machine asks the Debian mirror with (nginx.conf /local-machine/apt):
//
//	{"event":"console_attached"} or {"event":"console_attached","machine":"router"}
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
	Machine string            `json:"machine,omitempty"`
	Port    string            `json:"port,omitempty"`
	// Connected is set on set_port only, so it is a pointer: false is a cut.
	Connected *bool `json:"connected,omitempty"`
}

type agentReply struct {
	ID       int    `json:"id"`
	ExitCode int    `json:"exit_code"`
	Stdout   string `json:"stdout"`
	Stderr   string `json:"stderr"`
	Error    string `json:"error"`
	Event    string `json:"event"`
	Key      string `json:"key"`
	// Machine names, on console_attached, the machine of the run whose
	// console opened; absent, the run's own.
	Machine string `json:"machine"`
}

// maxMirrorKey bounds the key an agent announces; the tab sends a UUID.
const maxMirrorKey = 128

// agentCall sends a request to a terminal's agent and waits up to wait for
// its answer: on this replica's socket, or relayed to the replica holding it.
type agentCall func(req agentRequest, wait time.Duration) (agentReply, error)

// LocalAgentsConfig is how one ocf-core replica reaches its peers.
type LocalAgentsConfig struct {
	// Self is this replica's relay address (host:port); localhost when empty.
	Self string
	// RelaySecret is what peers present to relay a call; without it this
	// replica neither relays nor accepts relayed calls (one replica).
	RelaySecret string
	// Heartbeat is how often the row of each held tab is refreshed;
	// agentPingEvery when zero.
	Heartbeat time.Duration
}

// LocalAgents holds the sockets of the tabs connected to this replica. What
// every replica must know of a tab (who holds it, when it was last seen, its
// machine, its mirror key, its build) lives on its terminal row, so any
// replica answers for any tab, and a call for a tab held elsewhere is relayed
// to its holder (localAgentRelay.go).
type LocalAgents struct {
	db             *gorm.DB
	self           string
	relaySecret    string
	heartbeatEvery time.Duration

	// mu guards agents, and is held across the row writes that must agree
	// with it (claim, detach): a reconnect on this replica racing a detach
	// must not leave the row free under a live socket.
	mu     sync.Mutex
	agents map[string]*localAgent
}

func NewLocalAgents(db *gorm.DB, cfg LocalAgentsConfig) *LocalAgents {
	h := &LocalAgents{
		db:             db,
		self:           cfg.Self,
		relaySecret:    cfg.RelaySecret,
		heartbeatEvery: cfg.Heartbeat,
		agents:         map[string]*localAgent{},
	}
	if h.self == "" {
		h.self = net.JoinHostPort("localhost", ocfCoreListenPort)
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
// database. Built at first use, once main has opened it; without one (tests
// building the platform's controllers) the hub has no machine.
func Agents() *LocalAgents {
	platformAgents.once.Do(func() {
		platformAgents.hub = NewLocalAgents(sqldb.DB, localAgentsConfigFromEnv())
		terminalServices.SetLabPortObserver(platformAgents.hub.TellLabPort)
	})
	return platformAgents.hub
}

// ocfCoreListenPort is the port main.go serves on, so a peer's relay too.
const ocfCoreListenPort = "8080"

// localAgentsConfigFromEnv: POD_IP comes from the Kubernetes downward API,
// LOCAL_AGENT_RELAY_SECRET is shared by the replicas.
func localAgentsConfigFromEnv() LocalAgentsConfig {
	return LocalAgentsConfig{
		Self:        net.JoinHostPort(config.GetEnv("POD_IP", "localhost"), ocfCoreListenPort),
		RelaySecret: config.GetEnv("LOCAL_AGENT_RELAY_SECRET", ""),
	}
}

// MirrorKeyMatches reports whether terminal (nil: none, or not live) has its
// tab connected and announced key as its machine's key for the Debian mirror.
// No key matches an empty one.
func MirrorKeyMatches(terminal *terminalModels.Terminal, key string) bool {
	if terminal == nil || key == "" || terminal.LocalMirrorKeyHash == "" || terminal.LocalAgentHolder(time.Now()) == "" {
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

// MirrorOpen reports whether terminal's machine may use the Debian mirror,
// its only way out, on the terms a container gets the internet: while its
// world is built (a scenario's build features), and after that only when the
// run itself has the network, which a trainer may cut. A scenario one of whose
// machines offers apps to install from the launcher keeps it for the whole run
// too, since the installs come from it: the mirror is not the open internet.
func MirrorOpen(terminal *terminalModels.Terminal, scenario models.Scenario) bool {
	// ponytail: challenges get no Debian mirror in v1; lift for guests once one needs apt.
	return terminal != nil && !casdoor.IsGuestUserID(terminal.UserID) &&
		(Building(terminal) || slices.ContainsFunc(scenario.Machines, offersApps) || terminal.HasNetwork())
}

func offersApps(m models.ScenarioMachine) bool {
	return m.MachineTemplate != nil && m.MachineTemplate.OffersMachineApps()
}

// ReplaceMachine makes the next machine to connect terminalID's own.
func (h *LocalAgents) ReplaceMachine(terminalID string) {
	if err := h.terminalRow(terminalID).UpdateColumn("local_boot", "").Error; err != nil {
		utils.Error("forgetting the lost machine of %s: %v", terminalID, err)
	}
}

// startBuild marks terminalID as being built until the returned func is
// called. A terminal has one build: the launch's, or a rebuild's on a new
// terminal.
func (h *LocalAgents) startBuild(terminalID string) func() {
	now := time.Now()
	h.markBuilding(terminalID, &now)
	return func() { h.markBuilding(terminalID, nil) }
}

// markBuilding sets terminalID's build mark to since, nil clearing it.
func (h *LocalAgents) markBuilding(terminalID string, since *time.Time) {
	if h.db == nil {
		return
	}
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

// await returns how to call terminalID's agent. One that never connected is
// waited for up to bootWait (waitEnd) — the tab is booting its machine; one that
// connected and left is not: the learner closed or reloaded the tab.
func (h *LocalAgents) await(terminalID string, bootWait time.Duration) (agentCall, error) {
	return h.waitFor(terminalID, bootWait, false)
}

// awaitReturn waits up to wait for terminalID to have an agent, one that
// connected before included.
func (h *LocalAgents) awaitReturn(terminalID string, wait time.Duration) bool {
	call, _ := h.waitFor(terminalID, wait, true)
	return call != nil
}

// LocalRequestWait is how long a learner's request ("Vérifier") waits for a
// machine that never connected: the request is held open meanwhile. A build,
// off the request, waits as long as a slow computer takes to start it.
var LocalRequestWait = time.Minute

// agentPollEvery: how often a wait for a tab reads its terminal's row.
const agentPollEvery = 500 * time.Millisecond

// waitFor polls terminalID's row until waitEnd for a reachable agent: this
// replica's socket, or a peer to relay to. It gives up at once when the
// terminal is gone or no longer live and, unless orReturn, when its machine
// is known but has no agent.
func (h *LocalAgents) waitFor(terminalID string, wait time.Duration, orReturn bool) (agentCall, error) {
	if h.db == nil {
		return nil, ErrNoMachineAgent
	}
	start := time.Now()
	for {
		if call := h.attachedCall(terminalID); call != nil {
			return call, nil
		}
		var terminal terminalModels.Terminal
		if err := h.db.Where("session_id = ?", terminalID).First(&terminal).Error; err != nil || !terminal.IsLive() {
			return nil, ErrNoMachineAgent
		}
		if holder := terminal.LocalAgentHolder(time.Now()); holder != "" && holder != h.self && h.relaying() {
			return h.relayTo(holder, terminalID), nil
		}
		if (terminal.LocalBoot != "" && !orReturn) || time.Now().After(waitEnd(&terminal, start, wait)) {
			// A tab may have attached since the check above: attach claims the
			// row and records its socket under one lock, so asking again now
			// tells a tab that just arrived from one that left.
			if call := h.attachedCall(terminalID); call != nil {
				return call, nil
			}
			return nil, ErrNoMachineAgent
		}
		time.Sleep(agentPollEvery)
	}
}

// waitEnd is when a wait for terminal's machine begun at start gives up. One
// that never connected is waited for once by its build, however many calls the
// build makes: counted from the build's start. A request, with no build going
// on, waits for it LocalRequestWait at most.
func waitEnd(terminal *terminalModels.Terminal, start time.Time, wait time.Duration) time.Time {
	if terminal.LocalAgentSeenAt != nil {
		return start.Add(wait)
	}
	if Building(terminal) {
		return terminal.LocalBuildingSince.Add(wait)
	}
	return start.Add(min(wait, LocalRequestWait))
}

// attachedCall is how to call terminalID's agent attached to this replica,
// nil when none is.
func (h *LocalAgents) attachedCall(terminalID string) agentCall {
	h.mu.Lock()
	defer h.mu.Unlock()
	if agent := h.agents[terminalID]; agent != nil {
		return agent.call
	}
	return nil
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
	return agent, stale, nil
}

// claimRow takes terminalID's row for a socket of this replica from the
// machine boot, in one conditional write, while the row is bound to boot (the
// same machine replaces its stale socket, wherever held) or to no machine yet.
// Every claim binds the row, so of two machines racing only one wins. The
// mirror key is the tab's to announce again.
func (h *LocalAgents) claimRow(terminalID, boot string) (bool, error) {
	result := h.terminalRow(terminalID).Where("local_boot IN ?", []string{"", boot}).
		UpdateColumns(map[string]any{
			"local_agent_addr": h.self, "local_agent_seen_at": time.Now(),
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
	// Last seen now: the sweep counts the tab away from here.
	if err := h.heldRow(agent.terminalID).
		UpdateColumns(map[string]any{"local_agent_addr": "", "local_agent_seen_at": time.Now()}).Error; err != nil {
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

// heldTerminals lists the terminals whose tab this replica holds.
func (h *LocalAgents) heldTerminals() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	ids := make([]string, 0, len(h.agents))
	for id := range h.agents {
		ids = append(ids, id)
	}
	return ids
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
				go a.reportConsoleAttach(reply.Machine)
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
