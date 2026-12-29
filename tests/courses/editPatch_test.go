package courses_test

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"

	registration "soli/formations/src/courses/entityRegistration"
	"soli/formations/src/courses/models"
	ems "soli/formations/src/entityManagement/entityManagementService"
	"soli/formations/src/entityManagement/hooks"
	controller "soli/formations/src/entityManagement/routes"
)

// patchThroughGenericHandler sends body to the real generic EditEntity handler,
// with only the given registration loaded, and returns the response.
func patchThroughGenericHandler(t *testing.T, db *gorm.DB, register func(*ems.EntityRegistrationService), resource, id, body string) *httptest.ResponseRecorder {
	t.Helper()
	prevSvc, prevHooks := ems.GlobalEntityRegistrationService, hooks.GlobalHookRegistry
	ems.GlobalEntityRegistrationService = ems.NewEntityRegistrationService()
	hooks.GlobalHookRegistry = hooks.NewHookRegistry()
	t.Cleanup(func() { ems.GlobalEntityRegistrationService, hooks.GlobalHookRegistry = prevSvc, prevHooks })
	register(ems.GlobalEntityRegistrationService)

	gin.SetMode(gin.TestMode)
	r := gin.New()
	gc := controller.NewGenericController(db, nil)
	r.PATCH("/api/v1/"+resource+"/:id", func(c *gin.Context) { gc.EditEntity(c) })
	req := httptest.NewRequest(http.MethodPatch, "/api/v1/"+resource+"/"+id, bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func newEditPatchDB(t *testing.T, entities ...any) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(entities...))
	return db
}

func fullCourse() models.Course {
	return models.Course{
		Name: "linux", Category: "sysadmin", Version: "1", Title: "Linux",
		Subtitle: "Basics", Header: "head", Footer: "foot", Logo: "logo.png",
		Description: "desc", Prelude: "prelude", LearningObjectives: "objectives",
	}
}

func TestCoursePatch_EditorBody_KeepsUnsentFields(t *testing.T) {
	db := newEditPatchDB(t, &models.Course{})
	course := fullCourse()
	require.NoError(t, db.Create(&course).Error)

	// The body CourseEditor.vue sends when a course node is saved.
	w := patchThroughGenericHandler(t, db, registration.RegisterCourse, "courses", course.ID.String(),
		`{"title":"Linux 2","name":"linux","version":"2","content":"","description":"new desc"}`)
	require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())

	var got models.Course
	require.NoError(t, db.First(&got, "id = ?", course.ID).Error)
	assert.Equal(t, "Linux 2", got.Title)
	assert.Equal(t, "2", got.Version)
	assert.Equal(t, "new desc", got.Description)
	assert.Equal(t, "sysadmin", got.Category)
	assert.Equal(t, "Basics", got.Subtitle)
	assert.Equal(t, "head", got.Header)
	assert.Equal(t, "foot", got.Footer)
	assert.Equal(t, "logo.png", got.Logo)
	assert.Equal(t, "prelude", got.Prelude)
	assert.Equal(t, "objectives", got.LearningObjectives)
}

func TestCoursePatch_CourseModalBody_StoresEveryKeyItSends(t *testing.T) {
	// Same order as AutoMigrateAll: the join table carries an order column.
	db := newEditPatchDB(t, &models.Page{}, &models.Section{}, &models.Chapter{}, &models.Course{}, &models.CourseChapters{})
	require.NoError(t, db.SetupJoinTable(&models.Course{}, "Chapters", &models.CourseChapters{}))
	course := fullCourse()
	course.Chapters = []*models.Chapter{{Title: "intro"}}
	require.NoError(t, db.Create(&course).Error)

	// The body EntityModal sends from the courses store fieldList (keyed as
	// CourseOutput returns them), plus a chapters key that must not reach the
	// association.
	w := patchThroughGenericHandler(t, db, registration.RegisterCourse, "courses", course.ID.String(), `{
		"id":"`+course.ID.String()+`","name":"linux2","author_email":"a@example.org","category":"devops",
		"version":"3","title":"T","subtitles":"S","header":"H","footer":"F","logo":"L",
		"description":"D","prelude":"P","learning_objectives":"O","chapters":[]}`)
	require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())

	var got models.Course
	require.NoError(t, db.Preload("Chapters").First(&got, "id = ?", course.ID).Error)
	assert.Equal(t, models.Course{Name: "linux2", Category: "devops", Version: "3", Title: "T", Subtitle: "S",
		Header: "H", Footer: "F", Logo: "L", Description: "D", Prelude: "P", LearningObjectives: "O"},
		models.Course{Name: got.Name, Category: got.Category, Version: got.Version, Title: got.Title, Subtitle: got.Subtitle,
			Header: got.Header, Footer: got.Footer, Logo: got.Logo, Description: got.Description, Prelude: got.Prelude,
			LearningObjectives: got.LearningObjectives})
	require.Len(t, got.Chapters, 1, "a PATCH must not touch the chapters association")
}

func TestCoursePatch_EmptyString_ClearsThatFieldOnly(t *testing.T) {
	db := newEditPatchDB(t, &models.Course{})
	course := fullCourse()
	require.NoError(t, db.Create(&course).Error)

	w := patchThroughGenericHandler(t, db, registration.RegisterCourse, "courses", course.ID.String(), `{"subtitles":""}`)
	require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())

	var got models.Course
	require.NoError(t, db.First(&got, "id = ?", course.ID).Error)
	assert.Empty(t, got.Subtitle)
	assert.Equal(t, "head", got.Header)
}

func TestThemePatch_NameOnly_KeepsUnsentFields(t *testing.T) {
	db := newEditPatchDB(t, &models.Theme{})
	theme := models.Theme{Name: "dark", Repository: "https://git.example.org/theme", RepositoryBranch: "main", Size: "16:9"}
	require.NoError(t, db.Create(&theme).Error)

	w := patchThroughGenericHandler(t, db, registration.RegisterTheme, "themes", theme.ID.String(), `{"name":"light"}`)
	require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())

	var got models.Theme
	require.NoError(t, db.First(&got, "id = ?", theme.ID).Error)
	assert.Equal(t, "light", got.Name)
	assert.Equal(t, "https://git.example.org/theme", got.Repository)
	assert.Equal(t, "main", got.RepositoryBranch)
	assert.Equal(t, "16:9", got.Size)
}

func TestThemePatch_ThemeModalBody_StoresEveryKeyItSends(t *testing.T) {
	db := newEditPatchDB(t, &models.Theme{})
	theme := models.Theme{Name: "dark", Repository: "r", RepositoryBranch: "main", Size: "16:9"}
	require.NoError(t, db.Create(&theme).Error)

	w := patchThroughGenericHandler(t, db, registration.RegisterTheme, "themes", theme.ID.String(),
		`{"id":"`+theme.ID.String()+`","name":"light","repository":"r2","repositoryBranch":"dev","size":"4:3"}`)
	require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())

	var got models.Theme
	require.NoError(t, db.First(&got, "id = ?", theme.ID).Error)
	assert.Equal(t, []string{"light", "r2", "dev", "4:3"}, []string{got.Name, got.Repository, got.RepositoryBranch, got.Size})
}

func TestSchedulePatch_FrontMatterOnly_KeepsName(t *testing.T) {
	db := newEditPatchDB(t, &models.Schedule{})
	schedule := models.Schedule{Name: "day", FrontMatterContent: []string{"a: 1"}}
	require.NoError(t, db.Create(&schedule).Error)

	w := patchThroughGenericHandler(t, db, registration.RegisterSchedule, "schedules", schedule.ID.String(),
		`{"front_matter_content":["b: 2","c: 3"]}`)
	require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())

	var got models.Schedule
	require.NoError(t, db.First(&got, "id = ?", schedule.ID).Error)
	assert.Equal(t, "day", got.Name)
	assert.Equal(t, []string{"b: 2", "c: 3"}, got.FrontMatterContent)
}

func TestSessionPatch_TitleOnly_KeepsUnsentFields(t *testing.T) {
	db := newEditPatchDB(t, &models.Session{})
	start := time.Date(2026, 3, 2, 9, 0, 0, 0, time.UTC)
	end := start.Add(7 * time.Hour)
	session := models.Session{CourseId: "course-a", GroupId: "group-a", Title: "Day 1", Beginning: start, End: end}
	require.NoError(t, db.Create(&session).Error)

	w := patchThroughGenericHandler(t, db, registration.RegisterSession, "sessions", session.ID.String(), `{"title":"Day one"}`)
	require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())

	var got models.Session
	require.NoError(t, db.First(&got, "id = ?", session.ID).Error)
	assert.Equal(t, "Day one", got.Title)
	assert.Equal(t, "course-a", got.CourseId)
	assert.Equal(t, "group-a", got.GroupId)
	assert.True(t, start.Equal(got.Beginning), got.Beginning)
	assert.True(t, end.Equal(got.End), got.End)
}

func TestSessionPatch_StartTime_IsStored(t *testing.T) {
	db := newEditPatchDB(t, &models.Session{})
	session := models.Session{Title: "Day 1", Beginning: time.Date(2026, 3, 2, 9, 0, 0, 0, time.UTC)}
	require.NoError(t, db.Create(&session).Error)

	w := patchThroughGenericHandler(t, db, registration.RegisterSession, "sessions", session.ID.String(), `{"startTime":"2026-03-03T08:30:00Z"}`)
	require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())

	var got models.Session
	require.NoError(t, db.First(&got, "id = ?", session.ID).Error)
	assert.True(t, time.Date(2026, 3, 3, 8, 30, 0, 0, time.UTC).Equal(got.Beginning), got.Beginning)
	assert.Equal(t, "Day 1", got.Title)
}

func TestThemePatch_EmptyBody_ChangesNothing(t *testing.T) {
	db := newEditPatchDB(t, &models.Theme{})
	theme := models.Theme{Name: "dark", Repository: "r", RepositoryBranch: "main", Size: "16:9"}
	require.NoError(t, db.Create(&theme).Error)

	w := patchThroughGenericHandler(t, db, registration.RegisterTheme, "themes", theme.ID.String(), `{}`)
	require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())

	var got models.Theme
	require.NoError(t, db.First(&got, "id = ?", theme.ID).Error)
	assert.Equal(t, []string{"dark", "r", "main", "16:9"}, []string{got.Name, got.Repository, got.RepositoryBranch, got.Size})
}

func TestPagePatch_ParentSectionTitle_IsIgnored(t *testing.T) {
	db := newEditPatchDB(t, &models.Page{})
	page := models.Page{Order: 1}
	require.NoError(t, db.Create(&page).Error)

	// The output carries parentSectionTitle, so a client may send it back.
	w := patchThroughGenericHandler(t, db, registration.RegisterPage, "pages", page.ID.String(), `{"parentSectionTitle":"x","order":7}`)
	require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())

	var got models.Page
	require.NoError(t, db.First(&got, "id = ?", page.ID).Error)
	assert.Equal(t, 7, got.Order)
}

func TestCoursePost_CourseModalBody_StoresSubtitleAndObjectives(t *testing.T) {
	db := newEditPatchDB(t, &models.Page{}, &models.Section{}, &models.Chapter{}, &models.Course{}, &models.CourseChapters{})
	prevSvc, prevHooks := ems.GlobalEntityRegistrationService, hooks.GlobalHookRegistry
	ems.GlobalEntityRegistrationService = ems.NewEntityRegistrationService()
	hooks.GlobalHookRegistry = hooks.NewHookRegistry()
	t.Cleanup(func() { ems.GlobalEntityRegistrationService, hooks.GlobalHookRegistry = prevSvc, prevHooks })
	registration.RegisterCourse(ems.GlobalEntityRegistrationService)

	gin.SetMode(gin.TestMode)
	r := gin.New()
	gc := controller.NewGenericController(db, nil)
	r.POST("/api/v1/courses", func(c *gin.Context) { gc.AddEntity(c) })
	// The creation body EntityModal sends, keyed as CourseOutput returns them.
	req := httptest.NewRequest(http.MethodPost, "/api/v1/courses", bytes.NewBufferString(`{
		"name":"linux","author_email":"a@example.org","category":"c","version":"1","title":"T",
		"subtitles":"S","header":"H","footer":"F","logo":"L","description":"D","prelude":"P",
		"learning_objectives":"O"}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())

	var got models.Course
	require.NoError(t, db.First(&got, "name = ?", "linux").Error)
	assert.Equal(t, "S", got.Subtitle)
	assert.Equal(t, "O", got.LearningObjectives)
}

func TestSectionPatch_EmptyHiddenPages_ShowsEveryPageAgain(t *testing.T) {
	db := newEditPatchDB(t, &models.Page{}, &models.Section{})
	section := models.Section{Title: "intro", HiddenPages: []int{3}}
	require.NoError(t, db.Create(&section).Error)

	w := patchThroughGenericHandler(t, db, registration.RegisterSection, "sections", section.ID.String(), `{"hiddenPages":[]}`)
	require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())

	var got models.Section
	require.NoError(t, db.First(&got, "id = ?", section.ID).Error)
	assert.Empty(t, got.HiddenPages)
}
