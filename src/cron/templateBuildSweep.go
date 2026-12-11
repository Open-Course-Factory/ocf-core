package cron

import (
	"time"

	"soli/formations/src/scenarios/services"

	"gorm.io/gorm"
)

const (
	templateBuildSweep   = "Template build sweep"
	templateBuildRefresh = "Template build refresh"
)

// StartTemplateBuildSweepJob keeps the template builds in line with the
// templates, every hour (TemplateBuildService.SweepBuilds), and reads where the
// running ones stand every minute (RefreshRunningBuilds): a build takes a few,
// and runs use it once core knows it is ready. Their first rounds run in the
// background too: they call the servers that build, and startup does not wait
// on them. They hold no transaction while they do (onOnePodOutsideATransaction).
func StartTemplateBuildSweepJob(db *gorm.DB) {
	builds := services.NewTemplateBuildService(db)
	go startPodJob(templateBuildSweep, time.Hour, func() {
		onOnePodOutsideATransaction(db, templateBuildSweep, builds.SweepBuilds)
	})
	go startPodJob(templateBuildRefresh, time.Minute, func() {
		onOnePodOutsideATransaction(db, templateBuildRefresh, builds.RefreshRunningBuilds)
	})
}
