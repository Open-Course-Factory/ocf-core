package entityManagementInterfaces

import (
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	access "soli/formations/src/auth/access"
)

// EntityModel is a constraint satisfied by any model that embeds BaseModel.
type EntityModel interface {
	GetID() uuid.UUID
}

// TypedEntityConverters holds type-safe converter functions for an entity.
// M = model, C = create DTO, E = edit DTO, O = output DTO.
type TypedEntityConverters[M any, C any, E any, O any] struct {
	ModelToDto func(*M) (O, error)
	DtoToModel func(C) *M
	DtoToMap   func(E) map[string]any
	// After runs once DtoToModel has built the model, for defaults and
	// nested rows a field-by-field copy cannot set.
	After func(C, *M)
	// Extra adds to the update map the keys that are not columns of M, once
	// DtoToMap has filled the columns.
	Extra func(E, map[string]any)
}

// TypedEntityRegistration holds the full registration config for an entity.
type TypedEntityRegistration[M any, C any, E any, O any] struct {
	Converters          TypedEntityConverters[M, C, E, O]
	Roles               EntityRoles
	SubEntities         []any
	SwaggerConfig       *EntitySwaggerConfig
	RelationshipFilters []RelationshipFilter
	MembershipConfig    *MembershipConfig
	DefaultIncludes     []string
	// OwnershipConfig declares the owner field and the operations it guards.
	// RegisterOwnershipHooks(db) (called once at startup) reads these declarations
	// and wires the write-side hooks: "create" forces the owner to the caller,
	// "update"/"delete" verify ownership. The "read" op enables request-time read
	// scoping in the generic GET handlers instead. No hand-written hook needed.
	OwnershipConfig *access.OwnershipConfig `json:"-"`
	// VisibilityScope declares a boolean-flag read scope: non-admin callers only
	// see rows whose named bool field is true, while admins see all. The generic
	// GET handlers enforce it (list filter + get-by-id 404). Unlike
	// OwnershipConfig it is not keyed on the caller's identity, so an
	// unauthenticated caller still sees the visible rows.
	VisibilityScope *access.VisibilityScopeConfig `json:"-"`
	// Archivable opts the entity into the framework's archiving capability. The
	// model must embed models.Archivable (checked at boot, panics otherwise).
	// The framework then synthesizes POST /:id/archive and /:id/unarchive item
	// actions whose access rule is derived from the entity's PATCH permission,
	// fires the Before/After Archive/Unarchive hooks around the write, and hides
	// archived rows from the generic list unless ?include_archived=true.
	// Get-by-id is unaffected. Who may archive, and what an archived row still
	// permits, is the entity's business: guard it with a BeforeArchive hook.
	Archivable bool `json:"-"`
	// Actions declares custom REST actions beyond the generated CRUD verbs. Each
	// is mounted by the route generator and gets its Layer 1 / Layer 2 policies
	// registered from Role/Access at registration time.
	Actions []ActionConfig `json:"-"`

	// Computed fills output fields that need more than the row, once per page:
	// the generic GET handlers call it with every DTO of a list page, or with
	// the one DTO of GET /:id. It runs after conversion and before the DTO
	// redactor, so a field the redactor hides cannot come back. Batch the
	// queries over items; read the database from sqldb.DB.
	Computed func(c *gin.Context, items []*O) error `json:"-"`
	// Filters are list query parameters, by name, that the entity turns into SQL.
	Filters map[string]Filter `json:"-"`

	// Access declares who may do what, once: the Casbin policies, the roles the
	// security panel shows and the permissions page are derived from it. An
	// entity sets Access or Roles, never both (refused at boot).
	Access *access.EntityAccess `json:"-"`
	// Doc says what the entity is. It opens the Swagger description of each
	// operation of an Access entity, before who may call it and its note.
	Doc string `json:"-"`
	// Notes add to an Access entity's Swagger what its rules cannot say: a
	// refusal, a side effect, a field's format.
	Notes OperationNotes `json:"-"`
}

// OperationNotes holds one note per CRUD operation; Read covers the list and
// GET /:id.
type OperationNotes struct {
	Read, Create, Update, Delete string
}
