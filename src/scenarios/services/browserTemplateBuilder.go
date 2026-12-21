package services

import (
	"errors"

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
// None for a template with layers of its own (MachineLayers): a build is
// made over the network layer only, so it would hold none of what they
// bring, and the page runs the script over them instead.
func (b browserTemplateBuilder) BackendsOf(template models.MachineTemplate, backends []ttDto.BackendInfo) []string {
	if !template.IsPublic || !template.BrowserReady || !browserBoots(template) || template.HasMachineLayers() {
		return nil
	}
	return connectedBackends(backends)
}

// browserBoots is whether the browser runs template's machine
// (MachineTemplate.BrowserRefusal).
func browserBoots(template models.MachineTemplate) bool {
	return template.BrowserRefusal() == ""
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
