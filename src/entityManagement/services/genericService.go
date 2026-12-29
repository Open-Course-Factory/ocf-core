package services

import (
	"context"
	"fmt"
	"reflect"
	authInterfaces "soli/formations/src/auth/interfaces"
	entityErrors "soli/formations/src/entityManagement/errors"
	"soli/formations/src/entityManagement/hooks"
	"soli/formations/src/entityManagement/models"
	"soli/formations/src/entityManagement/repositories"
	appUtils "soli/formations/src/utils"
	"time"

	ems "soli/formations/src/entityManagement/entityManagementService"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/mitchellh/mapstructure"
	"gorm.io/gorm"
)

// stringToUUIDHookFunc returns a decode hook that converts strings to uuid.UUID
func stringToUUIDHookFunc() mapstructure.DecodeHookFunc {
	return func(
		f reflect.Type,
		t reflect.Type,
		data any,
	) (any, error) {
		// Target must be uuid.UUID
		if t != reflect.TypeFor[uuid.UUID]() {
			return data, nil
		}

		// If source is already uuid.UUID, pass it through
		if f == reflect.TypeFor[uuid.UUID]() {
			return data, nil
		}

		// If source is string, parse it
		if f.Kind() == reflect.String {
			return uuid.Parse(data.(string))
		}

		// For any other type, return as-is (will fail later if incompatible)
		return data, nil
	}
}

type GenericService interface {
	// The AsSystem writes are the platform's own (crons, cascades, Stripe syncs):
	// rule hooks let them pass as an administrator. Request handlers use the
	// WithUser writes, where an empty user is refused.
	CreateEntityAsSystem(inputDto any, entityName string) (any, error)
	CreateEntityWithUser(inputDto any, entityName string, userID string, userRoles ...string) (any, error)
	SaveEntity(entity any) (any, error)
	GetEntity(id uuid.UUID, data any, entityName string, includes []string) (any, error)
	GetEntities(data any, page int, pageSize int, filters map[string]any, includes []string) ([]any, int64, error)
	GetEntitiesCursor(data any, cursor string, limit int, filters map[string]any, includes []string) ([]any, string, bool, int64, error)
	DeleteEntityAsSystem(id uuid.UUID, entity any, scoped bool) error
	DeleteEntityWithUser(id uuid.UUID, entity any, scoped bool, userID string, userRoles ...string) error
	EditEntityAsSystem(id uuid.UUID, entityName string, entity any, data any) error
	EditEntityWithUser(id uuid.UUID, entityName string, entity any, data any, userID string, userRoles ...string) error
	SetArchived(entityName string, id uuid.UUID, at *time.Time, userID string, userRoles []string) (entity any, changed bool, err error)
	SetArchivedAsSystem(entityName string, id uuid.UUID, at *time.Time) (entity any, changed bool, err error)
	GetEntityModelInterface(entityName string) any
	ExtractUuidFromReflectEntity(entity any) uuid.UUID
	GetDtoArrayFromEntitiesPages(allEntitiesPages []any, entityModelInterface any, entityName string) ([]any, bool)
	GetEntityFromResult(entityName string, item any) (any, bool)
	AddDefaultAccessesForEntity(resourceName string, entity any, userId string) error
	DecodeInputDtoForEntityCreation(entityName string, ctx *gin.Context) (any, error)
	NarrowingIncludes(scopes repositories.IncludeScopes) GenericService
}

type genericService struct {
	genericRepository repositories.GenericRepository
	enforcer          authInterfaces.EnforcerInterface
}

// NewGenericService creates a new generic service with the given database and enforcer.
// The enforcer parameter can be nil for testing purposes.
func NewGenericService(db *gorm.DB, enforcer authInterfaces.EnforcerInterface) GenericService {
	return &genericService{
		genericRepository: repositories.NewGenericRepository(db),
		enforcer:          enforcer,
	}
}

// NarrowingIncludes returns a service whose reads preload ?include= relations
// only as far as scopes admits; see GenericRepository.NarrowingIncludes.
func (g genericService) NarrowingIncludes(scopes repositories.IncludeScopes) GenericService {
	g.genericRepository = g.genericRepository.NarrowingIncludes(scopes)
	return &g
}

// writer is who a generic write runs for, as its hooks see it: a user (none
// for an anonymous request) or the system.
type writer struct {
	userID string
	roles  []string
	system bool
}

var systemWriter = writer{system: true}

// userWriter defaults an authenticated user without roles to Member.
func userWriter(userID string, roles []string) writer {
	if userID != "" && len(roles) == 0 {
		roles = []string{"Member"}
	}
	return writer{userID: userID, roles: roles}
}

func (w writer) hookContext(entityName string, hookType hooks.HookType) *hooks.HookContext {
	return &hooks.HookContext{
		EntityName: entityName,
		HookType:   hookType,
		UserID:     w.userID,
		UserRoles:  w.roles,
		System:     w.system,
		Context:    context.Background(),
	}
}

func (g *genericService) CreateEntityAsSystem(inputDto any, entityName string) (any, error) {
	return g.createEntity(inputDto, entityName, systemWriter)
}

func (g *genericService) CreateEntityWithUser(inputDto any, entityName string, userID string, userRoles ...string) (any, error) {
	return g.createEntity(inputDto, entityName, userWriter(userID, userRoles))
}

func (g *genericService) createEntity(inputDto any, entityName string, w writer) (any, error) {
	// Convert DTO to model entity before calling BeforeCreate hook
	ops, ok := ems.GlobalEntityRegistrationService.GetEntityOps(entityName)
	if !ok {
		return nil, entityErrors.NewConversionError(entityName, "no typed operations registered")
	}

	entityModel, err := ops.ConvertDtoToModel(inputDto)
	if err != nil {
		return nil, entityErrors.NewConversionError(entityName, err.Error())
	}

	// Call BeforeCreate hook with the converted model
	beforeCtx := w.hookContext(entityName, hooks.BeforeCreate)
	beforeCtx.NewEntity = entityModel

	if err := hooks.GlobalHookRegistry.ExecuteHooks(beforeCtx); err != nil {
		return nil, entityErrors.WrapHookError("BeforeCreate", entityName, err)
	}

	// Create the entity in the database (the repository will use entityModel instead of inputDto)
	entity, createEntityError := g.genericRepository.CreateEntityFromModel(entityModel)
	if createEntityError != nil {
		return nil, createEntityError
	}

	afterCtx := w.hookContext(entityName, hooks.AfterCreate)
	afterCtx.NewEntity = entity
	afterCtx.EntityID = g.extractEntityID(entityName, entity)

	// Exécuter les hooks après création (synchrone)
	if err := hooks.GlobalHookRegistry.ExecuteHooks(afterCtx); err != nil {
		appUtils.Warn("after_create hooks failed for %s: %v", entityName, err)
	}

	return entity, nil
}

func (g *genericService) SaveEntity(entity any) (any, error) {

	entity, saveEntityError := g.genericRepository.SaveEntity(entity)
	if saveEntityError != nil {
		return nil, saveEntityError
	}

	return entity, nil
}

func (g *genericService) GetEntity(id uuid.UUID, data any, entityName string, includes []string) (any, error) {
	entity, err := g.genericRepository.GetEntity(id, data, entityName, includes)

	if err != nil {
		return nil, err
	}

	if g.extractEntityID(entityName, entity) == uuid.Nil {
		return nil, entityErrors.NewEntityNotFound(entityName, id)
	}

	return entity, nil

}

// should return an array of dtoEntityOutput
func (g *genericService) GetEntities(data any, page int, pageSize int, filters map[string]any, includes []string) ([]any, int64, error) {

	allPages, total, err := g.genericRepository.GetAllEntities(data, page, pageSize, filters, includes)

	if err != nil {
		return nil, 0, err
	}

	return allPages, total, nil
}

// GetEntitiesCursor retrieves entities using cursor-based pagination.
// This method delegates to the repository layer for efficient cursor-based traversal.
func (g *genericService) GetEntitiesCursor(data any, cursor string, limit int, filters map[string]any, includes []string) ([]any, string, bool, int64, error) {

	allPages, nextCursor, hasMore, total, err := g.genericRepository.GetAllEntitiesCursor(data, cursor, limit, filters, includes)

	if err != nil {
		return nil, "", false, 0, err
	}

	return allPages, nextCursor, hasMore, total, nil
}

func (g *genericService) DeleteEntityAsSystem(id uuid.UUID, entity any, scoped bool) error {
	return g.deleteEntity(id, entity, scoped, systemWriter)
}

func (g *genericService) DeleteEntityWithUser(id uuid.UUID, entity any, scoped bool, userID string, userRoles ...string) error {
	return g.deleteEntity(id, entity, scoped, userWriter(userID, userRoles))
}

func (g *genericService) deleteEntity(id uuid.UUID, entity any, scoped bool, w writer) error {
	typeOfEntity := reflect.TypeOf(entity)
	entityName := typeOfEntity.Name()

	if entityName == "" {
		entityName = typeOfEntity.Elem().Name()
	}

	entityModelInterface := g.GetEntityModelInterface(entityName)

	if entityName == "" {
		return entityErrors.NewInvalidInputError("entityName", "", "could not find entity type")
	}

	if entityModelInterface == nil {
		return entityErrors.NewEntityNotRegistered(entityName)
	}

	// Récupérer l'entité avant suppression
	existingEntity, err := g.GetEntity(id, entityModelInterface, entityName, nil)
	if err != nil {
		return err
	}

	// 🎯 Hook BEFORE_DELETE
	beforeCtx := w.hookContext(entityName, hooks.BeforeDelete)
	beforeCtx.EntityID = id
	beforeCtx.NewEntity = existingEntity

	if err := hooks.GlobalHookRegistry.ExecuteHooks(beforeCtx); err != nil {
		return entityErrors.WrapHookError("BeforeDelete", entityName, err)
	}

	errorDelete := g.genericRepository.DeleteEntity(id, entity, scoped)
	if errorDelete != nil {
		return errorDelete
	}

	afterCtx := w.hookContext(entityName, hooks.AfterDelete)
	afterCtx.EntityID = id
	afterCtx.NewEntity = existingEntity

	// Exécuter les hooks après suppression (synchrone)
	if err := hooks.GlobalHookRegistry.ExecuteHooks(afterCtx); err != nil {
		appUtils.Warn("after_delete hooks failed for %s: %v", entityName, err)
	}

	return nil
}

func (g *genericService) EditEntityAsSystem(id uuid.UUID, entityName string, entity any, data any) error {
	return g.editEntity(id, entityName, entity, data, systemWriter)
}

func (g *genericService) EditEntityWithUser(id uuid.UUID, entityName string, entity any, data any, userID string, userRoles ...string) error {
	return g.editEntity(id, entityName, entity, data, userWriter(userID, userRoles))
}

func (g *genericService) editEntity(id uuid.UUID, entityName string, entity any, data any, w writer) error {
	// Récupérer l'entité existante pour les hooks
	oldEntity, err := g.GetEntity(id, entity, entityName, nil)
	if err != nil {
		return err
	}

	beforeCtx := w.hookContext(entityName, hooks.BeforeUpdate)
	beforeCtx.EntityID = id
	beforeCtx.OldEntity = oldEntity
	beforeCtx.NewEntity = data

	if err := hooks.GlobalHookRegistry.ExecuteHooks(beforeCtx); err != nil {
		return entityErrors.WrapHookError("BeforeUpdate", entityName, err)
	}

	errorPatch := g.genericRepository.EditEntity(id, entityName, entity, data)
	if errorPatch != nil {
		return errorPatch
	}

	updatedEntity, err := g.GetEntity(id, entity, entityName, nil)
	if err != nil {
		appUtils.Warn("could not retrieve updated entity for hooks: %v", err)
		updatedEntity = data // Fallback
	}

	afterCtx := w.hookContext(entityName, hooks.AfterUpdate)
	afterCtx.EntityID = id
	afterCtx.OldEntity = oldEntity
	afterCtx.NewEntity = updatedEntity

	// Exécuter les hooks après mise à jour (synchrone)
	if err := hooks.GlobalHookRegistry.ExecuteHooks(afterCtx); err != nil {
		appUtils.Warn("after_update hooks failed for %s: %v", entityName, err)
	}
	return nil
}

// SetArchived stamps (at != nil) or clears (at == nil) archived_at on one row
// of an archivable entity, running the Before/After Archive or Unarchive hooks
// around the write. A Before* error aborts and leaves the row untouched. The
// Before* hooks run even when the row is already in the requested state, so a
// caller they refuse is refused whatever the row's state. Past them the call
// is idempotent: such a row is returned as is and no After* hook runs, so
// cascades never fire twice. changed is false for such a no-op, and the
// archive handler answers it as GET /:id would.
func (g *genericService) SetArchived(entityName string, id uuid.UUID, at *time.Time, userID string, userRoles []string) (entity any, changed bool, err error) {
	return g.setArchived(entityName, id, at, userWriter(userID, userRoles))
}

func (g *genericService) SetArchivedAsSystem(entityName string, id uuid.UUID, at *time.Time) (entity any, changed bool, err error) {
	return g.setArchived(entityName, id, at, systemWriter)
}

func (g *genericService) setArchived(entityName string, id uuid.UUID, at *time.Time, w writer) (entity any, changed bool, err error) {
	ops, ok := ems.GlobalEntityRegistrationService.GetEntityOps(entityName)
	if !ok {
		return nil, false, entityErrors.NewEntityNotRegistered(entityName)
	}
	entity, err = g.GetEntity(id, ops.NewModelInstance(), entityName, nil)
	if err != nil {
		return nil, false, err
	}
	archivable, ok := entity.(models.ArchivableModel)
	if !ok {
		return nil, false, entityErrors.NewInvalidInputError("entityName", entityName, "entity is not archivable")
	}

	archive := at != nil
	before, after := archiveHookTypes(archive)

	if err := hooks.GlobalHookRegistry.ExecuteHooks(newArchiveHookContext(w, before, entityName, id, entity)); err != nil {
		return nil, false, entityErrors.WrapHookError(string(before), entityName, err)
	}
	if archivable.IsArchived() == archive {
		return entity, false, nil
	}

	// A fresh model instance, not the loaded one: GORM writes the updated
	// column back through the pointer it is given, which would rewrite the
	// entity the BeforeArchive hooks just saw.
	changed, err = g.genericRepository.SetArchivedAt(id, ops.NewModelInstance(), at)
	if err != nil {
		return nil, false, err
	}

	updated, err := g.GetEntity(id, ops.NewModelInstance(), entityName, nil)
	if err != nil {
		return nil, false, err
	}
	if !changed { // a concurrent call changed the row first and runs the After hooks
		return updated, false, nil
	}
	if err := hooks.GlobalHookRegistry.ExecuteHooks(newArchiveHookContext(w, after, entityName, id, updated)); err != nil {
		appUtils.Warn("%s hooks failed for %s: %v", after, entityName, err)
	}
	return updated, true, nil
}

// archiveHookTypes returns the Before/After pair for an archive (true) or an
// unarchive (false).
func archiveHookTypes(archive bool) (before, after hooks.HookType) {
	if archive {
		return hooks.BeforeArchive, hooks.AfterArchive
	}
	return hooks.BeforeUnarchive, hooks.AfterUnarchive
}

// newArchiveHookContext builds the context every archive hook receives: the
// loaded model as NewEntity, no OldEntity, and the acting writer.
func newArchiveHookContext(w writer, hookType hooks.HookType, entityName string, id uuid.UUID, entity any) *hooks.HookContext {
	ctx := w.hookContext(entityName, hookType)
	ctx.EntityID = id
	ctx.NewEntity = entity
	return ctx
}

func (g *genericService) GetEntityModelInterface(entityName string) any {
	var result any
	result, _ = ems.GlobalEntityRegistrationService.GetEntityInterface(entityName)
	return result
}

func (g *genericService) ExtractUuidFromReflectEntity(entity any) uuid.UUID {
	// Legacy reflect path (kept for backward compatibility)
	entityReflectValue := reflect.ValueOf(entity).Elem()
	field := entityReflectValue.FieldByName("ID")

	var entityUUID uuid.UUID

	result, ok := field.Interface().(string)
	if ok {
		entityUUID, _ = uuid.Parse(result)
	} else {
		entityUUID = uuid.UUID(field.Bytes())
	}

	return entityUUID
}

// extractEntityID tries the typed EntityOperations first, falls back to reflect.
func (g *genericService) extractEntityID(entityName string, entity any) uuid.UUID {
	if ops, ok := ems.GlobalEntityRegistrationService.GetEntityOps(entityName); ok {
		id, err := ops.ExtractID(entity)
		if err == nil {
			return id
		}
	}
	return g.ExtractUuidFromReflectEntity(entity)
}

func (g *genericService) GetDtoArrayFromEntitiesPages(allEntitiesPages []any, entityModelInterface any, entityName string) ([]any, bool) {
	// Fast path: use typed operations (no reflect)
	if ops, ok := ems.GlobalEntityRegistrationService.GetEntityOps(entityName); ok {
		allDtos := make([]any, 0, len(allEntitiesPages)*10)
		for _, page := range allEntitiesPages {
			dtos, err := ops.ConvertSliceToDto(page)
			if err != nil {
				return nil, true
			}
			allDtos = append(allDtos, dtos...)
		}
		return allDtos, false
	}

	// Legacy reflect path
	estimatedCapacity := len(allEntitiesPages) * 10
	entitiesDto := make([]any, 0, estimatedCapacity)

	for _, page := range allEntitiesPages {

		entityModel := reflect.SliceOf(reflect.TypeOf(entityModelInterface))

		pageValue := reflect.ValueOf(page)

		if pageValue.Type().ConvertibleTo(entityModel) {
			convertedPage := pageValue.Convert(entityModel)

			for i := 0; i < convertedPage.Len(); i++ {

				item := convertedPage.Index(i).Interface()

				var shouldReturn bool
				entitiesDto, shouldReturn = g.appendEntityFromResult(entityName, item, entitiesDto)
				if shouldReturn {
					return nil, true
				}
			}
		} else {
			return nil, true
		}

	}
	return entitiesDto, false
}

// used in get
func (g *genericService) appendEntityFromResult(entityName string, item any, entitiesDto []any) ([]any, bool) {
	result, ko := g.GetEntityFromResult(entityName, item)
	if !ko {
		entitiesDto = append(entitiesDto, result)
		return entitiesDto, false
	}

	return nil, true
}

// used in post and get
func (g *genericService) GetEntityFromResult(entityName string, item any) (any, bool) {
	ops, ok := ems.GlobalEntityRegistrationService.GetEntityOps(entityName)
	if !ok {
		return nil, true
	}
	result, err := ops.ConvertModelToDto(item)
	if err != nil {
		return nil, true
	}
	return result, false
}

func (g *genericService) AddDefaultAccessesForEntity(resourceName string, entity any, userId string) error {
	// Skip enforcer setup if not initialized (e.g., in tests)
	if g.enforcer == nil {
		return nil
	}

	errPolicyLoading := g.enforcer.LoadPolicy()
	if errPolicyLoading != nil {
		return errPolicyLoading
	}

	entityUuid := g.ExtractUuidFromReflectEntity(entity)

	_, errAddingPolicy := g.enforcer.AddPolicy(userId, "/api/v1/"+resourceName+"/"+entityUuid.String(), "(GET|DELETE|PATCH|PUT)")
	if errAddingPolicy != nil {
		return errAddingPolicy
	}

	return nil
}

func (g *genericService) DecodeInputDtoForEntityCreation(entityName string, ctx *gin.Context) (any, error) {
	ops, ok := ems.GlobalEntityRegistrationService.GetEntityOps(entityName)
	if !ok {
		return nil, entityErrors.NewEntityNotRegistered(entityName)
	}

	entityCreateDtoInput := ops.NewCreateDto()
	decodedData := ops.NewCreateDto()

	bindError := ctx.BindJSON(&entityCreateDtoInput)
	if bindError != nil {
		appUtils.Error("BindJSON error for %s: %v", entityName, bindError)
		return nil, bindError
	}
	appUtils.Debug("BindJSON success for %s: %+v", entityName, entityCreateDtoInput)

	config := &mapstructure.DecoderConfig{
		WeaklyTypedInput: true,
		Result:           &decodedData,
		DecodeHook: mapstructure.ComposeDecodeHookFunc(
			stringToUUIDHookFunc(),                          // Handle UUID strings
			mapstructure.StringToTimeHookFunc(time.RFC3339), // Handle ISO8601 time strings
			mapstructure.StringToTimeDurationHookFunc(),     // Handle duration strings
		),
	}

	decoder, err := mapstructure.NewDecoder(config)
	if err != nil {
		return nil, fmt.Errorf("failed to create decoder for %s: %w", entityName, err)
	}

	appUtils.Debug("Decoding %s with mapstructure...", entityName)
	errDecode := decoder.Decode(entityCreateDtoInput)
	if errDecode != nil {
		appUtils.Error("Mapstructure decode error for %s: %v", entityName, errDecode)
		return nil, errDecode
	}
	appUtils.Debug("Mapstructure decode success for %s", entityName)

	return decodedData, nil
}
