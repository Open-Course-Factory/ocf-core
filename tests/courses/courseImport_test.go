package courses_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/go-git/go-git/v5/plumbing/transport"
	"github.com/go-git/go-git/v5/plumbing/transport/client"
	"github.com/go-git/go-git/v5/plumbing/transport/file"
	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"

	authModels "soli/formations/src/auth/models"
	courseRegistration "soli/formations/src/courses/entityRegistration"
	"soli/formations/src/courses/models"
	sqldb "soli/formations/src/db"
	ems "soli/formations/src/entityManagement/entityManagementService"
	entityManagementModels "soli/formations/src/entityManagement/models"
	testTools "soli/formations/tests/testTools"
)

// importFixture serves the https:// course repositories it publishes from local git
// repositories, which every caller can read, so the import checks the remote and clones
// for real, offline.
// The import looks courses up with a PostgreSQL array operator, so it needs PostgreSQL;
// test:auth runs it; test:unit (-short) skips it. Outside -short, an unreachable database
// fails the test when POSTGRES_HOST is set.
type importFixture struct {
	t     *testing.T
	db    *gorm.DB
	forge localForge
}

func newImportFixture(t *testing.T) *importFixture {
	if testing.Short() || os.Getenv("POSTGRES_HOST") == "" {
		t.Skip("needs PostgreSQL: run without -short and with POSTGRES_HOST set")
	}
	// Its own schema rather than a transaction, so the import's own transactions commit
	// as they do in production.
	admin, err := gorm.Open(postgres.Open(testTools.PostgresDSN()), &gorm.Config{})
	require.NoError(t, err)
	schema := "course_import_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	require.NoError(t, admin.Exec("CREATE SCHEMA "+schema).Error)
	t.Cleanup(func() { admin.Exec("DROP SCHEMA " + schema + " CASCADE") })
	db, err := gorm.Open(postgres.Open(testTools.PostgresDSN()+" search_path="+schema), &gorm.Config{})
	require.NoError(t, err)
	migrateCourseTablesLikeProduction(t, db)
	// The loader looks up the caller's SSH keys before cloning.
	require.NoError(t, db.AutoMigrate(&authModels.SshKey{}))
	courseRegistration.RegisterCourse(ems.GlobalEntityRegistrationService)
	prevDB := sqldb.DB
	sqldb.DB = db
	t.Cleanup(func() { sqldb.DB = prevDB })
	t.Setenv("HOME", t.TempDir())
	forge := localForge{root: t.TempDir()}
	prevHTTPS := client.Protocols["https"]
	client.InstallProtocol("https", forge)
	t.Cleanup(func() { client.InstallProtocol("https", prevHTTPS) })
	return &importFixture{t: t, db: db, forge: forge}
}

// localForge answers go-git's https:// requests from local repositories under root/<host>/<path>.
// The HTTP import accepts only https:// URLs of public hosts, so a local server cannot stand in.
type localForge struct{ root string }

func (l localForge) local(ep *transport.Endpoint) (*transport.Endpoint, error) {
	return transport.NewEndpoint(filepath.Join(l.root, ep.Host, ep.Path))
}

func (l localForge) NewUploadPackSession(ep *transport.Endpoint, _ transport.AuthMethod) (transport.UploadPackSession, error) {
	local, err := l.local(ep)
	if err != nil {
		return nil, err
	}
	return file.DefaultClient.NewUploadPackSession(local, nil)
}

func (l localForge) NewReceivePackSession(ep *transport.Endpoint, _ transport.AuthMethod) (transport.ReceivePackSession, error) {
	local, err := l.local(ep)
	if err != nil {
		return nil, err
	}
	return file.DefaultClient.NewReceivePackSession(local, nil)
}

// migrateCourseTablesLikeProduction mirrors the course part of initialization.AutoMigrateAll,
// whose package this test does not import: it drags in the generated swagger docs.
func migrateCourseTablesLikeProduction(t *testing.T, db *gorm.DB) {
	require.NoError(t, db.AutoMigrate(&models.Page{}, &models.Section{}, &models.Chapter{}, &models.Course{}, &models.Generation{},
		&models.CourseChapters{}, &models.ChapterSections{}, &models.SectionPages{}))
	for _, join := range []struct {
		model any
		field string
		table any
	}{
		{&models.Course{}, "Chapters", &models.CourseChapters{}}, {&models.Chapter{}, "Courses", &models.CourseChapters{}},
		{&models.Chapter{}, "Sections", &models.ChapterSections{}}, {&models.Section{}, "Chapters", &models.ChapterSections{}},
		{&models.Section{}, "Pages", &models.SectionPages{}}, {&models.Page{}, "Sections", &models.SectionPages{}},
	} {
		require.NoError(t, db.SetupJoinTable(join.model, join.field, join.table))
	}
}

// publish commits course.json and one section file to a new repository of the local forge
// and returns its https:// URL.
func (f *importFixture) publish(course map[string]any) string {
	name := uuid.NewString() + ".git"
	dir := filepath.Join(f.forge.root, "forge.example", name)
	require.NoError(f.t, os.MkdirAll(dir, 0o755))
	run := func(args ...string) {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		require.NoError(f.t, err, string(out))
	}
	run("init", "-q", "-b", "main")
	require.NoError(f.t, os.WriteFile(filepath.Join(dir, "s1.md"), []byte("---\nlayout: default\n---\n\n# Page\ncontent"), 0o644))
	raw, err := json.Marshal(course)
	require.NoError(f.t, err)
	require.NoError(f.t, os.WriteFile(filepath.Join(dir, "course.json"), raw, 0o644))
	run("add", "--all")
	run("-c", "user.name=t", "-c", "user.email=t@example.org", "commit", "-q", "-m", "course")
	return "https://forge.example/" + name
}

func (f *importFixture) importAs(userID, url string) {
	w := f.createByImport("/api/v1/courses/source", userID, url)
	require.Equal(f.t, http.StatusCreated, w.Code, w.Body.String())
}

// seedCourse stores a course owned by ownerID, with one chapter and one section when
// chapterTitle is set. The HTTP import cannot create a course yet (it hands the generic
// service a *CourseInput), so the course a member re-imports into is created directly.
func (f *importFixture) seedCourse(ownerID, name, chapterTitle string) models.Course {
	owners := pq.StringArray{ownerID}
	course := models.Course{BaseModel: entityManagementModels.BaseModel{OwnerIDs: owners}, Name: name, Version: "1"}
	require.NoError(f.t, f.db.Create(&course).Error)
	if chapterTitle == "" {
		return course
	}
	section := &models.Section{BaseModel: entityManagementModels.BaseModel{OwnerIDs: owners}, Title: chapterTitle + " section"}
	chapter := &models.Chapter{BaseModel: entityManagementModels.BaseModel{OwnerIDs: owners}, Title: chapterTitle, Sections: []*models.Section{section}}
	require.NoError(f.t, f.db.Create(chapter).Error)
	require.NoError(f.t, f.db.Create(&models.CourseChapters{CourseID: course.ID, ChapterID: chapter.ID}).Error)
	course.Chapters = []*models.Chapter{chapter}
	return course
}

func importedCourse(name, chapterTitle string, chapter, section gin.H) map[string]any {
	section["FileName"] = "s1.md"
	section["Title"] = chapterTitle + " section"
	chapter["Title"] = chapterTitle
	chapter["Sections"] = []any{section}
	return map[string]any{"Name": name, "Version": "1", "Chapters": []any{chapter}}
}

// A member's re-import whose course.json names another member's chapter and section ids
// must leave those rows, their owners and their course links untouched (#717).
func TestCourseReimport_OnPostgres_ForeignChapterAndSectionIDs_LeaveOtherMembersRowsUntouched(t *testing.T) {
	f := newImportFixture(t)
	memberA, memberB := uuid.NewString(), uuid.NewString()
	courseA := f.seedCourse(memberA, "course-a", "A chapter")
	chapterA, sectionA := courseA.Chapters[0], courseA.Chapters[0].Sections[0]
	courseB := f.seedCourse(memberB, "course-b", "")

	url := f.publish(importedCourse("course-b", "B chapter",
		gin.H{"ID": chapterA.ID.String(), "OwnerIDs": []string{memberB}},
		gin.H{"ID": sectionA.ID.String(), "OwnerIDs": []string{memberB}}))
	f.importAs(memberB, url)

	var chapterAfter models.Chapter
	require.NoError(t, f.db.Preload("Courses").First(&chapterAfter, "id = ?", chapterA.ID).Error)
	assert.Equal(t, "A chapter", chapterAfter.Title, "A's chapter content must not change")
	assert.Equal(t, []string{memberA}, []string(chapterAfter.OwnerIDs), "A's chapter owners must not change")
	assert.Equal(t, []uuid.UUID{courseA.ID}, courseIDs(chapterAfter.Courses), "A's chapter must stay linked to A's course only")

	var sectionAfter models.Section
	require.NoError(t, f.db.Preload("Chapters").First(&sectionAfter, "id = ?", sectionA.ID).Error)
	assert.Equal(t, "A chapter section", sectionAfter.Title, "A's section content must not change")
	assert.Equal(t, []string{memberA}, []string(sectionAfter.OwnerIDs), "A's section owners must not change")
	assert.Equal(t, []uuid.UUID{chapterA.ID}, chapterIDs(sectionAfter.Chapters), "A's section must stay linked to A's chapter only")

	var courseBAfter models.Course
	require.NoError(t, f.db.Preload("Chapters").First(&courseBAfter, "id = ?", courseB.ID).Error)
	require.Len(t, courseBAfter.Chapters, 1, "B's re-import still fills B's own course")
	assert.Equal(t, "B chapter", courseBAfter.Chapters[0].Title)
	assert.Equal(t, []string{memberB}, []string(courseBAfter.Chapters[0].OwnerIDs))
}

// The back-references a course.json may carry (a chapter's courses, a section's chapters)
// must not link the imported rows into another member's course or chapter (#717).
func TestCourseReimport_OnPostgres_ForeignBackReferences_LinkNothingIntoOtherMembersRows(t *testing.T) {
	f := newImportFixture(t)
	memberA, memberB := uuid.NewString(), uuid.NewString()
	courseA := f.seedCourse(memberA, "course-a", "A chapter")
	chapterA := courseA.Chapters[0]
	f.seedCourse(memberB, "course-b", "")

	url := f.publish(importedCourse("course-b", "B chapter",
		gin.H{"Courses": []gin.H{{"ID": courseA.ID.String()}}},
		gin.H{"Chapters": []gin.H{{"ID": chapterA.ID.String()}}}))
	f.importAs(memberB, url)

	var courseAAfter models.Course
	require.NoError(t, f.db.Preload("Chapters.Sections").First(&courseAAfter, "id = ?", courseA.ID).Error)
	assert.Equal(t, []uuid.UUID{chapterA.ID}, chapterIDs(courseAAfter.Chapters), "A's course must keep its own chapter only")
	if assert.Len(t, courseAAfter.Chapters, 1) {
		assert.Len(t, courseAAfter.Chapters[0].Sections, 1, "A's chapter must keep its own section only")
	}
	var courses int64
	require.NoError(t, f.db.Model(&models.Course{}).Count(&courses).Error)
	assert.Equal(t, int64(2), courses, "the import must not create courses")
}

func courseIDs(courses []*models.Course) []uuid.UUID {
	ids := []uuid.UUID{}
	for _, course := range courses {
		ids = append(ids, course.ID)
	}
	return ids
}

func chapterIDs(chapters []*models.Chapter) []uuid.UUID {
	ids := []uuid.UUID{}
	for _, chapter := range chapters {
		ids = append(ids, chapter.ID)
	}
	return ids
}

// A null page in course.json is harmless: the section file rebuilds the pages.
func TestCourseReimport_OnPostgres_NullPageInCourseJSON_StillImports(t *testing.T) {
	f := newImportFixture(t)
	member := uuid.NewString()
	course := f.seedCourse(member, "course-b", "")

	url := f.publish(importedCourse("course-b", "B chapter", gin.H{}, gin.H{"Pages": []any{nil}}))
	f.importAs(member, url)

	var after models.Course
	require.NoError(t, f.db.Preload("Chapters.Sections.Pages").First(&after, "id = ?", course.ID).Error)
	require.Len(t, after.Chapters, 1)
	require.Len(t, after.Chapters[0].Sections, 1)
	assert.NotEmpty(t, after.Chapters[0].Sections[0].Pages, "the pages come from the section file")
}

func (f *importFixture) createByImport(route, userID, url string) *httptest.ResponseRecorder {
	router := setupCourseSourceRouterAs(f.t, f.db, userID, "member")
	body := map[string]string{"source_type": "git", "source": url, "url": url, "name": "c"}
	raw, _ := json.Marshal(body)
	return serveGenerationBody(router, "POST", route, string(raw))
}

var courseImportRoutes = []string{"/api/v1/courses/source", "/api/v1/courses/git"}

func TestCourseCreateByImport_OnPostgres_NewCourse_CreatedForCaller(t *testing.T) {
	for _, route := range courseImportRoutes {
		t.Run(route, func(t *testing.T) {
			f := newImportFixture(t)
			member, other := uuid.NewString(), uuid.NewString()
			course := importedCourse("new-course", "New chapter", gin.H{"OwnerIDs": []string{other}}, gin.H{})
			course["ID"], course["OwnerIDs"] = uuid.NewString(), []string{other} // server-owned: discarded (#717)
			url := f.publish(course)

			w := f.createByImport(route, member, url)

			require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
			var created models.Course
			require.NoError(t, f.db.Preload("Chapters.Sections").First(&created, "name = ?", "new-course").Error)
			assert.Equal(t, []string{member}, []string(created.OwnerIDs))
			assert.NotEqual(t, course["ID"], created.ID.String())
			require.Len(t, created.Chapters, 1)
			assert.Equal(t, "New chapter", created.Chapters[0].Title)
			assert.Equal(t, []string{member}, []string(created.Chapters[0].OwnerIDs))
			assert.Len(t, created.Chapters[0].Sections, 1)
		})
	}
}

// A forge answers "not found" to a caller without access to a private repository; removing
// the repository from the local forge plays that answer while member A's clone stays cached.
func (f *importFixture) makePrivate(url string) {
	require.NoError(f.t, os.RemoveAll(filepath.Join(f.forge.root, "forge.example", filepath.Base(url))))
}

func TestCourseCreateByImport_OnPostgres_OtherMembersPrivateRepo_CreatesNothing(t *testing.T) {
	for _, route := range courseImportRoutes {
		t.Run(route, func(t *testing.T) {
			f := newImportFixture(t)
			memberA, memberB := uuid.NewString(), uuid.NewString()
			url := f.publish(importedCourse("a-private", "A chapter", gin.H{}, gin.H{}))
			require.Equal(t, http.StatusCreated, f.createByImport(route, memberA, url).Code)
			f.makePrivate(url)

			w := f.createByImport(route, memberB, url)

			assert.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
			var courses int64
			require.NoError(t, f.db.Model(&models.Course{}).Where("? = ANY(owner_ids)", memberB).Count(&courses).Error)
			assert.Zero(t, courses, "member B must not get a course from member A's cached repository")
		})
	}
}
