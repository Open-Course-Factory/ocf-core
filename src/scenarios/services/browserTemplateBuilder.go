package services

import (
	"errors"
	"slices"

	"soli/formations/src/scenarios/models"
	ttDto "soli/formations/src/terminalTrainer/dto"
	terminalModels "soli/formations/src/terminalTrainer/models"
	ttServices "soli/formations/src/terminalTrainer/services"
)

// browserTemplateBuilder builds image layers for the machines of the
// learner's browser, on the build service: its one backend, browser/<stack>,
// changes with the images a browser machine boots.
type browserTemplateBuilder struct {
	config terminalModels.BrowserBuilds
	ttServices.TemplateBuildClient
}

func newBrowserTemplateBuilder() browserTemplateBuilder {
	config := terminalModels.BrowserBuildsFromEnv()
	return browserTemplateBuilder{config: config, TemplateBuildClient: ttServices.NewTemplateBuildClient(config.ServiceURL, config.APIKey)}
}

// Backends is the service's; none without a service, and an error when its
// configuration is incomplete.
func (b browserTemplateBuilder) Backends() ([]ttDto.BackendInfo, error) {
	if b.config == (terminalModels.BrowserBuilds{}) {
		return nil, nil
	}
	if !b.config.Enabled() {
		return nil, errors.New("set LABINUX_BUILDS_URL, LABINUX_BUILDS_API_KEY and LABINUX_BUILDS_LAYERS_URL together")
	}
	return b.GetBackends()
}

// BackendsOf is the service's backend for a public template marked for the
// browser, whose machine a browser runs. Public only: the service publishes
// every layer, and a layer holds what the script fetched. An organization's
// templates will also need their author's plan to allow browser machines.
func (b browserTemplateBuilder) BackendsOf(template models.MachineTemplate, backends []ttDto.BackendInfo) []string {
	if !template.IsPublic || !template.BrowserReady || !browserBoots(template) {
		return nil
	}
	return connectedBackends(backends)
}

// browserBoots is whether a machine in the browser is template's machine: a
// container without extra disks, on an image the browser has.
func browserBoots(template models.MachineTemplate) bool {
	machines := models.MainMachineOn(&template)
	return !slices.ContainsFunc(machines, isVirtualMachine) && !slices.ContainsFunc(machines, hasExtraDisks) &&
		models.LabNetwork{Machines: machines}.BootsOn(terminalModels.BrowserCapabilities().Images)
}

func (b browserTemplateBuilder) RequestBuild(template models.MachineTemplate, backend string) (ttServices.TemplateBuildStatus, error) {
	run := LocalProvisioning(models.Scenario{Machines: models.MainMachineOn(&template)})
	features, err := template.GetFeaturesMap()
	if err != nil {
		return ttServices.TemplateBuildStatus{}, err
	}
	return b.RequestTemplateBuild(backend, templateBuildRequest(template, run.Distribution, run.Size, features))
}

func (b browserTemplateBuilder) ReadBuild(backend, hash string) (ttServices.TemplateBuildStatus, error) {
	return b.GetTemplateBuild(backend, hash)
}

func (b browserTemplateBuilder) DeleteBuild(backend, hash string) error {
	return b.DeleteTemplateBuild(backend, hash)
}
