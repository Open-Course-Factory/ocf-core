//go:build integration

package models_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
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
	pool, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { _ = pool.Close() })
	tx := db.Begin()
	require.NoError(t, tx.Error)
	t.Cleanup(func() { tx.Rollback() }) // runs before the pool closes
	require.NoError(t, tx.AutoMigrate(&authModels.SshKey{}))
	prevDB := sqldb.DB
	sqldb.DB = tx
	t.Cleanup(func() { sqldb.DB = prevDB })
	t.Setenv("HOME", t.TempDir()) // the cache lives under $HOME
	t.Setenv("FIELD_ENCRYPTION_SECRET", "test-secret")
}

// commitCourseJSON writes course.json with the given content, commits every
// change of the working tree on main and returns the repository's file:// URL.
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
	run("add", "--all")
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

// privateRemoteURL serves a repository URL that, like a private repository
// on a forge, refuses anyone without credentials.
func privateRemoteURL(t *testing.T) string {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("WWW-Authenticate", `Basic realm="forge"`)
		w.WriteHeader(http.StatusUnauthorized)
	}))
	t.Cleanup(server.Close)
	return server.URL + "/victim/private.git"
}

// plantCacheEntry writes the cache entry another user's import would leave.
func plantCacheEntry(t *testing.T, url, branch, commitHash, courseJSON string) {
	dir := filepath.Join(models.GetCacheDir(), models.GetCacheKey(url, branch))
	require.NoError(t, os.MkdirAll(dir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "course.json"), []byte(courseJSON), 0o644))
	info, err := json.Marshal(models.RepoCacheInfo{URL: url, Branch: branch, CommitHash: commitHash})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".cache_info.json"), info, 0o644))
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

// Members cannot hold SSH keys, so the attacker is a keyless member importing
// a private repository someone else imported. They get an error, none of the
// cached content, and the same error as for a URL nobody imported: the error
// text, returned to the client, must not reveal what is cached.
func TestGitCloneWithCache_KeylessMemberPrivateRemote_SameErrorCachedOrNot(t *testing.T) {
	setupGitCacheTest(t)
	url := privateRemoteURL(t)
	keylessMember := uuid.NewString()
	_, uncachedErr := models.GitCloneWithCache(keylessMember, url, "main")
	require.Error(t, uncachedErr)
	plantCacheEntry(t, url, "main", "0123456789abcdef0123456789abcdef01234567", "victim-private")

	fs, err := models.GitCloneWithCache(keylessMember, url, "main")

	assert.Nil(t, fs, "the keyless member must not receive the cached repository")
	require.Error(t, err)
	assert.Equal(t, uncachedErr.Error(), err.Error())
}

// Imports left entries without a commit hash ("unknown") on servers before
// the fix: the next import replaces them with fresh content.
func TestGitCloneWithCache_LegacyUnknownEntry_ServesFreshContent(t *testing.T) {
	setupGitCacheTest(t)
	url := commitCourseJSON(t, t.TempDir(), "fresh")
	plantCacheEntry(t, url, "main", "unknown", "stale")

	fs, err := models.GitCloneWithCache(uuid.NewString(), url, "")

	require.NoError(t, err)
	assert.Equal(t, "fresh", readCourseJSON(t, fs))
}

// An import without a branch and an import of the default branch are the
// same repository: they share one cache entry.
func TestGitCloneWithCache_NoBranchThenDefaultBranch_ServesCache(t *testing.T) {
	setupGitCacheTest(t)
	url := commitCourseJSON(t, t.TempDir(), "A-private")
	memberA := uuid.NewString()
	_, err := models.GitCloneWithCache(memberA, url, "")
	require.NoError(t, err)
	cacheDir := filepath.Join(models.GetCacheDir(), models.GetCacheKey(url, "main"))
	require.NoError(t, os.WriteFile(filepath.Join(cacheDir, "served-from-cache"), nil, 0o644))

	fs, err := models.GitCloneWithCache(memberA, url, "main")

	require.NoError(t, err)
	_, err = fs.Stat("served-from-cache")
	assert.NoError(t, err, "the re-import must use the cache")
}

// A file deleted upstream (a page, a leaked secret) is no longer served once
// the cache is refreshed.
func TestGitCloneWithCache_FileDeletedUpstream_GoneAfterReimport(t *testing.T) {
	setupGitCacheTest(t)
	repoDir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(repoDir, "secret.md"), []byte("leaked"), 0o644))
	url := commitCourseJSON(t, repoDir, "first")
	memberA := uuid.NewString()
	_, err := models.GitCloneWithCache(memberA, url, "main")
	require.NoError(t, err)
	require.NoError(t, os.Remove(filepath.Join(repoDir, "secret.md")))
	commitCourseJSON(t, repoDir, "second")
	_, err = models.GitCloneWithCache(memberA, url, "main")
	require.NoError(t, err)

	fs, err := models.GitCloneWithCache(memberA, url, "main")

	require.NoError(t, err)
	assert.Equal(t, "second", readCourseJSON(t, fs))
	_, err = fs.Stat("secret.md")
	assert.True(t, os.IsNotExist(err), "the deleted file must not be served from the cache")
}
