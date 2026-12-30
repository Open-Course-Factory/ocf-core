package organizationHooks

import (
	access "soli/formations/src/auth/access"
	sqldb "soli/formations/src/db"
	entityErrors "soli/formations/src/entityManagement/errors"
	"soli/formations/src/organizations/models"
	paymentServices "soli/formations/src/payment/services"

	"gorm.io/gorm"
)

// OrganizationCreators is who creates a team organization: one whose own plan
// includes classes.
//
// Trial exists to try terminals and Solo to use them alone; Formateur is the tier
// that buys the capacity to run classes, and an organization is the container
// classes live in, so a learner on Trial must not stand up an organization no plan
// of theirs would ever let them use (#476).
//
// The verdict is not re-derived here. CanRunClassrooms owns it, asked with a nil
// organization, as the personal-to-team conversion (#458) and the can_create_group
// flag (#453) ask it: "does a plan this user holds themselves grant classrooms".
// Their own plan is the only one that will apply inside the new organization, so
// a plan inherited from a school does not count (#721).
//
// A personal workspace is not a classroom container: creating one is not a
// teaching capability, and signup's personal organization is what a user with no
// plan is entitled to. Signup writes it through the repository, and the HTTP
// create cannot set the type, so that arm only guards a future path that would.
// Platform administrators pass every rule: they provision organizations for
// customers and hold no subscription of their own.
var OrganizationCreators access.Rule = organizationCreators{}

type organizationCreators struct{}

func (organizationCreators) AdmitsMembers() bool { return true }

func (organizationCreators) AdmitsAnonymous() bool { return false }

func (organizationCreators) Describe() access.AccessRule {
	return access.AccessRule{Type: access.SelfScoped,
		Description: "a member whose own plan includes classes"}
}

// Scope admits nothing: the rule guards creates, which no read asks.
func (organizationCreators) Scope(q *gorm.DB, _ access.Caller) *gorm.DB { return q.Where("1 = 0") }

func (r organizationCreators) Allows(caller access.Caller, rows []any) ([]bool, error) {
	return r.AllowsIn(sqldb.DB, caller, rows)
}

func (organizationCreators) AllowsIn(db *gorm.DB, caller access.Caller, rows []any) ([]bool, error) {
	allowed := make([]bool, len(rows))
	for i, row := range rows {
		org, ok := row.(*models.Organization)
		// The generic route's converter leaves the type empty, which BeforeSave
		// makes "team": only an explicit personal type is not gated.
		allowed[i] = ok && caller.UserID != "" &&
			(org.IsPersonalOrg() || paymentServices.NewEffectivePlanService(db).CanRunClassrooms(caller.UserID, nil).Allowed)
	}
	return allowed, nil
}

// RefusalFor builds the 403 the frontend renders its upgrade prompt from
// (Organizations.vue): the reason travels as the ClassroomDenied* code the
// verdict carries, under the classroom_denied_reason key the org-subscription
// DTO exposes, so the frontend keeps one mapping from code to prompt.
func (organizationCreators) RefusalFor(caller access.Caller, _ any) error {
	verdict := paymentServices.NewEffectivePlanService(sqldb.DB).CanRunClassrooms(caller.UserID, nil)
	if verdict.Allowed {
		return nil
	}
	err := entityErrors.NewUnauthorizedError(caller.UserID, "Organization", "create")
	err.Message = "your subscription plan does not allow creating organizations"
	return err.WithDetails("classroom_denied_reason", verdict.Reason)
}
