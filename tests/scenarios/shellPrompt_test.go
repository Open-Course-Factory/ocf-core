package scenarios_test

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"soli/formations/src/scenarios/models"
	"soli/formations/src/scenarios/services"
)

// debianPrompt is the colour prompt Debian's skeleton .bashrc sets, quoted
// the way an author writes it: backslashes the shell must keep, and a single
// quote that would end a naively quoted assignment.
const debianPrompt = `\[\033[01;32m\]\u@\h\[\033[00m\]:\[\033[01;34m\]\w\[\033[00m\]\$ it's '$(id)' `

func startShellPromptScenario(t *testing.T, verifySvc services.VerificationServiceInterface, prompt string) {
	t.Helper()
	db := freshTestDB(t)
	scenario := models.Scenario{
		Name: "shell-prompt", Title: "Shell Prompt", Machines: models.MainMachineOn(&models.MachineTemplate{InstanceType: "debian", ShellPrompt: prompt, SetupScript: "touch /tmp/ready"}), CreatedByID: "creator-1",
	}
	require.NoError(t, db.Create(&scenario).Error)
	require.NoError(t, db.Create(&models.ScenarioStep{ScenarioID: scenario.ID, Order: 0, Title: "First"}).Error)

	session, err := services.NewScenarioSessionService(db, &mockFlagService{}, verifySvc).
		StartScenario("student-1", scenario.ID, "terminal-prompt", "")
	require.NoError(t, err)
	require.Equal(t, "active", waitForSetupDone(t, db, session.ID), "the prompt must never fail the run")
}

func promptWrites(calls []execCall) []string {
	var writes []string
	for _, call := range calls {
		command := strings.Join(call.command, " ")
		if strings.Contains(command, services.ShellPromptProfilePath) {
			writes = append(writes, call.command[len(call.command)-1])
		}
	}
	return writes
}

// The command is run for real, into a temporary file instead of
// /etc/profile.d, then sourced by bash: the PS1 a login shell ends up with is
// the one thing that matters, quotes and backslashes included.
func TestShellPrompt_ValueWithSingleQuote_LoginShellGetsItVerbatim(t *testing.T) {
	verifySvc := &bgTrackingVerificationService{}
	startShellPromptScenario(t, verifySvc, debianPrompt)

	writes := promptWrites(verifySvc.execCalls)
	require.Len(t, writes, 1)
	setup := strings.Join(verifySvc.execCalls[1].command, " ")
	assert.Contains(t, setup, "touch /tmp/ready", "the prompt is written before the setup script runs")

	profile := filepath.Join(t.TempDir(), "zz-ocf-prompt.sh")
	command := strings.ReplaceAll(writes[0], services.ShellPromptProfilePath, profile)
	require.NoError(t, exec.Command("/bin/sh", "-c", command).Run())

	out, err := exec.Command("bash", "-c", `. "$1"; printf %s "$PS1"`, "_", profile).Output()
	require.NoError(t, err)
	assert.Equal(t, debianPrompt, string(out))
}

// runPromptWrite runs the run's prompt write against files in a temp dir in
// place of the container's.
func runPromptWrite(t *testing.T, write, profile, bashrc string) {
	t.Helper()
	command := strings.ReplaceAll(write, services.ShellPromptProfilePath, profile)
	command = strings.ReplaceAll(command, services.ShellPromptBashrcPath, bashrc)
	require.NoError(t, exec.Command("/bin/sh", "-c", command).Run())
}

func TestShellPrompt_BashrcSetsItsOwnPrompt_TemplatePromptWinsOnce(t *testing.T) {
	verifySvc := &bgTrackingVerificationService{}
	startShellPromptScenario(t, verifySvc, debianPrompt)
	writes := promptWrites(verifySvc.execCalls)
	require.Len(t, writes, 1)

	dir := t.TempDir()
	profile, bashrc := filepath.Join(dir, "zz-ocf-prompt.sh"), filepath.Join(dir, ".bashrc")
	require.NoError(t, os.WriteFile(bashrc, []byte("PS1='\\u@\\h:\\w\\$ '\n"), 0o644))
	runPromptWrite(t, writes[0], profile, bashrc)
	runPromptWrite(t, writes[0], profile, bashrc) // a rebuild writes it again

	out, err := exec.Command("bash", "-c", `. "$1"; printf %s "$PS1"`, "_", bashrc).Output()
	require.NoError(t, err)
	assert.Equal(t, debianPrompt, string(out), "an image whose ~/.bashrc sets PS1 (Ubuntu) must still show the template's prompt")
	content, err := os.ReadFile(bashrc)
	require.NoError(t, err)
	assert.Equal(t, 1, strings.Count(string(content), ". "+profile), "the bashrc sources the prompt once, however many times it is written")
}

func TestShellPrompt_NoBashrc_WritesThePromptAndCreatesNone(t *testing.T) {
	verifySvc := &bgTrackingVerificationService{}
	startShellPromptScenario(t, verifySvc, debianPrompt)
	writes := promptWrites(verifySvc.execCalls)
	require.Len(t, writes, 1)

	dir := t.TempDir()
	profile, bashrc := filepath.Join(dir, "zz-ocf-prompt.sh"), filepath.Join(dir, ".bashrc")
	runPromptWrite(t, writes[0], profile, bashrc)

	assert.FileExists(t, profile)
	assert.NoFileExists(t, bashrc, "an image without bash (Alpine) gets no bashrc")
}

func TestShellPrompt_EmptyValue_WritesNothing(t *testing.T) {
	verifySvc := &bgTrackingVerificationService{}
	startShellPromptScenario(t, verifySvc, "")

	assert.Empty(t, promptWrites(verifySvc.execCalls))
	require.Len(t, verifySvc.execCalls, 1, "only the setup script runs")
}

// failingPromptVerificationService refuses the prompt write and runs
// everything else.
type failingPromptVerificationService struct {
	bgTrackingVerificationService
}

func (m *failingPromptVerificationService) ExecInContainer(sessionID string, command []string, env map[string]string, timeout int) (int, string, string, error) {
	m.execCalls = append(m.execCalls, execCall{sessionID, command, env, timeout})
	if strings.Contains(strings.Join(command, " "), services.ShellPromptProfilePath) {
		return -1, "", "", errors.New("read-only file system")
	}
	return 0, "", "", nil
}

func TestShellPrompt_WriteFails_RunStillBuilds(t *testing.T) {
	verifySvc := &failingPromptVerificationService{}
	startShellPromptScenario(t, verifySvc, debianPrompt)

	require.Len(t, verifySvc.execCalls, 2)
	assert.Contains(t, strings.Join(verifySvc.execCalls[1].command, " "), "touch /tmp/ready")
}

func TestImportScenario_SetsShellPromptFromIndex(t *testing.T) {
	db := freshTestDB(t)
	dir := writeHostnameScenarioDir(t, `"shell_prompt": "\\u@\\h:\\w\\$ "`)

	scenario, err := services.NewScenarioImporterService(db).ImportFromDirectory(dir, "prompt-user", nil, nil, "")
	require.NoError(t, err)

	var reloaded models.Scenario
	require.NoError(t, db.Preload("Machines.MachineTemplate.CompatibleInstanceTypes").First(&reloaded, "id = ?", scenario.ID).Error)
	assert.Equal(t, `\u@\h:\w\$ `, reloaded.MainTemplate().ShellPrompt)
}

// Absent keeps, as for the hostname: an older index.json must not clear a
// prompt set in the editor.
func TestImportScenario_ReimportWithoutShellPrompt_KeepsCurrentOne(t *testing.T) {
	db := freshTestDB(t)
	importer := services.NewScenarioImporterService(db)
	first, err := importer.ImportFromDirectory(writeHostnameScenarioDir(t, `"shell_prompt": "old$ "`), "prompt-user", nil, nil, "")
	require.NoError(t, err)

	_, err = importer.ImportFromDirectory(writeHostnameScenarioDir(t, `"flags": false`), "prompt-user", nil, nil, "")
	require.NoError(t, err)

	var reloaded models.Scenario
	require.NoError(t, db.Preload("Machines.MachineTemplate.CompatibleInstanceTypes").First(&reloaded, "id = ?", first.ID).Error)
	assert.Equal(t, "old$ ", reloaded.MainTemplate().ShellPrompt)
}
