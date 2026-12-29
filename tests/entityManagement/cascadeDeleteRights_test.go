package entityManagement_tests

import (
	"testing"

	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	access "soli/formations/src/auth/access"
	"soli/formations/src/auth/access/rules"
	"soli/formations/src/courses/models"
	"soli/formations/src/entityManagement/hooks"
	entityManagementModels "soli/formations/src/entityManagement/models"
)

// Once Course and Chapter declare owner rules (step 6), a member deleting
// another member's course is refused before the cascade runs: the cascade
// deletes chapters as the system, so running it first would delete the
// owner's chapters even though the course delete is refused. The rule hooks
// are registered after the course hooks, as main.go does.
func TestCascadeDelete_OtherMembersCourse_IsRefusedAndKeepsItsChapters(t *testing.T) {
	db, service := setupCascadeDeleteTestWithHooks(t)
	t.Cleanup(hooks.GlobalHookRegistry.ClearAllHooks)
	for _, entity := range []string{"Course", "Chapter"} {
		require.NoError(t, hooks.GlobalHookRegistry.RegisterHook(hooks.NewRuleHook(entity, access.EntityAccess{Write: rules.Owner("OwnerIDs")})))
	}
	owned := entityManagementModels.BaseModel{ID: uuid.New(), OwnerIDs: pq.StringArray{"user-A"}}
	course := &models.Course{BaseModel: owned, Name: "A's course", Title: "A's course"}
	require.NoError(t, db.Create(course).Error)
	chapter := &models.Chapter{BaseModel: entityManagementModels.BaseModel{ID: uuid.New(), OwnerIDs: pq.StringArray{"user-A"}}, Title: "A's chapter"}
	require.NoError(t, db.Create(chapter).Error)
	require.NoError(t, db.Create(&models.CourseChapters{CourseID: course.ID, ChapterID: chapter.ID, Order: 1}).Error)

	err := service.DeleteEntityWithUser(course.ID, course, false, "user-B", access.RoleMember)

	assert.Error(t, err)
	var courses, chapters int64
	db.Model(&models.Course{}).Count(&courses)
	db.Model(&models.Chapter{}).Count(&chapters)
	assert.Equal(t, int64(1), courses)
	assert.Equal(t, int64(1), chapters, "the refused delete's cascade removed the owner's chapters")
}
