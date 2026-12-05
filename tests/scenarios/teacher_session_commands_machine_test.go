package scenarios_test

// The command history a teacher reads, machine by machine in a lab run.

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	groupModels "soli/formations/src/groups/models"
	"soli/formations/src/scenarios/models"
	"soli/formations/src/scenarios/services"
	terminalModels "soli/formations/src/terminalTrainer/models"
)

func TestGetSessionCommands_LabRun_ReadsTheMachineAsked(t *testing.T) {
	db := freshTestDB(t)
	groupID := uuid.New()
	studentID := "student-lab-cmd"
	require.NoError(t, db.Omit("Metadata").Create(&groupModels.GroupMember{
		GroupID: groupID, UserID: studentID, Role: groupModels.GroupMemberRoleMember, JoinedAt: time.Now(), IsActive: true,
	}).Error)
	scenario := models.Scenario{Name: "lab-cmd", Title: "Lab commands", CreatedByID: "c1",
		Machines: models.MainMachineOn(&models.MachineTemplate{InstanceType: "ubuntu:22.04"})}
	require.NoError(t, db.Create(&scenario).Error)
	require.NoError(t, db.Create(&models.ScenarioAssignment{ScenarioID: scenario.ID, GroupID: &groupID, Scope: "group",
		CreatedByID: "c1", IsActive: true}).Error)
	for machine, sessionID := range map[string]string{"main": "sess-lab-main", "router": "sess-lab-router"} {
		require.NoError(t, db.Create(&terminalModels.Terminal{SessionID: sessionID, UserID: studentID, Name: machine,
			State: terminalModels.StateRunning, ExpiresAt: time.Now().Add(time.Hour), LabRunID: "lab-cmd", LabMachine: machine}).Error)
	}
	mainTerminal := "sess-lab-main"
	session := models.ScenarioSession{ScenarioID: scenario.ID, UserID: studentID, Status: "active",
		StartedAt: time.Now(), TerminalSessionID: &mainTerminal}
	require.NoError(t, db.Create(&session).Error)
	tt := newCommandsCapturingTTService([]byte(`{"commands":[]}`))
	dashSvc := services.NewTeacherDashboardService(db, tt, services.NewScenarioSessionService(db, &mockFlagService{}, &mockVerificationService{}))

	_, _, err := dashSvc.GetSessionCommands(groupID, session.ID, "router", 0, 0)
	require.NoError(t, err)
	assert.Equal(t, "sess-lab-router", tt.lastSessionUUID)

	_, _, err = dashSvc.GetSessionCommands(groupID, session.ID, "", 0, 0)
	require.NoError(t, err)
	assert.Equal(t, mainTerminal, tt.lastSessionUUID, "the main machine by default")

	_, _, err = dashSvc.GetSessionCommands(groupID, session.ID, "nowhere", 0, 0)
	assert.ErrorIs(t, err, services.ErrRunMachineMissing)
}
