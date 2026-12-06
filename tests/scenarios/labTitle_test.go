package scenarios_test

// A lab run's machines name their lab, from the lab itself: a learner may
// rename a terminal, so its name cannot say which lab it belongs to.

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	groupModels "soli/formations/src/groups/models"
	terminalModels "soli/formations/src/terminalTrainer/models"
	terminalController "soli/formations/src/terminalTrainer/routes"
)

// renamedLabRun is a launched lab run whose terminals the learner renamed.
func renamedLabRun(t *testing.T) labRunFixture {
	t.Helper()
	f := newLabRunFixture(t, true, 2)
	require.Equal(t, http.StatusOK, f.launch(t).Code)
	require.NoError(t, f.db.Model(&terminalModels.Terminal{}).Where("user_id = ?", f.learner).Update("name", "my machines").Error)
	return f
}

func TestLabTitle_OnTheLearnersSessionList(t *testing.T) {
	f := renamedLabRun(t)
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(func(c *gin.Context) { c.Set("userId", f.learner); c.Set("userRoles", []string{"member"}); c.Next() })
	router.GET("/terminals/user-sessions", terminalController.NewTerminalController(f.db).GetUserSessions)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/terminals/user-sessions", nil))

	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var sessions []map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &sessions))
	require.Len(t, sessions, 2)
	for _, session := range sessions {
		assert.Equal(t, "Lab run", session["lab_title"], "machine %v", session["lab_machine"])
	}
}

func TestLabTitle_OnTheSupervisionWall(t *testing.T) {
	f := renamedLabRun(t)
	group := groupModels.ClassGroup{Name: "lab-title-class", DisplayName: "Lab title class", OwnerUserID: "trainer"}
	require.NoError(t, f.db.Omit("Metadata").Create(&group).Error)
	require.NoError(t, f.db.Omit("Metadata").Create(&groupModels.GroupMember{GroupID: group.ID, UserID: f.learner,
		Role: groupModels.GroupMemberRoleMember, JoinedAt: time.Now(), IsActive: true}).Error)

	sessions, ok := terminalController.ListGroupSupervisionSessions(f.db, group.ID.String(), "admin", true)

	require.True(t, ok)
	require.Len(t, sessions, 2)
	for _, session := range sessions {
		assert.Equal(t, "Lab run", session.LabTitle, "machine %s", session.LabMachine)
	}
}
