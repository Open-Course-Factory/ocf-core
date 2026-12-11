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

// RunHostname is the name the run's own machine gets. In a lab run, its name
// in the lab, as the others' (labMachineSession). Alone, the name its author
// gave it on a template it shares; otherwise the template's hostname: nobody
// chose the default name, nor one in no lab (a test boot), and on a template
// of the lab's own the lab's editor writes the hostname there.
func RunHostname(lab *models.Scenario) string {
	main := lab.MainMachine()
	if IsLabRun(lab) {
		return main.Name
	}
	isNamed := main.Name != "" && main.Name != models.DefaultMainMachineName
	isLabsOwn := main.MachineTemplate.LabOwned && main.MachineTemplate.FrozenAt == nil
	if isNamed && !isLabsOwn {
		return main.Name
	}
	return main.MachineTemplate.Hostname
}

// writeLocalHostname names terminalID's machine hostname on a runtime that
// does not name it when it creates it (the learner's browser), as tt-backend
// names an Incus container. Every build sets it again, because the machine
// comes back from a reload with the image's name. Best effort, like the prompt.
func (s *ScenarioSessionService) writeLocalHostname(job buildJob, terminalID, hostname string) {
	if terminalModels.SessionCapabilities(terminalID).HostnameAtCreate || s.verificationService == nil {
		return
	}
	install := localHostnameInstall(hostname)
	if install == "" {
		return
	}
	exitCode, _, stderr, err := s.verificationService.ExecInContainer(terminalID, []string{"/bin/sh", "-c", install}, nil, localHostnameTimeoutSeconds)
	if err != nil || exitCode != 0 {
		slog.Warn("could not set the local machine's hostname", "session_id", job.sessionID, "exit_code", exitCode, "stderr", truncateLog(stderr), "err", err)
	}
}
