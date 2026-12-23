package services

import (
	"encoding/base64"
	"fmt"
	"time"

	"soli/formations/src/scenarios/models"
	terminalServices "soli/formations/src/terminalTrainer/services"
)

const (
	// localBootWait is how long a build waits for the learner's tab to start
	// its machines, or to start them again after a reload. The tab connects
	// once all of them are up, which takes minutes on a busy computer. It
	// gives up before this (3 minutes) and deletes its terminal, which ends
	// the wait at once.
	localBootWait = 4 * time.Minute
	// localReplyGrace is what an answer may take beyond the command's own
	// timeout, for the round trip to the tab.
	localReplyGrace = 10 * time.Second
)

// LocalMachineService runs the engine's scripts in a machine in the learner's
// browser, through its agent: what VerificationService does through
// tt-backend for a container.
type LocalMachineService struct {
	agents     *LocalAgents
	bootWait   time.Duration
	replyGrace time.Duration
}

func NewLocalMachineService(agents *LocalAgents, bootWait, replyGrace time.Duration) *LocalMachineService {
	return &LocalMachineService{agents: agents, bootWait: bootWait, replyGrace: replyGrace}
}

func (s *LocalMachineService) ExecInContainer(sessionID string, command []string, env map[string]string, timeout int) (int, string, string, error) {
	agentTerminal, machine := s.agents.agentOf(sessionID)
	call, err := s.agents.await(agentTerminal, s.bootWait)
	if err != nil {
		return -1, "", "", err
	}
	reply, err := call(agentRequest{Op: "exec", Machine: machine, Command: command, Env: env, Timeout: timeout},
		time.Duration(timeout)*time.Second+s.replyGrace)
	if err != nil {
		return -1, "", "", err
	}
	if reply.Error != "" {
		return -1, "", "", fmt.Errorf("the machine in the learner's browser could not run the command: %s", capped(reply.Error, 200))
	}
	return reply.ExitCode, capped(reply.Stdout, MaxAgentOutput), capped(reply.Stderr, MaxAgentOutput), nil
}

// maxPushChunk is how much of a file one command carries: base64 makes it a
// third larger, and the browser machine refuses a command of more than 65535
// bytes, arguments and environment included.
const maxPushChunk = 36 << 10

// PushFile writes the file with commands, as tt-backend's file push would: the
// content travels base64-encoded as an argument, never as shell text, in as
// many pieces as it takes.
func (s *LocalMachineService) PushFile(sessionID string, targetPath string, content string, mode string) error {
	redirect := ">"
	for {
		chunk := content[:min(len(content), maxPushChunk)]
		content = content[len(chunk):]
		exitCode, _, stderr, err := s.ExecInContainer(sessionID, []string{
			"sh", "-c", `printf %s "$1" | base64 -d ` + redirect + ` "$2" && chmod "$3" "$2"`, "sh",
			base64.StdEncoding.EncodeToString([]byte(chunk)), targetPath, mode,
		}, nil, 10)
		if err != nil {
			return fmt.Errorf("push file to the machine failed: %w", err)
		}
		if exitCode != 0 {
			return fmt.Errorf("push file to the machine failed: exit %d: %s", exitCode, capped(stderr, 200))
		}
		if content == "" {
			return nil
		}
		redirect = ">>"
	}
}

// WriteToConsole types text into the learner's shell, as one line.
func (s *LocalMachineService) WriteToConsole(sessionID string, text string) error {
	agentTerminal, machine := s.agents.agentOf(sessionID)
	call, err := s.agents.await(agentTerminal, s.bootWait)
	if err != nil {
		return err
	}
	reply, err := call(agentRequest{Op: "console", Machine: machine, Data: text + "\n"}, s.replyGrace)
	if err != nil {
		return err
	}
	switch reply.Error {
	case "":
		return nil
	case "no_console":
		return ErrNoLiveConsole
	}
	return fmt.Errorf("write to console failed: %s", capped(reply.Error, 200))
}

// BuildOn marks terminalID's machine as being built until done is called.
func (s *LocalMachineService) BuildOn(terminalID string) (done func()) {
	return s.agents.startBuild(terminalID)
}

// AwaitMachine waits for terminalID's machine to be back, as long as for a
// booting one.
func (s *LocalMachineService) AwaitMachine(terminalID string) bool {
	return s.agents.awaitReturn(terminalID, s.bootWait)
}

func (s *LocalMachineService) VerifyStep(terminalSessionID string, step *models.ScenarioStep) (bool, string, error) {
	return verifyStep(s, terminalSessionID, step)
}

func capped(text string, limit int) string {
	if len(text) > limit {
		return text[:limit]
	}
	return text
}

// RunMachines sends each of the engine's calls to the machine of its
// terminal: the learner's browser for a local one, tt-backend for the others.
type RunMachines struct {
	machines terminalServices.ByRuntime[VerificationServiceInterface]
}

func NewRunMachines(incus, local VerificationServiceInterface) *RunMachines {
	return &RunMachines{machines: terminalServices.ByRuntime[VerificationServiceInterface]{Server: incus, Browser: local}}
}

// PlatformRunMachines is what the engine runs scripts with: tt-backend's
// containers, and the agents the platform serves.
func PlatformRunMachines() *RunMachines {
	return NewRunMachines(NewVerificationService(), NewLocalMachineService(Agents(), localBootWait, localReplyGrace))
}

func (m *RunMachines) of(sessionID string) VerificationServiceInterface {
	return m.machines.ForSession(sessionID)
}

func (m *RunMachines) VerifyStep(terminalSessionID string, step *models.ScenarioStep) (bool, string, error) {
	return m.of(terminalSessionID).VerifyStep(terminalSessionID, step)
}

func (m *RunMachines) PushFile(sessionID string, targetPath string, content string, mode string) error {
	return m.of(sessionID).PushFile(sessionID, targetPath, content, mode)
}

func (m *RunMachines) WriteToConsole(sessionID string, text string) error {
	return m.of(sessionID).WriteToConsole(sessionID, text)
}

// BuildOn and AwaitMachine are the local machine's (lostMachines); a
// container is never lost to a reload.
func (m *RunMachines) BuildOn(terminalID string) (done func()) {
	if local, ok := m.of(terminalID).(lostMachines); ok {
		return local.BuildOn(terminalID)
	}
	return func() {}
}

func (m *RunMachines) AwaitMachine(terminalID string) bool {
	local, ok := m.of(terminalID).(lostMachines)
	return ok && local.AwaitMachine(terminalID)
}

func (m *RunMachines) ExecInContainer(sessionID string, command []string, env map[string]string, timeout int) (int, string, string, error) {
	return m.of(sessionID).ExecInContainer(sessionID, command, env, timeout)
}

var (
	_ VerificationServiceInterface = (*VerificationService)(nil)
	_ VerificationServiceInterface = (*LocalMachineService)(nil)
	_ VerificationServiceInterface = (*RunMachines)(nil)
)
