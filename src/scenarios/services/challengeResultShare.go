package services

import (
	"fmt"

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
