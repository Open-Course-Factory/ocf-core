package models

import "gorm.io/gorm"

// RunSessionIDs are the session ids of the lab run sessionID is a machine
// of, every machine's; sessionID alone when it is no lab run's (or unknown).
// A scenario run names its main machine's session: whatever is asked of the
// run through one machine's session (its run, its policies) goes through this.
func RunSessionIDs(db *gorm.DB, sessionID string) ([]string, error) {
	labRuns := db.Model(&Terminal{}).Select("lab_run_id").Where("session_id = ? AND lab_run_id <> ''", sessionID)
	var sessionIDs []string
	if err := db.Model(&Terminal{}).Where("lab_run_id IN (?)", labRuns).Pluck("session_id", &sessionIDs).Error; err != nil {
		return nil, err
	}
	if len(sessionIDs) == 0 {
		return []string{sessionID}, nil
	}
	return sessionIDs, nil
}

// LabRunTitles is the title of the lab each lab run of terminals plays, by
// lab run id, read from the lab itself through the run that holds the lab
// run's terminal: a learner may rename a terminal. One query for the whole
// list; terminals of no lab run are left out.
func LabRunTitles(db *gorm.DB, terminals []Terminal) (map[string]string, error) {
	labRunIDs := make([]string, 0, len(terminals))
	for _, terminal := range terminals {
		if terminal.LabRunID != "" {
			labRunIDs = append(labRunIDs, terminal.LabRunID)
		}
	}
	titles := map[string]string{}
	if len(labRunIDs) == 0 {
		return titles, nil
	}
	var rows []struct {
		LabRunID string
		Title    string
	}
	err := db.Table("terminals").Select("terminals.lab_run_id, scenarios.title").
		Joins("JOIN scenario_sessions ON scenario_sessions.terminal_session_id = terminals.session_id AND scenario_sessions.deleted_at IS NULL").
		Joins("JOIN scenarios ON scenarios.id = scenario_sessions.scenario_id").
		Where("terminals.lab_run_id IN ?", labRunIDs).Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		titles[row.LabRunID] = row.Title
	}
	return titles, nil
}
