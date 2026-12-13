package scenarioRegistration

import (
	"log/slog"

	"soli/formations/src/auth/access"
	sqldb "soli/formations/src/db"
	"soli/formations/src/scenarios/dto"
	scenarioHooks "soli/formations/src/scenarios/hooks"
	"soli/formations/src/scenarios/models"
	"soli/formations/src/scenarios/services"
	terminalServices "soli/formations/src/terminalTrainer/services"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

// machineTemplateComputed is the generic read's Computed: MachineTemplateComputedIn
// on the framework's database.
func machineTemplateComputed(c *gin.Context, items []*dto.MachineTemplateOutput) error {
	return MachineTemplateComputedIn(sqldb.DB, c, items)
}

// MachineTemplateComputedIn fills what a template read needs besides its row,
// once for a whole page: the caller's rights, the labs on each template and
// its last run, its distribution and, for one who reads its script, its
// builds. For one who does not, it leaves the setup script out.
func MachineTemplateComputedIn(db *gorm.DB, c *gin.Context, items []*dto.MachineTemplateOutput) error {
	caller := access.Caller{UserID: c.GetString("userId"), Roles: readRoles(c)}
	ids := make([]uuid.UUID, len(items))
	for i, item := range items {
		ids[i] = item.ID
	}
	rights, err := scenarioHooks.MachineTemplateRightsOf(db, caller, rightsRows(items))
	if err != nil {
		return err
	}
	labs, err := models.LabCountsOn(db, ids)
	if err != nil {
		return err
	}
	lastRuns, err := models.LastRunsOn(db, ids)
	if err != nil {
		return err
	}
	builds, err := models.TemplateBuildsOfRecipes(db, builtRecipes(items, rights))
	if err != nil {
		return err
	}
	distributions := TemplateDistributions(db, ids)
	for i, item := range items {
		item.CanManage, item.CanApplyToAll = rights[i].Manage, rights[i].ApplyToAll
		item.UsedByLabs, item.LastUsedAt = labs[item.ID], lastRuns[item.ID]
		item.Distribution = distributions[item.ID]
		if !rights[i].ReadsScripts {
			item.SetupScript = ""
			continue
		}
		if item.Prebuild {
			item.Builds = templateBuildsOutput(builds[item.RecipeHash])
		}
	}
	return nil
}

// rightsRows are the template fields the rights read, from each output.
func rightsRows(items []*dto.MachineTemplateOutput) []*models.MachineTemplate {
	rows := make([]*models.MachineTemplate, len(items))
	for i, item := range items {
		rows[i] = &models.MachineTemplate{OrganizationID: item.OrganizationID, IsPublic: item.IsPublic,
			LabOwned: item.LabOwned, CreatedByID: item.CreatedByID}
		rows[i].ID = item.ID
	}
	return rows
}

// builtRecipes are the recipes whose builds the page shows: those of the
// templates that ask for builds, to one who reads their script.
func builtRecipes(items []*dto.MachineTemplateOutput, rights []scenarioHooks.TemplateRights) []string {
	var hashes []string
	for i, item := range items {
		if item.Prebuild && rights[i].ReadsScripts {
			hashes = append(hashes, item.RecipeHash)
		}
	}
	return hashes
}

// templateBuildsOutput are a recipe's builds as a read shows them.
func templateBuildsOutput(builds []models.TemplateBuild) []dto.TemplateBuildOutput {
	out := make([]dto.TemplateBuildOutput, 0, len(builds))
	for _, build := range builds {
		out = append(out, dto.TemplateBuildOutput{Backend: build.Backend, Status: build.Status, Message: build.Message})
	}
	return out
}

// TemplateDistributions are the distributions a launch of each template would
// get (services.TemplateDistribution), from tt-backend's catalogue read once;
// a template whose distribution the catalogue cannot tell is absent.
//
// ponytail: reads tt-backend's default catalogue; a template may resolve to
// another distribution on another backend, where the launch decides.
func TemplateDistributions(db *gorm.DB, templateIDs []uuid.UUID) map[uuid.UUID]string {
	distributions := map[uuid.UUID]string{}
	if len(templateIDs) == 0 {
		return distributions
	}
	tt := terminalServices.NewTerminalTrainerService(db)
	catalogue, err := tt.GetDistributions("")
	if err != nil {
		slog.Warn("could not read the catalogue to name the templates' distributions", "err", err)
		return distributions
	}
	sizes, _ := tt.GetCatalogSizes() // no sizes: the stored size is kept, as at launch
	var templates []models.MachineTemplate
	if err := db.Preload("CompatibleInstanceTypes").Where("id IN ?", templateIDs).Find(&templates).Error; err != nil {
		return distributions
	}
	for i := range templates {
		if distribution, err := services.TemplateDistribution(&templates[i], catalogue, sizes); err == nil {
			distributions[templates[i].ID] = distribution
		}
	}
	return distributions
}
