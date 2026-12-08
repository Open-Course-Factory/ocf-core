package filters

import (
	"sort"

	entityManagementInterfaces "soli/formations/src/entityManagement/interfaces"

	"gorm.io/gorm"
	"gorm.io/gorm/schema"
)

// FilterManager orchestrates multiple filter strategies to process query filters.
// It maintains a prioritized list of strategies and delegates each filter to the
// first matching strategy.
//
// The manager follows these principles:
//   - Strategies are checked in priority order (lower priority number = checked first)
//   - The first strategy that matches a filter handles it (first-match-wins)
//   - Unknown filters are silently ignored (allowing for flexible API parameters)
//   - A filter whose key becomes SQL text (a column or a join table) is applied
//     only when that name exists in the model's GORM schema
//
// Example usage:
//
//	// Create manager with relationship filters from entity registration
//	relationshipFilters := ems.GlobalEntityRegistrationService.GetRelationshipFilters("Course")
//	manager := NewFilterManager(relationshipFilters)
//
//	// Apply all filters to query
//	filters := map[string]any{
//	    "title": "Golang",
//	    "authorId": "123",
//	    "tagIDs": "1,2,3",
//	}
//	query = manager.ApplyFilters(query, filters, "courses")
type FilterManager struct {
	strategies []FilterStrategy
}

// NewFilterManager creates a new filter manager with all standard strategies.
// The manager is initialized with:
//   - DirectFieldFilter (priority 10) - regular fields
//   - ForeignKeyFilter (priority 20) - foreign keys (Id/ID suffix)
//   - ManyToManyFilter (priority 30) - many-to-many (IDs/Ids suffix)
//   - RelationshipPathFilter (priority 40) - registered relationship paths
//
// Strategies are automatically sorted by priority after initialization.
//
// Parameters:
//   - relationshipFilters: Registered relationship filters from entity registration
//
// Returns:
//   - Configured FilterManager ready to process filters
func NewFilterManager(relationshipFilters []entityManagementInterfaces.RelationshipFilter) *FilterManager {
	fm := &FilterManager{
		strategies: []FilterStrategy{
			// Generic membership filters are now added dynamically via AddStrategy
			// based on entity MembershipConfig, not hardcoded here
			&TimeRangeFilter{},
			&DirectFieldFilter{},
			&ForeignKeyFilter{},
			&ManyToManyFilter{},
			NewRelationshipPathFilter(relationshipFilters),
		},
	}

	// Sort strategies by priority (lower number = higher priority)
	sort.Slice(fm.strategies, func(i, j int) bool {
		return fm.strategies[i].Priority() < fm.strategies[j].Priority()
	})

	return fm
}

// ApplyFilters applies all filters to the query using the appropriate strategies.
// Each filter is processed by the first strategy that matches it.
//
// The process:
//  1. Iterate through each filter key-value pair
//  2. Check strategies in priority order
//  3. First matching strategy processes the filter, if the key passes the schema check
//  4. Unknown filters are ignored (no strategy matches, or no such column)
//
// Parameters:
//   - query: The GORM query to modify
//   - filters: Map of filter keys to values
//   - tableName: Current table being queried (used for column references)
//
// Returns:
//   - Modified query with all applicable filters applied
//
// Example:
//
//	filters := map[string]any{
//	    "title": "Golang",        // → DirectFieldFilter
//	    "courseId": "123",        // → ForeignKeyFilter
//	    "tagIDs": "1,2,3",        // → ManyToManyFilter
//	    "unknown": "value",       // → Ignored (not a column of courses)
//	}
//	query = manager.ApplyFilters(query, filters, "courses")
func (fm *FilterManager) ApplyFilters(
	query *gorm.DB,
	filters map[string]any,
	tableName string,
) *gorm.DB {
	modelSchema := parseModelSchema(query)
	for key, value := range filters {
		strategy := fm.strategyFor(key, value)
		if strategy == nil || !keyNamesModelSchema(strategy, key, modelSchema) {
			// Unknown filters are silently ignored, so API parameters that are
			// not filters never fail a list.
			continue
		}
		query = strategy.Apply(query, key, value, tableName)
	}

	return query
}

// strategyFor returns the first strategy, in priority order, that handles the key.
func (fm *FilterManager) strategyFor(key string, value any) FilterStrategy {
	for _, strategy := range fm.strategies {
		if strategy.Matches(key, value) {
			return strategy
		}
	}
	return nil
}

// keyDerivedFilter is a strategy that writes SQL identifiers derived from the
// filter key, which comes straight from a query parameter name. The other
// strategies match fixed or registered keys only, so their SQL never carries
// caller text.
type keyDerivedFilter interface {
	keyNamesSchema(key string, modelSchema *schema.Schema) bool
}

// keyNamesModelSchema accepts a key-derived filter only when the key maps to
// a real column or join table of the queried model. Without a parsed schema
// nothing derived from a key can be checked, so it is refused.
func keyNamesModelSchema(strategy FilterStrategy, key string, modelSchema *schema.Schema) bool {
	derived, ok := strategy.(keyDerivedFilter)
	if !ok {
		return true
	}
	return modelSchema != nil && derived.keyNamesSchema(key, modelSchema)
}

// parseModelSchema returns GORM's schema for the query's model, or nil when
// the query has no parsable model.
func parseModelSchema(query *gorm.DB) *schema.Schema {
	if query.Statement == nil || query.Statement.Model == nil {
		return nil
	}
	stmt := &gorm.Statement{DB: query}
	if err := stmt.Parse(query.Statement.Model); err != nil {
		return nil
	}
	return stmt.Schema
}

// AddStrategy adds a custom strategy to the manager.
// This allows for extending the filter system with custom filter types.
//
// After adding strategies, the manager re-sorts by priority.
//
// Example:
//
//	// Add a custom "contains" filter for text search
//	containsFilter := &ContainsFilter{}
//	manager.AddStrategy(containsFilter)
func (fm *FilterManager) AddStrategy(strategy FilterStrategy) {
	fm.strategies = append(fm.strategies, strategy)

	// Re-sort by priority
	sort.Slice(fm.strategies, func(i, j int) bool {
		return fm.strategies[i].Priority() < fm.strategies[j].Priority()
	})
}

// GetStrategies returns all registered strategies in priority order.
// This is primarily useful for testing and debugging.
func (fm *FilterManager) GetStrategies() []FilterStrategy {
	return fm.strategies
}
