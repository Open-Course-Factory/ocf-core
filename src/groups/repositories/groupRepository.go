package repositories

import (
	"fmt"
	"slices"

	emRepositories "soli/formations/src/entityManagement/repositories"
	"soli/formations/src/entityManagement/repositories/filters"
	"soli/formations/src/groups/models"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/schema"
)

type GroupRepository interface {
	// Group operations
	CreateGroup(group *models.ClassGroup) (*models.ClassGroup, error)
	GetGroupByID(groupID uuid.UUID, includeMembers bool) (*models.ClassGroup, error)
	GetGroupsByUserID(userID string) (*[]models.ClassGroup, error)
	GetGroupsByOwner(ownerUserID string) (*[]models.ClassGroup, error)
	GetGroupsByOrganization(organizationID uuid.UUID, includes []string, classes filters.ReadScope, related emRepositories.IncludeScopes) (*[]models.ClassGroup, error)
	UpdateGroup(groupID uuid.UUID, updates map[string]any) (*models.ClassGroup, error)
	DeleteGroup(groupID uuid.UUID) error

	// Group member operations
	AddGroupMember(member *models.GroupMember) error
	GetGroupMember(groupID uuid.UUID, userID string) (*models.GroupMember, error)
	GetGroupMembers(groupID uuid.UUID) (*[]models.GroupMember, error)
	RemoveGroupMember(groupID uuid.UUID, userID string) error
	UpdateGroupMemberRole(groupID uuid.UUID, userID string, role models.GroupMemberRole) error
}

type groupRepository struct {
	db *gorm.DB
}

func NewGroupRepository(db *gorm.DB) GroupRepository {
	return &groupRepository{db: db}
}

// CreateGroup creates a new group
func (gr *groupRepository) CreateGroup(group *models.ClassGroup) (*models.ClassGroup, error) {
	err := gr.db.Create(group).Error
	if err != nil {
		return nil, err
	}
	return group, nil
}

// GetGroupByID retrieves a group by ID
func (gr *groupRepository) GetGroupByID(groupID uuid.UUID, includeMembers bool) (*models.ClassGroup, error) {
	var group models.ClassGroup
	query := gr.db.Where("id = ?", groupID)

	if includeMembers {
		query = query.Preload("Members")
	}

	err := query.First(&group).Error
	if err != nil {
		return nil, err
	}
	return &group, nil
}

// GetGroupsByUserID returns all groups a user is a member of
func (gr *groupRepository) GetGroupsByUserID(userID string) (*[]models.ClassGroup, error) {
	var groups []models.ClassGroup

	// Join with group_members to get all groups the user is in
	// Preload Members to get accurate count
	err := gr.db.
		Select("class_groups.*, (SELECT COUNT(*) FROM group_members WHERE group_members.group_id = class_groups.id AND group_members.is_active = true) as cached_member_count").
		Joins("JOIN group_members ON group_members.group_id = class_groups.id").
		Where("group_members.user_id = ? AND group_members.is_active = ?", userID, true).
		Preload("Members", "is_active = ?", true).
		Find(&groups).Error

	if err != nil {
		return nil, err
	}
	return &groups, nil
}

// GetGroupsByOwner returns all groups owned by a user
func (gr *groupRepository) GetGroupsByOwner(ownerUserID string) (*[]models.ClassGroup, error) {
	var groups []models.ClassGroup
	err := gr.db.Where("owner_user_id = ?", ownerUserID).Preload("Members").Find(&groups).Error
	if err != nil {
		return nil, err
	}
	return &groups, nil
}

// GetGroupsByOrganization returns the groups of an organization that classes
// admits, with their active members and the relations in includes, each
// relation preloaded under the read scope related gives it. A nil scope admits
// every row.
func (gr *groupRepository) GetGroupsByOrganization(organizationID uuid.UUID, includes []string, classes filters.ReadScope, related emRepositories.IncludeScopes) (*[]models.ClassGroup, error) {
	query := gr.db.Model(&models.ClassGroup{}).Where("class_groups.organization_id = ?", organizationID)
	if classes != nil {
		query = classes(query)
	}
	query = emRepositories.PreloadIncludes(query, withMembers(includes), activeMembersOnly(related))

	var groups []models.ClassGroup
	if err := query.Find(&groups).Error; err != nil {
		return nil, err
	}
	return &groups, nil
}

// withMembers adds Members to includes: the member count reads them.
func withMembers(includes []string) []string {
	if slices.Contains(includes, "Members") {
		return includes
	}
	return append(slices.Clone(includes), "Members")
}

// activeMembersOnly is related, with a class's Members held to its active rows.
func activeMembersOnly(related emRepositories.IncludeScopes) emRepositories.IncludeScopes {
	return func(relation *schema.Relationship) filters.ReadScope {
		var scope filters.ReadScope
		if related != nil {
			scope = related(relation)
		}
		if relation.Name != "Members" || relation.Schema.Name != "ClassGroup" {
			return scope
		}
		return func(q *gorm.DB) *gorm.DB {
			q = q.Where("group_members.is_active = ?", true)
			if scope != nil {
				q = scope(q)
			}
			return q
		}
	}
}

// UpdateGroup updates a group
func (gr *groupRepository) UpdateGroup(groupID uuid.UUID, updates map[string]any) (*models.ClassGroup, error) {
	var group models.ClassGroup
	err := gr.db.Model(&group).Where("id = ?", groupID).Updates(updates).Error
	if err != nil {
		return nil, err
	}

	// Fetch the updated group
	return gr.GetGroupByID(groupID, false)
}

// DeleteGroup deletes a group (cascade will delete members)
func (gr *groupRepository) DeleteGroup(groupID uuid.UUID) error {
	return gr.db.Where("id = ?", groupID).Delete(&models.ClassGroup{}).Error
}

// AddGroupMember adds a member to a group
func (gr *groupRepository) AddGroupMember(member *models.GroupMember) error {
	return gr.db.Omit("Metadata").Create(member).Error
}

// GetGroupMember retrieves a specific active group member; a deactivated row
// confers no role, like CheckGroupRole on the Layer 2 side.
func (gr *groupRepository) GetGroupMember(groupID uuid.UUID, userID string) (*models.GroupMember, error) {
	var member models.GroupMember
	err := gr.db.Where("group_id = ? AND user_id = ? AND is_active = ?", groupID, userID, true).First(&member).Error
	if err != nil {
		return nil, err
	}
	return &member, nil
}

// GetGroupMembers returns all members of a group
func (gr *groupRepository) GetGroupMembers(groupID uuid.UUID) (*[]models.GroupMember, error) {
	var members []models.GroupMember
	err := gr.db.Where("group_id = ? AND is_active = ?", groupID, true).Find(&members).Error
	if err != nil {
		return nil, err
	}
	return &members, nil
}

// RemoveGroupMember removes a member from a group (soft delete by setting is_active = false)
func (gr *groupRepository) RemoveGroupMember(groupID uuid.UUID, userID string) error {
	return gr.db.Model(&models.GroupMember{}).
		Where("group_id = ? AND user_id = ?", groupID, userID).
		Update("is_active", false).Error
}

// UpdateGroupMemberRole updates a member's role in a group
func (gr *groupRepository) UpdateGroupMemberRole(groupID uuid.UUID, userID string, role models.GroupMemberRole) error {
	result := gr.db.Model(&models.GroupMember{}).
		Where("group_id = ? AND user_id = ?", groupID, userID).
		Update("role", role)

	if result.Error != nil {
		return result.Error
	}

	if result.RowsAffected == 0 {
		return fmt.Errorf("group member not found")
	}

	return nil
}
