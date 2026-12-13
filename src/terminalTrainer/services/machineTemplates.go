package services

import (
	"reflect"

	"soli/formations/src/auth/access"
	"soli/formations/src/auth/access/rules"
	configRepositories "soli/formations/src/configuration/repositories"
	sqldb "soli/formations/src/db"
	paymentServices "soli/formations/src/payment/services"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// MachineTemplatesFeatureKey is the platform switch for authoring machine
// templates. Running a lab never depends on it.
const MachineTemplatesFeatureKey = "machine_templates"

// MachineTemplatesEnabled reads the platform switch, failing closed like
// LocalMachinesEnabled.
func MachineTemplatesEnabled(db *gorm.DB) bool {
	feature, err := configRepositories.NewFeatureRepository(db).GetFeatureByKey(MachineTemplatesFeatureKey)
	return err == nil && feature.Enabled
}

// CanAuthorMachineTemplates is the one answer to "may this user create, edit,
// delete or test-boot machine templates in this organization":
// MachineTemplateAuthors, whose platform switch holds administrators too. A nil organization is the platform's own: administrators
// only. Every authoring path asks it; none restates a part of it.
func CanAuthorMachineTemplates(db *gorm.DB, userID string, roles []string, orgID *uuid.UUID) bool {
	allowed, err := access.AdmitsIn(db, MachineTemplateAuthors, access.Caller{UserID: userID, Roles: roles},
		[]any{&templateOrganization{OrganizationID: orgID}})
	return err == nil && allowed[0]
}

// templateOrganization is the one field MachineTemplateAuthors reads.
type templateOrganization struct{ OrganizationID *uuid.UUID }

// MachineTemplateAuthors admits, on a row of an organization, a member
// ranking at least the role that authors labs there whose plan in that
// organization allows machine templates, while the platform switch is on.
var MachineTemplateAuthors = rules.AllOf(
	rules.OrgRoleAtLeast("OrganizationID", access.RoleMinimumForClassrooms),
	templatePlan{},
)

// AuthorsMachineTemplatesSomewhere is CanAuthorMachineTemplates in at least
// one of the user's organizations: whether the template pages are theirs at
// all.
func AuthorsMachineTemplatesSomewhere(db *gorm.DB, userID string, roles []string) bool {
	if access.IsAdmin(roles) {
		return CanAuthorMachineTemplates(db, userID, roles, nil)
	}
	var orgIDs []uuid.UUID
	if err := access.OrganizationsWhereRoleAtLeast(db, userID, access.RoleMinimumForClassrooms).Pluck("om.organization_id", &orgIDs).Error; err != nil {
		return false
	}
	for i := range orgIDs {
		if CanAuthorMachineTemplates(db, userID, roles, &orgIDs[i]) {
			return true
		}
	}
	return false
}

// templatePlan admits the rows of the organizations where the caller's plan
// allows machine templates, while the platform switch is on: the part of
// MachineTemplateAuthors no built-in rule says.
type templatePlan struct{}

func (templatePlan) AdmitsMembers() bool { return true }

func (templatePlan) AdmitsAnonymous() bool { return false }

func (templatePlan) Describe() access.AccessRule {
	return access.AccessRule{Type: access.OrgRole, Field: "OrganizationID",
		Description: "with a plan there that includes machine templates, while they are switched on"}
}

func (templatePlan) Scope(q *gorm.DB, caller access.Caller) *gorm.DB {
	planned, err := plannedOrganizations(q.Session(&gorm.Session{NewDB: true}), caller.UserID)
	if err != nil || len(planned) == 0 {
		return q.Where("1 = 0")
	}
	return q.Where(clause.IN{Column: clause.Column{Table: clause.CurrentTable, Name: "organization_id"}, Values: planned})
}

// AdministratorsPassIn closes the rule to administrators too while machine
// templates are switched off.
func (templatePlan) AdministratorsPassIn(db *gorm.DB) (bool, error) {
	if db == nil {
		db = sqldb.DB
	}
	return MachineTemplatesEnabled(db), nil
}

func (p templatePlan) Allows(caller access.Caller, rows []any) ([]bool, error) {
	return p.AllowsIn(sqldb.DB, caller, rows)
}

// AllowsIn asks each organization of the page once.
func (templatePlan) AllowsIn(db *gorm.DB, caller access.Caller, rows []any) ([]bool, error) {
	allowed := make([]bool, len(rows))
	if caller.UserID == "" || !MachineTemplatesEnabled(db) {
		return allowed, nil
	}
	plans := map[uuid.UUID]bool{}
	for i, row := range rows {
		orgID := rowOrganizationID(row)
		if orgID == nil {
			continue
		}
		if _, asked := plans[*orgID]; !asked {
			plans[*orgID] = planAllowsMachineTemplates(db, caller.UserID, *orgID)
		}
		allowed[i] = plans[*orgID]
	}
	return allowed, nil
}

// rowOrganizationID reads a row's OrganizationID, nil when it has none.
func rowOrganizationID(row any) *uuid.UUID {
	field := reflect.Indirect(reflect.ValueOf(row)).FieldByName("OrganizationID")
	if !field.IsValid() {
		return nil
	}
	orgID, _ := field.Interface().(*uuid.UUID)
	return orgID
}

// plannedOrganizations are the caller's organizations whose plan allows
// machine templates, none while the platform switch is off.
func plannedOrganizations(db *gorm.DB, userID string) ([]any, error) {
	if userID == "" || !MachineTemplatesEnabled(db) {
		return nil, nil
	}
	var orgIDs []uuid.UUID
	if err := access.OrganizationsWhereRoleAtLeast(db, userID, access.RoleMember).Pluck("om.organization_id", &orgIDs).Error; err != nil {
		return nil, err
	}
	var planned []any
	for _, orgID := range orgIDs {
		if planAllowsMachineTemplates(db, userID, orgID) {
			planned = append(planned, orgID)
		}
	}
	return planned, nil
}

func planAllowsMachineTemplates(db *gorm.DB, userID string, orgID uuid.UUID) bool {
	result, err := paymentServices.NewEffectivePlanService(db).GetUserEffectivePlan(userID, &orgID)
	return err == nil && result != nil && result.Plan != nil && result.Plan.MachineTemplatesEnabled
}
