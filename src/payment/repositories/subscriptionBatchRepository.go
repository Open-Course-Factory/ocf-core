// src/payment/repositories/subscriptionBatchRepository.go
package repositories

import (
	"soli/formations/src/payment/models"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

type SubscriptionBatchRepository struct {
	db *gorm.DB
}

func NewSubscriptionBatchRepository(db *gorm.DB) *SubscriptionBatchRepository {
	return &SubscriptionBatchRepository{
		db: db,
	}
}

func (r *SubscriptionBatchRepository) Create(batch *models.SubscriptionBatch) error {
	return r.db.Create(batch).Error
}

func (r *SubscriptionBatchRepository) GetByID(id uuid.UUID) (*models.SubscriptionBatch, error) {
	var batch models.SubscriptionBatch
	err := r.db.Preload("SubscriptionPlan").Where("id = ?", id).First(&batch).Error
	if err != nil {
		return nil, err
	}
	return &batch, nil
}

func (r *SubscriptionBatchRepository) GetByStripeSubscriptionID(stripeSubID string) (*models.SubscriptionBatch, error) {
	var batch models.SubscriptionBatch
	err := r.db.Preload("SubscriptionPlan").
		Where("stripe_subscription_id = ?", stripeSubID).
		First(&batch).Error
	if err != nil {
		return nil, err
	}
	return &batch, nil
}

func (r *SubscriptionBatchRepository) GetByGroup(groupID uuid.UUID) (*[]models.SubscriptionBatch, error) {
	var batches []models.SubscriptionBatch
	err := r.db.Preload("SubscriptionPlan").
		Where("group_id = ?", groupID).
		Order("created_at DESC").
		Find(&batches).Error
	if err != nil {
		return nil, err
	}
	return &batches, nil
}

func (r *SubscriptionBatchRepository) Update(batch *models.SubscriptionBatch) error {
	return r.db.Save(batch).Error
}

func (r *SubscriptionBatchRepository) IncrementAssignedQuantity(batchID uuid.UUID, increment int) error {
	return r.db.Model(&models.SubscriptionBatch{}).
		Where("id = ?", batchID).
		UpdateColumn("assigned_quantity", gorm.Expr("assigned_quantity + ?", increment)).
		Error
}

func (r *SubscriptionBatchRepository) DecrementAssignedQuantity(batchID uuid.UUID, decrement int) error {
	return r.db.Model(&models.SubscriptionBatch{}).
		Where("id = ?", batchID).
		UpdateColumn("assigned_quantity", gorm.Expr("assigned_quantity - ?", decrement)).
		Error
}

