package casdoor

import (
	"errors"
	"fmt"
	"os"
	"strings"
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
	GuestRole         = "guest"
	GuestUserIDPrefix = "guest-"

	guestTokenKeyEnv = "GUEST_TOKEN_KEY"
	guestRunCtxKey   = "guestRun"
)

// ErrGuestTokensDisabled: without a key no guest token is issued or accepted.
var ErrGuestTokensDisabled = errors.New("guest tokens are disabled: " + guestTokenKeyEnv + " is not set")

type guestClaims struct {
	Run string `json:"run"`
	jwt.RegisteredClaims
}

// GuestTokensEnabled reports whether guest tokens can be issued.
func GuestTokensEnabled() bool {
	return os.Getenv(guestTokenKeyEnv) != ""
}

// IssueGuestToken signs the token of guestID for its one run, valid until expiresAt.
func IssueGuestToken(guestID, runID string, expiresAt time.Time) (string, error) {
	key := os.Getenv(guestTokenKeyEnv)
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
	key := os.Getenv(guestTokenKeyEnv)
	if key == "" {
		return nil, ErrGuestTokensDisabled
	}
	var claims guestClaims
	_, err := jwt.ParseWithClaims(token, &claims, func(*jwt.Token) (any, error) {
		return []byte(key), nil
	}, jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()}))
	if err != nil {
		return nil, fmt.Errorf("invalid guest token: %w", err)
	}
	// Valid() checks exp only when present, and neither iss nor aud.
	if claims.Issuer != GuestIssuer || !claims.VerifyAudience(GuestAudience, true) || claims.ExpiresAt == nil ||
		!strings.HasPrefix(claims.Subject, GuestUserIDPrefix) || claims.Run == "" {
		return nil, errors.New("invalid guest token: wrong issuer, audience, expiry, subject or run")
	}
	return &claims, nil
}
