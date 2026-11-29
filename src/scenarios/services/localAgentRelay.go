package services

import (
	"bytes"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// A tab's socket is held by one replica; an engine call made on another is
// relayed to it over the cluster network, as one HTTP request answered when
// the tab answers.

// LocalAgentRelayPath is the relay route, mounted outside /api/v1: no learner
// calls it, a peer replica does, with the shared secret.
const LocalAgentRelayPath = "/internal/local-agents/call"

const (
	relaySecretHeader = "X-Local-Agent-Relay-Secret"
	// relayGrace is what a relayed answer may take beyond the tab's own wait.
	relayGrace = 5 * time.Second
	// maxRelayedCall bounds a relayed request: a pushed file travels in it.
	maxRelayedCall = 1 << 20
)

type relayedCall struct {
	TerminalID string       `json:"terminal_id"`
	Request    agentRequest `json:"request"`
	WaitMS     int64        `json:"wait_ms"`
}

// RelayHandler answers a peer's relayed call with the tab this replica holds:
// 200 and the tab's reply, 404 when it holds no tab for the terminal (any
// more), 502 and the error when the tab did not answer. Without a relay
// secret configured it refuses everything.
func (h *LocalAgents) RelayHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !h.relaying() || subtle.ConstantTimeCompare([]byte(h.relaySecret), []byte(r.Header.Get(relaySecretHeader))) != 1 {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		var in relayedCall
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxRelayedCall)).Decode(&in); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		h.mu.Lock()
		agent := h.agents[in.TerminalID]
		h.mu.Unlock()
		if agent == nil {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		reply, err := agent.call(in.Request, time.Duration(in.WaitMS)*time.Millisecond)
		switch {
		case errors.Is(err, ErrNoMachineAgent):
			w.WriteHeader(http.StatusNotFound)
		case err != nil:
			http.Error(w, err.Error(), http.StatusBadGateway)
		default:
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(reply)
		}
	}
}

// relayTo calls terminalID's agent through the replica at addr. A replica
// unreachable, refusing, or no longer holding the tab is no machine.
func (h *LocalAgents) relayTo(addr, terminalID string) agentCall {
	return func(req agentRequest, wait time.Duration) (agentReply, error) {
		body, err := json.Marshal(relayedCall{TerminalID: terminalID, Request: req, WaitMS: wait.Milliseconds()})
		if err != nil {
			return agentReply{}, err
		}
		httpReq, err := http.NewRequest(http.MethodPost, "http://"+addr+LocalAgentRelayPath, bytes.NewReader(body))
		if err != nil {
			return agentReply{}, err
		}
		httpReq.Header.Set("Content-Type", "application/json")
		httpReq.Header.Set(relaySecretHeader, h.relaySecret)
		resp, err := (&http.Client{Timeout: wait + relayGrace}).Do(httpReq)
		if err != nil {
			return agentReply{}, fmt.Errorf("%w: relay to %s: %v", ErrNoMachineAgent, addr, err)
		}
		defer resp.Body.Close()
		answer := io.LimitReader(resp.Body, 2*MaxAgentMessage)
		switch resp.StatusCode {
		case http.StatusOK:
			var reply agentReply
			return reply, json.NewDecoder(answer).Decode(&reply)
		case http.StatusBadGateway:
			text, _ := io.ReadAll(answer)
			return agentReply{}, errors.New(strings.TrimSpace(string(text)))
		case http.StatusNotFound:
			return agentReply{}, ErrNoMachineAgent
		}
		return agentReply{}, fmt.Errorf("%w: relay to %s: status %d", ErrNoMachineAgent, addr, resp.StatusCode)
	}
}
