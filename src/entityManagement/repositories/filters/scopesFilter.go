package filters

import "gorm.io/gorm"

// ScopesKey is the sentinel filter key under which the generic list handler
// passes the SQL scopes of an entity's registered filters, already bound to
// the request's parameter values.
const ScopesKey = "__scopes"

// Scope narrows a list query.
type Scope func(*gorm.DB) *gorm.DB

// ScopesFilter applies the scopes stored under ScopesKey.
type ScopesFilter struct{}

// Priority matches the other framework scopes.
func (f *ScopesFilter) Priority() int {
	return 5
}

// Matches handles only the sentinel key.
func (f *ScopesFilter) Matches(key string, value any) bool {
	return key == ScopesKey
}

// Apply adds each scope as its own parenthesized group. A scope built on the
// live query could OR its way past the read scopes, which the repository
// applies in map order. A caller can send ?__scopes=… as text; only the
// handler can store functions, so anything else is ignored.
func (f *ScopesFilter) Apply(query *gorm.DB, key string, value any, tableName string) *gorm.DB {
	scopes, _ := value.([]Scope)
	for _, scope := range scopes {
		query = query.Where(scope(query.Session(&gorm.Session{NewDB: true})))
	}
	return query
}
