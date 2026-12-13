package rules

import (
	"fmt"
	"reflect"

	"soli/formations/src/auth/access"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type flag struct{ field string }

// Flag admits the rows whose named bool field is true, to every caller,
// anonymous ones included: combine it with AnyMember to keep a login.
func Flag(field string) access.Rule { return flag{field: field} }

func (flag) AdmitsMembers() bool { return true }

func (flag) AdmitsAnonymous() bool { return true }

func (f flag) Describe() access.AccessRule {
	return access.AccessRule{Type: access.Public, Field: f.field, Description: "Rows whose " + f.field + " is set"}
}

func (f flag) Scope(q *gorm.DB, _ access.Caller) *gorm.DB {
	column, ok := modelColumn(q, f.field)
	if !ok {
		return noRows(q)
	}
	return q.Where(clause.Eq{Column: column, Value: true})
}

func (f flag) Allows(_ access.Caller, rows []any) ([]bool, error) {
	allowed := make([]bool, len(rows))
	for i, row := range rows {
		value := reflect.Indirect(reflect.ValueOf(row))
		if value.Kind() != reflect.Struct {
			continue
		}
		field := value.FieldByName(f.field)
		allowed[i] = field.Kind() == reflect.Bool && field.Bool()
	}
	return allowed, nil
}

func (f flag) CheckModel(model any) error {
	modelType := reflect.Indirect(reflect.ValueOf(model)).Type()
	field, ok := modelType.FieldByName(f.field)
	if !ok || field.Type.Kind() != reflect.Bool {
		return fmt.Errorf("flag field %q is not a bool field of %s", f.field, modelType)
	}
	return nil
}

// modelColumn is the table-qualified column of the query model's field:
// includes and filters join other tables that may carry the same column.
func modelColumn(q *gorm.DB, field string) (clause.Column, bool) {
	statement := &gorm.Statement{DB: q}
	if q.Statement.Model == nil || statement.Parse(q.Statement.Model) != nil {
		return clause.Column{}, false
	}
	schemaField := statement.Schema.LookUpField(field)
	if schemaField == nil || schemaField.DBName == "" {
		return clause.Column{}, false
	}
	return clause.Column{Table: statement.Table, Name: schemaField.DBName}, true
}
