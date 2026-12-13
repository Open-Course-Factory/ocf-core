package rules

import (
	"strings"

	"soli/formations/src/auth/access"
	sqldb "soli/formations/src/db"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type anyOf struct{ rules []access.Rule }

// AnyOf admits what any of its rules admits.
func AnyOf(rules ...access.Rule) access.Rule {
	return anyOf{rules: ungated("AnyOf", atLeastOne("AnyOf", rules)...)}
}

func (a anyOf) AdmitsMembers() bool { return anyRule(a.rules, access.Rule.AdmitsMembers) }

func (a anyOf) AdmitsAnonymous() bool { return anyRule(a.rules, access.Rule.AdmitsAnonymous) }

func (a anyOf) AdmitsEveryMember() bool { return anyRule(a.rules, access.AdmitsEveryMember) }

func (a anyOf) Describe() access.AccessRule { return describeAll(a.rules, " or ") }

// Scope ORs its rules' conditions inside one group, so they do not OR with
// the list's other conditions. A rule that adds none admits every row.
func (a anyOf) Scope(q *gorm.DB, caller access.Caller) *gorm.DB {
	var alternatives []clause.Expression
	for _, rule := range a.rules {
		condition, kind := scopeCondition(q, rule, caller)
		switch kind {
		case admitsEveryRow:
			return q
		case narrowsByCondition:
			alternatives = append(alternatives, condition)
		}
	}
	if len(alternatives) == 0 {
		return noRows(q)
	}
	return q.Where(clause.Or(alternatives...))
}

func (a anyOf) Allows(caller access.Caller, rows []any) ([]bool, error) {
	return a.AllowsIn(sqldb.DB, caller, rows)
}

func (a anyOf) AllowsIn(db *gorm.DB, caller access.Caller, rows []any) ([]bool, error) {
	allowed := make([]bool, len(rows))
	for _, rule := range a.rules {
		answers, err := access.AllowsIn(db, rule, caller, rows)
		if err != nil {
			return nil, err
		}
		for i := range allowed {
			allowed[i] = allowed[i] || answers[i]
		}
	}
	return allowed, nil
}

func (a anyOf) CheckModel(model any) error { return checkModels(a.rules, model) }

type allOf struct{ rules []access.Rule }

// AllOf admits what every one of its rules admits.
func AllOf(rules ...access.Rule) access.Rule { return allOf{rules: atLeastOne("AllOf", rules)} }

// ungated refuses an AdministratorGate under Not, which would admit
// administrators, or among AnyOf's rules, whose other rules would release
// them. Combine a gate with AllOf only.
func ungated(name string, rules ...access.Rule) []access.Rule {
	if anyRule(rules, access.GatesAdministrators) {
		panic("rules." + name + " cannot hold an administrator gate: combine it with AllOf only")
	}
	return rules
}

// atLeastOne refuses a combination of no rules at boot: AllOf() would admit
// everyone, which no declaration means.
func atLeastOne(name string, rules []access.Rule) []access.Rule {
	if len(rules) == 0 {
		panic("rules." + name + " needs at least one rule")
	}
	return rules
}

func (a allOf) AdmitsMembers() bool { return everyRule(a.rules, access.Rule.AdmitsMembers) }

func (a allOf) AdmitsAnonymous() bool { return everyRule(a.rules, access.Rule.AdmitsAnonymous) }

func (a allOf) AdmitsEveryMember() bool { return everyRule(a.rules, access.AdmitsEveryMember) }

func (a allOf) Describe() access.AccessRule { return describeAll(a.rules, ", and ") }

// Scope chains its rules' conditions, which AND together.
func (a allOf) Scope(q *gorm.DB, caller access.Caller) *gorm.DB {
	for _, rule := range a.rules {
		q = rule.Scope(q, caller)
	}
	return q
}

func (a allOf) Allows(caller access.Caller, rows []any) ([]bool, error) {
	return a.AllowsIn(sqldb.DB, caller, rows)
}

func (a allOf) AllowsIn(db *gorm.DB, caller access.Caller, rows []any) ([]bool, error) {
	allowed := every(rows, true)
	for _, rule := range a.rules {
		answers, err := access.AllowsIn(db, rule, caller, rows)
		if err != nil {
			return nil, err
		}
		for i := range allowed {
			allowed[i] = allowed[i] && answers[i]
		}
	}
	return allowed, nil
}

func (a allOf) CheckModel(model any) error { return checkModels(a.rules, model) }

// GatesAdministrators: an AllOf holds administrators when one of its rules
// does.
func (a allOf) GatesAdministrators() bool { return anyRule(a.rules, access.GatesAdministrators) }

// AdministratorsPassIn: administrators pass when every one of its rules lets
// them.
func (a allOf) AdministratorsPassIn(db *gorm.DB) (bool, error) {
	for _, rule := range a.rules {
		if open, err := access.AdministratorsPassIn(db, rule); err != nil || !open {
			return false, err
		}
	}
	return true, nil
}

type not struct{ rule access.Rule }

// Not admits what its rule refuses. Administrators still pass every rule, so
// Not(AdminOnly()) admits everyone.
func Not(rule access.Rule) access.Rule { return not{rule: ungated("Not", rule)[0]} }

// AdmitsMembers and AdmitsAnonymous stay true: what the rule refuses depends
// on the rows, so a member may pass.
func (not) AdmitsMembers() bool { return true }

func (not) AdmitsAnonymous() bool { return true }

func (n not) Describe() access.AccessRule {
	described := n.rule.Describe()
	described.Description = "not (" + described.Description + ")"
	return described
}

// Scope negates the rule's condition, a NULL one (a row of no organization)
// counting as refused, as Allows reads it.
func (n not) Scope(q *gorm.DB, caller access.Caller) *gorm.DB {
	condition, kind := scopeCondition(q, n.rule, caller)
	if kind != narrowsByCondition {
		return noRows(q)
	}
	return q.Where(clause.Expr{SQL: "NOT COALESCE((?), ?)", Vars: []any{condition, false}})
}

func (n not) Allows(caller access.Caller, rows []any) ([]bool, error) {
	return n.AllowsIn(sqldb.DB, caller, rows)
}

func (n not) AllowsIn(db *gorm.DB, caller access.Caller, rows []any) ([]bool, error) {
	answers, err := access.AllowsIn(db, n.rule, caller, rows)
	if err != nil {
		return nil, err
	}
	allowed := make([]bool, len(answers))
	for i, admitted := range answers {
		allowed[i] = !admitted
	}
	return allowed, nil
}

func (n not) CheckModel(model any) error { return checkModels([]access.Rule{n.rule}, model) }

// subScope says what a rule's Scope did to a fresh query.
type subScope int

const (
	// admitsEveryRow: it added no condition.
	admitsEveryRow subScope = iota
	// narrowsByCondition: it added WHERE conditions, and nothing else.
	narrowsByCondition
	// cannotBeCombined: it joined, added another clause or failed. A
	// combination cannot carry that into one group, so it admits nothing
	// through that rule; a failure stays on the query.
	cannotBeCombined
)

// scopeCondition is the condition rule's Scope adds for caller, built on a
// fresh query of the same model.
func scopeCondition(q *gorm.DB, rule access.Rule, caller access.Caller) (clause.Expression, subScope) {
	fresh := q.Session(&gorm.Session{NewDB: true}).Model(q.Statement.Model)
	scoped := rule.Scope(fresh, caller)
	if scoped.Error != nil {
		_ = q.AddError(scoped.Error)
		return nil, cannotBeCombined
	}
	statement := scoped.Statement
	where, hasWhere := statement.Clauses["WHERE"].Expression.(clause.Where)
	otherClauses := len(statement.Clauses)
	if _, present := statement.Clauses["WHERE"]; present {
		otherClauses--
	}
	if len(statement.Joins) > 0 || otherClauses > 0 {
		return nil, cannotBeCombined
	}
	if !hasWhere || len(where.Exprs) == 0 {
		return nil, admitsEveryRow
	}
	return clause.And(where.Exprs...), narrowsByCondition
}

func anyRule(rules []access.Rule, admits func(access.Rule) bool) bool {
	for _, rule := range rules {
		if admits(rule) {
			return true
		}
	}
	return false
}

func everyRule(rules []access.Rule, admits func(access.Rule) bool) bool {
	for _, rule := range rules {
		if !admits(rule) {
			return false
		}
	}
	return true
}

// describeAll joins the rules' sentences, under the type of the first rule
// that narrows who passes, for the permissions page. A combined rule's
// sentence is parenthesized, so the grouping reads as it is enforced.
func describeAll(rules []access.Rule, joiner string) access.AccessRule {
	described := access.AccessRule{Type: access.Public}
	sentences := make([]string, 0, len(rules))
	for _, rule := range rules {
		description := rule.Describe()
		sentences = append(sentences, grouped(rule, description.Description))
		if described.Type == access.Public && description.Type != access.Public {
			described.Type, described.MinRole, described.Field = description.Type, description.MinRole, description.Field
		}
	}
	described.Description = strings.Join(sentences, joiner)
	return described
}

// grouped parenthesizes the sentence of a rule that combines others.
func grouped(rule access.Rule, sentence string) string {
	switch rule.(type) {
	case anyOf, allOf:
		return "(" + sentence + ")"
	}
	return sentence
}

func checkModels(rules []access.Rule, model any) error {
	for _, rule := range rules {
		if checker, ok := rule.(access.ModelChecker); ok {
			if err := checker.CheckModel(model); err != nil {
				return err
			}
		}
	}
	return nil
}
