package services

import (
	"github.com/google/uuid"
	"gorm.io/gorm"

	"soli/formations/src/scenarios/models"
)

// StepCounts is how many steps each of these scenarios has; one without steps
// is not in the map.
func StepCounts(db *gorm.DB, scenarioIDs []uuid.UUID) (map[uuid.UUID]int, error) {
	counts := map[uuid.UUID]int{}
	if len(scenarioIDs) == 0 {
		return counts, nil
	}
	var rows []struct {
		ScenarioID uuid.UUID
		Steps      int
	}
	err := db.Model(&models.ScenarioStep{}).Select("scenario_id, COUNT(*) AS steps").
		Where("scenario_id IN ?", scenarioIDs).Group("scenario_id").Scan(&rows).Error
	for _, row := range rows {
		counts[row.ScenarioID] = row.Steps
	}
	return counts, err
}
