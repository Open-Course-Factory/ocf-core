package services

import (
	"crypto/hmac"
	"fmt"
	"strconv"
	"strings"

	"github.com/google/uuid"
)

// challengeResultSignatureBytes: 128 bits, short enough for a shared link.
const challengeResultSignatureBytes = 16

// SignChallengeResult is the result_share a link carries to show a run of
// scenarioID: "<seconds>.<hints>.<signature>". It signs the scenario, not the
// challenge number, so a time cannot move to another challenge's link. ""
// without CHALLENGE_LINK_KEY.
func SignChallengeResult(scenarioID uuid.UUID, seconds, hints int) string {
	signature, err := signWithChallengeLinkKey(challengeResultMessage(scenarioID, seconds, hints), challengeResultSignatureBytes)
	if err != nil {
		return ""
	}
	return fmt.Sprintf("%d.%d.%s", seconds, hints, signature)
}

func challengeResultMessage(scenarioID uuid.UUID, seconds, hints int) string {
	return fmt.Sprintf("challenge-result:%s:%d:%d", scenarioID, seconds, hints)
}

// ChallengeResult is a run's result a share link carries.
type ChallengeResult struct {
	Seconds, Hints int
}

// VerifiedChallengeResult is the result share carries, if CHALLENGE_LINK_KEY
// signed it for scenarioID.
func VerifiedChallengeResult(scenarioID uuid.UUID, share string) (ChallengeResult, bool) {
	parts := strings.Split(share, ".")
	if len(parts) != 3 {
		return ChallengeResult{}, false
	}
	seconds, errSeconds := strconv.Atoi(parts[0])
	hints, errHints := strconv.Atoi(parts[1])
	if errSeconds != nil || errHints != nil || seconds < 0 || hints < 0 {
		return ChallengeResult{}, false
	}
	signed := SignChallengeResult(scenarioID, seconds, hints)
	if signed == "" || !hmac.Equal([]byte(signed), []byte(share)) {
		return ChallengeResult{}, false
	}
	return ChallengeResult{Seconds: seconds, Hints: hints}, true
}

// Summary writes the result as a shared link reads it: "1 min 40, 2 indices".
func (r ChallengeResult) Summary() string {
	return formatRunTime(r.Seconds) + ", " + frenchHintCount(r.Hints)
}

// frenchHintCount matches the result screen's card: "sans indice", "1 indice".
func frenchHintCount(hints int) string {
	switch hints {
	case 0:
		return "sans indice"
	case 1:
		return "1 indice"
	}
	return fmt.Sprintf("%d indices", hints)
}
