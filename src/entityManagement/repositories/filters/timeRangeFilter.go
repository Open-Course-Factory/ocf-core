package filters

import (
	"regexp"
	"time"

	"gorm.io/gorm"
)

// timeRangeKey reads `<field>After` and `<field>Before`. The field must be a
// plain camelCase name: it becomes a column name inside the SQL text.
var timeRangeKey = regexp.MustCompile(`^([a-z][a-zA-Z0-9]*)(After|Before)$`)

// TimeRangeFilter turns `startedAtAfter=<RFC3339>` into `started_at >= ?` and
// `startedAtBefore=<RFC3339>` into `started_at < ?`, so a range reads
// [after, before). No registered model has a field ending in After or Before,
// so the keys cannot shadow a direct field filter.
type TimeRangeFilter struct{}

func (f *TimeRangeFilter) Priority() int {
	return 8
}

func (f *TimeRangeFilter) Matches(key string, value any) bool {
	return timeRangeKey.MatchString(key)
}

// Apply ignores an unparsable time rather than failing the list: a filter
// strategy has no way to answer 400.
func (f *TimeRangeFilter) Apply(query *gorm.DB, key string, value any, tableName string) *gorm.DB {
	bound, ok := parseTimeRangeBound(value)
	if !ok {
		return query
	}
	parts := timeRangeKey.FindStringSubmatch(key)
	column := tableName + "." + camelToSnake(parts[1])
	if parts[2] == "After" {
		return query.Where(column+" >= ?", bound)
	}
	return query.Where(column+" < ?", bound)
}

func parseTimeRangeBound(value any) (time.Time, bool) {
	text, ok := value.(string)
	if !ok {
		return time.Time{}, false
	}
	bound, err := time.Parse(time.RFC3339, text)
	return bound.UTC(), err == nil
}
