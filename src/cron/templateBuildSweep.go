package cron

import (
	"time"

	"soli/formations/src/scenarios/services"

	"gorm.io/gorm"
)

// StartTemplateBuildSweepJob deletes, every hour, the template builds no
// live template asks for any more (TemplateBuildService.SweepUnneededBuilds).
func StartTemplateBuildSweepJob(db *gorm.DB) {
	builds := services.NewTemplateBuildService(db)
	startPodJob("Template build sweep", time.Hour, func() {
		onOnePod(db, "Template build sweep", builds.SweepUnneededBuilds)
	})
}
