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
	// Allows answers for rows already loaded (model pointers): the write hooks.
	// One call per page, so a rule costs one query per page, not per row.
	// Never called for an administrator.
	Allows(caller Caller, rows []any) ([]bool, error)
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

// CreatorStamp is implemented by a rule that names a row's creator (Owner):
// on create, the framework stamps the caller onto the new row before checking
// it, as OwnershipConfig's "create" operation does. An administrator may name
// another owner; an empty owner becomes the administrator.
type CreatorStamp interface {
	StampCreator(row any, caller Caller)
}

// Refusal is implemented by a rule that words its own refusal, for a client
// that reads why it is refused (a plan that does not allow the create): once
// Allows has refused the row, the rule hook answers this error instead of its
// generic 403, to a caller who may read the row (any other gets the not-found
// of a missing id). A nil error keeps the generic 403; it never admits the row.
// Return an *EntityError (NewForbiddenError): a plain error reaches the client
// as the hook-failure 500. AnyOf, AllOf and Not do not forward it.
// RefusalFor is not told the operation: declare a worded rule as Create, not
// Write, or every write is refused with the same sentence.
type Refusal interface {
	RefusalFor(caller Caller, row any) error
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
//
// It does not apply AdministratorGate: no Read rule is gated. A gated Read
// rule needs that check here, with a test.
func ScopeFor(rule Rule, q *gorm.DB, caller Caller) *gorm.DB {
	if IsAdmin(caller.Roles) {
		return q
	}
	return rule.Scope(q, caller)
}

// Admits answers Allows for caller, with the administrator bypass every rule
// gets: the one place it is applied for loaded rows.
func Admits(rule Rule, caller Caller, rows []any) ([]bool, error) {
	if IsAdmin(caller.Roles) {
		return administratorAnswers(nil, rule, rows)
	}
	return rule.Allows(caller, rows)
}

// AdministratorGate is implemented by a rule that also holds administrators,
// who pass every other rule: a platform switch that refuses everyone while
// off. db is the caller's database; nil means the framework's (sqldb.DB).
type AdministratorGate interface {
	AdministratorsPassIn(db *gorm.DB) (bool, error)
}

// AdministratorsPassIn says whether administrators pass rule: always, unless
// it is an AdministratorGate that is closed.
func AdministratorsPassIn(db *gorm.DB, rule Rule) (bool, error) {
	if gate, ok := rule.(AdministratorGate); ok {
		return gate.AdministratorsPassIn(db)
	}
	return true, nil
}

// GatesAdministrators reports whether rule is, or combines, an
// AdministratorGate.
func GatesAdministrators(rule Rule) bool {
	if combined, ok := rule.(interface{ GatesAdministrators() bool }); ok {
		return combined.GatesAdministrators()
	}
	_, gate := rule.(AdministratorGate)
	return gate
}

// administratorAnswers is every row admitted, or none behind a closed gate.
func administratorAnswers(db *gorm.DB, rule Rule, rows []any) ([]bool, error) {
	open, err := AdministratorsPassIn(db, rule)
	if err != nil {
		return nil, err
	}
	allowed := make([]bool, len(rows))
	for i := range allowed {
		allowed[i] = open
	}
	return allowed, nil
}

// RowsInDB is implemented by a rule that reads the database to answer for
// loaded rows. Allows reads sqldb.DB, the framework's; AdmitsIn hands the
// rule the caller's own database instead, a transaction included.
type RowsInDB interface {
	AllowsIn(db *gorm.DB, caller Caller, rows []any) ([]bool, error)
}

// AdmitsIn is Admits for a caller that holds its own database.
func AdmitsIn(db *gorm.DB, rule Rule, caller Caller, rows []any) ([]bool, error) {
	if IsAdmin(caller.Roles) {
		return administratorAnswers(db, rule, rows)
	}
	return AllowsIn(db, rule, caller, rows)
}

// AllowsIn answers rule's Allows from db, for a rule that reads the database
// (RowsInDB), and as Allows for any other.
func AllowsIn(db *gorm.DB, rule Rule, caller Caller, rows []any) ([]bool, error) {
	if reader, ok := rule.(RowsInDB); ok {
		return reader.AllowsIn(db, caller, rows)
	}
	return rule.Allows(caller, rows)
}

// RowPermissions tells the caller what they may do with one row.
type RowPermissions struct {
	Update bool `json:"update"`
	Delete bool `json:"delete"`
}

// WithPermissions opts an output DTO into a "permissions" field: embed it, and
// the generic read handlers fill it from the entity's declared rules.
type WithPermissions struct {
	// ems:"computed": the default converters leave it to the read handlers.
	Permissions RowPermissions `json:"permissions" ems:"computed"`
}

// SetPermissions is how the read handlers fill an embedding DTO.
func (w *WithPermissions) SetPermissions(permissions RowPermissions) {
	w.Permissions = permissions
}
