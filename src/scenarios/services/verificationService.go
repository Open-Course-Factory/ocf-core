package services

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"soli/formations/src/scenarios/models"
	"soli/formations/src/utils"
)

// VerificationService calls tt-backend's exec and file-push APIs
// to run verification scripts inside containers
type VerificationService struct {
	ttBackendURL string
	ttAPIKey     string
}

// NewVerificationService creates a new VerificationService reading config from env vars
func NewVerificationService() *VerificationService {
	return &VerificationService{
		ttBackendURL: os.Getenv("TERMINAL_TRAINER_URL"),
		ttAPIKey:     os.Getenv("TERMINAL_TRAINER_ADMIN_KEY"),
	}
}

// NewVerificationServiceWithConfig creates a VerificationService with explicit config (for testing)
func NewVerificationServiceWithConfig(ttBackendURL, ttAPIKey string) *VerificationService {
	return &VerificationService{
		ttBackendURL: ttBackendURL,
		ttAPIKey:     ttAPIKey,
	}
}

// execResponse represents the JSON response from tt-backend /1.0/exec endpoint
type execResponse struct {
	ExitCode int    `json:"exit_code"`
	Stdout   string `json:"stdout"`
	Stderr   string `json:"stderr"`
}

// ExecInContainer runs a command inside a container and returns the result.
//
// env is the only safe channel for secrets. tt-backend forwards it to Incus as
// the process environment, so values land in /proc/PID/environ — readable by
// the process owner alone, never in argv (world-readable via /proc), never on
// disk. Anything secret belongs here rather than in the command line. Pass nil
// when there is nothing to set: the request is then byte-identical to one from
// before this parameter existed.
func (s *VerificationService) ExecInContainer(sessionID string, command []string, env map[string]string, timeout int) (exitCode int, stdout string, stderr string, err error) {
	url := fmt.Sprintf("%s/1.0/exec", s.ttBackendURL)

	payload := map[string]any{
		"session_id": sessionID,
		"command":    command,
		"timeout":    timeout,
	}
	if len(env) > 0 {
		payload["env"] = env
	}

	var result execResponse
	// HTTP timeout must exceed the exec timeout to avoid killing the connection early
	httpTimeout := time.Duration(timeout+30) * time.Second
	opts := utils.DefaultHTTPClientOptions()
	utils.ApplyOptions(&opts, utils.WithAPIKey(s.ttAPIKey), utils.WithTimeout(httpTimeout))

	err = utils.MakeExternalAPIJSONRequest("Terminal Trainer", "POST", url, payload, &result, opts)
	if err != nil {
		return -1, "", "", fmt.Errorf("exec in container failed: %w", err)
	}

	return result.ExitCode, result.Stdout, result.Stderr, nil
}

// PushFile pushes a file into a container.
func (s *VerificationService) PushFile(sessionID string, targetPath string, content string, mode string) error {
	url := fmt.Sprintf("%s/1.0/file-push", s.ttBackendURL)

	payload := map[string]any{
		"session_id":  sessionID,
		"target_path": targetPath,
		"content":     content,
		"mode":        mode,
	}

	opts := utils.DefaultHTTPClientOptions()
	utils.ApplyOptions(&opts, utils.WithAPIKey(s.ttAPIKey))

	_, err := utils.MakeExternalAPIRequest("Terminal Trainer", "POST", url, payload, opts)
	if err != nil {
		return fmt.Errorf("push file to container failed: %w", err)
	}

	return nil
}

// ErrNoLiveConsole means the learner has no console attached, so there is no
// shell to type into. It is a normal condition — they may not have opened their
// terminal yet — and callers skip rather than fail on it.
var ErrNoLiveConsole = errors.New("session has no live console")

// WriteToConsole types text into the learner's live shell, as if they had
// entered it themselves.
//
// This is how a step's foreground script runs. It is NOT ExecInContainer with
// the output redirected: that would run in a separate process with its own
// environment, so `cd`, `export` and shell functions would have no effect on the
// shell the learner is actually using — which is the whole point of a foreground
// script.
//
// tt-backend answers 409 when nothing is attached; that becomes ErrNoLiveConsole
// so the caller can tell "nobody was watching" from "the write failed".
func (s *VerificationService) WriteToConsole(sessionID string, text string) error {
	url := fmt.Sprintf("%s/1.0/sessions/%s/console/input", s.ttBackendURL, sessionID)

	payload := map[string]any{
		"data":           text,
		"append_newline": true,
	}

	opts := utils.DefaultHTTPClientOptions()
	utils.ApplyOptions(&opts, utils.WithAPIKey(s.ttAPIKey))

	_, err := utils.MakeExternalAPIRequest("Terminal Trainer", "POST", url, payload, opts)
	if err != nil {
		if strings.Contains(err.Error(), "409") {
			return ErrNoLiveConsole
		}
		return fmt.Errorf("write to console failed: %w", err)
	}

	return nil
}

// VerifyStep executes the verify script inside the container via sh -c.
// The script is passed as a command argument — never written to the filesystem,
// so the learner cannot inspect it.
// Exit code 0 = passed, non-zero = failed. Returns stdout as output.
func (s *VerificationService) VerifyStep(terminalSessionID string, step *models.ScenarioStep) (passed bool, output string, err error) {
	return verifyStep(s, terminalSessionID, step)
}

// verifyStep is the one judgement of a step's check, whatever runs it.
func verifyStep(execer containerExecer, terminalSessionID string, step *models.ScenarioStep) (passed bool, output string, err error) {
	if step.VerifyScript == "" {
		return false, "", fmt.Errorf("step %d has no verify script", step.Order)
	}

	exitCode, output, err := RunVerifyScript(execer, terminalSessionID, step.VerifyScript)
	if err != nil {
		return false, "", err
	}
	return exitCode == 0, output, nil
}

// containerExecer is what running a script in a session's container needs
// from tt-backend.
type containerExecer interface {
	ExecInContainer(sessionID string, command []string, env map[string]string, timeout int) (exitCode int, stdout string, stderr string, err error)
	PushFile(sessionID string, targetPath string, content string, mode string) error
}

// runScriptInContainer runs a script with its interpreter: inline when it fits
// in one exec argument, otherwise pushed to tmpPath and run from disk, then
// removed. tt-backend caps each exec argument at 4 KB.
//
// tmpPath must sit under /root/: a script holds a step's logic — how a level
// is built, what a check looks for — and /root/ is unreadable to the learner.
func runScriptInContainer(execer containerExecer, sessionID, interpreter, script, tmpPath string, env map[string]string, timeout int) (int, string, string, error) {
	if len(script) <= maxInlineScriptSize {
		return execer.ExecInContainer(sessionID, []string{interpreter, "-c", script}, env, timeout)
	}
	if err := execer.PushFile(sessionID, tmpPath, script, "0700"); err != nil {
		return -1, "", "", fmt.Errorf("failed to push script: %w", err)
	}
	exitCode, stdout, stderr, err := execer.ExecInContainer(sessionID, []string{interpreter, tmpPath}, env, timeout)
	// Best-effort cleanup — no env, the flag has nothing to do with rm.
	_, _, _, _ = execer.ExecInContainer(sessionID, []string{"rm", "-f", tmpPath}, nil, 5)
	return exitCode, stdout, stderr, err
}

// RunVerifyScript runs a verify script in a session's container exactly as a
// learner's verify does, and returns its exit code and combined output. It is
// shared by VerifyStep and the author's "test this check", so a script that
// passes the test passes for the learner.
func RunVerifyScript(execer containerExecer, terminalSessionID string, script string) (exitCode int, output string, err error) {
	// 10s timeout; the shebang picks the interpreter (e.g., bash vs sh).
	// No env: a verify script checks the learner's work, so handing it the
	// step's flag would only widen the flag's exposure for nothing.
	exitCode, stdout, stderr, err := runScriptInContainer(
		execer,
		terminalSessionID,
		models.ParseShebang(script),
		script,
		"/root/.ocf_verify.sh",
		nil,
		10,
	)
	if err != nil {
		return -1, "", fmt.Errorf("failed to execute verify script: %w", err)
	}

	return exitCode, combinedOutput(stdout, stderr), nil
}

// combinedOutput is what a script printed, stdout then stderr, as a reader
// sees it. Both, so that what failed shows when the script exits non-zero:
// without stderr, a script like `[ -f /foo ] || echo "missing" >&2` shows an
// empty output panel — Karim's UX feedback.
func combinedOutput(stdout, stderr string) string {
	if stdout == "" || stderr == "" {
		return stdout + stderr
	}
	return stdout + "\n" + stderr
}
