package dto

import (
	access "soli/formations/src/auth/access"
	"soli/formations/src/groups/models"
	"time"

	"github.com/google/uuid"
)

// CreateGroupInput - DTO for creating a new group
type CreateGroupInput struct {
	Name               string         `json:"name" mapstructure:"name" binding:"required,min=2,max=255"`
	DisplayName        string         `json:"display_name" mapstructure:"display_name" binding:"required,min=2,max=255"`
	Description        string         `json:"description,omitempty" mapstructure:"description"`
	OrganizationID     uuid.UUID      `json:"organization_id" mapstructure:"organization_id" binding:"required"` // Link to organization (MANDATORY)
	ParentGroupID      *uuid.UUID     `json:"parent_group_id,omitempty" mapstructure:"parent_group_id"`          // Link to parent group for nesting
	SubscriptionPlanID *uuid.UUID     `json:"subscription_plan_id,omitempty" mapstructure:"subscription_plan_id"`
	MaxMembers         int            `json:"max_members" mapstructure:"max_members" binding:"omitempty,gte=0"` // 0 = unlimited
	ExpiresAt          *time.Time     `json:"expires_at,omitempty" mapstructure:"expires_at"`
	Metadata           map[string]any `json:"metadata,omitempty" mapstructure:"metadata"`
}

// EditGroupInput - DTO for editing a group (partial updates)
type EditGroupInput struct {
	DisplayName        *string         `json:"display_name,omitempty" mapstructure:"display_name" binding:"omitempty,min=2,max=255"`
	Description        *string         `json:"description,omitempty" mapstructure:"description"`
	OrganizationID     *uuid.UUID      `json:"organization_id,omitempty" mapstructure:"organization_id"` // Link to organization
	ParentGroupID      *uuid.UUID      `json:"parent_group_id,omitempty" mapstructure:"parent_group_id"` // Link to parent group for nesting
	SubscriptionPlanID *uuid.UUID      `json:"subscription_plan_id,omitempty" mapstructure:"subscription_plan_id"`
	MaxMembers         *int            `json:"max_members,omitempty" mapstructure:"max_members" binding:"omitempty,gte=0"`
	ExpiresAt          *time.Time      `json:"expires_at,omitempty" mapstructure:"expires_at"`
	Metadata           *map[string]any `json:"metadata,omitempty" mapstructure:"metadata"`
	CourseDays         *[]string       `json:"course_days,omitempty" mapstructure:"course_days"`
	// An empty string clears it.
	ConventionReference *string `json:"convention_reference,omitempty" mapstructure:"convention_reference"`
}

// GroupOutput - DTO for group responses
type GroupOutput struct {
	ID                 uuid.UUID      `json:"id"`
	Name               string         `json:"name"`
	DisplayName        string         `json:"display_name"`
	Description        string         `json:"description,omitempty"`
	OwnerUserID        string         `json:"owner_user_id"`
	OrganizationID     *uuid.UUID     `json:"organization_id,omitempty"` // Link to organization
	ParentGroupID      *uuid.UUID     `json:"parent_group_id,omitempty"` // Link to parent group for nesting
	SubscriptionPlanID *uuid.UUID     `json:"subscription_plan_id,omitempty"`
	MaxMembers         int            `json:"max_members"`
	MemberCount        int            `json:"member_count"`
	ExpiresAt          *time.Time     `json:"expires_at,omitempty"`
	CasdoorGroupName   *string        `json:"casdoor_group_name,omitempty"`
	ArchivedAt         *time.Time     `json:"archived_at,omitempty"`
	// IsActive is DERIVED from ArchivedAt (archived_at == nil). Transitional:
	// it keeps the deployed front working until ocf-front #330 reads archived_at,
	// after which it goes.
	IsActive           bool           `json:"is_active"`
	IsExpired          bool           `json:"is_expired"`
	IsFull             bool           `json:"is_full"`
	Metadata           map[string]any `json:"metadata,omitempty"`
	CourseDays         []string       `json:"course_days"`
	ConventionReference string `json:"convention_reference,omitempty"`
	CreatedAt          time.Time      `json:"created_at"`
	UpdatedAt          time.Time      `json:"updated_at"`

	// Optional relations (loaded with ?includes=members,SubGroups,ParentGroup)
	Members     *[]GroupMemberOutput `json:"members,omitempty"`
	SubGroups   *[]GroupOutput       `json:"sub_groups,omitempty"`   // Child groups (loaded with ?includes=SubGroups)
	ParentGroup *GroupOutput         `json:"parent_group,omitempty"` // Parent group (loaded with ?includes=ParentGroup)

	// What the caller may do with the class, from its declared rules: filled
	// by the generic reads and GET /organizations/:id/groups, false in the
	// nested sub_groups and parent_group.
	access.WithPermissions
}

// GroupListOutput - Simplified output for list views
type GroupListOutput struct {
	ID          uuid.UUID  `json:"id"`
	Name        string     `json:"name"`
	DisplayName string     `json:"display_name"`
	OwnerUserID string     `json:"owner_user_id"`
	MemberCount int        `json:"member_count"`
	MaxMembers  int        `json:"max_members"`
	ArchivedAt  *time.Time `json:"archived_at,omitempty"`
	// IsActive is derived from ArchivedAt; see GroupOutput.IsActive.
	IsActive    bool       `json:"is_active"`
	IsExpired   bool       `json:"is_expired"`
	ExpiresAt   *time.Time `json:"expires_at,omitempty"`
	CreatedAt   time.Time  `json:"created_at"`
}

// ArchivePreviewOutput is what a teacher sees before archiving a class: who is
// on the roster and whether each of them continues elsewhere in the
// organization, so the "and then?" of every learner is visible up front.
type ArchivePreviewOutput struct {
	// RetentionDays is how long a departed member's data is kept before erasure:
	// the class's organization's figure, or the platform default for a personal class.
	RetentionDays int                    `json:"retention_days"`
	Members       []ArchivePreviewMember `json:"members"`
}

// ArchivePreviewMember is one roster line of the preview.
type ArchivePreviewMember struct {
	UserID      string `json:"user_id"`
	Email       string `json:"email"`
	DisplayName string `json:"display_name"`
	Role        string `json:"role"`
	// OtherActiveClassesInOrg counts the member's OTHER non-archived classes in
	// the same organization: 0 means archiving this class leaves them in none.
	OtherActiveClassesInOrg int `json:"other_active_classes_in_org"`
	// OrgMemberState is the member's standing in the class's organization:
	// "active", "offboarded" (left through offboarding, data awaiting erasure),
	// "removed" (membership row stood down), or "none" (no row, or the class
	// has no organization).
	OrgMemberState string `json:"org_member_state"`
}

// CreateGroupMemberInput - DTO for creating a single group member (generic POST).
// The member is named by user_email, or by user_id when they already belong
// to the class's organization or, for a group, to its class (#722). When both
// are sent, the email decides.
type CreateGroupMemberInput struct {
	GroupID   uuid.UUID              `json:"group_id" mapstructure:"group_id" binding:"required"`
	UserID    string                 `json:"user_id,omitempty" mapstructure:"user_id"`
	UserEmail string                 `json:"user_email,omitempty" mapstructure:"user_email"`
	Role      models.GroupMemberRole `json:"role" mapstructure:"role" binding:"omitempty,oneof=member manager owner"`
	InvitedBy string                 `json:"invited_by,omitempty" mapstructure:"invited_by"`
}

// AddGroupMembersInput - DTO for adding members to a group
type AddGroupMembersInput struct {
	UserIDs []string               `json:"user_ids" binding:"required,min=1"`
	Role    models.GroupMemberRole `json:"role" binding:"omitempty,oneof=member manager owner"`
}

// UpdateGroupMemberRoleInput - DTO for updating a member's role
type UpdateGroupMemberRoleInput struct {
	Role models.GroupMemberRole `json:"role" binding:"required,oneof=member manager owner"`
}

// UserSummary contains basic user information (avoids import cycle with auth/dto)
type UserSummary struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	DisplayName string `json:"display_name"`
	Email       string `json:"email"`
	Username    string `json:"username,omitempty"`
}

// GroupMemberOutput - DTO for group member responses
type GroupMemberOutput struct {
	ID        uuid.UUID              `json:"id"`
	GroupID   uuid.UUID              `json:"group_id"`
	UserID    string                 `json:"user_id"`
	Role      models.GroupMemberRole `json:"role"`
	InvitedBy string                 `json:"invited_by,omitempty"`
	JoinedAt  time.Time              `json:"joined_at"`
	IsActive  bool                   `json:"is_active"`
	Metadata  map[string]any         `json:"metadata,omitempty"`
	CreatedAt time.Time              `json:"created_at"`
	UpdatedAt time.Time              `json:"updated_at"`

	// Optional user details (fetched from Casdoor)
	User *UserSummary `json:"user,omitempty"`
}

// Conversion functions

// GroupModelToGroupOutput converts a Group model to GroupOutput
func GroupModelToGroupOutput(group *models.ClassGroup) *GroupOutput {
	// CachedMemberCount is automatically populated by the BeforeFind hook
	// It contains the count from a SQL subquery when Members are not preloaded
	output := &GroupOutput{
		ID:                 group.ID,
		Name:               group.Name,
		DisplayName:        group.DisplayName,
		Description:        group.Description,
		OwnerUserID:        group.OwnerUserID,
		OrganizationID:     group.OrganizationID,
		ParentGroupID:      group.ParentGroupID,
		SubscriptionPlanID: group.SubscriptionPlanID,
		MaxMembers:         group.MaxMembers,
		MemberCount:        group.GetMemberCount(),
		ExpiresAt:          group.ExpiresAt,
		CasdoorGroupName:   group.CasdoorGroupName,
		ArchivedAt:         group.ArchivedAt,
		IsActive:           !group.IsArchived(),
		IsExpired:          group.IsExpired(),
		IsFull:             group.IsFull(),
		Metadata:           group.Metadata,
		CourseDays:         append([]string{}, group.CourseDays...), // an empty list in JSON, not null
		ConventionReference: group.ConventionReference,
		CreatedAt:          group.CreatedAt,
		UpdatedAt:          group.UpdatedAt,
	}

	// Include members if loaded
	if len(group.Members) > 0 {
		members := make([]GroupMemberOutput, len(group.Members))
		for i, member := range group.Members {
			members[i] = *GroupMemberModelToGroupMemberOutput(&member)
		}
		output.Members = &members
	}

	// Include sub-groups if loaded
	if len(group.SubGroups) > 0 {
		subGroups := make([]GroupOutput, len(group.SubGroups))
		for i, subGroup := range group.SubGroups {
			subGroups[i] = *GroupModelToGroupOutput(&subGroup)
		}
		output.SubGroups = &subGroups
	}

	// Include parent group if loaded
	if group.ParentGroup != nil {
		output.ParentGroup = GroupModelToGroupOutput(group.ParentGroup)
	}

	return output
}

// GroupModelToGroupListOutput converts a Group model to simplified list output
func GroupModelToGroupListOutput(group *models.ClassGroup) *GroupListOutput {
	return &GroupListOutput{
		ID:          group.ID,
		Name:        group.Name,
		DisplayName: group.DisplayName,
		OwnerUserID: group.OwnerUserID,
		MemberCount: group.GetMemberCount(),
		MaxMembers:  group.MaxMembers,
		ArchivedAt:  group.ArchivedAt,
		IsActive:    !group.IsArchived(),
		IsExpired:   group.IsExpired(),
		ExpiresAt:   group.ExpiresAt,
		CreatedAt:   group.CreatedAt,
	}
}

// GroupMemberModelToGroupMemberOutput converts a GroupMember model to GroupMemberOutput
func GroupMemberModelToGroupMemberOutput(member *models.GroupMember) *GroupMemberOutput {
	return &GroupMemberOutput{
		ID:        member.ID,
		GroupID:   member.GroupID,
		UserID:    member.UserID,
		Role:      member.Role,
		InvitedBy: member.InvitedBy,
		JoinedAt:  member.JoinedAt,
		IsActive:  member.IsActive,
		Metadata:  member.Metadata,
		CreatedAt: member.CreatedAt,
		UpdatedAt: member.UpdatedAt,
	}
}
