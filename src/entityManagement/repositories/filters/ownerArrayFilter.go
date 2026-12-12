package filters

import (
	"gorm.io/gorm"
)

// OwnerArrayContainsKey is the sentinel filter key injected by the generic list
// handler for array-owner read-scoped entities (OwnershipConfig.ArrayOwner). The
// double-underscore prefix guarantees it can never collide with a real entity
// field name coming from a query parameter.
const OwnerArrayContainsKey = "__owner_ids_contains"

// OwnerArrayFilter scopes a list query to rows whose BaseModel.OwnerIDs array
// column (owner_ids) CONTAINS the calling user's ID. It is the array twin of the
// scalar owner-scope filter: the scalar path filters `owner_column = userID`,
// this one filters `owner_ids CONTAINS userID`.
type OwnerArrayFilter struct{}

// NewOwnerArrayFilter creates the array-owner read-scope filter strategy.
func NewOwnerArrayFilter() *OwnerArrayFilter {
	return &OwnerArrayFilter{}
}

// Priority matches the membership filter — this is a security scope, not a
// user-supplied field filter, so it runs ahead of the standard field strategies.
func (f *OwnerArrayFilter) Priority() int {
	return 5
}

// Matches handles only the sentinel key injected by the read-scope handler.
func (f *OwnerArrayFilter) Matches(key string, value any) bool {
	return key == OwnerArrayContainsKey
}

// Apply restricts the query to rows whose owner_ids array contains userID.
func (f *OwnerArrayFilter) Apply(
	query *gorm.DB,
	key string,
	value any,
	tableName string,
) *gorm.DB {
	userID, ok := value.(string)
	if !ok || userID == "" {
		// Fail closed: an unknown or malformed actor sees zero rows rather than
		// the global unscoped set.
		return query.Where("1 = 0")
	}
	return ArrayColumnContains(query, "owner_ids", userID) // BaseModel.OwnerIDs array column
}

// ArrayColumnContains restricts the query to rows whose text-array column
// holds value. Postgres uses the array-overlap operator. SQLite (and any
// non-postgres dialect) stores pq.StringArray as the literal `{"a","b"}`, each
// element quoted, so a case-sensitive substring search for the quoted value
// (instr, which has no wildcards, unlike LIKE) reproduces the containment
// test. It assumes value holds no `"` or `\`, which pq would escape: user IDs
// are UUIDs. column is SQL text: pass a schema-derived name, never caller input.
func ArrayColumnContains(query *gorm.DB, column, value string) *gorm.DB {
	if query.Name() == "postgres" {
		return query.Where(column+" && ARRAY[?]", value)
	}
	return query.Where("instr("+column+", ?) > 0", `"`+value+`"`)
}
