package authorization_tests

import (
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/casdoor/casdoor-go-sdk/casdoorsdk"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"gorm.io/gorm/logger"
	"gorm.io/gorm/schema"

	"soli/formations/src/auth/access"
	sqldb "soli/formations/src/db"
	ems "soli/formations/src/entityManagement/entityManagementService"
	"soli/formations/src/entityManagement/repositories"
	controller "soli/formations/src/entityManagement/routes"
	"soli/formations/src/initialization"
)

const includeStranger = "include-stranger"

// includeWorld is the production registry over a migrated database, read by
// a member who belongs to nothing.
type includeWorld struct {
	db                      *gorm.DB
	repository              repositories.GenericRepository
	narrowed                repositories.GenericRepository
	stranger, administrator *gin.Engine
}

func migratedProductionDB(t *testing.T) *gorm.DB {
	t.Helper()
	bootProductionEntitiesAndHooks(t)
	db, err := gorm.Open(sqlite.Open(fmt.Sprintf("file:%s?mode=memory&cache=shared", t.Name())), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	casdoorsdk.InitConfig("http://localhost:0", "dummy", "dummy", "dummy", "dummy", "dummy")
	prev := log.Writer()
	log.SetOutput(io.Discard)
	initialization.AutoMigrateAll(db)
	log.SetOutput(prev)
	previousDB := sqldb.DB
	t.Cleanup(func() { sqldb.DB = previousDB })
	return db
}

// newIncludeWorld runs one subtest in a transaction rolled back on cleanup,
// so the zero rows of every subtest never meet on a unique index.
func newIncludeWorld(t *testing.T, db *gorm.DB) includeWorld {
	t.Helper()
	tx := db.Begin()
	t.Cleanup(func() { tx.Rollback() })
	sqldb.DB = tx // the converters count and look rows up through it

	generic := controller.NewGenericController(tx, nil)
	stranger := readRouter(generic, includeStranger, "member")
	administrator := readRouter(generic, "include-administrator", "administrator")
	repository := repositories.NewGenericRepository(tx)
	scopes := controller.IncludeReadScopes(access.Caller{UserID: includeStranger, Roles: []string{"member"}})
	return includeWorld{db: tx, repository: repository, narrowed: repository.NarrowingIncludes(scopes), stranger: stranger, administrator: administrator}
}

// readRouter mounts GET /:id of every registered entity, read as userID.
func readRouter(generic controller.GenericController, userID, role string) *gin.Engine {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(gin.Recovery())
	api := router.Group("/api/v1", func(c *gin.Context) {
		c.Set("userId", userID)
		c.Set("userRoles", []string{role})
	})
	for _, model := range ems.GlobalEntityRegistrationService.EntityModels() {
		name, _ := ems.GlobalEntityRegistrationService.EntityNameOfModel(reflect.Indirect(reflect.ValueOf(model)).Type())
		api.GET(ems.ResourceBasePath(name)+"/:id", generic.GetEntity)
	}
	return router
}

// directRead is the oracle: the stranger's GET /:id of the row, through the
// generic handler. A row counts as refused only when an administrator reads
// it; otherwise the handler failed on the zero row (a converter that panics
// or errors), which says nothing of the read rule, and known is false.
func (w includeWorld) directRead(t *testing.T, s *schema.Schema, id any) (admitted, known bool) {
	t.Helper()
	name, ok := ems.GlobalEntityRegistrationService.EntityNameOfModel(s.ModelType)
	if !ok {
		return true, true
	}
	path := fmt.Sprintf("/api/v1%s/%v", ems.ResourceBasePath(name), id)
	if readStatus(t, w.stranger, path) == http.StatusOK {
		return true, true
	}
	return false, readStatus(t, w.administrator, path) == http.StatusOK
}

func readStatus(t *testing.T, router *gin.Engine, path string) int {
	t.Helper()
	recorder := httptest.NewRecorder()
	request, err := http.NewRequest(http.MethodGet, path, nil)
	require.NoError(t, err)
	router.ServeHTTP(recorder, request)
	return recorder.Code
}

// includePath is a chain of relations from a registered entity, one or two
// deep.
type includePath []*schema.Relationship

func (p includePath) owner() *schema.Schema { return p[0].Schema }

func (p includePath) String() string {
	include := p[0].Name
	for _, rel := range p[1:] {
		include += "." + rel.Name
	}
	return p.owner().Name + "." + include
}

func (p includePath) include() string { return p.String()[len(p.owner().Name)+1:] }

func relationKey(rel *schema.Relationship) string { return rel.Schema.Name + "." + rel.Name }

func ownRelations(s *schema.Schema) []*schema.Relationship {
	var relations []*schema.Relationship
	for _, rel := range s.Relationships.Relations {
		if rel.Schema == s {
			relations = append(relations, rel)
		}
	}
	return relations
}

// includePaths lists every relation of every registered entity, and every
// second relation behind it, but the one that only walks back the first.
func includePaths(t *testing.T, db *gorm.DB) []includePath {
	t.Helper()
	var paths []includePath
	for _, model := range ems.GlobalEntityRegistrationService.EntityModels() {
		statement := &gorm.Statement{DB: db}
		require.NoError(t, statement.Parse(model))
		for _, first := range ownRelations(statement.Schema) {
			paths = append(paths, includePath{first})
			for _, second := range ownRelations(first.FieldSchema) {
				if !walksBack(first, second) {
					paths = append(paths, includePath{first, second})
				}
			}
		}
	}
	return paths
}

// walksBack reports whether second reuses first's foreign key on the row
// between them (ClassGroup.Members then GroupMember.Group), which leads back
// to the row the path started from.
func walksBack(first, second *schema.Relationship) bool {
	for _, a := range first.References {
		for _, b := range second.References {
			if a.ForeignKey.DBName == b.ForeignKey.DBName && a.OwnPrimaryKey != b.OwnPrimaryKey {
				return true
			}
		}
	}
	return false
}

// seedPath inserts one zero row per level of the path, each linked to the next
// through the relation's foreign key or join table, without hooks.
func (w includeWorld) seedPath(t *testing.T, path includePath) []reflect.Value {
	t.Helper()
	rows := []reflect.Value{newRowWithID(t, w.db, path.owner())}
	var joinRows []func()
	for _, rel := range path {
		rows = append(rows, newRowWithID(t, w.db, rel.FieldSchema))
		from, to := rows[len(rows)-2], rows[len(rows)-1]
		if rel.JoinTable != nil {
			joinRows = append(joinRows, func() { w.insertJoinRow(t, rel, from, to) })
			continue
		}
		for _, ref := range rel.References {
			holder, held := from, to // belongs-to: the owner holds the key
			if ref.OwnPrimaryKey {
				holder, held = to, from
			}
			key, _ := ref.PrimaryKey.ValueOf(w.db.Statement.Context, reflect.Indirect(held))
			require.NoError(t, ref.ForeignKey.Set(w.db.Statement.Context, reflect.Indirect(holder), key))
		}
	}
	for i, row := range rows {
		schemaOfRow := path.owner()
		if i > 0 {
			schemaOfRow = path[i-1].FieldSchema
		}
		insertRow(t, w.db, schemaOfRow, row)
	}
	for _, insert := range joinRows {
		insert()
	}
	return rows
}

// insertJoinRow links from and to through a many-to-many join table.
func (w includeWorld) insertJoinRow(t *testing.T, rel *schema.Relationship, from, to reflect.Value) {
	t.Helper()
	link := map[string]any{}
	for _, ref := range rel.References {
		side := to
		if ref.OwnPrimaryKey {
			side = from
		}
		link[ref.ForeignKey.DBName], _ = ref.PrimaryKey.ValueOf(w.db.Statement.Context, reflect.Indirect(side))
	}
	require.NoError(t, w.db.Table(rel.JoinTable.Table).Create(link).Error, "join %s", rel.JoinTable.Table)
}

// newRowWithID gives the row a fresh id, and fresh values to the strings and
// integers of its unique indexes (positive, as challenge numbers must be).
func newRowWithID(t *testing.T, db *gorm.DB, s *schema.Schema) reflect.Value {
	t.Helper()
	row := reflect.New(s.ModelType)
	require.NoError(t, s.LookUpField("ID").Set(db.Statement.Context, row.Elem(), uuid.New()))
	for _, index := range s.ParseIndexes() {
		if index.Class != "UNIQUE" {
			continue
		}
		for _, option := range index.Fields {
			switch option.FieldType.Kind() {
			case reflect.String:
				require.NoError(t, option.Set(db.Statement.Context, row.Elem(), uuid.NewString()))
			case reflect.Int:
				require.NoError(t, option.Set(db.Statement.Context, row.Elem(), int(uuid.New().ID()>>1)+1))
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

// loadedRows returns the rows loaded into the relation field of each parent.
func loadedRows(parents []reflect.Value, field string) []reflect.Value {
	var rows []reflect.Value
	for _, parent := range parents {
		value := reflect.Indirect(parent).FieldByName(field)
		switch {
		case value.Kind() == reflect.Slice:
			for i := 0; i < value.Len(); i++ {
				rows = append(rows, value.Index(i))
			}
		case value.Kind() == reflect.Pointer && value.IsNil():
		case !value.IsZero():
			rows = append(rows, value)
		}
	}
	return rows
}

// rowsAlong returns the rows loaded at the end of path, from loaded.
func rowsAlong(loaded reflect.Value, path includePath) []reflect.Value {
	rows := []reflect.Value{loaded}
	for _, rel := range path {
		rows = loadedRows(rows, rel.Name)
	}
	return rows
}

func loadedIDs(rows []reflect.Value) []any {
	ids := make([]any, len(rows))
	for i, row := range rows {
		ids[i] = rowID(row)
	}
	return ids
}

// readOwner loads the path's first row through the generic repository and
// converts it as the read handlers do; it returns whether it converted.
func (w includeWorld) readOwner(t *testing.T, repository repositories.GenericRepository, path includePath, id any, includes []string) (reflect.Value, bool) {
	t.Helper()
	name, ok := ems.GlobalEntityRegistrationService.EntityNameOfModel(path.owner().ModelType)
	require.True(t, ok, "%s is registered", path.owner().Name)
	loaded, err := repository.GetEntity(id.(uuid.UUID), nil, name, includes)
	require.NoError(t, err, "%s with %v", path, includes)
	return reflect.ValueOf(loaded), converts(name, loaded)
}

// converts reports whether the entity's converter accepts the loaded row; some
// converters panic on the zero rows this test seeds, which counts as no.
func converts(name string, loaded any) (ok bool) {
	ops, registered := ems.GlobalEntityRegistrationService.GetEntityOps(name)
	if !registered {
		return true
	}
	defer func() {
		if recover() != nil {
			ok = false
		}
	}()
	_, err := ops.ConvertModelToDto(loaded)
	return err == nil
}

// shownAgainstDirectRead fails on every row an include shows at each level of
// the path that the direct read refuses, unless the relation is read whole,
// and records the whole relations that showed such a row.
func (w includeWorld) shownAgainstDirectRead(t *testing.T, path includePath, loaded reflect.Value, readWholeNeeded map[string]bool, label string) {
	t.Helper()
	parents := []reflect.Value{loaded}
	for _, rel := range path {
		rows := loadedRows(parents, rel.Name)
		for _, row := range rows {
			if admitted, known := w.directRead(t, rel.FieldSchema, rowID(row)); admitted || !known {
				continue
			}
			if _, whole := controller.IncludesReadWhole[relationKey(rel)]; whole {
				readWholeNeeded[relationKey(rel)] = true
				continue
			}
			assert.Fail(t, "include shows a row the direct read refuses", "%s (%s): %s %v", path, label, rel.FieldSchema.Name, rowID(row))
		}
		parents = rows
	}
}

// #698: over every relation of every registered entity, one and two levels
// deep, an include never shows a row the caller's direct GET of it refuses,
// by name, through * or through the defaults of a read with no include,
// except the relations controller.IncludesReadWhole names, each of which
// must still be needed. Every read converts, and the last level shows its
// row when the direct read admits it.
func TestIncludes_EveryRelation_ShowOnlyRowsTheDirectReadAdmits(t *testing.T) {
	db := migratedProductionDB(t)
	readWholeNeeded := map[string]bool{}
	refusedSomewhere := map[string]bool{}

	for _, path := range includePaths(t, db) {
		t.Run(path.String(), func(t *testing.T) {
			w := newIncludeWorld(t, db)
			rows := w.seedPath(t, path)
			ownerID, last := rowID(rows[0]), path[len(path)-1]
			lastID := rowID(rows[len(rows)-1])

			whole, _ := w.readOwner(t, w.repository, path, ownerID, []string{path.include()})
			require.Contains(t, loadedIDs(rowsAlong(whole, path)), lastID, "the seeded row is reachable through the include")

			includeLists := [][]string{{path.include()}, nil}
			if len(path) == 1 {
				includeLists = append(includeLists, []string{"*"})
			}
			for _, includes := range includeLists {
				_, wholeConverts := w.readOwner(t, w.repository, path, ownerID, includes)
				loaded, converts := w.readOwner(t, w.narrowed, path, ownerID, includes)
				assert.Equal(t, wholeConverts, converts, "%s with %v: narrowing never breaks the converter", path, includes)
				w.shownAgainstDirectRead(t, path, loaded, readWholeNeeded, fmt.Sprint(includes))
			}

			named, _ := w.readOwner(t, w.narrowed, path, ownerID, []string{path.include()})
			parents := rowsAlong(named, path[:len(path)-1])
			admitted, known := w.directRead(t, last.FieldSchema, lastID)
			if known && !admitted {
				refusedSomewhere[path.String()] = true
			}
			if len(parents) > 0 && admitted {
				assert.Contains(t, loadedIDs(loadedRows(parents, last.Name)), lastID, "a row the direct read admits is shown")
			}
		})
	}

	for key := range controller.IncludesReadWhole {
		assert.True(t, readWholeNeeded[key], "%s is read whole but shows no row the direct read refuses: drop it from IncludesReadWhole", key)
	}
	for _, guarded := range []string{"ClassGroup.Members", "ClassGroup.ParentGroup", "ClassGroup.SubGroups", "ClassGroup.ParentGroup.Members", "Course.Generations"} {
		assert.True(t, refusedSomewhere[guarded], "%s reaches a row the stranger may not read, so the check above is not vacuous", guarded)
	}
}
