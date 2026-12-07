package dto

import (
	"time"

	"github.com/google/uuid"
)

type CreateLocalMachineRelayPoolInput struct {
	Name            string   `json:"name" mapstructure:"name"`
	OrganizationIDs []string `json:"organization_ids,omitempty" mapstructure:"organization_ids"`
	IsDefault       bool     `json:"is_default,omitempty" mapstructure:"is_default"`
}

type UpdateLocalMachineRelayPoolInput struct {
	Name            *string   `json:"name,omitempty" mapstructure:"name"`
	OrganizationIDs *[]string `json:"organization_ids,omitempty" mapstructure:"organization_ids"`
	IsDefault       *bool     `json:"is_default,omitempty" mapstructure:"is_default"`
}

type LocalMachineRelayPoolOutput struct {
	ID              uuid.UUID `json:"id"`
	Name            string    `json:"name"`
	OrganizationIDs []string  `json:"organization_ids"`
	IsDefault       bool      `json:"is_default"`
	CreatedAt       time.Time `json:"created_at"`
}

type CreateLocalMachineRelayInput struct {
	PoolID        uuid.UUID `json:"pool_id" mapstructure:"pool_id"`
	URL           string    `json:"url" mapstructure:"url"`
	EgressAddress string    `json:"egress_address,omitempty" mapstructure:"egress_address"`
	// Enabled is a pointer so that absent means a relay that serves at once.
	Enabled *bool `json:"enabled,omitempty" mapstructure:"enabled"`
}

type UpdateLocalMachineRelayInput struct {
	URL           *string `json:"url,omitempty" mapstructure:"url"`
	EgressAddress *string `json:"egress_address,omitempty" mapstructure:"egress_address"`
	Enabled       *bool   `json:"enabled,omitempty" mapstructure:"enabled"`
}

type LocalMachineRelayOutput struct {
	ID            uuid.UUID `json:"id"`
	PoolID        uuid.UUID `json:"pool_id"`
	URL           string    `json:"url"`
	EgressAddress string    `json:"egress_address"`
	Enabled       bool      `json:"enabled"`
	// Key is present only in the answer that created the relay: the relay's
	// RELAY_KEY, never shown again.
	Key       string    `json:"key,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

// LocalMachineRelayAccess is what a machine in a learner's browser needs to
// reach the internet: the relays of its pool, in random order so learners
// spread over them, and the token every one of them accepts.
type LocalMachineRelayAccess struct {
	URLs  []string `json:"urls"`
	Token string   `json:"token"`
}

// LocalMachineRelayConnectionOutput is one record of the connection log.
type LocalMachineRelayConnectionOutput struct {
	ID         uuid.UUID `json:"id"`
	RelayID    uuid.UUID `json:"relay_id"`
	EgressIP   string    `json:"egress_ip"`
	StartedAt  time.Time `json:"started_at"`
	EndedAt    time.Time `json:"ended_at"`
	TerminalID string    `json:"terminal_id"`
	UserID     string    `json:"user_id"`
	OrgID      string    `json:"org_id"`
	ClientIP   string    `json:"client_ip"`
	ClientPort int       `json:"client_port"`
	DestName   string    `json:"dest_name"`
	DestIP     string    `json:"dest_ip"`
	DestPort   int       `json:"dest_port"`
	Transport  string    `json:"transport"`
	BytesUp    int64     `json:"bytes_up"`
	BytesDown  int64     `json:"bytes_down"`
	Verdict    string    `json:"verdict"`
	Reason     string    `json:"reason"`
}

// LocalMachineRelayLogPush is what a relay sends every 30 s: the connections
// it closed or refused since its last push, and the terminals it still
// serves (CONTRACT.md, section 2).
type LocalMachineRelayLogPush struct {
	Records []LocalMachineRelayLogRecord `json:"records"`
	// Dropped counts the records the relay lost since its last successful
	// push, its buffer being full.
	Dropped         int      `json:"dropped"`
	ActiveTerminals []string `json:"active_terminals"`
	EgressIP        string   `json:"egress_ip"`
}

type LocalMachineRelayLogRecord struct {
	StartedAt  time.Time `json:"started_at"`
	EndedAt    time.Time `json:"ended_at"`
	Terminal   string    `json:"terminal"`
	User       string    `json:"user"`
	Org        string    `json:"org"`
	ClientIP   string    `json:"client_ip"`
	ClientPort int       `json:"client_port"`
	DestName   string    `json:"dest_name"`
	DestIP     string    `json:"dest_ip"`
	DestPort   int       `json:"dest_port"`
	Transport  string    `json:"transport"`
	BytesUp    int64     `json:"bytes_up"`
	BytesDown  int64     `json:"bytes_down"`
	Verdict    string    `json:"verdict"`
	Reason     string    `json:"reason"`
}

// LocalMachineRelayLogAnswer tells the relay which of its terminals to close.
type LocalMachineRelayLogAnswer struct {
	EndedTerminals []string `json:"ended_terminals"`
}
