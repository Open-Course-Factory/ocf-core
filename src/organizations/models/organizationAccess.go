package models

import (
	"slices"

	access "soli/formations/src/auth/access"
	"soli/formations/src/auth/access/rules"
	sqldb "soli/formations/src/db"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// OrganizationReaders is who reads an organization: one with a live
// membership row there, whatever their role. An owner without a row does not
// read it, as under the membership read scope.
var OrganizationReaders = rules.OrgRoleAtLeast("ID", access.RoleMember)

// OrganizationManagers is who edits an organization: CanUserManageOrganization
// asks it too.
var OrganizationManagers = managersOf("ID")

// OrganizationOwners is who deletes an organization and sets how long its data
// is kept.
var OrganizationOwners = ownersOf("ID")

// OrganizationMemberReaders is MemberRowsReadableBy as a rule: who reads which
// member rows, for the generic reads, the Members include and GET
// /organizations/:id/members. That route also hides plainly deactivated rows
// (organizationRepository.GetOrganizationMembers), a display filter on top of
// this rule.
var OrganizationMemberReaders access.Rule = memberRowReaders{}

// OrganizationMemberWriters is who adds, changes and removes an organization's
// member rows: its managers, as managersOf. The member hooks then apply the
// role cap, the rank rule and the owner protection.
var OrganizationMemberWriters = managersOf("OrganizationID")

// managersOf: an active manager or owner of the live organization field names,
// or its owner_user_id, who manages it without a membership row (as
// CanUserManageOrganization always did; CheckOrgRole, on the custom routes,
// still asks for the row).
func managersOf(field string) access.Rule {
	return rules.AnyOf(rules.OrgRoleAtLeast(field, access.RoleManager), rules.OrganizationOwnedBy(field))
}

// ownersOf: an active owner of the live organization field names, or its
// owner_user_id, as in managersOf.
func ownersOf(field string) access.Rule {
	return rules.AnyOf(rules.OrgRoleAtLeast(field, access.RoleOwner), rules.OrganizationOwnedBy(field))
}

type memberRowReaders struct{}

func (memberRowReaders) AdmitsMembers() bool { return true }

func (memberRowReaders) AdmitsAnonymous() bool { return false }

func (memberRowReaders) Describe() access.AccessRule {
	return access.AccessRule{Type: access.OrgRole, Description: "every row for the organization's managers, former members included; " +
		"the current members for its teachers; their own row and the current staff (teacher and above) for its learners"}
}

func (memberRowReaders) Scope(q *gorm.DB, caller access.Caller) *gorm.DB {
	if caller.UserID == "" {
		return q.Where("1 = 0")
	}
	condition, args := MemberRowsReadableBy(q.Session(&gorm.Session{NewDB: true}), caller.UserID, "organization_members")
	return q.Where(condition, args...)
}

func (r memberRowReaders) Allows(caller access.Caller, rows []any) ([]bool, error) {
	return r.AllowsIn(sqldb.DB, caller, rows)
}

func (r memberRowReaders) AllowsIn(db *gorm.DB, caller access.Caller, rows []any) ([]bool, error) {
	allowed := make([]bool, len(rows))
	ids := make([]uuid.UUID, 0, len(rows))
	for _, row := range rows {
		if member, ok := row.(*OrganizationMember); ok {
			ids = append(ids, member.ID)
		}
	}
	if caller.UserID == "" || len(ids) == 0 {
		return allowed, nil
	}
	var admitted []uuid.UUID
	query := db.Model(&OrganizationMember{}).Where("organization_members.id IN ?", ids)
	if err := r.Scope(query, caller).Pluck("organization_members.id", &admitted).Error; err != nil {
		return nil, err
	}
	for i, row := range rows {
		member, ok := row.(*OrganizationMember)
		allowed[i] = ok && slices.Contains(admitted, member.ID)
	}
	return allowed, nil
}
