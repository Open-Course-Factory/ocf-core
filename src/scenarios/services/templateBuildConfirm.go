package services

import (
	"errors"
	"log/slog"
	"strings"

	"soli/formations/src/scenarios/models"
	terminalModels "soli/formations/src/terminalTrainer/models"
)

// templateLayerRecipeFile holds, in a machine that booted its template's
// layer, the recipe the layer was built from (local-machine-image
// template-builds/README.md).
const templateLayerRecipeFile = "/usr/lib/kw-layers/template"

const templateLayerCheckTimeoutSeconds = 10

// startedFromBuild is whether terminalID's machine started from its
// template's build, its setup script already run. Where the runtime is only
// offered the build (ConfirmsBuilds), the machine is asked: one that does not
// say so is taken for a plain one, as running the script again beats running a
// lab without it. Its tab having left is no answer: ErrNoMachineAgent.
func (s *ScenarioSessionService) startedFromBuild(terminalID string) (bool, error) {
	build := s.templateBuildCopiedInto(terminalID)
	if build == "" {
		return false, nil
	}
	if !terminalModels.SessionCapabilities(terminalID).ConfirmsBuilds {
		return true, nil
	}
	exitCode, recipe, _, err := s.verificationService.ExecInContainer(terminalID, []string{"cat", templateLayerRecipeFile}, nil, templateLayerCheckTimeoutSeconds)
	if errors.Is(err, ErrNoMachineAgent) {
		return false, err
	}
	if err == nil && exitCode == 0 && strings.TrimSpace(recipe) == build {
		return true, nil
	}
	slog.Info("the machine started without its template's build: its setup script runs", "terminal_session_id", terminalID, "build", build, "exit_code", exitCode, "err", err)
	s.forgetRefusedBuild(terminalID, build)
	return false, nil
}

// forgetRefusedBuild records that terminalID's machine did not start from
// build, and checks in the background that its runtime still has it.
func (s *ScenarioSessionService) forgetRefusedBuild(terminalID, build string) {
	var terminal terminalModels.Terminal
	row := s.db.Model(&terminal).Where("session_id = ?", terminalID)
	if err := row.UpdateColumn("template_build", "").Error; err != nil {
		slog.Error("cannot record that a machine started without its build", "terminal_session_id", terminalID, "err", err)
	}
	if err := s.db.Select("backend").Where("session_id = ?", terminalID).First(&terminal).Error; err != nil {
		return
	}
	go NewTemplateBuildService(s.db).refreshReadyBuild(build, terminal.Backend)
}

// refreshReadyBuild asks whether the ready build of hash that machines on
// backend use is still there: a lost one is no longer offered, and the sweep
// asks for it again.
func (s *TemplateBuildService) refreshReadyBuild(hash, backend string) {
	build, err := models.ReadyTemplateBuild(s.db, hash, backend)
	if err != nil {
		slog.Warn("template builds: cannot read a build", "hash", hash, "backend", backend, "err", err)
		return
	}
	if build != nil {
		s.refreshBuild(*build)
	}
}
