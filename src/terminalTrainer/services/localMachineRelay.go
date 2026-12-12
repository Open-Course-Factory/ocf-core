package services

import (
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	configRepositories "soli/formations/src/configuration/repositories"
	"soli/formations/src/terminalTrainer/dto"
	"soli/formations/src/terminalTrainer/models"
	"soli/formations/src/utils"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

// LocalMachineRelaySigningKeyEnv holds core's Ed25519 seed, base64: the key
// relay tokens are signed with. Unset, no machine gets a relay.
const LocalMachineRelaySigningKeyEnv = "LOCAL_MACHINE_RELAY_SIGNING_KEY"

// The caps a relay enforces on one machine, from Platform Settings.
const (
	LocalMachineRelayStreamsKey = "local_machine_relay_streams"
	LocalMachineRelayKbpsKey    = "local_machine_relay_kbps"
	LocalMachineRelayIdleKey    = "local_machine_relay_idle_seconds"
)

// LocalMachineRelayLogRetentionDaysKey is how long connection records are kept.
const LocalMachineRelayLogRetentionDaysKey = "local_machine_relay_log_retention_days"

// LocalMachineRelayLogRetention reads the retention of the relays' connection
// records: a year unless Platform Settings say otherwise.
func LocalMachineRelayLogRetention(db *gorm.DB) time.Duration {
	return time.Duration(platformInt(db, LocalMachineRelayLogRetentionDaysKey, 365)) * 24 * time.Hour
}

// LocalMachineRelayFor is the relay access of the machine of terminalID, for
// a lab that gives the internet, as readerID reads the run, or nil when that
// machine stays offline: the run has no network (its plan, or a trainer's cut:
// Terminal.HasNetwork), the platform has no signing key, or the machine's pool
// has no enabled relay. Only the machine's learner gets one: the token reaches
// the internet in their name, so an administrator reading the run gets none.
func LocalMachineRelayFor(db *gorm.DB, terminalID, readerID string) *dto.LocalMachineRelayAccess {
	if !models.IsLocalSessionID(terminalID) {
		return nil
	}
	var terminal models.Terminal
	if err := db.Where("session_id = ?", terminalID).First(&terminal).Error; err != nil ||
		terminal.UserID != readerID || !terminal.IsLive() || !terminal.HasNetwork() {
		return nil
	}
	key := localMachineRelaySigningKey()
	if key == nil {
		return nil
	}
	orgID := ""
	if terminal.OrganizationID != nil {
		orgID = terminal.OrganizationID.String()
	}
	pool, urls := localMachineRelayPoolOf(db, orgID)
	if len(urls) == 0 {
		return nil
	}
	token, err := signLocalMachineRelayToken(db, key, pool.ID.String(), terminal, orgID)
	if err != nil {
		utils.Error("signing the relay token of %s: %v", terminalID, err)
		return nil
	}
	rand.Shuffle(len(urls), func(i, j int) { urls[i], urls[j] = urls[j], urls[i] })
	return &dto.LocalMachineRelayAccess{URLs: urls, Token: token}
}

// localMachineRelaySigningKey reads core's signing key; nil when it is unset
// or unreadable, which switches relays off rather than failing a start.
func localMachineRelaySigningKey() ed25519.PrivateKey {
	encoded := os.Getenv(LocalMachineRelaySigningKeyEnv)
	if encoded == "" {
		return nil
	}
	seed, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil || len(seed) != ed25519.SeedSize {
		utils.Error("%s is not the base64 of a %d-byte Ed25519 seed: relays are off", LocalMachineRelaySigningKeyEnv, ed25519.SeedSize)
		return nil
	}
	return ed25519.NewKeyFromSeed(seed)
}

// localMachineRelayPoolOf is the pool that carries orgID's machines, with the
// URLs of its enabled relays: the pool that names orgID, else the default
// one. An organization with a pool of its own never falls back to the
// default: its traffic leaves from its own relays or not at all.
//
// ponytail: every pool is read to pick one; pools are a handful.
func localMachineRelayPoolOf(db *gorm.DB, orgID string) (models.LocalMachineRelayPool, []string) {
	var pools []models.LocalMachineRelayPool
	if err := db.Order("created_at").Find(&pools).Error; err != nil {
		utils.Error("reading the local machine relay pools: %v", err)
		return models.LocalMachineRelayPool{}, nil
	}
	index := slices.IndexFunc(pools, func(p models.LocalMachineRelayPool) bool {
		return orgID != "" && slices.Contains(p.OrganizationIDs, orgID)
	})
	if index < 0 {
		index = slices.IndexFunc(pools, func(p models.LocalMachineRelayPool) bool { return p.IsDefault })
	}
	if index < 0 {
		return models.LocalMachineRelayPool{}, nil
	}
	var urls []string
	if err := db.Model(&models.LocalMachineRelay{}).Where("pool_id = ? AND enabled = ?", pools[index].ID, true).
		Order("created_at").Pluck("url", &urls).Error; err != nil {
		utils.Error("reading the relays of pool %s: %v", pools[index].ID, err)
		return models.LocalMachineRelayPool{}, nil
	}
	return pools[index], urls
}

// signLocalMachineRelayToken is the token of CONTRACT.md: a relay of poolID
// checks it with core's public key alone, so it carries everything the relay
// enforces, and dies with the terminal.
func signLocalMachineRelayToken(db *gorm.DB, key ed25519.PrivateKey, poolID string, terminal models.Terminal, orgID string) (string, error) {
	claims := jwt.MapClaims{
		"iss": "ocf-core",
		"aud": poolID, // a plain string, as the contract says, not RegisteredClaims' array
		"sub": terminal.SessionID,
		"uid": terminal.UserID,
		"org": orgID,
		"caps": map[string]int{
			"streams": platformInt(db, LocalMachineRelayStreamsKey, 64),
			"kbps":    platformInt(db, LocalMachineRelayKbpsKey, 20000),
			"idle_s":  platformInt(db, LocalMachineRelayIdleKey, 600),
		},
		"iat": time.Now().Unix(),
		"exp": terminal.ExpiresAt.Unix(),
	}
	return jwt.NewWithClaims(jwt.SigningMethodEdDSA, claims).SignedString(key)
}

// platformInt reads a positive number from Platform Settings; a missing,
// blank, unreadable or non-positive value gives fallback.
func platformInt(db *gorm.DB, key string, fallback int) int {
	feature, err := configRepositories.NewFeatureRepository(db).GetFeatureByKey(key)
	if err != nil {
		return fallback
	}
	if n, err := strconv.Atoi(strings.TrimSpace(feature.Value)); err == nil && n > 0 {
		return n
	}
	return fallback
}

// LocalMachineRelayPublicKey is the key relays verify tokens with, base64,
// for their RELAY_CORE_PUBLIC_KEY; false when the platform has no signing key.
func LocalMachineRelayPublicKey() (string, bool) {
	key := localMachineRelaySigningKey()
	if key == nil {
		return "", false
	}
	return base64.StdEncoding.EncodeToString(key.Public().(ed25519.PublicKey)), true
}

// ErrUnknownLocalMachineRelayKey refuses a log push no relay's key matches.
var ErrUnknownLocalMachineRelayKey = errors.New("unknown relay key")

// MaxLocalMachineRelayLogRecords bounds one push (CONTRACT.md).
const MaxLocalMachineRelayLogRecords = 1000

// LocalMachineRelayByKey is the relay that holds relayKey. A disabled relay
// is found too: it still pushes the logs of connections opened before.
func LocalMachineRelayByKey(db *gorm.DB, relayKey string) (models.LocalMachineRelay, error) {
	var relay models.LocalMachineRelay
	if relayKey == "" || db.Where("key_hash = ?", models.HashLocalMachineRelayKey(relayKey)).First(&relay).Error != nil {
		return relay, ErrUnknownLocalMachineRelayKey
	}
	return relay, nil
}

// ErrUnknownLocalMachineRelay answers a key rotation for a relay that does not exist.
var ErrUnknownLocalMachineRelay = errors.New("unknown relay")

// RotateLocalMachineRelayKey gives the relay a new key and returns it: the
// old key stops working as soon as its hash is replaced.
func RotateLocalMachineRelayKey(db *gorm.DB, relayID uuid.UUID) (string, error) {
	var relay models.LocalMachineRelay
	models.NewLocalMachineRelayKey(&relay)
	result := db.Model(&models.LocalMachineRelay{}).Where("id = ?", relayID).Update("key_hash", relay.KeyHash)
	if result.Error != nil {
		return "", result.Error
	}
	if result.RowsAffected == 0 {
		return "", ErrUnknownLocalMachineRelay
	}
	return relay.Key, nil
}

// RecordLocalMachineRelayConnections stores the connection records relay
// pushed; the records it lost on its side are only logged.
func RecordLocalMachineRelayConnections(db *gorm.DB, relay models.LocalMachineRelay, push dto.LocalMachineRelayLogPush) error {
	if push.Dropped > 0 {
		utils.Warn("relay %s (%s) lost %d connection records: its buffer was full", relay.ID, relay.URL, push.Dropped)
	}
	if len(push.Records) == 0 {
		return nil
	}
	if err := db.CreateInBatches(connectionRows(relay.ID, push), 200).Error; err != nil {
		return fmt.Errorf("store the connection records: %w", err)
	}
	return nil
}

func connectionRows(relayID uuid.UUID, push dto.LocalMachineRelayLogPush) []models.LocalMachineRelayConnection {
	rows := make([]models.LocalMachineRelayConnection, len(push.Records))
	for i, r := range push.Records {
		rows[i] = models.LocalMachineRelayConnection{
			RelayID: relayID, EgressIP: push.EgressIP, StartedAt: r.StartedAt, EndedAt: r.EndedAt,
			TerminalID: r.Terminal, UserID: r.User, OrgID: r.Org, ClientIP: r.ClientIP, ClientPort: r.ClientPort,
			DestName: r.DestName, DestIP: r.DestIP, DestPort: r.DestPort, Transport: r.Transport,
			BytesUp: r.BytesUp, BytesDown: r.BytesDown, Verdict: r.Verdict, Reason: r.Reason,
		}
	}
	return rows
}

// EndedLocalMachines is the part of terminalIDs whose machine may no longer
// use a relay: ended, unknown, or with its network cut (Terminal.HasNetwork).
// The error of a failed read comes with an empty list: the caller decides
// whether that closes nothing (LocalMachineRelayLogAnswer).
func EndedLocalMachines(db *gorm.DB, terminalIDs []string) ([]string, error) {
	ended := []string{}
	if len(terminalIDs) == 0 {
		return ended, nil
	}
	var terminals []models.Terminal
	if err := db.Where("session_id IN ?", terminalIDs).Find(&terminals).Error; err != nil {
		return ended, fmt.Errorf("read the terminals a relay serves: %w", err)
	}
	online := map[string]bool{}
	for _, t := range terminals {
		online[t.SessionID] = t.IsLive() && t.HasNetwork()
	}
	for _, id := range terminalIDs {
		if !online[id] {
			ended = append(ended, id)
		}
	}
	return ended, nil
}
