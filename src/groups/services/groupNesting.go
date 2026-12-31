package services

import (
	"errors"
	"fmt"

	entityErrors "soli/formations/src/entityManagement/errors"
	"soli/formations/src/groups/models"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// ParentClassNotFound is the answer for a parent class that does not exist,
// and for one the caller may not manage (the nesting hook), alike.
func ParentClassNotFound() error {
	return entityErrors.NewValidationError("parent_group_id", "this class does not exist")
}

// ValidateParentClass holds the nesting rules of #701: a group's parent is a
// class of the same organization, there are two levels only — a class holds
// groups, a group holds none — and a group's learners are learners of its
// class. groupID is uuid.Nil for a group not created yet. Every path that sets
// parent_group_id calls it.
func ValidateParentClass(db *gorm.DB, groupID uuid.UUID, orgID *uuid.UUID, parentID uuid.UUID) error {
	if parentID == groupID {
		return entityErrors.NewValidationError("parent_group_id", "a class cannot be one of its own groups")
	}

	var parent models.ClassGroup
	if err := db.Select("id", "organization_id", "parent_group_id").Where("id = ?", parentID).First(&parent).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ParentClassNotFound()
		}
		return fmt.Errorf("failed to load class %s: %w", parentID, err)
	}
	if parent.ParentGroupID != nil {
		return entityErrors.NewValidationError("parent_group_id", "a group cannot hold groups: choose a class")
	}
	if orgID == nil || parent.OrganizationID == nil || *orgID != *parent.OrganizationID {
		return entityErrors.NewValidationError("parent_group_id", "the class must belong to the same organization")
	}

	if groupID == uuid.Nil {
		return nil
	}
	hasGroups, err := HasGroups(db, groupID)
	if err != nil {
		return err
	}
	if hasGroups {
		return entityErrors.NewValidationError("parent_group_id", "a class that has groups cannot become a group")
	}

	var outsiders int64
	if err := db.Model(&models.GroupMember{}).
		Where("group_id = ? AND role = ? AND is_active = ?", groupID, models.GroupMemberRoleMember, true).
		Where("user_id NOT IN (?)", ClassMembers(db, parentID)).
		Count(&outsiders).Error; err != nil {
		return fmt.Errorf("failed to compare the learners of %s with its new class: %w", groupID, err)
	}
	if outsiders > 0 {
		return entityErrors.NewValidationError("parent_group_id", "add this class's learners to the new class first")
	}
	return nil
}

// ClassMembers selects the user ids of a class's active members. A group's
// learners are chosen among them (#701).
func ClassMembers(db *gorm.DB, classID uuid.UUID) *gorm.DB {
	return db.Model(&models.GroupMember{}).Select("user_id").Where("group_id = ? AND is_active = ?", classID, true)
}

// IsClassMember reports whether userID is an active member of the class.
func IsClassMember(db *gorm.DB, classID uuid.UUID, userID string) (bool, error) {
	var n int64
	err := ClassMembers(db, classID).Where("user_id = ?", userID).Count(&n).Error
	return n > 0, err
}

// HasGroups reports whether a class is divided into groups.
func HasGroups(db *gorm.DB, classID uuid.UUID) (bool, error) {
	var groups int64
	if err := db.Model(&models.ClassGroup{}).Where("parent_group_id = ?", classID).Count(&groups).Error; err != nil {
		return false, fmt.Errorf("failed to count the groups of class %s: %w", classID, err)
	}
	return groups > 0, nil
}
