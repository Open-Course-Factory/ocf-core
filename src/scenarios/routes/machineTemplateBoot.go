package scenarioController

import (
	"net/http"
	"time"

	"soli/formations/src/auth/errors"
	"soli/formations/src/scenarios/dto"
	"soli/formations/src/scenarios/models"
	terminalServices "soli/formations/src/terminalTrainer/services"

	"github.com/gin-gonic/gin"
)

// GetMachineTemplateBoot godoc
// @Summary Read how a template machine's setup goes
// @Description The boot a test boot or a template session answered (boot_id): running_setup while the setup script runs, then ready once it ran to its exit status (setup_exit_code tells whether it succeeded), or failed when it was interrupted (a restart of the API). elapsed_seconds is how long the setup has run, or ran. Readable by the one who started it and by those who may author the template.
// @Tags machine-templates
// @Produce json
// @Param id path string true "Machine template ID"
// @Param bootId path string true "Boot ID"
// @Success 200 {object} dto.MachineTemplateBootOutput
// @Failure 404 {object} errors.APIError
// @Security Bearer
// @Router /machine-templates/{id}/boots/{bootId} [get]
func (sc *scenarioLaunchController) GetMachineTemplateBoot(ctx *gin.Context) {
	var boot models.MachineTemplateBoot
	if sc.db.First(&boot, "id = ? AND machine_template_id = ?", ctx.Param("bootId"), ctx.Param("id")).Error != nil || !sc.mayReadBoot(ctx, boot) {
		errors.Respond(ctx, http.StatusNotFound, "Machine template boot not found")
		return
	}
	ctx.JSON(http.StatusOK, dto.MachineTemplateBootOutput{
		BootID:            boot.ID,
		Status:            boot.Status,
		ElapsedSeconds:    int(boot.Elapsed(time.Now()).Seconds()),
		TerminalSessionID: boot.TerminalSessionID,
		MachineSetupReport: dto.MachineSetupReport{
			SetupOutput: boot.SetupOutput, SetupExitCode: boot.SetupExitCode, SetupFromBuild: boot.SetupFromBuild,
		},
	})
}

// mayReadBoot says whether the caller started the boot, or may author its
// template, as a test boot asks.
func (sc *scenarioLaunchController) mayReadBoot(ctx *gin.Context, boot models.MachineTemplateBoot) bool {
	userID := ctx.GetString("userId")
	if boot.UserID == userID {
		return true
	}
	var template models.MachineTemplate
	if sc.db.Select("organization_id").First(&template, "id = ?", boot.MachineTemplateID).Error != nil {
		return false
	}
	return terminalServices.CanAuthorMachineTemplates(sc.db, userID, ctx.GetStringSlice("userRoles"), template.OrganizationID)
}
