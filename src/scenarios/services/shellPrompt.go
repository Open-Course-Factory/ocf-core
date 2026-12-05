package services

import (
	"encoding/base64"
	"fmt"
	"log/slog"
	"strings"

	"soli/formations/src/scenarios/models"
)

// ShellPromptProfilePath is where a scenario's prompt is written. A login
// shell sources /etc/profile.d in name order, so zz- sorts after the image's
// own prompt (kw-prompt.sh on a machine in the learner's browser) and wins.
const ShellPromptProfilePath = "/etc/profile.d/zz-ocf-prompt.sh"

// ShellPromptBashrcPath is root's ~/.bashrc. Bash reads it after
// /etc/profile.d, and Ubuntu's sets PS1 again, so it sources the prompt last.
const ShellPromptBashrcPath = "/root/.bashrc"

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
	return fmt.Sprintf("echo %s | base64 -d > %s\n%s",
		base64.StdEncoding.EncodeToString([]byte(profile)), ShellPromptProfilePath, bashrcSourcesPrompt())
}

// bashrcSourcesPrompt appends to root's ~/.bashrc a line that reads the prompt
// file again, once however often the prompt is written. An image without one
// (Alpine has no bash) gets none.
func bashrcSourcesPrompt() string {
	line := fmt.Sprintf("[ -r %[1]s ] && . %[1]s", ShellPromptProfilePath)
	return fmt.Sprintf("if [ -f %[1]s ] && ! grep -qxF '%[2]s' %[1]s; then echo '%[2]s' >> %[1]s; fi\n",
		ShellPromptBashrcPath, line)
}

// writeShellPrompt sets the learner's prompt before the scenario builds its
// world. Best effort, like the quiz answers: a run must not fail over the look
// of its prompt.
// writeShellPrompt writes machine's prompt on terminalID: the main machine's
// on the run's terminal, each other machine's of a lab run on its own.
func (s *ScenarioSessionService) writeShellPrompt(job buildJob, terminalID string, machine *models.MachineTemplate) {
	install := shellPromptInstall(machine.ShellPrompt)
	if install == "" || s.verificationService == nil {
		return
	}
	exitCode, _, stderr, err := s.verificationService.ExecInContainer(terminalID, []string{"/bin/sh", "-c", install}, nil, shellPromptTimeoutSeconds)
	if err != nil || exitCode != 0 {
		slog.Warn("could not write the scenario's shell prompt", "session_id", job.sessionID, "exit_code", exitCode, "stderr", truncateLog(stderr), "err", err)
	}
}
