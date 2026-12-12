// Package rules holds the built-in access.Rule values an entity declares in
// its registration. Administrators pass every rule: the framework applies that
// once, so no rule here checks for them.
package rules

import "soli/formations/src/auth/access"

type public struct{}

// Public admits anyone, logged in or not.
func Public() access.Rule { return public{} }

func (public) AdmitsMembers() bool { return true }

func (public) AdmitsAnonymous() bool { return true }

func (public) AdmitsEveryMember() bool { return true }

func (public) Describe() access.AccessRule {
	return access.AccessRule{Type: access.Public, Description: "Anyone, without logging in"}
}

type anyMember struct{}

// AnyMember admits every logged-in user.
func AnyMember() access.Rule { return anyMember{} }

func (anyMember) AdmitsMembers() bool { return true }

func (anyMember) AdmitsAnonymous() bool { return false }

func (anyMember) AdmitsEveryMember() bool { return true }

// Describe keeps today's "public" type, which Layer 2 and the permissions page
// read as "the Casbin role check is enough".
func (anyMember) Describe() access.AccessRule {
	return access.AccessRule{Type: access.Public, Description: "Any logged-in user"}
}

type adminOnly struct{}

// AdminOnly admits platform administrators only.
func AdminOnly() access.Rule { return adminOnly{} }

func (adminOnly) AdmitsMembers() bool { return false }

func (adminOnly) AdmitsAnonymous() bool { return false }

func (adminOnly) Describe() access.AccessRule {
	return access.AccessRule{Type: access.AdminOnly, Description: "Platform administrators only"}
}
