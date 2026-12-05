package services

import (
	"errors"
	"fmt"
	"log/slog"
	"maps"

	"gorm.io/gorm"

	"soli/formations/src/scenarios/models"
	ttDto "soli/formations/src/terminalTrainer/dto"
	ttServices "soli/formations/src/terminalTrainer/services"
)

// templateBuildCatalog is the part of the terminal service a build reads: the
// backends, and what each offers.
type templateBuildCatalog interface {
	GetBackends() ([]ttDto.BackendInfo, error)
	GetDistributions(backend string) ([]ttDto.TTDistribution, error)
	GetCatalogSizes() ([]ttDto.TTSize, error)
}

// templateBuilder is tt-backend's template-build routes.
type templateBuilder interface {
	Request(backend string, request ttServices.TemplateBuildRequest) (ttServices.TemplateBuildStatus, error)
	Status(backend, hash string) (ttServices.TemplateBuildStatus, error)
	Delete(backend, hash string) error
}

// TemplateBuildService asks backends to build machine templates and keeps
// what they answer (models.TemplateBuild).
type TemplateBuildService struct {
	db      *gorm.DB
	catalog templateBuildCatalog
	builds  templateBuilder
}

func NewTemplateBuildService(db *gorm.DB) *TemplateBuildService {
	return &TemplateBuildService{db: db, catalog: ttServices.NewTerminalTrainerService(db), builds: ttServices.NewTemplateBuildClient()}
}

// RequestBuilds asks every connected backend to build template's recipe, and
// records each answer. The template's images must be loaded. A backend that
// cannot build it records why; nothing here fails the caller.
func (s *TemplateBuildService) RequestBuilds(template models.MachineTemplate) {
	backends, err := s.catalog.GetBackends()
	if err != nil {
		slog.Warn("template builds: cannot list the backends", "template_id", template.ID, "err", err)
		return
	}
	for _, backend := range backends {
		if backend.Connected {
			s.RequestBuild(template, backend.ID)
		}
	}
}

// RequestBuild asks one backend to build template's recipe, and records its
// answer.
func (s *TemplateBuildService) RequestBuild(template models.MachineTemplate, backend string) {
	status, message := s.requestBuild(template, backend)
	if err := models.RecordTemplateBuild(s.db, template.RecipeHash, backend, status, message); err != nil {
		slog.Error("template builds: cannot record a build", "hash", template.RecipeHash, "backend", backend, "err", err)
	}
}

func (s *TemplateBuildService) requestBuild(template models.MachineTemplate, backend string) (status, message string) {
	request, err := s.buildRequest(template, backend)
	if err != nil {
		return models.TemplateBuildError, err.Error()
	}
	answer, err := s.builds.Request(backend, request)
	return buildStateOf(answer, err)
}

// buildRequest is template's recipe on backend: the distribution, size and
// features a run of it would get there (resolveDistribution), with its build
// features too, since the build is when they are needed.
func (s *TemplateBuildService) buildRequest(template models.MachineTemplate, backend string) (ttServices.TemplateBuildRequest, error) {
	distributions, err := s.catalog.GetDistributions(backend)
	if err != nil {
		return ttServices.TemplateBuildRequest{}, fmt.Errorf("cannot read the backend's distributions: %w", err)
	}
	sizes, _ := s.catalog.GetCatalogSizes() // none: resolveDistribution passes the size through
	distribution, size, features, err := resolveDistribution(models.Scenario{MachineTemplate: &template}, distributions, sizes)
	if err != nil {
		return ttServices.TemplateBuildRequest{}, err
	}
	buildFeatures, _ := template.GetBuildFeaturesMap()
	if features == nil {
		features = map[string]bool{}
	}
	maps.Copy(features, buildFeatures)
	return ttServices.TemplateBuildRequest{
		Hash:         template.RecipeHash,
		Distribution: distribution,
		InstanceKind: sessionInstanceKind(template.InstanceKind),
		Size:         size,
		Features:     features,
		Script:       template.SetupScript,
	}, nil
}

// buildStateOf is the state to record from tt-backend's answer.
func buildStateOf(answer ttServices.TemplateBuildStatus, err error) (status, message string) {
	switch {
	case errors.Is(err, ttServices.ErrTemplateBuildsUnsupported):
		return models.TemplateBuildUnsupported, "This terminal server does not build templates yet: runs build the machine each time"
	case err != nil:
		return models.TemplateBuildError, err.Error()
	case answer.ErrorDetail != "":
		return answer.Status, answer.Message + ": " + answer.ErrorDetail
	default:
		return answer.Status, answer.Message
	}
}
