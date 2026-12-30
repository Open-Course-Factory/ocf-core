package organizationHooks

import (
	"fmt"

	access "soli/formations/src/auth/access"
	"soli/formations/src/entityManagement/hooks"
	"soli/formations/src/organizations/models"
	"soli/formations/src/utils"

	"gorm.io/gorm"
)

// OrganizationRetentionAuthorizationHook makes retention_days and
// report_archive_years owners' only (models.OrganizationOwners) on PATCH
// /organizations/:id. Managers may edit the organization, but how long a
// departed student's data is kept is the data controller's decision, and the UI
// hiding the field is not a rule.
type OrganizationRetentionAuthorizationHook struct {
	db *gorm.DB
}

func NewOrganizationRetentionAuthorizationHook(db *gorm.DB) hooks.Hook {
	return &OrganizationRetentionAuthorizationHook{db: db}
}

func (h *OrganizationRetentionAuthorizationHook) GetName() string {
	return "organization_retention_authorization"
}
func (h *OrganizationRetentionAuthorizationHook) GetEntityName() string { return "Organization" }
func (h *OrganizationRetentionAuthorizationHook) GetHookTypes() []hooks.HookType {
	return []hooks.HookType{hooks.BeforeUpdate}
}
func (h *OrganizationRetentionAuthorizationHook) IsEnabled() bool  { return true }
func (h *OrganizationRetentionAuthorizationHook) GetPriority() int { return 5 }

func (h *OrganizationRetentionAuthorizationHook) Execute(ctx *hooks.HookContext) error {
	patch, ok := ctx.NewEntity.(map[string]any)
	if !ok {
		return fmt.Errorf("expected map[string]any for BeforeUpdate, got %T", ctx.NewEntity)
	}
	_, retentionChanged := patch["retention_days"]
	_, archiveYearsChanged := patch["report_archive_years"]
	if (!retentionChanged && !archiveYearsChanged) || ctx.IsAdmin() {
		return nil
	}
	org, ok := ctx.OldEntity.(*models.Organization)
	if !ok {
		return fmt.Errorf("expected *models.Organization as OldEntity, got %T", ctx.OldEntity)
	}
	owner, err := access.AllowsIn(h.db, models.OrganizationOwners, access.Caller{UserID: ctx.UserID}, []any{org})
	if err != nil {
		return err
	}
	if !owner[0] {
		return utils.PermissionDeniedError("change the retention period of", "organization")
	}
	return nil
}
