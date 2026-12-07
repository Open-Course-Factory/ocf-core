package models

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"time"

	entityManagementModels "soli/formations/src/entityManagement/models"

	"github.com/google/uuid"
	"github.com/lib/pq"
)

// LocalMachineRelayPool groups the Wisp relays that carry the internet
// connections of machines in learners' browsers. Relays hold no state, so a
// machine is given every enabled relay of its pool and keeps the first that
// answers.
type LocalMachineRelayPool struct {
	entityManagementModels.BaseModel
	Name string `gorm:"type:varchar(255);not null"`
	// OrganizationIDs are the organizations whose machines go through this
	// pool rather than the default one; empty serves no organization by name.
	OrganizationIDs pq.StringArray `gorm:"type:text[]"`
	// IsDefault marks the pool of every organization that has none of its own.
	IsDefault bool `gorm:"default:false"`
}

// LocalMachineRelay is one relay of a pool: where browsers reach it, and the
// key it pushes its connection logs with.
type LocalMachineRelay struct {
	entityManagementModels.BaseModel
	PoolID uuid.UUID `gorm:"type:uuid;not null;index"`
	// URL is the relay's public WebSocket address, given to browsers as is.
	URL string `gorm:"type:varchar(1000);not null"`
	// EgressAddress is the address sites see the relay's connections come
	// from: what an abuse complaint names.
	EgressAddress string `gorm:"type:varchar(255)"`
	Enabled       bool   `gorm:"not null"`
	// KeyHash is the SHA-256, in hex, of the key the relay pushes logs with.
	KeyHash string `gorm:"type:varchar(64);uniqueIndex"`
	// Key is the plain key, set only on the instance that was just created so
	// the operator sees it once; it is never stored.
	Key string `gorm:"-"`
}

// NewLocalMachineRelayKey sets a fresh key on relay, and its hash.
func NewLocalMachineRelayKey(relay *LocalMachineRelay) {
	relay.Key = rand.Text()
	relay.KeyHash = HashLocalMachineRelayKey(relay.Key)
}

// HashLocalMachineRelayKey is how a relay key is stored and looked up.
func HashLocalMachineRelayKey(key string) string {
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:])
}

// LocalMachineRelayConnection is one connection a relay carried, or refused,
// for a machine in a learner's browser: what an operator needs to answer an
// abuse complaint about the relay's address. Never the content.
type LocalMachineRelayConnection struct {
	entityManagementModels.BaseModel
	RelayID    uuid.UUID `gorm:"type:uuid;not null;index"`
	EgressIP   string    `gorm:"type:varchar(64)"`
	StartedAt  time.Time `gorm:"not null;index"`
	EndedAt    time.Time
	TerminalID string `gorm:"type:varchar(255);index"`
	UserID     string `gorm:"type:varchar(255);index"`
	OrgID      string `gorm:"type:varchar(255)"`
	ClientIP   string `gorm:"type:varchar(64)"`
	ClientPort int
	DestName   string `gorm:"type:varchar(255);index"`
	DestIP     string `gorm:"type:varchar(64)"`
	DestPort   int
	Transport  string `gorm:"type:varchar(8)"`
	BytesUp    int64
	BytesDown  int64
	Verdict    string `gorm:"type:varchar(16)"`
	Reason     string `gorm:"type:varchar(32)"`
}
