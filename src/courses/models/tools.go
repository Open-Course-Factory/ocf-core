package models

import (
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/go-git/go-billy/v5"
	"github.com/go-git/go-billy/v5/memfs"
	"github.com/go-git/go-billy/v5/osfs"
	"github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/config"

	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/transport/ssh"
	"github.com/go-git/go-git/v5/storage/memory"
	stdssh "golang.org/x/crypto/ssh"

	authServices "soli/formations/src/auth/services"
	sqldb "soli/formations/src/db"
	"soli/formations/src/utils"
)

type URLFormat int

const (
	UNKNOWN URLFormat = iota
	GIT_HTTP
	GIT_SSH
)

func fileExists(filename string) bool {
	info, err := os.Stat(filename)
	if os.IsNotExist(err) {
		return false
	}
	return !info.IsDir()
}

func CopyFile(src, dst string) error {
	var err error
	var srcfd *os.File
	var dstfd *os.File
	var srcinfo os.FileInfo

	if srcfd, err = os.Open(src); err != nil {
		return err
	}
	defer srcfd.Close()

	if dstfd, err = os.Create(dst); err != nil {
		return err
	}
	defer dstfd.Close()

	if _, err = io.Copy(dstfd, srcfd); err != nil {
		return err
	}
	if srcinfo, err = os.Stat(src); err != nil {
		return err
	}
	return os.Chmod(dst, srcinfo.Mode())
}

func CopyDir(src string, dst string) error {
	var err error
	var fds []os.DirEntry
	var srcinfo os.FileInfo

	if srcinfo, err = os.Stat(src); err != nil {
		return err
	}

	if err = os.MkdirAll(dst, srcinfo.Mode()); err != nil {
		return err
	}

	if fds, err = os.ReadDir(src); err != nil {
		return err
	}
	for _, fd := range fds {
		srcfp := path.Join(src, fd.Name())
		dstfp := path.Join(dst, fd.Name())

		if fd.IsDir() {
			if err = CopyDir(srcfp, dstfp); err != nil {
				utils.Error("%v", err)
			}
		} else {
			if err = CopyFile(srcfp, dstfp); err != nil {
				utils.Error("%v", err)
			}
		}
	}
	return nil
}

func SSHToHTTP(ssh string) string {
	// Replace the SSH specific parts with the http equivalent
	http := strings.Replace(ssh, "git@", "https://", 1)
	http = strings.Replace(http, ".com:", ".com/", 1)
	http = strings.Replace(http, ".git", "", 1)

	return http
}

func HTTPToSSH(http string) string {
	// Replace the http specific parts with the SSH equivalent
	ssh := strings.Replace(http, "https://", "git@", 1)
	ssh = strings.Replace(ssh, ".com/", ".com:", 1)
	ssh += ".git"

	return ssh
}

func DetectURLFormat(url string) URLFormat {
	if strings.HasPrefix(url, "https://") {
		return GIT_HTTP
	} else if strings.HasPrefix(url, "git@") {
		return GIT_SSH
	}
	return UNKNOWN
}

// defaultGitBranch is the branch an import without a branch clones.
const defaultGitBranch = "main"

func GitClone(ownerId string, repositoryURL string, repositoryBranch string) (billy.Filesystem, error) {
	fs, _, err := cloneWithCommitHash(ownerId, repositoryURL, repositoryBranch)
	return fs, err
}

// cloneWithCommitHash clones the branch and returns the commit it checked out,
// so the cache records the hash of the files it stores.
func cloneWithCommitHash(ownerId string, repositoryURL string, repositoryBranch string) (billy.Filesystem, string, error) {
	gitCloneOption, err := prepareGitCloneOptions(ownerId, repositoryURL, repositoryBranch)
	if err != nil {
		return nil, "", err
	}

	fs := memfs.New()

	repo, errClone := git.Clone(memory.NewStorage(), fs, gitCloneOption)

	if errClone != nil {
		utils.Error("cloning repository")
		return nil, "", errClone
	}
	head, err := repo.Head()
	if err != nil {
		return nil, "", err
	}
	return fs, head.Hash().String(), nil
}

func prepareGitCloneOptions(userId string, courseURL string, branchName ...string) (*git.CloneOptions, error) {
	var key ssh.AuthMethod
	var gitCloneOption *git.CloneOptions

	if branchName[0] == "" {
		branchName[0] = defaultGitBranch
	}

	sks := authServices.NewSshKeyService(sqldb.DB)
	sshKeys, errSsh := sks.GetKeysByUserId(userId)

	if errSsh != nil {
		return nil, errSsh
	}

	if len(sshKeys) == 0 {
		utils.Info("No SSH key found, trying without auth")

		urlFormat := DetectURLFormat(courseURL)

		if urlFormat == GIT_SSH {
			courseURL = SSHToHTTP(courseURL)
		}

		gitCloneOption = &git.CloneOptions{
			URL:           courseURL,
			Progress:      os.Stdout,
			ReferenceName: plumbing.ReferenceName("refs/heads/" + branchName[0]),
			SingleBranch:  true,
		}

	} else {
		firstKey := sshKeys[0].PrivateKey

		var err error
		key, err = ssh.NewPublicKeys("git", []byte(firstKey), "")

		if err != nil {
			utils.Error("%s", err.Error())
			return nil, err
		}

		key.(*ssh.PublicKeys).HostKeyCallback = stdssh.InsecureIgnoreHostKey()

		urlFormat := DetectURLFormat(courseURL)

		if urlFormat == GIT_HTTP {
			courseURL = HTTPToSSH(courseURL)
		}

		gitCloneOption = &git.CloneOptions{
			Auth:          key,
			URL:           courseURL,
			Progress:      os.Stdout,
			ReferenceName: plumbing.ReferenceName("refs/heads/" + branchName[0]),
			SingleBranch:  true,
		}
	}
	return gitCloneOption, nil
}

// RepoCacheInfo stores repository cache metadata
type RepoCacheInfo struct {
	URL        string    `json:"url"`
	Branch     string    `json:"branch"`
	CommitHash string    `json:"commit_hash"`
	CachedAt   time.Time `json:"cached_at"`
}

// GetRemoteCommitHash retrieves the latest commit hash from a remote repository without cloning
func GetRemoteCommitHash(ownerId string, repositoryURL string, repositoryBranch string) (string, error) {
	gitCloneOption, err := prepareGitCloneOptions(ownerId, repositoryURL, repositoryBranch)
	if err != nil {
		return "", err
	}

	// Create a remote reference to get the commit hash without cloning
	remote := git.NewRemote(memory.NewStorage(), &config.RemoteConfig{
		Name: "origin",
		URLs: []string{gitCloneOption.URL},
	})

	// List references from the remote
	refs, err := remote.List(&git.ListOptions{
		Auth: gitCloneOption.Auth,
	})
	if err != nil {
		return "", fmt.Errorf("failed to list remote references: %w", err)
	}

	// The clone options resolve an empty branch to the default one: compare
	// against the branch the clone fetches.
	branchRef := gitCloneOption.ReferenceName
	for _, ref := range refs {
		if ref.Name() == branchRef {
			return ref.Hash().String(), nil
		}
	}

	return "", fmt.Errorf("branch %s not found in remote repository", branchRef.Short())
}

// GetCacheKey generates a unique cache key for a repository
func GetCacheKey(repositoryURL string, repositoryBranch string) string {
	hasher := md5.New()
	hasher.Write([]byte(repositoryURL + ":" + repositoryBranch))
	return hex.EncodeToString(hasher.Sum(nil))
}

// GetCacheDir returns the cache directory path
func GetCacheDir() string {
	homeDir, err := os.UserHomeDir()
	if err != nil {
		return "~/.ocf-cache"
	}
	return filepath.Join(homeDir, ".ocf-cache", "repositories")
}

// GetCachedRepo checks if a repository is cached and up-to-date
func GetCachedRepo(ownerId string, repositoryURL string, repositoryBranch string) (billy.Filesystem, bool, error) {
	cacheKey := GetCacheKey(repositoryURL, repositoryBranch)
	cacheDir := GetCacheDir()
	repoCacheDir := filepath.Join(cacheDir, cacheKey)
	cacheInfoFile := filepath.Join(repoCacheDir, ".cache_info.json")

	// Check if cache directory exists
	if _, err := os.Stat(repoCacheDir); os.IsNotExist(err) {
		return nil, false, nil
	}

	// Check if cache info file exists
	if _, err := os.Stat(cacheInfoFile); os.IsNotExist(err) {
		return nil, false, nil
	}

	// Read cache info
	cacheInfoBytes, err := os.ReadFile(cacheInfoFile)
	if err != nil {
		return nil, false, nil
	}

	var cacheInfo RepoCacheInfo
	if err := json.Unmarshal(cacheInfoBytes, &cacheInfo); err != nil {
		return nil, false, nil
	}

	// Get remote commit hash
	// The cache is shared by every user: only a caller whose own remote check
	// succeeds may read it, so a failed check is an error, never the cached copy.
	remoteCommitHash, err := GetRemoteCommitHash(ownerId, repositoryURL, repositoryBranch)
	if err != nil {
		return nil, false, err
	}

	// Compare commit hashes
	if cacheInfo.CommitHash == remoteCommitHash {
		utils.Debug("Repository cache is up-to-date (commit: %s)", remoteCommitHash[:8])
		fs := osfs.New(repoCacheDir)
		return fs, true, nil
	}

	utils.Info("Repository cache is outdated (cached: %s, remote: %s)", cacheInfo.CommitHash, remoteCommitHash)
	return nil, false, nil
}

// CacheRepo saves a repository to the cache. The entry is built beside the
// old one and swapped in, so files deleted upstream are not served any more
// and a concurrent import never reads a half-written entry.
func CacheRepo(repositoryURL string, repositoryBranch string, commitHash string, fs billy.Filesystem) error {
	cacheDir := GetCacheDir()
	cacheKey := GetCacheKey(repositoryURL, repositoryBranch)
	repoCacheDir := filepath.Join(cacheDir, cacheKey)

	if err := os.MkdirAll(cacheDir, 0755); err != nil {
		return fmt.Errorf("failed to create cache directory: %w", err)
	}
	stagingDir, err := os.MkdirTemp(cacheDir, cacheKey+".tmp-")
	if err != nil {
		return fmt.Errorf("failed to create cache directory: %w", err)
	}
	defer func() { _ = os.RemoveAll(stagingDir) }() // no-op once renamed into place

	cacheInfo := RepoCacheInfo{
		URL:        repositoryURL,
		Branch:     repositoryBranch,
		CommitHash: commitHash,
		CachedAt:   time.Now(),
	}
	if err := writeCacheEntry(stagingDir, cacheInfo, fs); err != nil {
		return err
	}
	if err := os.RemoveAll(repoCacheDir); err != nil {
		return fmt.Errorf("failed to remove the outdated cache: %w", err)
	}
	if err := os.Rename(stagingDir, repoCacheDir); err != nil {
		return fmt.Errorf("failed to move the cache into place: %w", err)
	}

	utils.Info("Repository cached successfully at %s", repoCacheDir)
	return nil
}

// writeCacheEntry writes the repository files and their cache info into dir.
func writeCacheEntry(dir string, cacheInfo RepoCacheInfo, fs billy.Filesystem) error {
	if err := copyFilesFromBillyFS(fs, dir); err != nil {
		return fmt.Errorf("failed to copy files to cache: %w", err)
	}

	cacheInfoBytes, err := json.MarshalIndent(cacheInfo, "", "  ")
	if err != nil {
		return fmt.Errorf("failed to marshal cache info: %w", err)
	}

	cacheInfoFile := filepath.Join(dir, ".cache_info.json")
	if err := os.WriteFile(cacheInfoFile, cacheInfoBytes, 0644); err != nil {
		return fmt.Errorf("failed to write cache info: %w", err)
	}
	return nil
}

// copyFilesFromBillyFS copies files from a billy.Filesystem to a local directory
func copyFilesFromBillyFS(fs billy.Filesystem, destDir string) error {
	return copyBillyFSRecursive(fs, "/", destDir)
}

// copyBillyFSRecursive recursively copies files from billy.Filesystem
func copyBillyFSRecursive(fs billy.Filesystem, srcPath string, destPath string) error {
	files, err := fs.ReadDir(srcPath)
	if err != nil {
		return err
	}

	for _, file := range files {
		srcFilePath := filepath.Join(srcPath, file.Name())
		destFilePath := filepath.Join(destPath, file.Name())

		if file.IsDir() {
			// Create directory and recurse
			if err := os.MkdirAll(destFilePath, file.Mode()); err != nil {
				return err
			}
			if err := copyBillyFSRecursive(fs, srcFilePath, destFilePath); err != nil {
				return err
			}
		} else {
			// Copy file
			srcFile, err := fs.Open(srcFilePath)
			if err != nil {
				return err
			}
			defer srcFile.Close()

			destFile, err := os.Create(destFilePath)
			if err != nil {
				return err
			}
			defer destFile.Close()

			if _, err := io.Copy(destFile, srcFile); err != nil {
				return err
			}

			// Set file permissions
			if err := os.Chmod(destFilePath, file.Mode()); err != nil {
				return err
			}
		}
	}
	return nil
}

// GitCloneWithCache clones a repository with caching support
func GitCloneWithCache(ownerId string, repositoryURL string, repositoryBranch string) (billy.Filesystem, error) {
	// One cache entry per repository branch: the key, the check and the clone
	// must name the same branch.
	if repositoryBranch == "" {
		repositoryBranch = defaultGitBranch
	}
	// A failed cache check falls through to a clone with the caller's own
	// credentials, so the error does not depend on what is cached.
	if cachedFS, isCached, err := GetCachedRepo(ownerId, repositoryURL, repositoryBranch); err == nil && isCached {
		return cachedFS, nil
	}

	// If not cached or outdated, clone normally
	utils.Info("Cloning repository: %s (branch: %s)", repositoryURL, repositoryBranch)
	fs, commitHash, err := cloneWithCommitHash(ownerId, repositoryURL, repositoryBranch)
	if err != nil {
		return nil, err
	}

	// Cache the repository for future use
	if err := CacheRepo(repositoryURL, repositoryBranch, commitHash, fs); err != nil {
		utils.Warn("Failed to cache repository: %v", err)
		// Continue with the cloned repository even if caching fails
	}

	return fs, nil
}

// LoadLocalDirectory loads a course from a local filesystem path
func LoadLocalDirectory(localPath string) (billy.Filesystem, error) {
	// Validate path exists
	info, err := os.Stat(localPath)
	if os.IsNotExist(err) {
		return nil, fmt.Errorf("local path not found: %s", localPath)
	}
	if err != nil {
		return nil, fmt.Errorf("error accessing path: %w", err)
	}

	// Ensure it's a directory
	if !info.IsDir() {
		return nil, fmt.Errorf("path is not a directory: %s", localPath)
	}

	// Return OS filesystem wrapper
	utils.Info("Loading course from local path: %s", localPath)
	return osfs.New(localPath), nil
}

// LoadTheme loads a theme from either a git repository or a local filesystem path
func LoadTheme(ownerId string, sourceType string, source string, branch string) (billy.Filesystem, error) {
	var fs billy.Filesystem
	var err error

	switch sourceType {
	case "git":
		utils.Info("Loading theme from git repository: %s (branch: %s)", source, branch)
		fs, err = GitClone(ownerId, source, branch)
	case "local":
		utils.Info("Loading theme from local path: %s", source)
		fs, err = LoadLocalDirectory(source)
	default:
		return nil, fmt.Errorf("unknown source type: %s (must be 'git' or 'local')", sourceType)
	}

	return fs, err
}
