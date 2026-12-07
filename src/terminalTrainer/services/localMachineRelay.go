package services

import (
	"crypto/ed25519"
	"encoding/base64"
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

// LocalMachineRelayFor is the relay access of the machine of terminalID, for
// a lab that gives the internet, or nil when that machine stays offline: the
// run has no network (its plan, or a trainer's cut: Terminal.HasNetwork), the
// platform has no signing key, or the machine's pool has no enabled relay.
func LocalMachineRelayFor(db *gorm.DB, terminalID string) *dto.LocalMachineRelayAccess {
	if !models.IsLocalSessionID(terminalID) {
		return nil
	}
	var terminal models.Terminal
	if err := db.Where("session_id = ?", terminalID).First(&terminal).Error; err != nil || !terminal.IsLive() || !terminal.HasNetwork() {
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
