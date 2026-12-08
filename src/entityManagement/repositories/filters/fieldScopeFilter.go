package filters

import (
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// OwnerFieldScopeKey and VisibilityFieldScopeKey are the sentinel filter keys
// the generic list handler injects for the owner read scope and the visibility
// scope. Their value is a FieldScope. Like the other sentinels, they never go
// through the caller-key schema check, so a scope is never dropped as an
// unknown filter.
const (
	OwnerFieldScopeKey      = "__owner_field_equals"
	VisibilityFieldScopeKey = "__visibility_field_equals"
)

// FieldScope restricts a list to rows whose model field (Go field name, as
// declared in the entity registration) equals Value.
type FieldScope struct {
	Field string
	Value any
}

// FieldScopeFilter applies the owner and visibility read scopes.
type FieldScopeFilter struct{}

// NewFieldScopeFilter creates the owner and visibility read-scope strategy.
func NewFieldScopeFilter() *FieldScopeFilter {
	return &FieldScopeFilter{}
}

// Priority matches the other read scopes, ahead of the caller field filters.
func (f *FieldScopeFilter) Priority() int {
	return 5
}

// Matches handles only the sentinel keys injected by the list handler.
func (f *FieldScopeFilter) Matches(key string, value any) bool {
	return key == OwnerFieldScopeKey || key == VisibilityFieldScopeKey
}

// Apply restricts the query to rows whose scope column equals the scope value.
// A scope that cannot be applied, because its value is malformed or its field
// is not a column of the model, hides every row: a read scope fails closed.
func (f *FieldScopeFilter) Apply(query *gorm.DB, key string, value any, tableName string) *gorm.DB {
	scope, ok := value.(FieldScope)
	modelSchema := parseModelSchema(query)
	if !ok || modelSchema == nil {
		return query.Where("1 = 0")
	}
	field := modelSchema.LookUpField(scope.Field)
	if field == nil || field.DBName == "" {
		return query.Where("1 = 0")
	}
	return query.Where(clause.Eq{Column: clause.Column{Name: field.DBName}, Value: scope.Value})
}
