package services

import (
	"soli/formations/src/payment/catalog"
	"soli/formations/src/scenarios/models"
)

// localMachineMinMemoryMiB: below 1 GiB a Debian lab does not run.
const localMachineMinMemoryMiB = 1024

// localMachineSize is the catalog size a run of scenario gets in the
// learner's browser: the one LocalProvisioning gives it.
// Zero if the catalog no longer has it.
func localMachineSize(scenario models.Scenario) catalog.MachineSize {
	size, _ := catalog.LookupSize(LocalProvisioning(scenario).Size)
	return size
}

// LocalMachineMemoryMiB is the memory, in MiB, a run of scenario gets on a
// machine in the learner's browser: its size's, at least 1 GiB. Above 2 GiB
// the page warns that the learner's computer needs that much (the front's rule).
func LocalMachineMemoryMiB(scenario models.Scenario) int {
	return max(localMachineSize(scenario).MemoryMB, localMachineMinMemoryMiB)
}

// LocalMachineCPUs is the size's vCPUs, rounded up: the catalog counts
// millicores, and half a vCPU still needs a whole one in the browser.
func LocalMachineCPUs(scenario models.Scenario) int {
	return max((localMachineSize(scenario).CPU+catalog.MilliCPUPerVCPU-1)/catalog.MilliCPUPerVCPU, 1)
}

// LocalRunMemoryMiB is the memory a run of lab takes in the learner's
// browser: every machine's (LocalMachineMemoryMiB), together.
func LocalRunMemoryMiB(lab models.Scenario) int {
	if !IsLabRun(&lab) {
		return LocalMachineMemoryMiB(lab)
	}
	total := 0
	for _, machine := range lab.Machines {
		total += LocalMachineMemoryMiB(labMachineView(&lab, machine))
	}
	return total
}

// localMachineLayerMinCPUs are the CPUs the learner's device needs to boot a
// machine with that layer at all: k3s's control plane does not start on one.
var localMachineLayerMinCPUs = map[string]int{"k3s": 2}

// LocalRunMinCPUs is the fewest CPUs the learner's device needs to run lab in
// the browser: the most any of its machines' layers needs, 0 for none.
func LocalRunMinCPUs(lab models.Scenario) int {
	minimum := 0
	for _, machine := range lab.Machines {
		if machine.MachineTemplate == nil {
			continue
		}
		// Unparseable reads as none: the hooks refuse it on save.
		layers, _ := machine.MachineTemplate.GetMachineLayers()
		for _, layer := range layers {
			minimum = max(minimum, localMachineLayerMinCPUs[layer])
		}
	}
	return minimum
}
