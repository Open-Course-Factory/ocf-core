package rules

import (
	"fmt"
	"reflect"

	"soli/formations/src/auth/access"
	"soli/formations/src/entityManagement/repositories/filters"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type owner struct{ field string }

// Owner admits the row's owner: the caller's ID equals the named field, or is
// one of its elements when the field is an array (BaseModel.OwnerIDs).
func Owner(field string) access.Rule { return owner{field: field} }

func (owner) AdmitsMembers() bool { return true }

func (owner) AdmitsAnonymous() bool { return false }

func (o owner) Describe() access.AccessRule {
	return access.AccessRule{Type: access.EntityOwner, Field: o.field, Description: "The row's owner"}
}

// Scope qualifies the owner column with the table: includes and membership
// filters join other tables that may carry the same column.
func (o owner) Scope(q *gorm.DB, caller access.Caller) *gorm.DB {
	if caller.UserID == "" {
		return noRows(q)
	}
	statement := &gorm.Statement{DB: q}
	if q.Statement.Model == nil || statement.Parse(q.Statement.Model) != nil {
		return noRows(q)
	}
	field := statement.Schema.LookUpField(o.field)
	if field == nil || field.DBName == "" {
		return noRows(q)
	}
	if field.FieldType.Kind() == reflect.Slice {
		return filters.ArrayColumnContains(q, statement.Table+"."+field.DBName, caller.UserID)
	}
	return q.Where(clause.Eq{Column: clause.Column{Table: statement.Table, Name: field.DBName}, Value: caller.UserID})
}

// CheckModel accepts an owner field of kind string or []string, the only two
// that Scope, Allows and StampCreator read alike.
func (o owner) CheckModel(model any) error {
	modelType := reflect.Indirect(reflect.ValueOf(model)).Type()
	field, ok := modelType.FieldByName(o.field)
	if !ok {
		return fmt.Errorf("owner field %q is not a field of %s", o.field, modelType)
	}
	kind := field.Type.Kind()
	if kind == reflect.String || (kind == reflect.Slice && field.Type.Elem().Kind() == reflect.String) {
		return nil
	}
	return fmt.Errorf("owner field %q of %s is a %s, not a string or a string slice", o.field, modelType, field.Type)
}
