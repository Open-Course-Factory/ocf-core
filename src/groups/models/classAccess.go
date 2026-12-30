package models

import (
	"slices"

	access "soli/formations/src/auth/access"
	sqldb "soli/formations/src/db"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// ClassReaders is who reads a class: one on its roster, whatever their role
// (learners see their classmates), a manager of its organization, or, for a
// group inside a class, a manager of that class (SubClassOfClassManagedBy).
var ClassReaders = classRule{
	classes:     readableClasses,
	description: "someone on the class's roster, a manager of its organization, or a manager of the class it sits in",
	guarded:     classGroupRows,
}

// ClassManagers is who edits, archives and restores a class: ManagedByScope,
// the one home of "manages this class". It says nothing of the archive, so
// an archived class can be restored.
var ClassManagers = classRule{
	classes:     classesManagedBy,
	description: "the class's creator, a manager on its roster, or a manager of its organization",
	guarded:     classGroupRows,
}

// ClassDeleters is who deletes a class: its creator while the class keeps an
// organization that lives (access.CreatorAuthorityCondition), or a manager of
// its organization. A co-trainer runs the class and may archive it, but
// deleting it is not their call (decided 2026-10-08).
var ClassDeleters = classRule{
	classes:     deletableClasses,
	description: "the class's creator or a manager of its organization",
	guarded:     classGroupRows,
}

// RosterReaders is who reads a roster row: whoever reads its class, and its
// roster once the class is deleted (rosterReadableClasses).
var RosterReaders = classRule{
	classes:     rosterReadableClasses,
	description: ClassReaders.description,
	guarded:     rosterRows,
}

// RosterWriters is who adds, re-ranks and removes a roster row: whoever
// manages its class. The role cap and the creator's fixed role stay hooks.
var RosterWriters = ClassManagers.guarding(rosterRows)

// classRule admits the rows whose class is among those classes, a subquery
// of class_groups ids, returns for the caller. The read scope and the loaded
// rows ask the same subquery, so the two forms of the rule cannot disagree.
type classRule struct {
	classes     func(db *gorm.DB, userID string) *gorm.DB
	description string
	guarded     classRows
}

// classRows is a table whose rows belong to a class: the column holding the
// class's id, and the class of a loaded row (false for another type).
type classRows struct {
	classColumn string
	classOf     func(row any) (uuid.UUID, bool)
}

var classGroupRows = classRows{"class_groups.id", func(row any) (uuid.UUID, bool) {
	class, ok := row.(*ClassGroup)
	if !ok {
		return uuid.Nil, false
	}
	return class.ID, true
}}

var rosterRows = classRows{"group_members.group_id", func(row any) (uuid.UUID, bool) {
	member, ok := row.(*GroupMember)
	if !ok {
		return uuid.Nil, false
	}
	return member.GroupID, true
}}

func (r classRule) guarding(rows classRows) classRule {
	r.guarded = rows
	return r
}

func (classRule) AdmitsMembers() bool { return true }

func (classRule) AdmitsAnonymous() bool { return false }

func (r classRule) Describe() access.AccessRule {
	return access.AccessRule{Type: access.GroupRole, Description: r.description}
}

func (r classRule) Scope(q *gorm.DB, caller access.Caller) *gorm.DB {
	if caller.UserID == "" {
		return q.Where("1 = 0")
	}
	return q.Where(r.guarded.classColumn+" IN (?)", r.classes(q.Session(&gorm.Session{NewDB: true}), caller.UserID))
}

func (r classRule) Allows(caller access.Caller, rows []any) ([]bool, error) {
	return r.AllowsIn(sqldb.DB, caller, rows)
}

// AllowsIn asks the subquery once for the whole page.
func (r classRule) AllowsIn(db *gorm.DB, caller access.Caller, rows []any) ([]bool, error) {
	allowed := make([]bool, len(rows))
	ids := make([]uuid.UUID, 0, len(rows))
	for _, row := range rows {
		if id, ok := r.guarded.classOf(row); ok {
			ids = append(ids, id)
		}
	}
	if caller.UserID == "" || len(ids) == 0 {
		return allowed, nil
	}
	var admitted []uuid.UUID
	if err := r.classes(db, caller.UserID).Where("class_groups.id IN ?", ids).Pluck("class_groups.id", &admitted).Error; err != nil {
		return nil, err
	}
	for i, row := range rows {
		id, ok := r.guarded.classOf(row)
		allowed[i] = ok && slices.Contains(admitted, id)
	}
	return allowed, nil
}

// readableClasses is rosterReadableClasses without the deleted classes.
func readableClasses(db *gorm.DB, userID string) *gorm.DB {
	return rosterReadableClasses(db, userID).Where("class_groups.deleted_at IS NULL")
}

// rosterReadableClasses: its roster test is managedBy's without the role, and
// without the live organization managedBy asks of authority: a learner of a
// class of a deleted organization still reads it, as before Access. The roster
// test also holds once the class is deleted, so its members keep listing their
// rows of it, as under the membership read scope; the other tests do not.
func rosterReadableClasses(db *gorm.DB, userID string) *gorm.DB {
	subClass, subClassArgs := SubClassOfClassManagedBy(db, userID, "class_groups")
	return db.Unscoped().Model(&ClassGroup{}).Select("class_groups.id").Where(
		`(EXISTS (
			SELECT 1 FROM group_members roster
			WHERE roster.group_id = class_groups.id
			  AND roster.user_id = ?
			  AND roster.is_active = ?
			  AND roster.deleted_at IS NULL)
		OR (class_groups.deleted_at IS NULL AND (
			class_groups.organization_id IN (?)
			OR `+subClass+`)))`,
		append([]any{userID, true, access.OrganizationsWhereRoleAtLeast(db, userID, access.RoleManager)}, subClassArgs...)...,
	)
}

// deletableClasses is managedBy without its roster managers: keep the two
// creator and organization tests alike.
func deletableClasses(db *gorm.DB, userID string) *gorm.DB {
	return db.Model(&ClassGroup{}).Select("class_groups.id").Where(
		"((class_groups.owner_user_id = ? AND "+access.CreatorAuthorityCondition+") OR class_groups.organization_id IN (?))",
		userID, access.OrganizationsWhereRoleAtLeast(db, userID, access.RoleManager),
	)
}
