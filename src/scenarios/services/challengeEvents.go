package services

import (
	"log/slog"
	"slices"

	genericServices "soli/formations/src/entityManagement/services"
	"soli/formations/src/scenarios/dto"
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
	ChallengeShareChannels  = []string{"linkedin", "x", "facebook", "bluesky", "instagram", "copy", "native", "email"}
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

// RecordChallengeEvent counts one event through the ChallengeEvent entity's
// generic service, as the system: an anonymous count has no owner. A count
// never fails what it counts: an error is logged and dropped.
func RecordChallengeEvent(db *gorm.DB, number int, event, detail, device, level string) {
	input := dto.CreateChallengeEventInput{ChallengeNumber: number, Event: event, Detail: detail, Device: device, Level: level}
	if _, err := genericServices.NewGenericService(db, nil).CreateEntityAsSystem(input, "ChallengeEvent"); err != nil {
		slog.Error("could not count a challenge event", "number", number, "event", event, "err", err)
	}
}

// challengeEventCounts are one challenge's counts, summed three ways.
type challengeEventCounts struct {
	byDevice map[string]map[string]int64 // event → device → count
	byDetail map[string]map[string]int64 // event → detail → count
	byLevel  map[string]map[string]int64 // event → level → count
}

func (c *challengeEventCounts) add(event, detail, device, level string, count int64) {
	addCount(c.byDevice, event, device, count)
	addCount(c.byDetail, event, detail, count)
	addCount(c.byLevel, event, level, count)
}

func addCount(counts map[string]map[string]int64, event, key string, count int64) {
	if counts[event] == nil {
		counts[event] = map[string]int64{}
	}
	counts[event][key] += count
}

// SolvedCounts is each challenge's finished runs, both levels and replays
// included, by number: the real figure the public pages may show.
func SolvedCounts(db *gorm.DB) (map[int]int64, error) {
	var rows []struct {
		ChallengeNumber int
		Count           int64
	}
	if err := db.Model(&models.ChallengeEvent{}).Select("challenge_number, COUNT(*) AS count").
		Where("event = ?", ChallengeEventFinish).Group("challenge_number").Scan(&rows).Error; err != nil {
		return nil, err
	}
	counts := make(map[int]int64, len(rows))
	for _, row := range rows {
		counts[row.ChallengeNumber] = row.Count
	}
	return counts, nil
}

// ReadChallengeStats is every challenge's counts, all time, newest number first.
func ReadChallengeStats(db *gorm.DB) (dto.ChallengeStatsOutput, error) {
	var challenges []models.Challenge
	if err := db.Order("number DESC").Find(&challenges).Error; err != nil {
		return dto.ChallengeStatsOutput{}, err
	}
	var rows []struct {
		ChallengeNumber              int
		Event, Detail, Device, Level string
		Count                        int64
	}
	if err := db.Model(&models.ChallengeEvent{}).Select("challenge_number, event, detail, device, level, COUNT(*) AS count").
		Group("challenge_number, event, detail, device, level").Scan(&rows).Error; err != nil {
		return dto.ChallengeStatsOutput{}, err
	}
	counts := map[int]*challengeEventCounts{}
	for _, row := range rows {
		if counts[row.ChallengeNumber] == nil {
			counts[row.ChallengeNumber] = &challengeEventCounts{
				byDevice: map[string]map[string]int64{}, byDetail: map[string]map[string]int64{}, byLevel: map[string]map[string]int64{},
			}
		}
		counts[row.ChallengeNumber].add(row.Event, row.Detail, row.Device, row.Level, row.Count)
	}
	out := dto.ChallengeStatsOutput{Challenges: make([]dto.ChallengeStats, 0, len(challenges))}
	for _, challenge := range challenges {
		out.Challenges = append(out.Challenges, challengeStats(challenge, counts[challenge.Number]))
	}
	return out, nil
}

func challengeStats(challenge models.Challenge, counts *challengeEventCounts) dto.ChallengeStats {
	stats := dto.ChallengeStats{
		Number: challenge.Number, TitleFr: challenge.TitleFr, TitleEn: challenge.TitleEn, PublishAt: challenge.PublishAt,
		ByDevice: []dto.ChallengeDeviceFunnel{}, ViewsBySource: []dto.ChallengeSourceCount{},
		Refusals: []dto.ChallengeReasonCount{}, Shares: []dto.ChallengeChannelCount{}, ByLevel: []dto.ChallengeLevelFunnel{},
	}
	if counts == nil {
		return stats
	}
	for _, device := range ChallengeDevices {
		funnel := dto.ChallengeDeviceFunnel{Device: device,
			View: counts.byDevice[ChallengeEventView][device], Refused: counts.byDevice[ChallengeEventRefused][device],
			Start: counts.byDevice[ChallengeEventStart][device], Full: counts.byDevice[ChallengeEventFull][device],
			Ready: counts.byDevice[ChallengeEventReady][device], Finish: counts.byDevice[ChallengeEventFinish][device]}
		if funnel != (dto.ChallengeDeviceFunnel{Device: device}) {
			stats.ByDevice = append(stats.ByDevice, funnel)
		}
	}
	for _, source := range ChallengeViewSources {
		if n := counts.byDetail[ChallengeEventView][source]; n > 0 {
			stats.ViewsBySource = append(stats.ViewsBySource, dto.ChallengeSourceCount{Source: source, Count: n})
		}
	}
	for _, reason := range ChallengeRefusalReasons {
		if n := counts.byDetail[ChallengeEventRefused][reason]; n > 0 {
			stats.Refusals = append(stats.Refusals, dto.ChallengeReasonCount{Reason: reason, Count: n})
		}
	}
	for _, channel := range ChallengeShareChannels {
		if n := counts.byDetail[ChallengeEventShare][channel]; n > 0 {
			stats.Shares = append(stats.Shares, dto.ChallengeChannelCount{Channel: channel, Count: n})
		}
	}
	stats.TrainerCTA = counts.byDetail[ChallengeEventTrainerCTA][""]
	for _, level := range []string{models.ChallengeLevelDiscovery, models.ChallengeLevelExpert} {
		funnel := dto.ChallengeLevelFunnel{Level: level, Start: counts.byLevel[ChallengeEventStart][level],
			Ready: counts.byLevel[ChallengeEventReady][level], Finish: counts.byLevel[ChallengeEventFinish][level]}
		if funnel != (dto.ChallengeLevelFunnel{Level: level}) {
			stats.ByLevel = append(stats.ByLevel, funnel)
		}
	}
	return stats
}
