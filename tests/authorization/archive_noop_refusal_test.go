package authorization_tests

import (
	"net/http"
	"reflect"
	"sort"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	ems "soli/formations/src/entityManagement/entityManagementService"
	entityErrors "soli/formations/src/entityManagement/errors"
	"soli/formations/src/entityManagement/services"
	groupModels "soli/formations/src/groups/models"
	orgModels "soli/formations/src/organizations/models"
	scenarioModels "soli/formations/src/scenarios/models"
)

// For every archivable entity of the real registry, a caller the hooks refuse
// on a real archive (or unarchive) gets the same refusal when the row is
// already in the requested state. Answering a no-op before the hooks run
// would tell a learner "200" on a class they may not archive (#719 item 10).
func TestArchiveNoOp_RealRegistry_RefusedCallerGetsTheSameRefusal(t *testing.T) {
	db := bootProductionEntitiesAndHooks(t)
	require.NoError(t, db.AutoMigrate(archiveRuleTables...))
	svc := services.NewGenericService(db, nil)
	outsider, roles := "outsider-1", []string{"member"}
	now := time.Now()

	archivable := archivableEntityNames()
	require.NotEmpty(t, archivable, "no archivable entity registered: this test checks nothing")
	for _, entity := range archivable {
		ops, _ := ems.GlobalEntityRegistrationService.GetEntityOps(entity)
		require.NoError(t, db.AutoMigrate(ops.NewModelInstance()))
		active := seedArchivableRow(t, db, ops.NewModelInstance(), nil)
		archived := seedArchivableRow(t, db, ops.NewModelInstance(), &now)

		for _, c := range []struct {
			action         string
			at             *time.Time
			change, noOpID uuid.UUID
		}{
			{"archive", &now, active, archived},
			{"unarchive", nil, archived, active},
		} {
			_, _, refusal := svc.SetArchived(entity, c.change, c.at, outsider, roles)
			require.Error(t, refusal, "%s %s: the fixture caller must be refused on a real change", entity, c.action)
			var structured *entityErrors.EntityError
			require.ErrorAs(t, refusal, &structured, "%s %s", entity, c.action)
			require.Contains(t, []int{http.StatusForbidden, http.StatusNotFound}, structured.HTTPStatus,
				"%s %s: the refusal must be the hooks', not a fixture error: %v", entity, c.action, refusal)

			row, changed, err := svc.SetArchived(entity, c.noOpID, c.at, outsider, roles)
			assert.False(t, changed, "%s %s", entity, c.action)
			assert.Nil(t, row, "%s %s: a refused no-op returns no row", entity, c.action)
			assert.Equal(t, refusalOf(structured, c.noOpID), err, "%s %s on a row already in that state", entity, c.action)
		}
	}
}

// refusalOf is the refusal a caller gets on row id: a not-found names the row
// it was asked about, any other refusal is the same for every row.
func refusalOf(refusal *entityErrors.EntityError, id uuid.UUID) *entityErrors.EntityError {
	if refusal.Code == entityErrors.ErrEntityNotFound.Code {
		return entityErrors.NewEntityNotFound(refusal.Details["entityName"].(string), id)
	}
	return refusal
}

// archiveRuleTables are the tables the archive hooks query besides the
// entity's own (rosters, organizations), and those its load preloads.
var archiveRuleTables = []any{
	&orgModels.Organization{}, &orgModels.OrganizationMember{},
	&groupModels.GroupMember{},
	&scenarioModels.ScenarioStep{}, &scenarioModels.ScenarioStepQuestion{},
	&scenarioModels.ScenarioMachine{}, &scenarioModels.MachineTemplate{},
	&scenarioModels.ScenarioInstanceType{},
}

func archivableEntityNames() []string {
	var names []string
	for name := range ems.GlobalEntityRegistrationService.GetAllSwaggerConfigs() {
		if ems.GlobalEntityRegistrationService.IsArchivable(name) {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	return names
}

// seedArchivableRow inserts a row owned by nobody the test acts as, with
// archived_at set to at. Only its string columns are written, each non-empty
// so NOT NULL holds: some models carry types the SQLite driver cannot store.
func seedArchivableRow(t *testing.T, db *gorm.DB, row any, at *time.Time) uuid.UUID {
	t.Helper()
	value := reflect.ValueOf(row).Elem()
	id := uuid.New()
	value.FieldByName("ID").Set(reflect.ValueOf(id))
	value.FieldByName("ArchivedAt").Set(reflect.ValueOf(at))
	columns := []string{"ID", "ArchivedAt"}
	for i := 0; i < value.NumField(); i++ {
		field, f := value.Type().Field(i), value.Field(i)
		if field.Anonymous || !f.CanSet() || f.Kind() != reflect.String {
			continue
		}
		f.SetString("owner-1") // owner, creator: anyone but the caller
		columns = append(columns, field.Name)
	}
	require.NoError(t, db.Select(columns).Create(row).Error)
	return id
}
