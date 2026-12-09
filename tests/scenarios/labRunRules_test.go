package scenarios_test

// Names and ports the way tt-backend's lab runs accept them
// (tt-backend backend/lab_runs.go): a lab that saves here launches there.

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	"soli/formations/src/scenarios/models"
)

func TestLabMachineName_TtBackendRule(t *testing.T) {
	for name, valid := range map[string]bool{
		"router": true, "web-01": true, "a": true, strings.Repeat("a", 31): true,
		"1router": false, strings.Repeat("a", 32): false, "Router": false, "web-": false, "": false,
	} {
		assert.Equal(t, valid, models.LabMachineNameProblem(name) == "", name)
	}
}

func TestMainMachineName_AlwaysALabMachineName(t *testing.T) {
	for _, hostname := range []string{"web01", "1web", strings.Repeat("h", 40), "Admin", ""} {
		name := models.MainMachineName(hostname)
		assert.Empty(t, models.LabMachineNameProblem(name), "%q gave %q", hostname, name)
	}
	assert.Equal(t, "admin", models.MainMachineName("Admin"))
}

func TestMachineTemplatePorts_TtBackendRule(t *testing.T) {
	ports := func(names ...string) []models.MachinePort {
		out := make([]models.MachinePort, len(names))
		for i, name := range names {
			out[i] = models.MachinePort{Name: name}
		}
		return out
	}
	nine := make([]string, 9)
	for i := range nine {
		nine[i] = fmt.Sprintf("eth%d", i)
	}
	cases := map[string]struct {
		ports []models.MachinePort
		valid bool
	}{
		"interface names":      {ports("eth0", "lan", "ens3"), true},
		"eight ports":          {ports(nine[:8]...), true},
		"nine ports":           {ports(nine...), false},
		"one letter":           {ports("e"), false},
		"a leading digit":      {ports("0eth"), false},
		"an underscore":        {ports("eth_0"), false},
		"a dash":               {ports("eth-0"), false},
		"capitals":             {ports("ETH0"), false},
		"the root disk's name": {ports("root"), false},
		"the data volume's":    {ports("data"), false},
		"the build NIC device": {ports("ocfbuild"), false},
		"the build NIC's name": {ports("build0"), false},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, c.valid, models.PortsProblem(c.ports) == "", models.PortsProblem(c.ports))
		})
	}
}

func TestLabSwitchName_TtBackendRule(t *testing.T) {
	sw := models.ScenarioSwitch{Name: "1lan", Kind: models.SwitchKindLab}
	_, problem := sw.ShapeProblem()
	assert.Contains(t, problem, "switch name")
}

func TestCableVlans_TaggedTwice_Refused(t *testing.T) {
	assert.NotEmpty(t, models.ScenarioCable{TaggedVlans: []int{10, 20, 10}}.VlanProblem())
	assert.Empty(t, models.ScenarioCable{TaggedVlans: []int{10, 20}}.VlanProblem())
}
