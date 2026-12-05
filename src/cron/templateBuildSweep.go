package cron

import (
	"log"
	"time"

	"soli/formations/src/scenarios/services"

	"gorm.io/gorm"
)

const templateBuildSweep = "Template build sweep"

// StartTemplateBuildSweepJob keeps the template builds in line with the
// templates, every hour (TemplateBuildService.SweepBuilds). Its first round
// runs in the background too: it calls the terminal server, and startup does
// not wait on it. It holds no transaction while it does
// (onOnePodOutsideATransaction).
func StartTemplateBuildSweepJob(db *gorm.DB) {
	builds := services.NewTemplateBuildService(db)
	log.Printf("✅ %s job started (runs every %s)", templateBuildSweep, time.Hour)
	go func() {
		ticker := time.NewTicker(time.Hour)
		for {
			onOnePodOutsideATransaction(db, templateBuildSweep, builds.SweepBuilds)
			<-ticker.C
		}
	}()
}
