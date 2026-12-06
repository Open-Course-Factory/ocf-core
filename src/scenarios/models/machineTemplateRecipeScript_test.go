package models

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func scriptedTemplate(script string) MachineTemplate {
	return MachineTemplate{InstanceType: "s", OsType: "deb", InstanceKind: InstanceKindContainer, SetupScript: script,
		CompatibleInstanceTypes: []ScenarioInstanceType{{InstanceType: "debian-13"}}}
}

// A build bakes the script as a run executes it, so a change to what the
// platform adds to every script makes every recipe a new one: its builds are
// redone by the sweep, never copied stale.
func TestRecipeHash_PlatformPreludeChangesIt(t *testing.T) {
	before := scriptedTemplate("apt-get install -y samba").ComputeRecipeHash()
	saved := maskNetworkWait
	maskNetworkWait = "systemctl mask --quiet another.service || true\n"
	t.Cleanup(func() { maskNetworkWait = saved })

	assert.NotEqual(t, before, scriptedTemplate("apt-get install -y samba").ComputeRecipeHash())
}

// Two scripts a run executes alike are one recipe.
func TestRecipeHash_ScriptsThatRunAlikeAreOneRecipe(t *testing.T) {
	assert.Equal(t,
		scriptedTemplate("#!/bin/bash\napt-get install -y samba").ComputeRecipeHash(),
		scriptedTemplate("#!/usr/bin/env bash\napt-get install -y samba").ComputeRecipeHash())
}
