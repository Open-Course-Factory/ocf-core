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
