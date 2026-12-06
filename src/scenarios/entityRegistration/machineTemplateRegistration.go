package scenarioRegistration

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"

	"soli/formations/src/auth/access"
	authModels "soli/formations/src/auth/models"
	ems "soli/formations/src/entityManagement/entityManagementService"
	entityManagementInterfaces "soli/formations/src/entityManagement/interfaces"
	entityManagementModels "soli/formations/src/entityManagement/models"
	"soli/formations/src/scenarios/dto"
	scenarioHooks "soli/formations/src/scenarios/hooks"
	"soli/formations/src/scenarios/models"
	"soli/formations/src/scenarios/services"
	terminalDto "soli/formations/src/terminalTrainer/dto"
	terminalServices "soli/formations/src/terminalTrainer/services"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

// RegisterMachineTemplate lets members read the machine templates the read
// scope gives them and edit or delete those the template hooks let them
// author. Members create templates through POST
// /organizations/:id/machine-templates, which names the organization; the
// generic POST is for administrators.
func RegisterMachineTemplate(service *ems.EntityRegistrationService) {
	ems.RegisterTypedEntity[models.MachineTemplate, dto.CreateMachineTemplateInput, dto.EditMachineTemplateInput, dto.MachineTemplateOutput](
		service,
		"MachineTemplate",
		entityManagementInterfaces.TypedEntityRegistration[models.MachineTemplate, dto.CreateMachineTemplateInput, dto.EditMachineTemplateInput, dto.MachineTemplateOutput]{
			Converters: entityManagementInterfaces.TypedEntityConverters[models.MachineTemplate, dto.CreateMachineTemplateInput, dto.EditMachineTemplateInput, dto.MachineTemplateOutput]{
				ModelToDto: func(model *models.MachineTemplate) (dto.MachineTemplateOutput, error) {
					return MachineTemplateToOutput(model), nil
				},
				DtoToModel: MachineTemplateFromCreateInput,
				DtoToMap:   MachineTemplateUpdates,
			},
			DefaultIncludes: []string{"CompatibleInstanceTypes"},
			Roles: entityManagementInterfaces.EntityRoles{
				Roles: map[string]string{
					string(authModels.Member): "(" + http.MethodGet + "|" + http.MethodPatch + "|" + http.MethodDelete + ")",
					string(authModels.Admin):  "(" + http.MethodGet + "|" + http.MethodPost + "|" + http.MethodPatch + "|" + http.MethodDelete + ")",
				},
			},
			SwaggerConfig: &entityManagementInterfaces.EntitySwaggerConfig{
				Tag:        "machine-templates",
				EntityName: "MachineTemplate",
				GetAll:     &entityManagementInterfaces.SwaggerOperation{Summary: "List machine templates", Description: "The templates of the organizations where the caller authors labs, and public ones. ?unused=true keeps those no live lab runs on (an archived lab still uses its template), the managers' view; ?for_lab=<lab id> those the lab may run on (its organization's library, public templates and the lab's own), the editor's", Tags: []string{"machine-templates"}, Security: true},
				GetOne:     &entityManagementInterfaces.SwaggerOperation{Summary: "Get a machine template", Description: "One template the caller may read", Tags: []string{"machine-templates"}, Security: true},
				Create:     &entityManagementInterfaces.SwaggerOperation{Summary: "Create a machine template", Description: "Administrators only; teachers use POST /organizations/{id}/machine-templates", Tags: []string{"machine-templates"}, Security: true},
				Update:     &entityManagementInterfaces.SwaggerOperation{Summary: "Edit a machine template", Description: "Teacher+ of the template's organization whose plan allows templates; a public template, administrators only. A template labs run on needs mode freeze or all in the body (409 with error.details {labs, other_count} otherwise), unless the edit changes nothing. Mode all, which changes the machine under every one of those labs, takes a manager or owner of the organization, or an administrator, except on a lab's own template (lab_owned), which runs under that lab only (403 otherwise; can_apply_to_all on the template says it). A frozen template is never edited: copy it with POST /organizations/{id}/machine-templates and copy_of. compatible_instance_types, when sent, replaces the images.", Tags: []string{"machine-templates"}, Security: true},
				Delete:     &entityManagementInterfaces.SwaggerOperation{Summary: "Delete a machine template", Description: "Teacher+ of the template's organization whose plan allows templates; a public template, administrators only. Refused while a lab runs on it", Tags: []string{"machine-templates"}, Security: true},
			},
		},
	)
	service.RegisterReadScope("MachineTemplate", machineTemplateReadScope, "unused", "for_lab")
	service.RegisterDtoRedactor("MachineTemplate", settleMachineTemplateOutput)
}

// settleMachineTemplateOutput sets what a template read needs the request
// for: the caller's rights on it, its use and its distribution.
//
// The rights (can_manage, can_apply_to_all: scenarioHooks.CanManageMachineTemplate,
// CanApplyEditToAllLabs) depend on the organization and the publication
// only, so a list asks once for each pair (memo kept on the request); a
// lab's own template follows its lab, so it is asked alone.
func settleMachineTemplateOutput(c *gin.Context, dtoPtr any, db *gorm.DB) error {
	wrapper, ok := dtoPtr.(*any)
	if !ok {
		return nil
	}
	output, ok := (*wrapper).(dto.MachineTemplateOutput)
	if !ok {
		return nil
	}
	rights := templateRightsLike(c, db, models.MachineTemplate{BaseModel: entityManagementModels.BaseModel{ID: output.ID},
		OrganizationID: output.OrganizationID, IsPublic: output.IsPublic, LabOwned: output.LabOwned, CreatedByID: output.CreatedByID})
	output.CanManage, output.CanApplyToAll = rights.manage, rights.applyToAll
	if err := settleTemplateUse(db, &output); err != nil {
		return err
	}
	output.Distribution = TemplateDistributionFor(c, db, output.ID)
	*wrapper = output
	return nil
}

// settleTemplateUse sets used_by_labs and last_used_at, read from the labs
// on the template and their runs (models.LabsRunningOn, LastRunOn).
// ponytail: two queries per template read; one grouped query each for the
// list if pages grow.
func settleTemplateUse(db *gorm.DB, output *dto.MachineTemplateOutput) error {
	var labs int64
	if err := models.LabsRunningOn(db, output.ID).Count(&labs).Error; err != nil {
		return err
	}
	lastRun, err := models.LastRunOn(db, output.ID)
	output.UsedByLabs, output.LastUsedAt = int(labs), lastRun
	return err
}

const templateCatalogueMemoKey = "machine_template_catalogue"

// templateCatalogue is tt-backend's catalogue, read once for a request.
type templateCatalogue struct {
	distributions []terminalDto.TTDistribution
	sizes         []terminalDto.TTSize
	err           error
}

// TemplateDistributionFor is the distribution a launch of the template would
// get (services.TemplateDistribution), "" when the catalogue cannot tell:
// what every template output says, read or created.
//
// ponytail: reads tt-backend's default catalogue; a template may resolve to
// another distribution on another backend, where the launch decides.
func TemplateDistributionFor(c *gin.Context, db *gorm.DB, templateID uuid.UUID) string {
	catalogue := requestCatalogue(c, db)
	if catalogue.err != nil {
		return ""
	}
	var template models.MachineTemplate
	if err := db.Preload("CompatibleInstanceTypes").First(&template, "id = ?", templateID).Error; err != nil {
		return ""
	}
	distribution, err := services.TemplateDistribution(&template, catalogue.distributions, catalogue.sizes)
	if err != nil {
		return ""
	}
	return distribution
}

// requestCatalogue is tt-backend's catalogue for this request: one read for a
// whole list.
func requestCatalogue(c *gin.Context, db *gorm.DB) templateCatalogue {
	if memo, ok := c.Get(templateCatalogueMemoKey); ok {
		return memo.(templateCatalogue)
	}
	tt := terminalServices.NewTerminalTrainerService(db)
	catalogue := templateCatalogue{}
	catalogue.distributions, catalogue.err = tt.GetDistributions("")
	if catalogue.err == nil {
		catalogue.sizes, _ = tt.GetCatalogSizes() // no sizes: the stored size is kept, as at launch
	} else {
		slog.Warn("could not read the catalogue to name the templates' distributions", "err", catalogue.err)
	}
	c.Set(templateCatalogueMemoKey, catalogue)
	return catalogue
}

const templateRightsMemoKey = "machine_template_rights"

type templateRights struct{ manage, applyToAll bool }

func templateRightsLike(c *gin.Context, db *gorm.DB, template models.MachineTemplate) templateRights {
	memo, _ := c.Get(templateRightsMemoKey)
	answers, ok := memo.(map[string]templateRights)
	if !ok {
		answers = map[string]templateRights{}
		c.Set(templateRightsMemoKey, answers)
	}
	org := "platform"
	if template.OrganizationID != nil {
		org = template.OrganizationID.String()
	}
	key := fmt.Sprintf("%s|%t", org, template.IsPublic)
	if template.LabOwned {
		// ponytail: its lab's rights, one answer per template: a labs query and
		// an organization role check for each lab-owned template of a page.
		// One grouped query over the page's templates if pages grow past ~100.
		key = template.ID.String()
	}
	if answer, known := answers[key]; known {
		return answer
	}
	userID, roles := c.GetString("userId"), readRoles(c)
	answers[key] = templateRights{
		manage:     scenarioHooks.CanManageMachineTemplate(db, userID, roles, &template),
		applyToAll: scenarioHooks.CanApplyEditToAllLabs(db, userID, roles, &template),
	}
	return answers[key]
}

// machineTemplateReadScope holds both the list and GET /:id to the templates
// the caller may read (scenarioHooks.ReadableMachineTemplateIDs), narrowed by
// the list's own filters (templateListFilter).
func machineTemplateReadScope(c *gin.Context, db *gorm.DB) ([]string, error) {
	var readable []string
	if !access.IsAdmin(readRoles(c)) {
		var err error
		if readable, err = scenarioHooks.ReadableMachineTemplateIDs(db, c.GetString("userId")); err != nil {
			return nil, err
		}
	}
	filtered, err := templateListFilter(c, db)
	if err != nil || filtered == nil {
		return readable, err
	}
	if readable != nil {
		filtered = filtered.Where("machine_templates.id IN ?", readable)
	}
	ids := []string{}
	err = filtered.Pluck("machine_templates.id", &ids).Error
	return ids, err
}

// templateListFilter is the templates the list's filters keep, nil when it
// asks none: ?unused=true, those no live lab runs on (models.TemplatesInUse),
// the managers' view; ?for_lab=<lab id>, those the lab may run on
// (models.TemplatesALabMayRunOn), the editor's. An unknown lab keeps none.
func templateListFilter(c *gin.Context, db *gorm.DB) (*gorm.DB, error) {
	unused, forLab := c.Query("unused") == "true", c.Query("for_lab")
	if !unused && forLab == "" {
		return nil, nil
	}
	newQuery := db.Session(&gorm.Session{NewDB: true})
	templates := db.Model(&models.MachineTemplate{})
	if unused {
		templates = templates.Where("machine_templates.id NOT IN (?)", models.TemplatesInUse(newQuery))
	}
	if forLab == "" {
		return templates, nil
	}
	lab, err := labToListTemplatesFor(db, forLab)
	if err != nil || lab == nil {
		return templates.Where("1 = 0"), err
	}
	return templates.Where("machine_templates.id IN (?)", models.TemplatesALabMayRunOn(newQuery, lab).Select("machine_templates.id")), nil
}

// labToListTemplatesFor is the live lab ?for_lab names, nil when none is.
func labToListTemplatesFor(db *gorm.DB, labID string) (*models.Scenario, error) {
	id, err := uuid.Parse(labID)
	if err != nil {
		return nil, nil
	}
	var lab models.Scenario
	err = db.Select("id", "organization_id").First(&lab, "id = ?", id).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	return &lab, err
}

// MachineTemplateToOutput is the one MachineTemplate -> output mapper.
func MachineTemplateToOutput(model *models.MachineTemplate) dto.MachineTemplateOutput {
	return dto.MachineTemplateOutput{
		ID:                      model.ID,
		Name:                    model.Name,
		Title:                   model.Title,
		Description:             model.Description,
		OrganizationID:          model.OrganizationID,
		CreatedByID:             model.CreatedByID,
		IsPublic:                model.IsPublic,
		Kind:                    model.Kind,
		Ports:                   orEmpty(model.Ports),
		InstanceKind:            model.InstanceKind,
		BrowserReady:            model.BrowserReady,
		Disks:                   orEmpty(model.Disks),
		FrozenAt:                model.FrozenAt,
		LabOwned:                model.LabOwned,
		InstanceType:            model.InstanceType,
		OsType:                  model.OsType,
		Hostname:                model.Hostname,
		ShellPrompt:             model.ShellPrompt,
		SessionUser:             model.SessionUser,
		RequiredFeatures:        model.RequiredFeatures,
		BuildFeatures:           model.BuildFeatures,
		SetupScript:             model.SetupScript,
		MachineApps:             model.MachineApps,
		MachineDisplay:          model.MachineDisplay,
		MachineBoot:             model.MachineBoot,
		CompatibleInstanceTypes: orEmpty(InstanceTypesToOutput(model.CompatibleInstanceTypes)),
		CreatedAt:               model.CreatedAt,
		UpdatedAt:               model.UpdatedAt,
	}
}

// orEmpty answers none as an empty list: a client reads [] where a legacy row
// or an unset field holds null.
func orEmpty[T any](items []T) []T {
	if items == nil {
		return []T{}
	}
	return items
}

// MachineTemplateFromCreateInput is the one create input -> MachineTemplate
// mapping, shared by the generic POST and the organization route. An unnamed
// kind is a server and an unnamed instance kind a container: the defaults,
// not a guess from the rest.
func MachineTemplateFromCreateInput(input dto.CreateMachineTemplateInput) *models.MachineTemplate {
	template := &models.MachineTemplate{
		Name:                    input.Name,
		Title:                   input.Title,
		Description:             input.Description,
		OrganizationID:          input.OrganizationID,
		IsPublic:                input.IsPublic,
		Kind:                    input.Kind,
		Ports:                   input.Ports,
		InstanceKind:            input.InstanceKind,
		BrowserReady:            input.BrowserReady,
		Disks:                   input.Disks,
		InstanceType:            input.InstanceType,
		OsType:                  input.OsType,
		Hostname:                input.Hostname,
		ShellPrompt:             input.ShellPrompt,
		SessionUser:             input.SessionUser,
		RequiredFeatures:        input.RequiredFeatures,
		BuildFeatures:           input.BuildFeatures,
		SetupScript:             input.SetupScript,
		MachineApps:             input.MachineApps,
		MachineDisplay:          input.MachineDisplay,
		MachineBoot:             input.MachineBoot,
		CompatibleInstanceTypes: TemplateImagesFromInput(input.CompatibleInstanceTypes),
	}
	template.DefaultKinds()
	return template
}

// TemplateImagesFromInput are the template's own distributions, cleaned like
// a lab's (PreferenceOrderedImages). No lab added them, so they name none.
func TemplateImagesFromInput(images []dto.MachineImageInput) []models.ScenarioInstanceType {
	out := make([]models.ScenarioInstanceType, 0, len(images))
	for _, image := range images {
		out = append(out, models.ScenarioInstanceType{InstanceType: image.InstanceType, OsType: image.OsType, Priority: image.Priority})
	}
	return models.PreferenceOrderedImages(out)
}

// MachineTemplateUpdates is the column update of an edit: only the fields it
// names, plus its mode and new images, which the template hooks take out.
func MachineTemplateUpdates(input dto.EditMachineTemplateInput) map[string]any {
	updates := map[string]any{}
	setUpdate(updates, "name", input.Name)
	setUpdate(updates, "title", input.Title)
	setUpdate(updates, "description", input.Description)
	setUpdate(updates, "is_public", input.IsPublic)
	setUpdate(updates, "kind", input.Kind)
	setUpdate(updates, "ports", input.Ports)
	setUpdate(updates, "instance_kind", input.InstanceKind)
	setUpdate(updates, "browser_ready", input.BrowserReady)
	setUpdate(updates, "disks", input.Disks)
	setUpdate(updates, "instance_type", input.InstanceType)
	setUpdate(updates, "os_type", input.OsType)
	setUpdate(updates, "hostname", input.Hostname)
	setUpdate(updates, "shell_prompt", input.ShellPrompt)
	setUpdate(updates, "session_user", input.SessionUser)
	setUpdate(updates, "required_features", input.RequiredFeatures)
	setUpdate(updates, "build_features", input.BuildFeatures)
	setUpdate(updates, "setup_script", input.SetupScript)
	setUpdate(updates, "machine_apps", input.MachineApps)
	setUpdate(updates, "machine_display", input.MachineDisplay)
	setUpdate(updates, "machine_boot", input.MachineBoot)
	setUpdate(updates, models.MachineTemplateImagesKey, input.CompatibleInstanceTypes)
	setUpdate(updates, models.MachineTemplateEditModeKey, input.Mode)
	return updates
}

func setUpdate[T any](updates map[string]any, column string, value *T) {
	if value != nil {
		updates[column] = *value
	}
}
