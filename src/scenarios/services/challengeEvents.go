package services

import (
	"log/slog"
	"slices"

	"soli/formations/src/scenarios/models"

	"gorm.io/gorm"
)

// The devices and events of challenge_events: the one list the public route,
// the server's writers and the statistics read.
const DeviceUnknown = "unknown"

var ChallengeDevices = []string{"phone", "tablet", "desktop", DeviceUnknown}

// Events only the server writes; the public route refuses them.
const (
	ChallengeEventStart  = "start"
	ChallengeEventFull   = "full"
	ChallengeEventReady  = "ready"
	ChallengeEventFinish = "finish"
)

// Events the browser reports, with the details each one accepts.
const (
	ChallengeEventView       = "view"
	ChallengeEventRefused    = "refused"
	ChallengeEventShare      = "share"
	ChallengeEventTrainerCTA = "trainer_cta"
)

var (
	ChallengeViewSources    = []string{"linkedin", "x", "facebook", "bluesky", "instagram", "labinux", "email", "direct", "other"}
	ChallengeRefusalReasons = []string{"device", "browser", "memory"}
	ChallengeShareChannels  = []string{"linkedin", "x", "facebook", "bluesky", "instagram", "copy", "native"}
)

var browserChallengeEvents = map[string][]string{
	ChallengeEventView:       ChallengeViewSources,
	ChallengeEventRefused:    ChallengeRefusalReasons,
	ChallengeEventShare:      ChallengeShareChannels,
	ChallengeEventTrainerCTA: {""},
}

// IsBrowserChallengeEvent says whether the public route may record this event.
func IsBrowserChallengeEvent(event, detail, device string) bool {
	details, ok := browserChallengeEvents[event]
	return ok && slices.Contains(details, detail) && slices.Contains(ChallengeDevices, device)
}

// ChallengeDevice is device when it is one of ChallengeDevices, else unknown.
func ChallengeDevice(device string) string {
	if slices.Contains(ChallengeDevices, device) {
		return device
	}
	return DeviceUnknown
}

// RecordChallengeEvent counts one event. A count never fails what it counts:
// an error is logged and dropped.
func RecordChallengeEvent(db *gorm.DB, number int, event, detail, device string) {
	row := models.ChallengeEvent{ChallengeNumber: number, Event: event, Detail: detail, Device: device}
	if err := db.Create(&row).Error; err != nil {
		slog.Error("could not count a challenge event", "number", number, "event", event, "err", err)
	}
}
