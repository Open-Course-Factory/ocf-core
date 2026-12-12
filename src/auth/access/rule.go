package access

// Rule is one authorization rule an entity declares for an operation. The
// framework derives every enforcement point of that operation from it.
type Rule interface {
	// AdmitsMembers says whether a plain member can ever pass: the member's
	// Casbin policy for the operation is derived from it.
	AdmitsMembers() bool
	// Describe states the rule for the permissions page, in the AccessRule
	// vocabulary that page and Layer 2 already speak.
	Describe() AccessRule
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
