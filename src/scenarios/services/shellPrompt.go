package services

import (
	"encoding/base64"
	"fmt"
	"log/slog"
	"strings"
)

// ShellPromptProfilePath is where a scenario's prompt is written. A login
// shell sources /etc/profile.d in name order, so zz- sorts after the image's
// own prompt (kw-prompt.sh on a machine in the learner's browser) and wins.
// A user's ~/.bashrc that sets PS1 again still has the last word.
const ShellPromptProfilePath = "/etc/profile.d/zz-ocf-prompt.sh"

// shellPromptTimeoutSeconds bounds the write: one base64 decode into a file.
const shellPromptTimeoutSeconds = 10

// shellPromptInstall is the shell that writes prompt as the learner's PS1, or
// "" when the scenario sets none.
//
// Single quotes keep the value from being expanded when the profile is
// sourced; base64 keeps it from ever being read as part of this command.
// Prompt escapes ($(...) included) still run at each prompt, as they would in
// any PS1: the author already runs the setup script as root.
func shellPromptInstall(prompt string) string {
	if prompt == "" {
		return ""
	}
	profile := "PS1='" + strings.ReplaceAll(prompt, "'", `'\''`) + "'\n"
	return fmt.Sprintf("echo %s | base64 -d > %s\n",
		base64.StdEncoding.EncodeToString([]byte(profile)), ShellPromptProfilePath)
}

// writeShellPrompt sets the learner's prompt before the scenario builds its
// world. Best effort, like the quiz answers: a run must not fail over the look
// of its prompt.
func (s *ScenarioSessionService) writeShellPrompt(job buildJob) {
	install := shellPromptInstall(job.scenario.MachineTemplate.ShellPrompt)
	if install == "" || s.verificationService == nil {
		return
	}
	exitCode, _, stderr, err := s.verificationService.ExecInContainer(job.terminalID, []string{"/bin/sh", "-c", install}, nil, shellPromptTimeoutSeconds)
	if err != nil || exitCode != 0 {
		slog.Warn("could not write the scenario's shell prompt", "session_id", job.sessionID, "exit_code", exitCode, "stderr", truncateLog(stderr), "err", err)
	}
}
