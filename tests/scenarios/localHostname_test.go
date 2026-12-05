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
	terminalModels "soli/formations/src/terminalTrainer/models"
)

const localTerminalID = terminalModels.LocalSessionIDPrefix + "hostname"

func startHostnameScenario(t *testing.T, verifySvc services.VerificationServiceInterface, hostname, terminalID string) {
	t.Helper()
	db := freshTestDB(t)
	scenario := models.Scenario{
		Name: "local-hostname", Title: "Local Hostname", Machines: models.MainMachineOn(&models.MachineTemplate{InstanceType: "debian", Hostname: hostname, SetupScript: "touch /tmp/ready"}), CreatedByID: "creator-1",
	}
	require.NoError(t, db.Create(&scenario).Error)
	require.NoError(t, db.Create(&models.ScenarioStep{ScenarioID: scenario.ID, Order: 0, Title: "First"}).Error)

	session, err := services.NewScenarioSessionService(db, &mockFlagService{}, verifySvc).
		StartScenario("student-1", scenario.ID, terminalID, "")
	require.NoError(t, err)
	require.Equal(t, "active", waitForSetupDone(t, db, session.ID), "the hostname must never fail the run")
}

func hostnameWrites(calls []execCall) []string {
	var writes []string
	for _, call := range calls {
		if strings.Contains(strings.Join(call.command, " "), "/etc/hostname") {
			writes = append(writes, call.command[len(call.command)-1])
		}
	}
	return writes
}

// runHostnameCommand runs the command for real against temporary copies of
// /etc/hostname and /etc/hosts, with the hostname binary shadowed.
func runHostnameCommand(t *testing.T, command, hostnameFile, hostsFile string) {
	t.Helper()
	command = strings.ReplaceAll(command, "/etc/hostname", hostnameFile)
	command = strings.ReplaceAll(command, "/etc/hosts", hostsFile)
	out, err := exec.Command("/bin/sh", "-c", "hostname() { :; }; "+command).CombinedOutput()
	require.NoError(t, err, string(out))
}

func TestLocalHostname_LocalMachine_WritesHostnameAndHostsOnce(t *testing.T) {
	verifySvc := &bgTrackingVerificationService{}
	startHostnameScenario(t, verifySvc, "srv-inventaire", localTerminalID)

	writes := hostnameWrites(verifySvc.execCalls)
	require.Len(t, writes, 1)
	assert.Contains(t, writes[0], "hostname srv-inventaire")
	assert.Contains(t, strings.Join(verifySvc.execCalls[len(verifySvc.execCalls)-1].command, " "), "touch /tmp/ready",
		"the hostname is set before the setup script runs")

	dir := t.TempDir()
	hostnameFile, hostsFile := filepath.Join(dir, "hostname"), filepath.Join(dir, "hosts")
	require.NoError(t, os.WriteFile(hostsFile, []byte("127.0.0.1 localhost\n127.0.1.1 srv\n"), 0o644))
	runHostnameCommand(t, writes[0], hostnameFile, hostsFile)
	runHostnameCommand(t, writes[0], hostnameFile, hostsFile) // a rebuild on reload runs it again

	name, err := os.ReadFile(hostnameFile)
	require.NoError(t, err)
	assert.Equal(t, "srv-inventaire\n", string(name))
	hosts, err := os.ReadFile(hostsFile)
	require.NoError(t, err)
	assert.Equal(t, "127.0.0.1 localhost\n127.0.1.1 srv\n127.0.1.1 srv-inventaire\n", string(hosts),
		"one line for the name, however often the world is built, and a prefix of it is not the name")
}

// tt-backend names an Incus container when it creates it.
func TestLocalHostname_IncusTerminal_WritesNothing(t *testing.T) {
	verifySvc := &bgTrackingVerificationService{}
	startHostnameScenario(t, verifySvc, "srv-inventaire", "terminal-incus")

	assert.Empty(t, hostnameWrites(verifySvc.execCalls))
}

func TestLocalHostname_EmptyOrInvalid_WritesNothing(t *testing.T) {
	for _, hostname := range []string{"", "srv;reboot", "$(id)"} {
		verifySvc := &bgTrackingVerificationService{}
		startHostnameScenario(t, verifySvc, hostname, localTerminalID)

		assert.Empty(t, hostnameWrites(verifySvc.execCalls), "hostname %q", hostname)
	}
}

// failingHostnameVerificationService refuses the hostname write and runs
// everything else.
type failingHostnameVerificationService struct {
	bgTrackingVerificationService
}

func (m *failingHostnameVerificationService) ExecInContainer(sessionID string, command []string, env map[string]string, timeout int) (int, string, string, error) {
	m.execCalls = append(m.execCalls, execCall{sessionID, command, env, timeout})
	if strings.Contains(strings.Join(command, " "), "/etc/hostname") {
		return -1, "", "", errors.New("read-only file system")
	}
	return 0, "", "", nil
}

func TestLocalHostname_WriteFails_RunStillBuilds(t *testing.T) {
	verifySvc := &failingHostnameVerificationService{}
	startHostnameScenario(t, verifySvc, "srv-inventaire", localTerminalID)

	last := verifySvc.execCalls[len(verifySvc.execCalls)-1]
	assert.Contains(t, strings.Join(last.command, " "), "touch /tmp/ready")
}
