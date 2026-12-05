package cron

import (
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// One replica: there is no other to run the tick, so it always runs.
func TestOnOnePod_RunsOnSQLite(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	ran := 0
	onOnePod(db, "a job", func() { ran++ })
	assert.Equal(t, 1, ran)
}

// Several replicas on PostgreSQL: a tick is skipped while another replica
// runs the same job, and runs once it is done; another job is not held up.
//
//	TEST_PG_DSN="host=127.0.0.1 port=5432 user=ocf password=... dbname=ocf sslmode=disable"
func TestOnOnePod_SkipsATickWhileAnotherPodRunsTheJob(t *testing.T) {
	dsn := os.Getenv("TEST_PG_DSN")
	if dsn == "" {
		t.Skip("TEST_PG_DSN not set: the guard is a PostgreSQL advisory lock")
	}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)

	ran := map[string]int{}
	tick := func(name string) func() { return func() { ran[name]++ } }
	onOnePod(db, "job A", func() {
		// While this pod runs job A, another pod's ticks:
		onOnePod(db, "job A", tick("job A"))
		onOnePod(db, "job B", tick("job B"))
	})
	assert.Equal(t, 0, ran["job A"], "another pod runs job A: the tick is skipped")
	assert.Equal(t, 1, ran["job B"], "job B has its own lock")

	onOnePod(db, "job A", tick("job A"))
	assert.Equal(t, 1, ran["job A"], "the lock is released after the tick")
}

func TestOnOnePodOutsideATransaction_RunsOnSQLite(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	ran := 0
	onOnePodOutsideATransaction(db, "a job", func() { ran++ })
	assert.Equal(t, 1, ran)
}

// The same guard as onOnePod, held by a session lock rather than a
// transaction: the job calls other servers, and no transaction stays open
// while it waits on them.
func TestOnOnePodOutsideATransaction_SkipsATickWhileAnotherPodRunsTheJob(t *testing.T) {
	dsn := os.Getenv("TEST_PG_DSN")
	if dsn == "" {
		t.Skip("TEST_PG_DSN not set: the guard is a PostgreSQL advisory lock")
	}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)

	ran := 0
	inTransaction := true
	onOnePodOutsideATransaction(db, "job C", func() {
		var open int64
		db.Raw("SELECT count(*) FROM pg_stat_activity WHERE state = 'idle in transaction' AND datname = current_database()").Scan(&open)
		inTransaction = open > 0
		onOnePodOutsideATransaction(db, "job C", func() { ran++ })
	})
	assert.False(t, inTransaction, "no transaction is held while the job runs")
	assert.Equal(t, 0, ran, "another pod runs job C: the tick is skipped")

	onOnePodOutsideATransaction(db, "job C", func() { ran++ })
	assert.Equal(t, 1, ran, "the lock is released after the tick")
}
