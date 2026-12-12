package cron

import (
	"log"
	"time"

	sqldb "soli/formations/src/db"

	"gorm.io/gorm"
)

// startJob runs fn once now, then every interval in the background, each
// tick on one ocf-core replica at a time (OnOnePod, locking on the platform
// database).
func startJob(name string, every time.Duration, fn func()) {
	startPodJob(name, every, func() { OnOnePod(sqldb.DB, name, fn) })
}

// startPodJob is startJob on every replica: for work on what this replica
// alone holds in memory.
func startPodJob(name string, every time.Duration, fn func()) {
	log.Printf("✅ %s job started (runs every %s)", name, every)
	fn()
	go func() {
		for range time.Tick(every) {
			fn()
		}
	}()
}

// OnOnePod runs fn unless another replica is running the work named name,
// under a PostgreSQL advisory lock on name: the replica that cannot take it
// skips this round. Elsewhere (the tests' SQLite, or no database) fn just runs.
//
// The transaction holds the lock and nothing else: fn writes through db, so
// it holds no row lock that the writes it triggers would wait on.
func OnOnePod(db *gorm.DB, name string, fn func()) {
	if db == nil || db.Dialector.Name() != "postgres" {
		fn()
		return
	}
	err := db.Transaction(func(tx *gorm.DB) error {
		var locked bool
		if err := tx.Raw("SELECT pg_try_advisory_xact_lock(hashtext(?))", name).Row().Scan(&locked); err != nil {
			return err
		}
		if locked {
			fn()
		}
		return nil
	})
	if err != nil {
		log.Printf("❌ %s: taking its lock: %v", name, err)
	}
}

// deleteExpired removes every row of model whose expires_at is in the past.
func deleteExpired(db *gorm.DB, model any, label string) {
	result := db.Where("expires_at < ?", time.Now()).Delete(model)
	if result.Error != nil {
		log.Printf("❌ [%s CLEANUP] Failed to delete expired rows: %v", label, result.Error)
		return
	}
	if result.RowsAffected > 0 {
		log.Printf("🧹 [%s CLEANUP] Deleted %d expired rows", label, result.RowsAffected)
	}
}

// onOnePodOutsideATransaction is onOnePod for a job that calls other
// servers: the lock is a session lock on one connection, so no transaction
// stays open while the job waits on them.
func onOnePodOutsideATransaction(db *gorm.DB, name string, fn func()) {
	if db == nil || db.Name() != "postgres" {
		fn()
		return
	}
	err := db.Connection(func(conn *gorm.DB) error {
		var locked bool
		if err := conn.Raw("SELECT pg_try_advisory_lock(hashtext(?))", name).Row().Scan(&locked); err != nil || !locked {
			return err
		}
		defer conn.Exec("SELECT pg_advisory_unlock(hashtext(?))", name)
		fn()
		return nil
	})
	if err != nil {
		log.Printf("❌ %s: taking its lock: %v", name, err)
	}
}

// OnePodAtATime runs fn under a PostgreSQL session advisory lock on name,
// waiting for a replica that holds it: work every replica must do, but never
// two at once, such as the startup migrations. Elsewhere (the tests' SQLite)
// fn just runs. The lock lives on one pinned connection while fn uses the
// pool, and dies with the process if fn exits it.
func OnePodAtATime(db *gorm.DB, name string, fn func()) {
	if db == nil || db.Name() != "postgres" {
		fn()
		return
	}
	err := db.Connection(func(conn *gorm.DB) error {
		if err := conn.Exec("SELECT pg_advisory_lock(hashtext(?))", name).Error; err != nil {
			return err
		}
		defer conn.Exec("SELECT pg_advisory_unlock(hashtext(?))", name)
		fn()
		return nil
	})
	if err != nil {
		log.Fatalf("❌ %s: taking its lock: %v", name, err)
	}
}
