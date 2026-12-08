package filters_test

import (
	"testing"
	"time"

	entityManagementInterfaces "soli/formations/src/entityManagement/interfaces"
	"soli/formations/src/entityManagement/repositories/filters"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

type timedEvent struct {
	ID        string
	StartedAt time.Time
}

// eventsAtNineTenEleven holds three rows started at 09:00, 10:00 and 11:00 UTC.
func eventsAtNineTenEleven(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&timedEvent{}))
	for i, hour := range []int{9, 10, 11} {
		require.NoError(t, db.Create(&timedEvent{ID: string(rune('a' + i)), StartedAt: time.Date(2026, 12, 7, hour, 0, 0, 0, time.UTC)}).Error)
	}
	return db
}

func eventIDsMatching(t *testing.T, db *gorm.DB, filterMap map[string]any) []string {
	t.Helper()
	manager := filters.NewFilterManager([]entityManagementInterfaces.RelationshipFilter{})
	var ids []string
	require.NoError(t, manager.ApplyFilters(db.Model(&timedEvent{}), filterMap, "timed_events").Order("id").Pluck("id", &ids).Error)
	return ids
}

func TestTimeRangeFilter_AfterAndBefore_KeepRowsFromTheStartUpToTheEnd(t *testing.T) {
	db := eventsAtNineTenEleven(t)
	ids := eventIDsMatching(t, db, map[string]any{
		"startedAtAfter":  "2026-12-07T10:00:00Z",
		"startedAtBefore": "2026-12-07T11:00:00Z",
	})
	assert.Equal(t, []string{"b"}, ids, "the start is included, the end is not")
}

func TestTimeRangeFilter_UnparsableTime_IsIgnoredInsteadOfFailingTheList(t *testing.T) {
	db := eventsAtNineTenEleven(t)
	ids := eventIDsMatching(t, db, map[string]any{"startedAtAfter": "yesterday"})
	assert.Equal(t, []string{"a", "b", "c"}, ids)
}
