package models

import (
	"errors"
	"fmt"

	access "soli/formations/src/auth/access"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// ErrClassArchived is the single refusal reason shared by every path that an
// archived class must refuse: enrolling a member, assigning a scenario,
// starting it for the class. Controllers map it to 409 Conflict.
var ErrClassArchived = errors.New("this class has been archived and can no longer be changed")

// ManagerRoles are the group_members roles that carry authority over a class-group.
// Exported so every surface asking "is this caller a manager+ of that group?" spells
// the role set the same way instead of re-listing the constants.
var ManagerRoles = []GroupMemberRole{
	GroupMemberRoleOwner,
	GroupMemberRoleManager,
}

// LearnerRoles is the SINGLE definition of which membership roles make someone
// an apprenant (issue #480), and the complement of ManagerRoles above.
//
// Teaching staff are on the roster like everyone else — the creator is
// auto-enrolled with the owner role by GroupOwnerSetupHook — so "active member"
// is NOT the population any learner-facing figure is about: how many apprenants
// a class has, how many of them are connected or idle, and who a teacher
// invigilates all filter on this list instead.
//
// The pair lives in one file on purpose: adding a role means deciding, right
// here, which side of the apprenant / staff line it falls on. A role that is on
// neither list disappears from both views.
var LearnerRoles = []GroupMemberRole{
	GroupMemberRoleMember,
}

// OrgLearnerRoles is LearnerRoles at organization level (organization_members
// roles): a plain member only. Teacher, manager and owner are staff, as owner
// and manager are in a class; kept here so both lines are drawn side by side.
var OrgLearnerRoles = []string{access.RoleMember}

// LearnerRoleScope narrows a query that already reads group_members under
// `alias` to learner-role memberships, so no call site spells the role list out.
// Raw-SQL callers, which no Scope can reach, bind LearnerRoles to their own
// `role IN ?` instead.
func LearnerRoleScope(alias string) func(*gorm.DB) *gorm.DB {
	return func(tx *gorm.DB) *gorm.DB {
		return tx.Where(alias+".role IN ?", LearnerRoles)
	}
}

// ManagedByScope is the single home of the "callerUserID manages this class-group"
// predicate as a composable WHERE clause on class_groups: the caller either OWNS
// the group (ClassGroup.OwnerUserID) or holds an ACTIVE manager/owner
// membership row, both only while the class has no organization or a live one
// (access.CreatorAuthorityCondition). A plain member never manages.
//
// The scope deliberately says nothing about whether the group itself is
// archived, so the two questions stay separable:
//
//   - AUTHORITY ("may this caller act on the group?") ANDs it with
//     entityManagementModels.NotArchived("class_groups") — an archived class
//     grants nothing.
//   - LISTING ("which classes are mine?") uses it bare, so a teacher still sees
//     the classes they archived, flagged rather than vanished.
//
// Mirrors the SSOT pattern of terminalTrainer/models' OccupiesSlotScope and
// RunningDisplayScope: the rule is expressed once, callers compose the rest.
// Columns are qualified with the `class_groups.` prefix so the scope survives
// JOINs against tables sharing these column names, and the whole condition is
// parenthesised so an OR can never leak past an AND added by the caller.
//
// Usage:
//
//	db.Model(&models.ClassGroup{}).Scopes(models.ManagedByScope(userID)).Find(&groups)
//	db.Model(&models.ClassGroup{}).Scopes(models.ManagedByScope(userID)).
//	    Scopes(entityManagementModels.NotArchived("class_groups")).Pluck("id", &ids)
func ManagedByScope(callerUserID string) func(*gorm.DB) *gorm.DB {
	return managedBy(callerUserID)
}

// managedBy is ManagedByScope for user: a bound user id, or a column
// (gorm.Expr) to ask it of the user of every row of an outer query.
func managedBy(callerUserID any) func(*gorm.DB) *gorm.DB {
	return func(tx *gorm.DB) *gorm.DB {
		return tx.Where(
			`(((class_groups.owner_user_id = ? OR EXISTS (
				SELECT 1 FROM group_members gm
				WHERE gm.group_id = class_groups.id
				  AND gm.user_id = ?
				  AND gm.is_active = ?
				  AND gm.deleted_at IS NULL
				  AND gm.role IN ?)) AND `+access.CreatorAuthorityCondition+`) OR EXISTS (
				SELECT 1 FROM organization_members om
				JOIN organizations o ON o.id = om.organization_id AND o.deleted_at IS NULL
				WHERE om.organization_id = class_groups.organization_id
				  AND om.user_id = ?
				  AND om.is_active = ?
				  AND om.deleted_at IS NULL
				  AND om.role IN ?))`,
			callerUserID, callerUserID, true, ManagerRoles,
			// An organization's managers manage every class of it
			// (access.GormMembershipChecker.ManagesGroupViaOrg).
			callerUserID, true, access.RolesAtLeast(access.RoleManager),
		)
	}
}

// CanTeachInOrg reports whether the user runs classes in the organization:
// they hold at least the classroom rank there (access.RoleMinimumForClassrooms),
// or they manage one of its classes (TeachesInOrganization, the SQL every
// caller shares). The one definition of "staff here", for scenario authoring
// and running and for the own-plan rung of a team organization's plan.
func CanTeachInOrg(db *gorm.DB, orgID uuid.UUID, userID string) (bool, error) {
	teaches, args := TeachesInOrganization(db, userID, "organizations.id")
	var organizations int64
	if err := db.Table("organizations").Where("organizations.id = ?", orgID).Where(teaches, args...).Count(&organizations).Error; err != nil {
		return false, fmt.Errorf("check teaching in org: %w", err)
	}
	return organizations > 0, nil
}

// TeachesInOrganization is CanTeachInOrg as SQL, for the organization whose id
// is in orgColumn: userID holds the classroom rank there
// (access.RoleMinimumForClassrooms) or manages one of its classes.
func TeachesInOrganization(db *gorm.DB, userID, orgColumn string) (string, []any) {
	return "(" + orgColumn + " IN (?) OR EXISTS (?))", []any{
		access.OrganizationsWhereRoleAtLeast(db, userID, access.RoleMinimumForClassrooms),
		classOfOrganizationManagedBy(db, userID, orgColumn),
	}
}

// MemberRowTeaches is TeachesInOrganization asked of each organization_members
// row under table: the row's role is the classroom rank or above, or its user
// manages a class of its organization.
func MemberRowTeaches(db *gorm.DB, table string) (string, []any) {
	return "(" + table + ".role IN ? OR EXISTS (?))", []any{
		access.RolesAtLeast(access.RoleMinimumForClassrooms),
		classOfOrganizationManagedBy(db, gorm.Expr(table+".user_id"), table+".organization_id"),
	}
}

func classOfOrganizationManagedBy(db *gorm.DB, user any, orgColumn string) *gorm.DB {
	return db.Model(&ClassGroup{}).Select("1").Where("class_groups.organization_id = " + orgColumn).Scopes(managedBy(user))
}

// SubClassOfClassManagedBy admits a sub-class to whoever manages its parent
// class, as ManagedByScope decides it. A group holds no groups
// (services.ValidateParentClass), so the parent is a sub-class's only
// ancestor. The class's own members gain nothing: managing needs a manager
// role. MembershipConfig.ReadableAlso of ClassGroup.
func SubClassOfClassManagedBy(db *gorm.DB, userID, table string) (string, []any) {
	return table + ".parent_group_id IN (?)", []any{classesManagedBy(db, userID)}
}

// MemberOfSubClassOfClassManagedBy admits the roster rows of such a
// sub-class. MembershipConfig.ReadableAlso of GroupMember.
func MemberOfSubClassOfClassManagedBy(db *gorm.DB, userID, table string) (string, []any) {
	subClasses := db.Model(&ClassGroup{}).Select("id").Where("parent_group_id IN (?)", classesManagedBy(db, userID))
	return table + ".group_id IN (?)", []any{subClasses}
}

func classesManagedBy(db *gorm.DB, userID string) *gorm.DB {
	return db.Model(&ClassGroup{}).Select("class_groups.id").Scopes(ManagedByScope(userID))
}

// OrgLearnerRoleScope is LearnerRoleScope for a query reading
// organization_members under `alias`.
func OrgLearnerRoleScope(alias string) func(*gorm.DB) *gorm.DB {
	return func(tx *gorm.DB) *gorm.DB {
		return tx.Where(alias+".role IN ?", OrgLearnerRoles)
	}
}
