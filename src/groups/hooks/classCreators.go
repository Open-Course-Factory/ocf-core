package groupHooks

import (
	access "soli/formations/src/auth/access"
	sqldb "soli/formations/src/db"
	entityErrors "soli/formations/src/entityManagement/errors"
	"soli/formations/src/groups/models"
	paymentServices "soli/formations/src/payment/services"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// ClassCreators is who creates a class: one who may run classrooms in the
// organization it names (EffectivePlanService.CanRunClassrooms: a teacher or
// above there, whose plan in that organization includes classes). Its refusal
// says which of these is missing. A group inside a class also needs its
// creator to manage that class: this rule judges the new row only, so
// GroupNestingValidationHook asks it of the parent.
var ClassCreators access.Rule = classroomRunners{}

type classroomRunners struct{}

func (classroomRunners) AdmitsMembers() bool { return true }

func (classroomRunners) AdmitsAnonymous() bool { return false }

func (classroomRunners) Describe() access.AccessRule {
	return access.AccessRule{Type: access.OrgRole, Field: "OrganizationID", MinRole: access.RoleMinimumForClassrooms,
		Description: access.RoleMinimumForClassrooms + " or above in the class's organization, with a plan there that includes classes"}
}

// Scope admits nothing: the rule guards creates, which no read asks.
func (classroomRunners) Scope(q *gorm.DB, _ access.Caller) *gorm.DB { return q.Where("1 = 0") }

func (r classroomRunners) Allows(caller access.Caller, rows []any) ([]bool, error) {
	return r.AllowsIn(sqldb.DB, caller, rows)
}

func (classroomRunners) AllowsIn(db *gorm.DB, caller access.Caller, rows []any) ([]bool, error) {
	allowed := make([]bool, len(rows))
	for i, row := range rows {
		orgID, ok := classOrganization(row)
		allowed[i] = ok && caller.UserID != "" && paymentServices.NewEffectivePlanService(db).CanRunClassrooms(caller.UserID, &orgID).Allowed
	}
	return allowed, nil
}

// RefusalFor keeps the sentences the class creation form shows. A class of
// no organization gets the generic refusal, which names the rule.
func (classroomRunners) RefusalFor(caller access.Caller, row any) error {
	orgID, ok := classOrganization(row)
	if !ok {
		return nil
	}
	return classroomRefusal(paymentServices.NewEffectivePlanService(sqldb.DB).CanRunClassrooms(caller.UserID, &orgID))
}

// classOrganization is the organization a new class names. A class of none is
// refused: CanRunClassrooms would read a nil organization as the caller's own
// plan, the rule for buying seats.
func classOrganization(row any) (uuid.UUID, bool) {
	class, ok := row.(*models.ClassGroup)
	if !ok || class.OrganizationID == nil || *class.OrganizationID == uuid.Nil {
		return uuid.Nil, false
	}
	return *class.OrganizationID, true
}

// classroomRefusal words a CanRunClassrooms refusal, nil when it allows. It
// translates the verdict's code into a sentence; it does not re-derive the
// verdict, whose membership, rank and plan checks drifted into five
// disagreeing versions before CanRunClassrooms owned them.
func classroomRefusal(verdict paymentServices.ClassroomEntitlement) error {
	if verdict.Allowed {
		return nil
	}
	switch verdict.Reason {
	case paymentServices.ClassroomDeniedNotOrgMember:
		return entityErrors.NewForbiddenError("you are not a member of this organization")
	case paymentServices.ClassroomDeniedInsufficientOrgRole:
		return entityErrors.NewForbiddenError("only organization teachers and managers can create groups in this organization")
	case paymentServices.ClassroomDeniedPersonalOrg:
		return entityErrors.NewConflictError("a personal organization cannot hold groups — convert it to a team organization first")
	case paymentServices.ClassroomDeniedNoPlan:
		return entityErrors.NewForbiddenError("no active subscription plan allows managing groups")
	default:
		return entityErrors.NewForbiddenError("your subscription plan does not allow managing groups")
	}
}
