// src/payment/routes/bulkLicenseController.go
package paymentController

import (
	"fmt"
	"net/http"
	"soli/formations/src/auth/errors"
	authServices "soli/formations/src/auth/services"
	entityErrors "soli/formations/src/entityManagement/errors"
	entityManagementController "soli/formations/src/entityManagement/routes"
	"soli/formations/src/payment/dto"
	"soli/formations/src/payment/services"
	"soli/formations/src/utils"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

type BulkLicenseController struct {
	db                *gorm.DB
	bulkService       *services.BulkLicenseService
	stripeService     services.StripeService
	accounts          authServices.AccountsByEmail
}

func NewBulkLicenseController(db *gorm.DB, accounts authServices.AccountsByEmail) *BulkLicenseController {
	return &BulkLicenseController{
		db:                db,
		bulkService:       services.NewBulkLicenseService(db),
		stripeService:     services.NewStripeService(db),
		accounts:          accounts,
	}
}

// CreateBulkCheckoutSession godoc
//
//	@Summary		Create Stripe checkout session for bulk license purchase
//	@Description	Creates a Stripe checkout session for purchasing multiple licenses. User will be redirected to Stripe to complete payment. Licenses are activated after successful payment via webhook.
//	@Tags			bulk-licenses
//	@Accept			json
//	@Produce		json
//	@Param			checkout	body		dto.CreateBulkCheckoutSessionInput	true	"Bulk checkout session parameters"
//	@Security		Bearer
//	@Success		200			{object}	dto.CheckoutSessionOutput	"Checkout session created - redirect user to the URL"
//	@Failure		400			{object}	errors.APIError				"Invalid input"
//	@Failure		404			{object}	errors.APIError				"Subscription plan not found"
//	@Failure		500			{object}	errors.APIError				"Failed to create checkout session"
//	@Router			/subscription-batches/create-checkout-session [post]
func (bc *BulkLicenseController) CreateBulkCheckoutSession(ctx *gin.Context) {
	userID := ctx.GetString("userId")

	var input dto.CreateBulkCheckoutSessionInput
	if err := ctx.ShouldBindJSON(&input); err != nil {
		errors.Respond(ctx, http.StatusBadRequest, fmt.Sprintf("Invalid input: %v", err))
		return
	}

	// Create Stripe checkout session
	checkoutSession, err := bc.stripeService.CreateBulkCheckoutSession(userID, input)
	if err != nil {
		utils.Error("Failed to create bulk checkout session for user %s: %v", userID, err)

		statusCode := http.StatusInternalServerError
		if err.Error() == "subscription plan not found" || err.Error() == "Subscription plan not found" {
			statusCode = http.StatusNotFound
		} else if err.Error() == "subscription plan is not active" {
			statusCode = http.StatusBadRequest
		}

		errors.Respond(ctx, statusCode, err.Error())
		return
	}

	ctx.JSON(http.StatusOK, checkoutSession)
}

// PurchaseBulkLicenses godoc
//
//	@Summary		Purchase multiple licenses in bulk
//	@Description	Create a bulk license purchase with tiered pricing. The purchased plan must include the group_management feature.
//	@Tags			bulk-licenses
//	@Accept			json
//	@Produce		json
//	@Param			purchase	body		dto.BulkPurchaseInput	true	"Bulk purchase details"
//	@Security		Bearer
//	@Success		201	{object}	dto.SubscriptionBatchOutput
//	@Failure		400	{object}	errors.APIError	"Invalid input"
//	@Failure		403	{object}	errors.APIError	"Feature not available in your plan"
//	@Failure		500	{object}	errors.APIError	"Internal server error"
//	@Router			/user-subscriptions/purchase-bulk [post]
func (c *BulkLicenseController) PurchaseBulkLicenses(ctx *gin.Context) {
	userID := ctx.GetString("userId")

	var input dto.BulkPurchaseInput
	if err := ctx.ShouldBindJSON(&input); err != nil {
		errors.Respond(ctx, http.StatusBadRequest, err.Error())
		return
	}

	// Create the bulk purchase
	batch, _, err := c.bulkService.PurchaseBulkLicenses(userID, input)
	if err != nil {
		utils.Error("Failed to create bulk purchase: %v", err)
		errors.Respond(ctx, http.StatusInternalServerError, fmt.Sprintf("Failed to create bulk purchase: %v", err))
		return
	}

	// Convert to output DTO
	batchOutput := dto.SubscriptionBatchOutput{
		ID:                       batch.ID,
		PurchaserUserID:          batch.PurchaserUserID,
		SubscriptionPlanID:       batch.SubscriptionPlanID,
		GroupID:                  batch.GroupID,
		StripeSubscriptionID:     batch.StripeSubscriptionID,
		StripeSubscriptionItemID: batch.StripeSubscriptionItemID,
		TotalQuantity:            batch.TotalQuantity,
		AssignedQuantity:         batch.AssignedQuantity,
		AvailableQuantity:        batch.TotalQuantity - batch.AssignedQuantity,
		Status:                   batch.Status,
		CurrentPeriodStart:       batch.CurrentPeriodStart,
		CurrentPeriodEnd:         batch.CurrentPeriodEnd,
		CancelledAt:              batch.CancelledAt,
		CreatedAt:                batch.CreatedAt,
		UpdatedAt:                batch.UpdatedAt,
	}

	// Convert subscription plan
	planOutput := services.SubscriptionPlanToDTO(&batch.SubscriptionPlan)
	batchOutput.SubscriptionPlan = *planOutput

	ctx.JSON(http.StatusCreated, batchOutput)
}

// GetMyBatches godoc
//
//	@Summary		Get all bulk purchases by current user
//	@Description	Returns all bulk license batches purchased by the authenticated user
//	@Tags			bulk-licenses
//	@Produce		json
//	@Security		Bearer
//	@Success		200	{array}		dto.SubscriptionBatchOutput
//	@Failure		500	{object}	errors.APIError
//	@Router			/subscription-batches [get]
// ListPurchasableSeatPlans godoc
//
//	@Summary		List the seat products this trainer may buy for learners
//	@Description	Seat plans are hidden from the public catalogue, so they need their own listing. Returns only what a purchase would actually accept, plus whether the caller may buy at all.
//	@Tags			bulk-licenses
//	@Produce		json
//	@Security		Bearer
//	@Success		200	{object}	dto.PurchasableSeatPlansOutput
//	@Failure		500	{object}	errors.APIError
//	@Router			/subscription-batches/purchasable-plans [get]
func (c *BulkLicenseController) ListPurchasableSeatPlans(ctx *gin.Context) {
	userID := ctx.GetString("userId")

	out, err := c.bulkService.ListPurchasableSeatPlans(userID)
	if err != nil {
		errors.Respond(ctx, http.StatusInternalServerError, "Failed to list purchasable seat plans")
		return
	}

	// An ineligible caller is a 200 with can_purchase=false, not a 403: the
	// screen needs to explain why buying is unavailable, and "you have no plan
	// that allows it" is an answer rather than an error.
	ctx.JSON(http.StatusOK, out)
}

func (c *BulkLicenseController) GetMyBatches(ctx *gin.Context) {
	userID := ctx.GetString("userId")

	batches, err := c.bulkService.GetAccessibleBatches(userID)
	if err != nil {
		errors.Respond(ctx, http.StatusInternalServerError, "Failed to retrieve batches")
		return
	}

	// Convert to output DTOs
	// Initialize as empty array instead of nil to ensure JSON returns [] instead of null
	output := make([]dto.SubscriptionBatchOutput, 0)
	for _, batch := range *batches {
		batchOutput := dto.SubscriptionBatchOutput{
			ID:                       batch.ID,
			PurchaserUserID:          batch.PurchaserUserID,
			SubscriptionPlanID:       batch.SubscriptionPlanID,
			GroupID:                  batch.GroupID,
			StripeSubscriptionID:     batch.StripeSubscriptionID,
			StripeSubscriptionItemID: batch.StripeSubscriptionItemID,
			TotalQuantity:            batch.TotalQuantity,
			AssignedQuantity:         batch.AssignedQuantity,
			AvailableQuantity:        batch.TotalQuantity - batch.AssignedQuantity,
			Status:                   batch.Status,
			CurrentPeriodStart:       batch.CurrentPeriodStart,
			CurrentPeriodEnd:         batch.CurrentPeriodEnd,
			CancelledAt:              batch.CancelledAt,
			CreatedAt:                batch.CreatedAt,
			UpdatedAt:                batch.UpdatedAt,
		}

		planOutput := services.SubscriptionPlanToDTO(&batch.SubscriptionPlan)
		batchOutput.SubscriptionPlan = *planOutput

		output = append(output, batchOutput)
	}

	ctx.JSON(http.StatusOK, output)
}

// GetBatchDetails godoc
//
//	@Summary		Get batch details
//	@Description	Get details of a specific batch
//	@Tags			bulk-licenses
//	@Produce		json
//	@Param			id	path		string	true	"Batch ID"
//	@Security		Bearer
//	@Success		200	{object}	dto.SubscriptionBatchOutput
//	@Failure		404	{object}	errors.APIError
//	@Router			/subscription-batches/{id} [get]
func (c *BulkLicenseController) GetBatchDetails(ctx *gin.Context) {
	userID := ctx.GetString("userId")
	batchIDStr := ctx.Param("id")

	batchID, ok := parseUUIDParam(ctx, batchIDStr, "Invalid batch ID")
	if !ok {
		return
	}

	batch, err := c.bulkService.GetAccessibleBatchByID(batchID, userID)
	if err != nil {
		errors.Respond(ctx, http.StatusNotFound, "Batch not found or access denied")
		return
	}

	batchOutput := dto.SubscriptionBatchOutput{
		ID:                       batch.ID,
		PurchaserUserID:          batch.PurchaserUserID,
		SubscriptionPlanID:       batch.SubscriptionPlanID,
		GroupID:                  batch.GroupID,
		StripeSubscriptionID:     batch.StripeSubscriptionID,
		StripeSubscriptionItemID: batch.StripeSubscriptionItemID,
		TotalQuantity:            batch.TotalQuantity,
		AssignedQuantity:         batch.AssignedQuantity,
		AvailableQuantity:        batch.TotalQuantity - batch.AssignedQuantity,
		Status:                   batch.Status,
		CurrentPeriodStart:       batch.CurrentPeriodStart,
		CurrentPeriodEnd:         batch.CurrentPeriodEnd,
		CancelledAt:              batch.CancelledAt,
		CreatedAt:                batch.CreatedAt,
		UpdatedAt:                batch.UpdatedAt,
	}

	planOutput := services.SubscriptionPlanToDTO(&batch.SubscriptionPlan)
	batchOutput.SubscriptionPlan = *planOutput

	ctx.JSON(http.StatusOK, batchOutput)
}

// GetBatchLicenses godoc
//
//	@Summary		Get licenses in a batch
//	@Description	Get all licenses (assigned and unassigned) in a batch
//	@Tags			bulk-licenses
//	@Produce		json
//	@Param			id	path		string	true	"Batch ID"
//	@Security		Bearer
//	@Success		200	{array}		dto.UserSubscriptionOutput
//	@Failure		403	{object}	errors.APIError
//	@Failure		404	{object}	errors.APIError
//	@Router			/subscription-batches/{id}/licenses [get]
func (c *BulkLicenseController) GetBatchLicenses(ctx *gin.Context) {
	userID := ctx.GetString("userId")
	batchIDStr := ctx.Param("id")

	batchID, ok := parseUUIDParam(ctx, batchIDStr, "Invalid batch ID")
	if !ok {
		return
	}

	licenses, err := c.bulkService.GetBatchLicenses(batchID, userID)
	if err != nil {
		if strings.Contains(err.Error(), "access denied") {
			errors.Respond(ctx, http.StatusForbidden, "Access denied")
		} else {
			errors.Respond(ctx, http.StatusNotFound, "Batch not found")
		}
		return
	}

	// Convert to output DTOs
	// Initialize as empty array instead of nil to ensure JSON returns [] instead of null
	output := make([]dto.UserSubscriptionOutput, 0)
	for _, license := range *licenses {
		licenseOutput := services.UserSubscriptionToDTO(&license)
		output = append(output, *licenseOutput)
	}

	ctx.JSON(http.StatusOK, output)
}

// AssignLicense godoc
//
//	@Summary		Assign a license to a user
//	@Description	Assign an unassigned license from a batch to a specific user
//	@Tags			bulk-licenses
//	@Accept			json
//	@Produce		json
//	@Param			id		path		string					true	"Batch ID"
//	@Param			assign	body		dto.AssignLicenseInput	true	"User to assign to"
//	@Security		Bearer
//	@Success		200	{object}	dto.UserSubscriptionOutput
//	@Failure		400	{object}	errors.APIError
//	@Failure		403	{object}	errors.APIError
//	@Router			/subscription-batches/{id}/assign [post]
func (c *BulkLicenseController) AssignLicense(ctx *gin.Context) {
	userID := ctx.GetString("userId")
	batchIDStr := ctx.Param("id")

	batchID, ok := parseUUIDParam(ctx, batchIDStr, "Invalid batch ID")
	if !ok {
		return
	}

	var input dto.AssignLicenseInput
	if err := ctx.ShouldBindJSON(&input); err != nil {
		errors.Respond(ctx, http.StatusBadRequest, err.Error())
		return
	}

	assigneeID, err := c.licenceAssigneeID(batchID, userID, input)
	if err != nil {
		utils.Warn("Refused licence assignment on batch %s: %v", batchID, err)
		entityManagementController.HandleEntityError(ctx, err)
		return
	}

	license, err := c.bulkService.AssignLicense(batchID, userID, assigneeID)
	if err != nil {
		utils.Error("Failed to assign license: %v", err)
		errors.Respond(ctx, http.StatusBadRequest, err.Error())
		return
	}

	licenseOutput := services.UserSubscriptionToDTO(license)
	ctx.JSON(http.StatusOK, licenseOutput)
}

// licenceAssigneeID settles who gets the seat (#730), as the class add door
// does (#722): the account an email names. A bare id names someone already in
// the batch's class, and only for a caller who manages that class
// (MayAssignByID): otherwise assign, revoke and assign again enrols any number
// of strangers for one seat. It is never looked up, so an unknown id is refused
// like a stranger's.
//
// The person is settled before AssignLicense checks the caller may manage the
// batch. That order tells nothing to an outsider: Layer 2 refuses anyone but
// the batch's purchaser before this handler runs (permissions.go, EntityOwner).
func (c *BulkLicenseController) licenceAssigneeID(batchID uuid.UUID, callerID string, input dto.AssignLicenseInput) (string, error) {
	if strings.TrimSpace(input.UserEmail) != "" {
		return authServices.AccountIDForEmail(c.accounts, input.UserEmail)
	}
	if strings.TrimSpace(input.UserID) == "" {
		return "", entityErrors.NewValidationError("user_email", "name the person by user_email")
	}
	mayName, err := c.bulkService.MayAssignByID(batchID, callerID, input.UserID)
	if err != nil {
		return "", err
	}
	if !mayName {
		return "", entityErrors.NewForbiddenError("assign this licence by the person's email")
	}
	return input.UserID, nil
}

// RevokeLicense godoc
//
//	@Summary		Revoke a license assignment
//	@Description	Remove a license assignment and return it to the unassigned pool
//	@Tags			bulk-licenses
//	@Produce		json
//	@Param			id			path	string	true	"Batch ID"
//	@Param			license_id	path	string	true	"License ID"
//	@Security		Bearer
//	@Success		200	{object}	map[string]string
//	@Failure		403	{object}	errors.APIError
//	@Failure		404	{object}	errors.APIError
//	@Router			/subscription-batches/{id}/licenses/{license_id}/revoke [delete]
func (c *BulkLicenseController) RevokeLicense(ctx *gin.Context) {
	userID := ctx.GetString("userId")
	licenseIDStr := ctx.Param("license_id")

	licenseID, ok := parseUUIDParam(ctx, licenseIDStr, "Invalid license ID")
	if !ok {
		return
	}

	err := c.bulkService.RevokeLicense(licenseID, userID)
	if err != nil {
		utils.Error("Failed to revoke license: %v", err)

		statusCode := http.StatusInternalServerError
		msg := "Internal error"

		if strings.Contains(err.Error(), "not found") {
			statusCode = http.StatusNotFound
			msg = "License or batch not found"
		} else if strings.Contains(err.Error(), "access denied") {
			statusCode = http.StatusForbidden
			msg = "Access denied"
		} else if strings.Contains(err.Error(), "not part of a batch") {
			statusCode = http.StatusBadRequest
			msg = "This license is not part of a batch"
		}

		errors.Respond(ctx, statusCode, msg)
		return
	}

	ctx.JSON(http.StatusOK, gin.H{
		"message": "License revoked successfully",
	})
}

// UpdateBatchQuantity godoc
//
//	@Summary		Update batch quantity
//	@Description	Scale up or down the number of licenses in a batch
//	@Tags			bulk-licenses
//	@Accept			json
//	@Produce		json
//	@Param			id		path		string							true	"Batch ID"
//	@Param			update	body		dto.UpdateBatchQuantityInput	true	"New quantity"
//	@Security		Bearer
//	@Success		200	{object}	map[string]string
//	@Failure		400	{object}	errors.APIError
//	@Failure		403	{object}	errors.APIError
//	@Router			/subscription-batches/{id}/quantity [patch]
func (c *BulkLicenseController) UpdateBatchQuantity(ctx *gin.Context) {
	userID := ctx.GetString("userId")
	batchIDStr := ctx.Param("id")

	batchID, ok := parseUUIDParam(ctx, batchIDStr, "Invalid batch ID")
	if !ok {
		return
	}

	var input dto.UpdateBatchQuantityInput
	if err := ctx.ShouldBindJSON(&input); err != nil {
		errors.Respond(ctx, http.StatusBadRequest, err.Error())
		return
	}

	err := c.bulkService.UpdateBatchQuantity(batchID, userID, input.NewQuantity)
	if err != nil {
		utils.Error("Failed to update batch quantity: %v", err)
		errors.Respond(ctx, http.StatusBadRequest, err.Error())
		return
	}

	ctx.JSON(http.StatusOK, gin.H{
		"message": fmt.Sprintf("Batch quantity updated to %d", input.NewQuantity),
	})
}

// PermanentlyDeleteBatch godoc
//
//	@Summary		Permanently delete a bulk license batch
//	@Description	Permanently deletes a batch and all its licenses. This will cancel the Stripe subscription, terminate all active terminals for assigned users, and remove all records from the database.
//	@Tags			bulk-licenses
//	@Produce		json
//	@Param			id	path		string	true	"Batch ID"
//	@Security		Bearer
//	@Success		200	{object}	map[string]string
//	@Failure		400	{object}	errors.APIError
//	@Failure		403	{object}	errors.APIError	"Only the purchaser can delete the batch"
//	@Failure		404	{object}	errors.APIError	"Batch not found"
//	@Failure		500	{object}	errors.APIError
//	@Router			/subscription-batches/{id}/permanent [delete]
func (c *BulkLicenseController) PermanentlyDeleteBatch(ctx *gin.Context) {
	userID := ctx.GetString("userId")
	batchIDStr := ctx.Param("id")

	batchID, ok := parseUUIDParam(ctx, batchIDStr, "Invalid batch ID")
	if !ok {
		return
	}

	err := c.bulkService.PermanentlyDeleteBatch(batchID, userID)
	if err != nil {
		utils.Error("Failed to permanently delete batch: %v", err)

		statusCode := http.StatusInternalServerError
		msg := "Internal error"

		if strings.Contains(err.Error(), "batch not found") {
			statusCode = http.StatusNotFound
			msg = "Batch not found"
		} else if strings.Contains(err.Error(), "access denied") {
			statusCode = http.StatusForbidden
			msg = "Access denied"
		}

		errors.Respond(ctx, statusCode, msg)
		return
	}

	ctx.JSON(http.StatusOK, gin.H{
		"message": "Batch and all licenses permanently deleted",
	})
}
