package services

import (
	"soli/formations/src/groups/models"
	"soli/formations/src/utils"

	"gorm.io/gorm"
)

// BackfillClassMembershipOfGroups brings the groups that predate #701 under
// its rule: a group's learner missing from the class joins it. An archived
// class is left as it is: its roster is evidence. So is a learner deactivated
// in the class. Idempotent, so it runs at every start. Trees deeper than two levels are only reported:
// moving a class under another is a trainer's decision.
func BackfillClassMembershipOfGroups(db *gorm.DB) {
	var missing []models.GroupMember
	if err := db.Model(&models.GroupMember{}).
		Select("group_members.group_id, group_members.user_id, group_members.invited_by").
		Joins("JOIN class_groups ON class_groups.id = group_members.group_id AND class_groups.deleted_at IS NULL").
		Joins("JOIN class_groups AS classes ON classes.id = class_groups.parent_group_id AND classes.archived_at IS NULL AND classes.deleted_at IS NULL").
		Where("group_members.role = ? AND group_members.is_active = ?", models.GroupMemberRoleMember, true).
		Where("NOT EXISTS (SELECT 1 FROM group_members AS in_class WHERE in_class.group_id = class_groups.parent_group_id AND in_class.user_id = group_members.user_id AND in_class.deleted_at IS NULL)").
		Find(&missing).Error; err != nil {
		utils.Error("class membership backfill: failed to list group learners missing from their class: %v", err)
		return
	}

	service := NewGroupService(db)
	for _, learner := range missing {
		if err := service.EnrolInClassOf(learner.GroupID, learner.UserID, learner.InvitedBy); err != nil {
			utils.Error("class membership backfill: user %s of group %s: %v", learner.UserID, learner.GroupID, err)
		}
	}
	if len(missing) > 0 {
		utils.Info("class membership backfill: %d group learners joined their class", len(missing))
	}

	var tooDeep int64
	if err := db.Model(&models.ClassGroup{}).
		Joins("JOIN class_groups AS parents ON parents.id = class_groups.parent_group_id AND parents.deleted_at IS NULL").
		Where("parents.parent_group_id IS NOT NULL").
		Count(&tooDeep).Error; err == nil && tooDeep > 0 {
		utils.Warn("class nesting: %d groups sit inside another group; move them under a class", tooDeep)
	}
}
