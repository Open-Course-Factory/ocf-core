package rules

import (
	"fmt"
	"reflect"

	"soli/formations/src/auth/access"
	sqldb "soli/formations/src/db"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type orgRoleAtLeast struct{ field, role string }

// OrgRoleAtLeast admits the caller who ranks role or above in the row's
// organization, the one its field (a uuid.UUID or *uuid.UUID) names, as
// access.OrganizationsWhereRoleAtLeast answers it. A row of no organization
// admits no one.
func OrgRoleAtLeast(field, role string) access.Rule { return orgRoleAtLeast{field: field, role: role} }

func (orgRoleAtLeast) AdmitsMembers() bool { return true }

func (orgRoleAtLeast) AdmitsAnonymous() bool { return false }

func (o orgRoleAtLeast) Describe() access.AccessRule {
	return access.AccessRule{Type: access.OrgRole, Field: o.field, MinRole: o.role,
		Description: o.role + " or above in the row's organization"}
}

func (o orgRoleAtLeast) Scope(q *gorm.DB, caller access.Caller) *gorm.DB {
	column, ok := modelColumn(q, o.field)
	if !ok || caller.UserID == "" {
		return noRows(q)
	}
	organizations := access.OrganizationsWhereRoleAtLeast(q.Session(&gorm.Session{NewDB: true}), caller.UserID, o.role)
	return q.Where(clause.Expr{SQL: "? IN (?)", Vars: []any{column, organizations}})
}

func (o orgRoleAtLeast) Allows(caller access.Caller, rows []any) ([]bool, error) {
	return o.AllowsIn(sqldb.DB, caller, rows)
}

// AllowsIn reads the caller's organizations once for the whole page.
func (o orgRoleAtLeast) AllowsIn(db *gorm.DB, caller access.Caller, rows []any) ([]bool, error) {
	if caller.UserID == "" {
		return make([]bool, len(rows)), nil
	}
	var organizations []uuid.UUID
	if err := access.OrganizationsWhereRoleAtLeast(db, caller.UserID, o.role).Pluck("om.organization_id", &organizations).Error; err != nil {
		return nil, err
	}
	return rowsInOrganizations(rows, o.field, organizations), nil
}

// rowsInOrganizations answers, row by row, whether its organization is one of
// organizations.
func rowsInOrganizations(rows []any, field string, organizations []uuid.UUID) []bool {
	admitted := make(map[uuid.UUID]bool, len(organizations))
	for _, id := range organizations {
		admitted[id] = true
	}
	allowed := make([]bool, len(rows))
	for i, row := range rows {
		organization, ok := rowOrganization(row, field)
		allowed[i] = ok && admitted[organization]
	}
	return allowed
}

type organizationOwnedBy struct{ field string }

// OrganizationOwnedBy admits the rows of a live organization whose
// owner_user_id is the caller, with or without a membership row there.
func OrganizationOwnedBy(field string) access.Rule { return organizationOwnedBy{field: field} }

func (organizationOwnedBy) AdmitsMembers() bool { return true }

func (organizationOwnedBy) AdmitsAnonymous() bool { return false }

func (o organizationOwnedBy) Describe() access.AccessRule {
	return access.AccessRule{Type: access.OrgRole, Field: o.field, MinRole: access.RoleOwner,
		Description: "the owner recorded on the row's organization"}
}

func (o organizationOwnedBy) Scope(q *gorm.DB, caller access.Caller) *gorm.DB {
	column, ok := modelColumn(q, o.field)
	if !ok || caller.UserID == "" {
		return noRows(q)
	}
	owned := organizationsOwnedBy(q.Session(&gorm.Session{NewDB: true}), caller.UserID)
	return q.Where(clause.Expr{SQL: "? IN (?)", Vars: []any{column, owned}})
}

func (o organizationOwnedBy) Allows(caller access.Caller, rows []any) ([]bool, error) {
	return o.AllowsIn(sqldb.DB, caller, rows)
}

func (o organizationOwnedBy) AllowsIn(db *gorm.DB, caller access.Caller, rows []any) ([]bool, error) {
	if caller.UserID == "" {
		return make([]bool, len(rows)), nil
	}
	var organizations []uuid.UUID
	if err := organizationsOwnedBy(db, caller.UserID).Pluck("owned.id", &organizations).Error; err != nil {
		return nil, err
	}
	return rowsInOrganizations(rows, o.field, organizations), nil
}

func (o organizationOwnedBy) CheckModel(model any) error {
	return checkOrganizationField(model, o.field)
}

// organizationsOwnedBy is, as a subquery, the ids of the live organizations
// userID owns. A deleted one grants nothing, as in liveOrgMemberships.
func organizationsOwnedBy(db *gorm.DB, userID string) *gorm.DB {
	return db.Table("organizations owned").Select("owned.id").Where("owned.owner_user_id = ? AND owned.deleted_at IS NULL", userID)
}

func (o orgRoleAtLeast) CheckModel(model any) error { return checkOrganizationField(model, o.field) }

// checkOrganizationField refuses at boot a field that cannot hold an
// organization id.
func checkOrganizationField(model any, name string) error {
	modelType := reflect.Indirect(reflect.ValueOf(model)).Type()
	field, ok := modelType.FieldByName(name)
	if !ok || (field.Type != reflect.TypeFor[uuid.UUID]() && field.Type != reflect.TypeFor[*uuid.UUID]()) {
		return fmt.Errorf("organization field %q is not a uuid.UUID or *uuid.UUID field of %s", name, modelType)
	}
	return nil
}

// rowOrganization reads the organization a row's field names, if any.
func rowOrganization(row any, field string) (uuid.UUID, bool) {
	value := reflect.Indirect(reflect.ValueOf(row))
	if value.Kind() != reflect.Struct {
		return uuid.Nil, false
	}
	switch organization := value.FieldByName(field).Interface().(type) {
	case uuid.UUID:
		return organization, organization != uuid.Nil
	case *uuid.UUID:
		return derefOrganization(organization)
	}
	return uuid.Nil, false
}

func derefOrganization(organization *uuid.UUID) (uuid.UUID, bool) {
	if organization == nil {
		return uuid.Nil, false
	}
	return *organization, *organization != uuid.Nil
}
