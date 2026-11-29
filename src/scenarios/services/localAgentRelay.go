package services

import (
	"bytes"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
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

type relayedAnswer struct {
	Reply agentReply `json:"reply"`
	// NoAgent: the replica holds no socket for the terminal (any more).
	NoAgent bool   `json:"no_agent,omitempty"`
	Error   string `json:"error,omitempty"`
}

// RelayHandler answers a peer's relayed call with the tab this replica holds.
// Without a relay secret configured it refuses everything.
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
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(h.answerRelayedCall(in))
	}
}

func (h *LocalAgents) answerRelayedCall(in relayedCall) relayedAnswer {
	h.mu.Lock()
	agent := h.agents[in.TerminalID]
	h.mu.Unlock()
	if agent == nil {
		return relayedAnswer{NoAgent: true}
	}
	reply, err := agent.call(in.Request, time.Duration(in.WaitMS)*time.Millisecond)
	switch {
	case errors.Is(err, ErrNoMachineAgent):
		return relayedAnswer{NoAgent: true}
	case err != nil:
		return relayedAnswer{Error: err.Error()}
	}
	return relayedAnswer{Reply: reply}
}

// relayTo calls terminalID's agent through the replica at addr. A replica
// unreachable, refusing, or no longer holding the tab is no machine.
func (h *LocalAgents) relayTo(addr, terminalID string) agentCall {
	return func(req agentRequest, wait time.Duration) (agentReply, error) {
		answer, err := h.postRelayedCall(addr, relayedCall{TerminalID: terminalID, Request: req, WaitMS: wait.Milliseconds()}, wait+relayGrace)
		switch {
		case err != nil:
			return agentReply{}, fmt.Errorf("%w: relay to %s: %v", ErrNoMachineAgent, addr, err)
		case answer.NoAgent:
			return agentReply{}, ErrNoMachineAgent
		case answer.Error != "":
			return agentReply{}, errors.New(answer.Error)
		}
		return answer.Reply, nil
	}
}

func (h *LocalAgents) postRelayedCall(addr string, call relayedCall, timeout time.Duration) (relayedAnswer, error) {
	body, err := json.Marshal(call)
	if err != nil {
		return relayedAnswer{}, err
	}
	req, err := http.NewRequest(http.MethodPost, "http://"+addr+LocalAgentRelayPath, bytes.NewReader(body))
	if err != nil {
		return relayedAnswer{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(relaySecretHeader, h.relaySecret)
	resp, err := (&http.Client{Timeout: timeout}).Do(req)
	if err != nil {
		return relayedAnswer{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return relayedAnswer{}, fmt.Errorf("status %d", resp.StatusCode)
	}
	var answer relayedAnswer
	err = json.NewDecoder(io.LimitReader(resp.Body, 2*MaxAgentMessage)).Decode(&answer)
	return answer, err
}
