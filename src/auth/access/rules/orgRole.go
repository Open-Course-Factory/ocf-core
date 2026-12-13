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
	allowed := make([]bool, len(rows))
	if caller.UserID == "" {
		return allowed, nil
	}
	var organizations []uuid.UUID
	if err := access.OrganizationsWhereRoleAtLeast(db, caller.UserID, o.role).Pluck("om.organization_id", &organizations).Error; err != nil {
		return nil, err
	}
	ranked := make(map[uuid.UUID]bool, len(organizations))
	for _, id := range organizations {
		ranked[id] = true
	}
	for i, row := range rows {
		organization, ok := rowOrganization(row, o.field)
		allowed[i] = ok && ranked[organization]
	}
	return allowed, nil
}

func (o orgRoleAtLeast) CheckModel(model any) error {
	modelType := reflect.Indirect(reflect.ValueOf(model)).Type()
	field, ok := modelType.FieldByName(o.field)
	if !ok || (field.Type != reflect.TypeFor[uuid.UUID]() && field.Type != reflect.TypeFor[*uuid.UUID]()) {
		return fmt.Errorf("organization field %q is not a uuid.UUID or *uuid.UUID field of %s", o.field, modelType)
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
