package scenarios_test

import (
	"testing"

	"soli/formations/src/scenarios/models"
	"soli/formations/src/scenarios/services"

	"github.com/stretchr/testify/assert"
)

// A lab that gives its machine the internet asks for the network like one
// whose setup needs the mirror, so the plan decides at launch, as it does for
// a container (StartLocalSession).
func TestLocalProvisioning_LabWithInternet_AsksForTheNetwork(t *testing.T) {
	provisioning := services.LocalProvisioning(models.Scenario{InstanceType: "s", MachineNetwork: true})
	assert.Equal(t, map[string]bool{"network": true}, provisioning.Features)
}
