package services

import (
	"crypto/hmac"
	"fmt"
	"strconv"
	"strings"

	"soli/formations/src/scenarios/models"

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

// ChallengeResult is a run's result a share link carries, and the level it was run at.
type ChallengeResult struct {
	Seconds, Hints int
	Level          string
}

// VerifiedChallengeResult is the result share carries, if CHALLENGE_LINK_KEY
// signed it for the scenario of one of challenge's levels: that level's.
func VerifiedChallengeResult(challenge *models.Challenge, share string) (ChallengeResult, bool) {
	for _, level := range []string{models.ChallengeLevelDiscovery, models.ChallengeLevelExpert} {
		scenarioID, ok := challenge.LevelScenarioID(level)
		if !ok {
			continue
		}
		if result, ok := verifiedScenarioResult(scenarioID, share); ok {
			result.Level = level
			return result, true
		}
	}
	return ChallengeResult{}, false
}

// verifiedScenarioResult is the result share carries, if CHALLENGE_LINK_KEY
// signed it for scenarioID.
func verifiedScenarioResult(scenarioID uuid.UUID, share string) (ChallengeResult, bool) {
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
func (r ChallengeResult) Summary(words ShareWords) string {
	return formatRunTime(r.Seconds) + ", " + words.HintCount(r.Hints)
}
