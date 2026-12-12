package hooks

// RuleHookName names the hook the framework generates from an entity's
// declared write rules. The member-write guard looks it up by this name.
func RuleHookName(entityName string) string {
	return entityName + "RuleHook"
}
