//go:build integration

package models_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/go-git/go-billy/v5"
	"github.com/go-git/go-billy/v5/util"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"

	authModels "soli/formations/src/auth/models"
	"soli/formations/src/courses/models"
	sqldb "soli/formations/src/db"
	entityManagementModels "soli/formations/src/entityManagement/models"
	testTools "soli/formations/tests/testTools"
)

// The SSH key lookup that decides a caller's access uses PostgreSQL-only SQL
// (owner_ids &&), so these tests need PostgreSQL: integration-tagged, CI runs
// them in test:auth.
func setupGitCacheTest(t *testing.T) {
	if os.Getenv("POSTGRES_HOST") == "" {
		t.Skip("POSTGRES_HOST not set")
	}
	db, err := gorm.Open(postgres.Open(testTools.PostgresDSN()), &gorm.Config{})
	require.NoError(t, err)
	tx := db.Begin()
	require.NoError(t, tx.AutoMigrate(&authModels.SshKey{}))
	prevDB := sqldb.DB
	sqldb.DB = tx
	t.Cleanup(func() { sqldb.DB = prevDB; tx.Rollback() })
	t.Setenv("HOME", t.TempDir()) // the cache lives under $HOME
	t.Setenv("FIELD_ENCRYPTION_SECRET", "test-secret")
}

// commitCourseJSON commits course.json with the given content on main and
// returns the repository's file:// URL.
func commitCourseJSON(t *testing.T, repoDir string, content string) string {
	run := func(args ...string) {
		cmd := exec.Command("git", args...)
		cmd.Dir = repoDir
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, string(out))
	}
	if _, err := os.Stat(filepath.Join(repoDir, ".git")); os.IsNotExist(err) {
		run("init", "-q", "-b", "main")
	}
	require.NoError(t, os.WriteFile(filepath.Join(repoDir, "course.json"), []byte(content), 0o644))
	run("add", "course.json")
	run("-c", "user.name=t", "-c", "user.email=t@example.org", "commit", "-q", "-m", content)
	return "file://" + repoDir
}

// userWithUnusableKey models a member whose credentials the remote refuses:
// their stored key cannot authenticate, so their remote check fails.
func userWithUnusableKey(t *testing.T) string {
	id := uuid.NewString()
	key := authModels.SshKey{BaseModel: entityManagementModels.BaseModel{ID: uuid.New(), OwnerIDs: []string{id}}, KeyName: "k", PrivateKey: "not a private key"}
	require.NoError(t, sqldb.DB.Create(&key).Error)
	return id
}

func readCourseJSON(t *testing.T, fs billy.Filesystem) string {
	content, err := util.ReadFile(fs, "course.json")
	require.NoError(t, err)
	return string(content)
}

// A member whose own remote check fails gets an error, never the copy another
// member's import left in the cache.
func TestGitCloneWithCache_CallerRemoteCheckFails_GetsErrorNotOtherMembersCopy(t *testing.T) {
	setupGitCacheTest(t)
	url := commitCourseJSON(t, t.TempDir(), "A-private")
	memberA := uuid.NewString()
	_, err := models.GitCloneWithCache(memberA, url, "main")
	require.NoError(t, err)

	fs, err := models.GitCloneWithCache(userWithUnusableKey(t), url, "main")

	assert.Error(t, err)
	assert.Nil(t, fs, "member B must not receive member A's cached repository")
}

// A member whose remote check succeeds and finds the cached commit is served
// the cached copy rather than a fresh clone.
func TestGitCloneWithCache_FreshCacheAndCallerWithAccess_ServesCache(t *testing.T) {
	setupGitCacheTest(t)
	url := commitCourseJSON(t, t.TempDir(), "A-private")
	memberA := uuid.NewString()
	_, err := models.GitCloneWithCache(memberA, url, "main")
	require.NoError(t, err)
	cacheDir := filepath.Join(models.GetCacheDir(), models.GetCacheKey(url, "main"))
	require.NoError(t, os.WriteFile(filepath.Join(cacheDir, "served-from-cache"), nil, 0o644))

	fs, err := models.GitCloneWithCache(memberA, url, "main")

	require.NoError(t, err)
	_, err = fs.Stat("served-from-cache")
	assert.NoError(t, err, "the re-import must use the cache")
	assert.Equal(t, "A-private", readCourseJSON(t, fs))
}

// An import without a branch (the /courses/git route's default) checks the
// cache against the branch it clones, so a new commit is picked up.
func TestGitCloneWithCache_NoBranch_ServesNewCommit(t *testing.T) {
	setupGitCacheTest(t)
	repoDir := t.TempDir()
	url := commitCourseJSON(t, repoDir, "first")
	memberA := uuid.NewString()
	_, err := models.GitCloneWithCache(memberA, url, "")
	require.NoError(t, err)
	commitCourseJSON(t, repoDir, "second")

	fs, err := models.GitCloneWithCache(memberA, url, "")

	require.NoError(t, err)
	assert.Equal(t, "second", readCourseJSON(t, fs))
}
