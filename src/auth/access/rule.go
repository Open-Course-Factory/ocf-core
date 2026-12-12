package access

import "gorm.io/gorm"

// Caller is who makes a request: anonymous when UserID is empty.
type Caller struct {
	UserID string
	Roles  []string
}

// Rule is one authorization rule an entity declares for an operation. The
// framework derives every enforcement point of that operation from it.
type Rule interface {
	// AdmitsMembers says whether a plain member can ever pass: the member's
	// Casbin policy for the operation is derived from it.
	AdmitsMembers() bool
	// AdmitsAnonymous says whether a caller without a token can pass: the
	// operation's route then identifies the caller instead of requiring a login.
	AdmitsAnonymous() bool
	// Scope narrows a query on the entity's table to the rows the caller
	// passes: the list and GET /:id. Never called for an administrator.
	Scope(q *gorm.DB, caller Caller) *gorm.DB
	// Describe states the rule for the permissions page, in the AccessRule
	// vocabulary that page and Layer 2 already speak.
	Describe() AccessRule
}

// ModelChecker is implemented by a rule that reads fields of the model: the
// framework calls it at registration so a misnamed or mistyped field fails
// the boot instead of failing closed, or open, at the first request.
type ModelChecker interface {
	CheckModel(model any) error
}

// EntityAccess declares who may do what on a generic entity. An operation
// without a rule is not offered: no one, administrators included, is granted it.
type EntityAccess struct {
	Read   Rule
	Create Rule
	Update Rule
	Delete Rule
	// Write is the rule for Create, Update and Delete when they set none.
	Write Rule
}

// RuleFor returns the rule guarding a CRUD operation, named by its HTTP method
// (GET, POST, PATCH, DELETE), or nil when the operation is not offered.
func (a EntityAccess) RuleFor(method string) Rule {
	switch method {
	case "GET":
		return a.Read
	case "POST":
		return writeRule(a.Create, a.Write)
	case "PATCH":
		return writeRule(a.Update, a.Write)
	case "DELETE":
		return writeRule(a.Delete, a.Write)
	}
	return nil
}

func writeRule(own, shared Rule) Rule {
	if own != nil {
		return own
	}
	return shared
}

// AdmitsEveryMember reports whether a rule lets every logged-in member pass
// (AnyMember, Public). It is decided by behaviour, not by Describe(): a rule
// that does not say so narrows who passes, and its writes need the generated
// rule hook. Unknown rules fail closed.
func AdmitsEveryMember(rule Rule) bool {
	everyMember, ok := rule.(interface{ AdmitsEveryMember() bool })
	return ok && everyMember.AdmitsEveryMember()
}

// ScopeFor narrows a query to the rows caller may read under rule, with the
// administrator bypass every rule gets: the one place it is applied in SQL.
func ScopeFor(rule Rule, q *gorm.DB, caller Caller) *gorm.DB {
	if IsAdmin(caller.Roles) {
		return q
	}
	return rule.Scope(q, caller)
}
