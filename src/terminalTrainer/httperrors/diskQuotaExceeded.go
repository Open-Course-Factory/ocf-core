package httperrors

import (
	stderrors "errors"
	"net/http"

	"github.com/gin-gonic/gin"

	"soli/formations/src/terminalTrainer/models"
)

// DiskQuotaExceededBody is the refusal of a run whose extra disks do not fit
// its organization's quota: the code and the three numbers, so the interface
// can say how much is used of what.
func DiskQuotaExceededBody(exceeded *models.DiskQuotaExceededError) gin.H {
	return gin.H{
		"error_code":        http.StatusForbidden,
		"error_message":     exceeded.Error(),
		"reason":            models.DiskQuotaExceededReason,
		"disk_quota_gb":     exceeded.QuotaGB,
		"disk_used_gb":      exceeded.UsedGB,
		"disk_requested_gb": exceeded.RequestedGB,
	}
}

func WriteDiskQuotaExceeded(ctx *gin.Context, err error) bool {
	var exceeded *models.DiskQuotaExceededError
	if !stderrors.As(err, &exceeded) {
		return false
	}
	ctx.JSON(http.StatusForbidden, DiskQuotaExceededBody(exceeded))
	return true
}
