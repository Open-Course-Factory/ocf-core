package filters

import "gorm.io/gorm"

// ReadScopeKey is the sentinel filter key the generic list handler injects for
// an entity that declares Access. Its value is a ReadScope.
const ReadScopeKey = "__read_scope"

// ReadScope narrows a list query to the rows the caller may read: the entity's
// Read rule, bound to the caller.
type ReadScope func(query *gorm.DB) *gorm.DB

// ReadScopeFilter applies a declared Read rule to the page, the offset COUNT
// and the cursor query alike.
type ReadScopeFilter struct{}

// Priority matches the other read scopes, ahead of the caller field filters.
func (f ReadScopeFilter) Priority() int { return 5 }

// Matches handles only the sentinel key injected by the list handler.
func (f ReadScopeFilter) Matches(key string, value any) bool { return key == ReadScopeKey }

// Apply chains the scope; a malformed value hides every row.
func (f ReadScopeFilter) Apply(query *gorm.DB, key string, value any, tableName string) *gorm.DB {
	scope, ok := value.(ReadScope)
	if !ok || scope == nil {
		return query.Where("1 = 0")
	}
	return scope(query)
}
