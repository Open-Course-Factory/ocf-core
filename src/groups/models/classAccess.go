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
var ClassReaders access.Rule = classRule{
	classes:     readableClasses,
	description: "someone on the class's roster, a manager of its organization, or a manager of the class it sits in",
}

// ClassManagers is who edits, archives and restores a class: ManagedByScope,
// the one home of "manages this class". It says nothing of the archive, so
// an archived class can be restored.
var ClassManagers access.Rule = classRule{
	classes:     classesManagedBy,
	description: "the class's creator, a manager on its roster, or a manager of its organization",
}

// ClassDeleters is who deletes a class: its creator while the class keeps an
// organization that lives (access.CreatorAuthorityCondition), or a manager of
// its organization. A co-trainer runs the class and may archive it, but
// deleting it is not their call (decided 2026-10-08).
var ClassDeleters access.Rule = classRule{
	classes:     deletableClasses,
	description: "the class's creator or a manager of its organization",
}

// classRule admits the classes that classes, a subquery of class_groups ids,
// returns for the caller. The read scope and the loaded rows ask the same
// subquery, so the two forms of the rule cannot disagree.
type classRule struct {
	classes     func(db *gorm.DB, userID string) *gorm.DB
	description string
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
	return q.Where("class_groups.id IN (?)", r.classes(q.Session(&gorm.Session{NewDB: true}), caller.UserID))
}

func (r classRule) Allows(caller access.Caller, rows []any) ([]bool, error) {
	return r.AllowsIn(sqldb.DB, caller, rows)
}

// AllowsIn asks the subquery once for the whole page.
func (r classRule) AllowsIn(db *gorm.DB, caller access.Caller, rows []any) ([]bool, error) {
	allowed := make([]bool, len(rows))
	ids := make([]uuid.UUID, 0, len(rows))
	for _, row := range rows {
		if class, ok := row.(*ClassGroup); ok {
			ids = append(ids, class.ID)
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
		class, ok := row.(*ClassGroup)
		allowed[i] = ok && slices.Contains(admitted, class.ID)
	}
	return allowed, nil
}

// readableClasses: its roster test is managedBy's without the role, and
// without the live organization managedBy asks of authority: a learner of a
// class of a deleted organization still reads it, as before Access.
func readableClasses(db *gorm.DB, userID string) *gorm.DB {
	subClass, subClassArgs := SubClassOfClassManagedBy(db, userID, "class_groups")
	return db.Model(&ClassGroup{}).Select("class_groups.id").Where(
		`(EXISTS (
			SELECT 1 FROM group_members roster
			WHERE roster.group_id = class_groups.id
			  AND roster.user_id = ?
			  AND roster.is_active = ?
			  AND roster.deleted_at IS NULL)
		OR class_groups.organization_id IN (?)
		OR `+subClass+`)`,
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
