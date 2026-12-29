package hooks

// RightsHookPriority runs the generated rule and ownership hooks before the
// hand-written hooks of the same entity and type, whose priorities are
// positive: a business hook, a cascade above all, must never act on a write
// the rights then refuse. A hand-written check that must answer first (a 404
// for an unreadable row, a refusal that says why) takes a lower priority and
// writes nothing.
const RightsHookPriority = 0

// RuleHookName names the hook the framework generates from an entity's
// declared write rules. The member-write guard looks it up by this name.
func RuleHookName(entityName string) string {
	return entityName + "RuleHook"
}
