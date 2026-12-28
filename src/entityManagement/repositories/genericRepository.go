package repositories

import (
	"encoding/base64"
	"fmt"
	"reflect"
	"slices"
	ems "soli/formations/src/entityManagement/entityManagementService"
	entityErrors "soli/formations/src/entityManagement/errors"
	"soli/formations/src/entityManagement/repositories/filters"
	"soli/formations/src/utils"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"gorm.io/gorm/schema"
)

type GenericRepository interface {
	CreateEntityFromModel(entityModel any) (any, error)
	SaveEntity(entity any) (any, error)
	GetEntity(id uuid.UUID, data any, entityName string, includes []string) (any, error)
	GetAllEntities(data any, page int, pageSize int, filters map[string]any, includes []string) ([]any, int64, error)
	GetAllEntitiesCursor(data any, cursor string, limit int, filters map[string]any, includes []string) ([]any, string, bool, int64, error)
	EditEntity(id uuid.UUID, entityName string, entity any, data any) error
	SetArchivedAt(id uuid.UUID, entityName string, model any, at *time.Time) error
	DeleteEntity(id uuid.UUID, entity any, scoped bool) error
	NarrowingIncludes(scopes IncludeScopes) GenericRepository
}

// IncludeScopes returns the read scope a preloaded association of entityName
// is held to, or nil to preload it unnarrowed.
type IncludeScopes func(entityName string) filters.ReadScope

type genericRepository struct {
	db            *gorm.DB
	includeScopes IncludeScopes
}

// NarrowingIncludes returns a repository whose ?include= preloads keep only
// the related rows scopes admits, at every level of a nested path.
func (o genericRepository) NarrowingIncludes(scopes IncludeScopes) GenericRepository {
	o.includeScopes = scopes
	return &o
}

func NewGenericRepository(db *gorm.DB) GenericRepository {
	repository := &genericRepository{
		db: db,
	}
	return repository
}

// getFilterManager creates a filter manager configured for the given entity.
// It retrieves registered relationship filters for the entity and initializes
// the manager with all standard filter strategies.
func (o *genericRepository) getFilterManager(entityName string) *filters.FilterManager {
	relationshipFilters := ems.GlobalEntityRegistrationService.GetRelationshipFilters(entityName)
	manager := filters.NewFilterManager(relationshipFilters)

	// NEW: Generic membership filter system
	// Check if entity has a registered membership configuration
	membershipConfig := ems.GlobalEntityRegistrationService.GetMembershipConfig(entityName)
	if membershipConfig != nil {
		// Use generic membership filter instead of entity-specific filters
		manager.AddStrategy(filters.NewGenericMembershipFilter(membershipConfig))
	}

	// Array-owner read scope. Registered unconditionally: it only matches the
	// sentinel key, which the read handler injects solely for ArrayOwner
	// entities, so it is inert everywhere else. Registering here routes it
	// through the page query, the offset COUNT, and the cursor query alike.
	manager.AddStrategy(filters.NewOwnerArrayFilter())

	// Archive read scope. Same contract as the array-owner filter: it only
	// matches the sentinel key the list handler injects for archivable
	// entities, so it is inert everywhere else.
	manager.AddStrategy(filters.NewNotArchivedFilter())

	// Owner and visibility read scopes, same sentinel contract as above.
	manager.AddStrategy(filters.NewFieldScopeFilter())

	// Registered entity filters (TypedEntityRegistration.Filters), same
	// sentinel contract.
	manager.AddStrategy(&filters.ScopesFilter{})

	// Declared Access read rule, same sentinel contract as above.
	manager.AddStrategy(filters.ReadScopeFilter{})

	return manager
}

// getTableName extracts the table name from a model instance using GORM's parser.
func (o *genericRepository) getTableName(modelData any) string {
	stmt := &gorm.Statement{DB: o.db}
	stmt.Parse(modelData)
	return stmt.Table
}

func (o *genericRepository) CreateEntityFromModel(entityModel any) (any, error) {
	result := o.db.Create(entityModel)
	if result.Error != nil {
		return nil, entityErrors.WrapDatabaseError(result.Error, "create entity from model")
	}

	return result.Statement.Model, nil
}

func (o *genericRepository) SaveEntity(entity any) (any, error) {
	result := o.db.Save(entity)
	if result.Error != nil {
		return nil, entityErrors.WrapDatabaseError(result.Error, "save entity")
	}
	return result.Statement.Model, nil
}

func (r genericRepository) EditEntity(id uuid.UUID, entityName string, entity any, data any) error {
	result := r.db.Model(&entity).Where("id = ?", id).Updates(data)
	if result.Error != nil {
		return entityErrors.WrapDatabaseError(result.Error, "update entity")
	}
	if result.RowsAffected == 0 {
		return entityErrors.NewEntityNotFound(entityName, id)
	}
	return nil
}

// SetArchivedAt writes archived_at by explicit column rather than through the
// loaded struct, so a nil value clears the column instead of being skipped as a
// zero value.
func (r genericRepository) SetArchivedAt(id uuid.UUID, entityName string, model any, at *time.Time) error {
	result := r.db.Model(model).Where("id = ?", id).Update("archived_at", at)
	if result.Error != nil {
		return entityErrors.WrapDatabaseError(result.Error, "set archived_at")
	}
	if result.RowsAffected == 0 {
		return entityErrors.NewEntityNotFound(entityName, id)
	}
	return nil
}

// GetEntity retrieves a single entity by ID with optional relationship preloading.
//
// Parameters:
//   - id: UUID of the entity to retrieve
//   - data: Empty instance of the entity type to query
//   - entityName: Name of the entity (for legacy preload support)
//   - includes: Slice of relation names to preload (same format as GetAllEntities)
//     If nil or empty, uses legacy getPreloadString behavior for backward compatibility
//
// Example:
//
//	// No preloading (uses legacy behavior)
//	entity, err := repo.GetEntity(id, &Course{}, "Course", nil)
//
//	// Selective preloading
//	entity, err := repo.GetEntity(id, &Course{}, "Course", []string{"Chapters", "Authors"})
func (o *genericRepository) GetEntity(id uuid.UUID, data any, entityName string, includes []string) (any, error) {

	// Fast path: use typed operations for instance creation (no reflect)
	var model any
	if ops, ok := ems.GlobalEntityRegistrationService.GetEntityOps(entityName); ok {
		model = ops.NewModelInstance()
	} else {
		model = reflect.New(reflect.TypeOf(data)).Interface()
	}
	query := o.db.Model(model)

	// Apply selective preloading.
	// Default includes are always merged with requested includes so that
	// callers can extend, never silently shrink, the preload set. This
	// matches GetAllEntities's behavior — keep both paths consistent.
	merged := o.mergeDefaultIncludes(entityName, includes)
	if len(merged) > 0 {
		query = applyIncludes(query, merged, o.includeScopes)
	} else {
		queryPreloadString := ""
		getPreloadString(entityName, &queryPreloadString, true)
		if queryPreloadString != "" {
			query = query.Preload(queryPreloadString)
		}
	}

	result := query.Find(model, id)

	if result.Error != nil {
		if result.Error == gorm.ErrRecordNotFound {
			return nil, entityErrors.NewEntityNotFound(entityName, id)
		}
		return nil, entityErrors.WrapDatabaseError(result.Error, "get entity")
	}

	return model, nil
}

func getPreloadString(entityName string, queryPreloadsString *string, firstIteration bool) {
	subEntities := ems.GlobalEntityRegistrationService.GetSubEntites(entityName)
	for _, subEntity := range subEntities {
		subEntityName := reflect.TypeOf(subEntity).Name()
		resourceName := ems.Pluralize(subEntityName)
		if firstIteration {
			*queryPreloadsString = resourceName
		} else {
			*queryPreloadsString = *queryPreloadsString + "." + resourceName
		}

		getPreloadString(subEntityName, queryPreloadsString, false)
	}
}

// GetAllEntities retrieves a paginated list of entities with optional filtering.
//
// Parameters:
//   - data: Empty instance of the entity type to query
//   - page: Page number (1-indexed)
//   - pageSize: Number of items per page
//   - filters: Map of field names to filter values
//
// Supported filter types:
//   - Direct fields: map[string]any{"title": "Golang"}
//   - Foreign keys: map[string]any{"courseId": "uuid-string"}
//   - Many-to-many: map[string]any{"tagIDs": []string{"id1", "id2"}}
//   - Registered relationship filters: Complex multi-level joins
//
// Returns:
//   - Slice containing one element: a slice of entities for the requested page
//   - Total count of entities matching filters
//   - Error if database operation fails
//
// Parameters:
//   - includes: Slice of relation names to preload (e.g., ["Chapters", "Chapters.Sections"])
//     If nil or empty, no preloading is performed.
//     If contains "*", all associations are preloaded (Preload(clause.Associations))
//
// Example:
//
//	// No preloading
//	result, total, err := repo.GetAllEntities(&Course{}, 1, 20, filters, nil)
//
//	// Selective preloading
//	result, total, err := repo.GetAllEntities(&Course{}, 1, 20, filters, []string{"Chapters", "Authors"})
//
//	// Nested preloading
//	result, total, err := repo.GetAllEntities(&Course{}, 1, 20, filters, []string{"Chapters.Sections"})
//
//	// All associations (backward compatible)
//	result, total, err := repo.GetAllEntities(&Course{}, 1, 20, filters, []string{"*"})
func (o *genericRepository) GetAllEntities(data any, page int, pageSize int, filters map[string]any, includes []string) ([]any, int64, error) {
	// Get entity name for relationship filters lookup
	t := reflect.TypeOf(data)
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	entityName := t.Name()

	// Fast path: use typed operations for slice creation (no reflect)
	var pageSlice any
	if ops, ok := ems.GlobalEntityRegistrationService.GetEntityOps(entityName); ok {
		pageSlice = ops.NewModelSlice()
	} else {
		pageSlice = createEmptySliceOfCalledType(data)
	}

	// Start building the query
	query := o.db.Model(pageSlice)

	// Apply filters using filter manager
	filterManager := o.getFilterManager(entityName)
	tableName := o.getTableName(data)
	query = filterManager.ApplyFilters(query, filters, tableName)

	// Get total count with filters applied
	var total int64
	if err := query.Count(&total).Error; err != nil {
		return nil, 0, err
	}

	// Calculate offset
	offset := (page - 1) * pageSize

	// Apply pagination with deterministic ordering.
	// ORDER BY is required for correct offset pagination; without it PostgreSQL
	// returns rows in heap order which changes after UPDATEs, causing entities
	// to silently jump between pages.
	query = query.Order("id ASC").Limit(pageSize).Offset(offset)

	// Merge default includes with requested includes
	includes = o.mergeDefaultIncludes(entityName, includes)

	// Apply selective preloading
	query = applyIncludes(query, includes, o.includeScopes)

	result := query.Find(&pageSlice)

	if result.Error != nil {
		return nil, 0, entityErrors.WrapDatabaseError(result.Error, "get all entities")
	}

	return []any{pageSlice}, total, nil
}

// GetAllEntitiesCursor retrieves entities using cursor-based pagination for efficient traversal.
//
// Unlike offset pagination which scans all skipped rows, cursor-based pagination uses
// the last seen ID to fetch the next batch, providing O(1) performance regardless of page depth.
//
// Parameters:
//   - data: Empty instance of the entity type to query
//   - cursor: Base64-encoded UUID of the last entity from previous page (empty string for first page)
//   - limit: Maximum number of items to return
//   - filters: Map of field names to filter values (same as GetAllEntities)
//   - includes: Slice of relation names to preload (same as GetAllEntities)
//
// Returns:
//   - Slice containing one element: a slice of entities for the requested cursor position
//   - nextCursor: Base64-encoded UUID for fetching the next page (empty if no more results)
//   - hasMore: Boolean indicating if more results exist
//   - Error if database operation fails
//
// Example:
//
//	// First page with includes
//	results, nextCursor, hasMore, err := repo.GetAllEntitiesCursor(&Course{}, "", 20, filters, []string{"Chapters"})
//	// Next page
//	results, nextCursor, hasMore, err := repo.GetAllEntitiesCursor(&Course{}, nextCursor, 20, filters, []string{"Chapters"})
func (o *genericRepository) GetAllEntitiesCursor(data any, cursor string, limit int, filters map[string]any, includes []string) ([]any, string, bool, int64, error) {
	// Get entity name for relationship filters lookup
	t := reflect.TypeOf(data)
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	entityName := t.Name()

	// Fast path: use typed operations for slice creation (no reflect)
	var pageSlice any
	if ops, ok := ems.GlobalEntityRegistrationService.GetEntityOps(entityName); ok {
		pageSlice = ops.NewModelSlice()
	} else {
		pageSlice = createEmptySliceOfCalledType(data)
	}

	// Build base query for count (without cursor, limit, or preloads)
	countQuery := o.db.Model(pageSlice)
	filterManager := o.getFilterManager(entityName)
	tableName := o.getTableName(data)
	countQuery = filterManager.ApplyFilters(countQuery, filters, tableName)

	// Get total count of all items matching filters
	var total int64
	if err := countQuery.Count(&total).Error; err != nil {
		return nil, "", false, 0, err
	}

	// Start building the main query
	query := o.db.Model(pageSlice)

	// Apply cursor if provided
	if cursor != "" {
		// Decode base64 cursor to UUID
		decodedBytes, err := base64.StdEncoding.DecodeString(cursor)
		if err != nil {
			utils.Error("Cursor decode error for '%s': %v", cursor, err)
			return nil, "", false, 0, entityErrors.NewInvalidCursorError(cursor, "failed to decode base64")
		}

		// Ensure we have exactly 16 bytes for UUID
		if len(decodedBytes) != 16 {
			utils.Error("Invalid cursor length for entity '%s': cursor='%s' decoded to %d bytes (expected 16)", entityName, cursor, len(decodedBytes))
			utils.Debug("Decoded content: %v", string(decodedBytes))
			return nil, "", false, 0, entityErrors.NewInvalidCursorError(cursor, fmt.Sprintf("expected 16 bytes, got %d", len(decodedBytes)))
		}

		// Convert bytes directly to UUID
		var cursorID uuid.UUID
		copy(cursorID[:], decodedBytes)

		utils.Debug("Cursor pagination for %s: cursor UUID = %s", entityName, cursorID.String())

		// Apply cursor filter: only get entities with ID > cursor
		query = query.Where("id > ?", cursorID)
	}

	// Apply filters using filter manager (reuse from count query above)
	query = filterManager.ApplyFilters(query, filters, tableName)

	// Fetch limit+1 to determine if there are more results
	query = query.Limit(limit + 1).Order("id ASC")

	// Merge default includes with requested includes
	includes = o.mergeDefaultIncludes(entityName, includes)

	// Apply selective preloading
	query = applyIncludes(query, includes, o.includeScopes)

	result := query.Find(&pageSlice)
	if result.Error != nil {
		return nil, "", false, 0, entityErrors.WrapDatabaseError(result.Error, "get entities with cursor")
	}

	// Get the slice value to check length
	// pageSlice is already a slice (from createEmptySliceOfCalledType), not a pointer
	sliceValue := reflect.ValueOf(pageSlice)
	actualCount := sliceValue.Len()

	// Check if there are more results
	hasMore := actualCount > limit

	// Trim to limit if we fetched limit+1
	if hasMore {
		sliceValue = sliceValue.Slice(0, limit)
		// Update pageSlice to the trimmed slice
		pageSlice = sliceValue.Interface()
		// Update sliceValue to point to trimmed slice for cursor generation
		sliceValue = reflect.ValueOf(pageSlice)
	}

	// Generate next cursor if there are more results
	var nextCursor string
	if hasMore && sliceValue.Len() > 0 {
		// Get the last entity's ID
		lastEntity := sliceValue.Index(sliceValue.Len() - 1)
		idField := lastEntity.FieldByName("ID")
		if idField.IsValid() && idField.Type() == reflect.TypeFor[uuid.UUID]() {
			lastID := idField.Interface().(uuid.UUID)
			nextCursor = base64.StdEncoding.EncodeToString(lastID[:])
			utils.Debug("Generated nextCursor for %s: UUID=%s, cursor=%s", entityName, lastID.String(), nextCursor)
		}
	}

	utils.Debug("Cursor pagination result for %s: returned %d items, hasMore=%v, total=%d, nextCursor=%s", entityName, sliceValue.Len(), hasMore, total, nextCursor)
	return []any{pageSlice}, nextCursor, hasMore, total, nil
}

func createEmptySliceOfCalledType(data any) any {
	t := reflect.TypeOf(data)
	if t.Kind() == reflect.Pointer {
		t = t.Elem().Elem()
	}

	sliceType := reflect.SliceOf(t)
	emptySlice := reflect.MakeSlice(sliceType, 0, 0)

	return emptySlice.Interface()
}

func (o *genericRepository) DeleteEntity(id uuid.UUID, entity any, scoped bool) error {
	var result *gorm.DB
	if scoped {
		result = o.db.Delete(&entity, id)
	} else {
		result = o.db.Unscoped().Delete(&entity, id)
	}

	if result.Error != nil {
		// Detect FK constraint violations
		errMsg := result.Error.Error()
		if isConstraintViolation(errMsg) {
			return entityErrors.NewConstraintViolationError("delete entity", result.Error)
		}
		return entityErrors.WrapDatabaseError(result.Error, "delete entity")
	}
	if result.RowsAffected == 0 {
		// Get entity name from type
		entityType := reflect.TypeOf(entity)
		if entityType.Kind() == reflect.Pointer {
			entityType = entityType.Elem()
		}
		entityName := entityType.Name()
		return entityErrors.NewEntityNotFound(entityName, id)
	}
	return nil
}

// isConstraintViolation checks if a database error is a foreign key constraint violation.
// Supports both SQLite and PostgreSQL error messages.
func isConstraintViolation(errMsg string) bool {
	// SQLite: "FOREIGN KEY constraint failed"
	// PostgreSQL: "violates foreign key constraint" or error code 23503
	return strings.Contains(errMsg, "FOREIGN KEY constraint failed") ||
		strings.Contains(errMsg, "violates foreign key constraint") ||
		strings.Contains(errMsg, "foreign key constraint")
}

// applyIncludes applies selective preloading to a GORM query based on the includes parameter.
//
// This is a generic helper function that works for all entities.
//
// Parameters:
//   - query: The GORM query to apply preloads to
//   - includes: Slice of relation names to preload
//
// Supported formats:
//   - nil or empty slice: No preloading
//   - ["*"]: Load all associations (using clause.Associations)
//   - ["Relation1", "Relation2"]: Load specific top-level relations
//   - ["Relation1.Nested"]: Load nested relations (dot notation)
//   - ["Relation1.Nested.Deep"]: Multi-level nesting supported
//
// Examples:
//
//	// No preloading
//	query = applyIncludes(query, nil)
//	query = applyIncludes(query, []string{})
//
//	// All associations (backward compatible)
//	query = applyIncludes(query, []string{"*"})
//
//	// Specific relations
//	query = applyIncludes(query, []string{"Chapters", "Authors"})
//
//	// Nested relations
//	query = applyIncludes(query, []string{"Chapters.Sections", "Chapters.Sections.Pages"})
//
// mergeDefaultIncludes merges default includes with requested includes
// Default includes are always added unless explicitly excluded or already requested
func (o *genericRepository) mergeDefaultIncludes(entityName string, requestedIncludes []string) []string {
	// Get default includes for this entity
	defaultIncludes := ems.GlobalEntityRegistrationService.GetDefaultIncludes(entityName)

	// If no defaults, return requested as-is
	if len(defaultIncludes) == 0 {
		return requestedIncludes
	}

	// If no requested includes, return defaults
	if len(requestedIncludes) == 0 {
		return defaultIncludes
	}

	// Create a map to track all includes (avoid duplicates)
	includesMap := make(map[string]bool)

	// Add requested includes first
	for _, inc := range requestedIncludes {
		includesMap[inc] = true
	}

	// Add default includes if not already present
	for _, inc := range defaultIncludes {
		if !includesMap[inc] {
			includesMap[inc] = true
		}
	}

	// Convert map back to slice
	merged := make([]string, 0, len(includesMap))
	for inc := range includesMap {
		merged = append(merged, inc)
	}

	return merged
}

// Technical notes:
//   - Relation names must match the struct field names exactly (case-sensitive)
//   - GORM will automatically handle the join logic
//   - Nested relations use dot notation (e.g., "Chapters.Sections")
//   - Invalid relation names are silently ignored by GORM
func applyIncludes(query *gorm.DB, includes []string, scopes IncludeScopes) *gorm.DB {
	if len(includes) == 0 {
		return query
	}
	if scopes != nil {
		return applyNarrowedIncludes(query, includes, scopes)
	}

	// Wildcard: every direct association, plus the nested relations named
	// alongside it (the registration's defaults among them), which
	// clause.Associations does not reach.
	if slices.Contains(includes, "*") {
		query = query.Preload(clause.Associations)
		for _, include := range includes {
			if strings.Contains(include, ".") {
				query = query.Preload(strings.TrimSpace(include))
			}
		}
		return query
	}

	// Apply selective preloading for each specified relation
	for _, include := range includes {
		// Trim whitespace
		include = strings.TrimSpace(include)
		if include != "" {
			// GORM's Preload handles both top-level and nested relations with dot notation
			query = query.Preload(include)
		}
	}

	return query
}

// applyNarrowedIncludes preloads every prefix of every path on its own, so
// each level carries the read scope of the entity it loads: GORM conditions
// only the last segment of a dotted Preload. "*" expands to the model's direct
// relations so each gets its own scope too.
func applyNarrowedIncludes(query *gorm.DB, includes []string, scopes IncludeScopes) *gorm.DB {
	statement := &gorm.Statement{DB: query}
	if err := statement.Parse(query.Statement.Model); err != nil {
		_ = query.AddError(err)
		return query
	}
	for _, path := range expandWildcard(statement.Schema, includes) {
		if strings.TrimSpace(path) == "" {
			continue
		}
		query = preloadEachLevel(query, statement.Schema, path, scopes)
	}
	return query
}

func expandWildcard(root *schema.Schema, includes []string) []string {
	if !slices.Contains(includes, "*") {
		return includes
	}
	var paths []string
	for name, relation := range root.Relationships.Relations {
		// GORM also files here the relations other models hold toward this
		// one; clause.Associations skips them, so does this.
		if relation.Schema == root {
			paths = append(paths, name)
		}
	}
	for _, include := range includes {
		if strings.Contains(include, ".") {
			paths = append(paths, include)
		}
	}
	return paths
}

// preloadEachLevel walks path through the schema. A segment that names no
// relation is handed to GORM whole, which refuses it as before.
func preloadEachLevel(query *gorm.DB, root *schema.Schema, path string, scopes IncludeScopes) *gorm.DB {
	segments := strings.Split(strings.TrimSpace(path), ".")
	current := root
	for i, segment := range segments {
		rel := current.Relationships.Relations[segment]
		if rel == nil {
			return query.Preload(strings.Join(segments, "."))
		}
		prefix := strings.Join(segments[:i+1], ".")
		if scope := scopes(rel.FieldSchema.Name); scope != nil {
			// GORM only runs a condition of this exact func type.
			query = query.Preload(prefix, (func(*gorm.DB) *gorm.DB)(scope))
		} else {
			query = query.Preload(prefix)
		}
		current = rel.FieldSchema
	}
	return query
}
