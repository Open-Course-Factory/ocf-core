package authorization_tests

import (
	"fmt"
	"io"
	"log"
	"reflect"
	"slices"
	"testing"

	"github.com/casdoor/casdoor-go-sdk/casdoorsdk"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"gorm.io/gorm/logger"
	"gorm.io/gorm/schema"

	"soli/formations/src/auth/access"
	ems "soli/formations/src/entityManagement/entityManagementService"
	"soli/formations/src/entityManagement/repositories"
	controller "soli/formations/src/entityManagement/routes"
	"soli/formations/src/initialization"
)

// includedRelation is one association of a registered entity toward another.
type includedRelation struct {
	owner, target *schema.Schema
	rel           *schema.Relationship
	name          string
}

func (r includedRelation) String() string { return r.owner.Name + "." + r.name }

// includesNotNarrowed are associations toward an entity whose direct GET
// refuses some rows, that ?include= still loads whole, each with its reason.
var includesNotNarrowed = map[string]string{
	"OrganizationRolePlan.SubscriptionPlan": "a hidden plan stays shown on the role plan that grants it",
	"UserSubscription.SubscriptionPlan":     "a hidden plan stays shown on the subscription that uses it",
	"Scenario.Cables":                       "a lab's topology is read through the lab",
	"Scenario.Machines":                     "a lab's topology is read through the lab",
	"Scenario.Switches":                     "a lab's topology is read through the lab",
}

// directReadIsGated reports whether GET /:id of entityName refuses some rows
// to some member: the gates getEntity.go applies.
func directReadIsGated(entityName string) bool {
	registry := ems.GlobalEntityRegistrationService
	_, itemScoped := registry.ItemReadScope(entityName)
	owner := registry.GetOwnershipConfig(entityName)
	return registry.GetDeclaredAccess(entityName) != nil ||
		registry.GetMembershipConfig(entityName) != nil ||
		(owner != nil && slices.Contains(owner.Operations, "read")) ||
		registry.GetVisibilityScope(entityName) != nil ||
		itemScoped
}

// gatedRelations lists every association of a registered entity toward an
// entity whose direct GET is gated.
func gatedRelations(t *testing.T, db *gorm.DB) []includedRelation {
	t.Helper()
	var found []includedRelation
	for _, model := range ems.GlobalEntityRegistrationService.EntityModels() {
		statement := &gorm.Statement{DB: db}
		require.NoError(t, statement.Parse(model))
		for name, rel := range statement.Schema.Relationships.Relations {
			if rel.Schema == statement.Schema && directReadIsGated(rel.FieldSchema.Name) {
				found = append(found, includedRelation{owner: statement.Schema, target: rel.FieldSchema, rel: rel, name: name})
			}
		}
	}
	return found
}

// seedLinkedPair inserts an owner row and a target row linked through the
// relation's foreign key, both zero but for their ids, without hooks, so every
// entity is seeded the same way.
func seedLinkedPair(t *testing.T, db *gorm.DB, r includedRelation) (owner, target reflect.Value) {
	t.Helper()
	require.Nil(t, r.rel.JoinTable, "%s: many-to-many relations need a join row this seeding does not write", r)
	owner, target = newRowWithID(t, db, r.owner), newRowWithID(t, db, r.target)
	for _, ref := range r.rel.References {
		from, to := owner, target // belongs-to: the owner holds the key
		if ref.OwnPrimaryKey {
			from, to = target, owner
		}
		key, _ := ref.PrimaryKey.ValueOf(db.Statement.Context, reflect.Indirect(to))
		require.NoError(t, ref.ForeignKey.Set(db.Statement.Context, reflect.Indirect(from), key))
	}
	insertRow(t, db, r.owner, owner)
	insertRow(t, db, r.target, target)
	return owner, target
}

// newRowWithID gives the row a fresh id and fresh unique strings, so the zero
// rows of every subtest fit in one table.
func newRowWithID(t *testing.T, db *gorm.DB, s *schema.Schema) reflect.Value {
	t.Helper()
	row := reflect.New(s.ModelType)
	require.NoError(t, s.LookUpField("ID").Set(db.Statement.Context, row.Elem(), uuid.New()))
	for _, index := range s.ParseIndexes() {
		if index.Class != "UNIQUE" {
			continue
		}
		for _, option := range index.Fields {
			if option.FieldType.Kind() == reflect.String {
				require.NoError(t, option.Set(db.Statement.Context, row.Elem(), uuid.NewString()))
			}
		}
	}
	return row
}

// insertRow leaves map (jsonb) columns out: SQLite cannot bind a map.
func insertRow(t *testing.T, db *gorm.DB, s *schema.Schema, row reflect.Value) {
	t.Helper()
	omitted := []string{clause.Associations}
	for _, field := range s.Fields {
		if field.FieldType.Kind() == reflect.Map {
			omitted = append(omitted, field.Name)
		}
	}
	require.NoError(t, db.Session(&gorm.Session{SkipHooks: true}).Omit(omitted...).Create(row.Interface()).Error, "seed %s", s.Name)
}

func rowID(row reflect.Value) any {
	return reflect.Indirect(row).FieldByName("ID").Interface()
}

// includedIDs returns the ids of the rows loaded into the association field.
func includedIDs(loaded any, field string) []any {
	value := reflect.Indirect(reflect.ValueOf(loaded)).FieldByName(field)
	switch value.Kind() {
	case reflect.Slice:
		ids := make([]any, value.Len())
		for i := range ids {
			ids[i] = rowID(value.Index(i))
		}
		return ids
	case reflect.Pointer:
		if value.IsNil() {
			return nil
		}
	}
	if value.IsZero() {
		return nil
	}
	return []any{rowID(value)}
}

func directReadAdmits(t *testing.T, db *gorm.DB, scopes repositories.IncludeScopes, rel *schema.Relationship, id any) bool {
	target := rel.FieldSchema
	t.Helper()
	var matches int64
	query := db.Model(reflect.New(target.ModelType).Interface()).Where(target.Table+".id = ?", id)
	require.NoError(t, scopes(rel)(query).Count(&matches).Error)
	return matches > 0
}

// #698: over every registered entity, an included association never carries
// a row the caller's direct GET of that entity refuses, by name or through *,
// while a caller with no rule in the way (unnarrowed) still gets the row.
func TestIncludes_EveryRuledAssociation_ShowOnlyRowsTheDirectReadAdmits(t *testing.T) {
	bootProductionEntitiesAndHooks(t)
	db, err := gorm.Open(sqlite.Open(fmt.Sprintf("file:%s?mode=memory&cache=shared", t.Name())), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	casdoorsdk.InitConfig("http://localhost:0", "dummy", "dummy", "dummy", "dummy", "dummy")
	prev := log.Writer()
	log.SetOutput(io.Discard)
	initialization.AutoMigrateAll(db)
	log.SetOutput(prev)

	stranger := controller.IncludeReadScopes(access.Caller{UserID: "include-stranger", Roles: []string{"member"}})
	var narrowed []includedRelation
	notNarrowed := map[string]string{}
	for _, r := range gatedRelations(t, db) {
		if stranger(r.rel) == nil {
			notNarrowed[r.String()] = includesNotNarrowed[r.String()]
			continue
		}
		narrowed = append(narrowed, r)
	}
	assert.Equal(t, includesNotNarrowed, notNarrowed, "an include toward a gated entity is narrowed, or listed with its reason")
	names := make([]string, len(narrowed))
	for i, r := range narrowed {
		names[i] = r.String()
	}
	assert.Subset(t, names, []string{"ClassGroup.Members", "ClassGroup.ParentGroup", "ClassGroup.SubGroups", "Course.Generations"})

	repository := repositories.NewGenericRepository(db)
	for _, r := range narrowed {
		t.Run(r.String(), func(t *testing.T) {
			owner, target := seedLinkedPair(t, db, r)
			targetID := rowID(target)

			unnarrowed, err := repository.GetEntity(rowID(owner).(uuid.UUID), nil, r.owner.Name, []string{r.name})
			require.NoError(t, err)
			require.Contains(t, includedIDs(unnarrowed, r.name), targetID, "the seeded row is reachable through the include")

			admitted := directReadAdmits(t, db, stranger, r.rel, targetID)
			for _, include := range []string{r.name, "*"} {
				narrowed, err := repository.NarrowingIncludes(stranger).GetEntity(rowID(owner).(uuid.UUID), nil, r.owner.Name, []string{include})
				require.NoError(t, err)
				assert.Equal(t, admitted, assert.ObjectsAreEqual(includedIDs(narrowed, r.name), []any{targetID}), "include=%s shows the row iff the direct read admits it", include)
			}
		})
	}
}
