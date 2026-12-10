package services

import (
	"fmt"
	"log/slog"

	"soli/formations/src/scenarios/models"
	terminalModels "soli/formations/src/terminalTrainer/models"
)

// localHostnameTimeoutSeconds bounds the write: one command and two files.
const localHostnameTimeoutSeconds = 10

// localHostnameInstall is the shell that names a machine hostname: the kernel's
// name, /etc/hostname, and a 127.0.1.1 line in /etc/hosts so sudo can resolve
// it. Running it again adds no second line.
//
// It returns "" for a hostname that is empty or not a valid one: the value is
// pasted into the command, and models.ValidateScenarioHostname admits only
// lowercase letters, digits and hyphens, none of which the shell or grep -E
// reads as anything but itself.
func localHostnameInstall(hostname string) string {
	if hostname == "" || models.ValidateScenarioHostname(hostname) != nil {
		return ""
	}
	return fmt.Sprintf("hostname %[1]s && echo %[1]s > /etc/hostname && "+
		"{ grep -Eq '[[:space:]]%[1]s([[:space:]]|$)' /etc/hosts || echo '127.0.1.1 %[1]s' >> /etc/hosts; }\n", hostname)
}

// writeLocalHostname gives a machine in the learner's browser the scenario's
// hostname, which tt-backend gives an Incus container when it creates it.
// Every build sets it again, because the machine comes back from a reload
// with the image's name. Best effort, like the prompt.
func (s *ScenarioSessionService) writeLocalHostname(job buildJob) {
	if terminalModels.SessionCapabilities(job.terminalID).HostnameAtCreate || s.verificationService == nil {
		return
	}
	install := localHostnameInstall(job.scenario.MainTemplate().Hostname)
	if install == "" {
		return
	}
	exitCode, _, stderr, err := s.verificationService.ExecInContainer(job.terminalID, []string{"/bin/sh", "-c", install}, nil, localHostnameTimeoutSeconds)
	if err != nil || exitCode != 0 {
		slog.Warn("could not set the local machine's hostname", "session_id", job.sessionID, "exit_code", exitCode, "stderr", truncateLog(stderr), "err", err)
	}
}
