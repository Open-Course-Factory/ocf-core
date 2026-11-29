package casdoor

import (
	"crypto/hmac"
	"crypto/sha256"
	"errors"
	"fmt"
	"log"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v4"
)

// A guest is a visitor running a public challenge without an account. ocf-core
// signs its token itself; it names one run, and Layer 2 lets it reach that
// run's routes only (access.RoutePermission.AllowGuest).
const (
	GuestIssuer       = "ocf-guest"
	GuestAudience     = "ocf"
	// GuestRole is the Casbin subject of every guest; a name no Casdoor
	// role mapping uses.
	GuestRole         = "ocf-guest-run"
	GuestUserIDPrefix = "guest-"

	guestTokenKeyEnv = "GUEST_TOKEN_KEY"
	// guestTokenMinKeyBytes: a shorter HMAC key could be guessed offline from one token.
	guestTokenMinKeyBytes = 32
	guestRunCtxKey   = "guestRun"
)

// ErrGuestTokensDisabled: without a key no guest token is issued or accepted.
var ErrGuestTokensDisabled = errors.New("guest tokens are disabled: " + guestTokenKeyEnv + " is not set or shorter than 32 bytes")

type guestClaims struct {
	Run string `json:"run"`
	jwt.RegisteredClaims
}

// IsGuestUserID reports whether userID is a guest's.
func IsGuestUserID(userID string) bool {
	return strings.HasPrefix(userID, GuestUserIDPrefix)
}

// GuestTokensEnabled reports whether guest tokens can be issued.
func GuestTokensEnabled() bool {
	return guestTokenKey() != ""
}

// guestTokenKey is the signing key, "" when unset or too short to be safe.
func guestTokenKey() string {
	key := os.Getenv(guestTokenKeyEnv)
	if key != "" && len(key) < guestTokenMinKeyBytes {
		shortGuestKeyLogged.Do(func() {
			log.Printf("%s is shorter than %d bytes: guest tokens stay disabled", guestTokenKeyEnv, guestTokenMinKeyBytes)
		})
		return ""
	}
	return key
}

var shortGuestKeyLogged sync.Once

// IssueGuestToken signs the token of guestID for its one run, valid until expiresAt.
func IssueGuestToken(guestID, runID string, expiresAt time.Time) (string, error) {
	key := guestTokenKey()
	if key == "" {
		return "", ErrGuestTokensDisabled
	}
	claims := guestClaims{Run: runID, RegisteredClaims: jwt.RegisteredClaims{
		Issuer:    GuestIssuer,
		Subject:   guestID,
		Audience:  jwt.ClaimStrings{GuestAudience},
		IssuedAt:  jwt.NewNumericDate(time.Now()),
		ExpiresAt: jwt.NewNumericDate(expiresAt),
	}}
	return jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString([]byte(key))
}

// GuestRunOfRequest says whether the request carries a guest token and, if it
// does and the token is genuine, which run it names. A token that claims to be
// a guest's and is not is an error; any other token is not a guest's.
func GuestRunOfRequest(ctx *gin.Context) (runID string, isGuest bool, err error) {
	token, err := extractBearerToken(ctx)
	if err != nil || !claimsGuestIssuer(token) {
		return "", false, nil
	}
	claims, err := parseGuestToken(token)
	if err != nil {
		return "", true, err
	}
	ctx.Set(guestRunCtxKey, claims.Run)
	return claims.Run, true, nil
}

// GuestRun is the run of the guest token already verified on this request.
func GuestRun(ctx *gin.Context) (runID string, isGuest bool) {
	runID = ctx.GetString(guestRunCtxKey)
	return runID, runID != ""
}

// claimsGuestIssuer reads the issuer WITHOUT checking the signature: it only
// picks the verifier, it grants nothing.
func claimsGuestIssuer(token string) bool {
	var claims jwt.RegisteredClaims
	_, _, err := jwt.NewParser().ParseUnverified(token, &claims)
	return err == nil && claims.Issuer == GuestIssuer
}

func parseGuestToken(token string) (*guestClaims, error) {
	return parseGuestTokenWithGrace(token, 0)
}

// GuestRunOfToken reads the run a guest token names, accepting it up to grace
// after its expiry: a visitor who finished a run may keep its result a little
// after the machine and its token are gone. Never use it to authorize a call.
func GuestRunOfToken(token string, grace time.Duration) (runID, guestID string, err error) {
	claims, err := parseGuestTokenWithGrace(token, grace)
	if err != nil {
		return "", "", err
	}
	return claims.Run, claims.Subject, nil
}

func parseGuestTokenWithGrace(token string, grace time.Duration) (*guestClaims, error) {
	key := guestTokenKey()
	if key == "" {
		return nil, ErrGuestTokensDisabled
	}
	var claims guestClaims
	// The signature is checked here, the times below: the expiry with grace.
	_, err := jwt.ParseWithClaims(token, &claims, func(*jwt.Token) (any, error) {
		return []byte(key), nil
	}, jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()}), jwt.WithoutClaimsValidation())
	if err != nil {
		return nil, fmt.Errorf("invalid guest token: %w", err)
	}
	if claims.Issuer != GuestIssuer || !claims.VerifyAudience(GuestAudience, true) || claims.ExpiresAt == nil ||
		!IsGuestUserID(claims.Subject) || claims.Run == "" {
		return nil, errors.New("invalid guest token: wrong issuer, audience, expiry, subject or run")
	}
	now := time.Now()
	if !now.Before(claims.ExpiresAt.Add(grace)) || !claims.VerifyIssuedAt(now, false) || !claims.VerifyNotBefore(now, false) {
		return nil, errors.New("invalid guest token: expired or not valid yet")
	}
	return &claims, nil
}

// GuestKeyDigest is an HMAC-SHA256 of data under the guest token key,
// separated by purpose so that no digest stands for a guest token or for a
// digest of another purpose. A feature of the public challenges uses it to
// rebuild a secret from what it stores, without storing the secret.
func GuestKeyDigest(purpose string, data []byte) ([]byte, error) {
	key := guestTokenKey()
	if key == "" {
		return nil, ErrGuestTokensDisabled
	}
	mac := hmac.New(sha256.New, []byte(key))
	mac.Write([]byte(purpose))
	mac.Write([]byte{0})
	mac.Write(data)
	return mac.Sum(nil), nil
}
