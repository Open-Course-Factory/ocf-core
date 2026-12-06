package models

import "strings"

// ParseShebang extracts the interpreter path from a script's shebang line.
// If no shebang is present, it returns "/bin/sh" as the default interpreter.
//
// For "#!/usr/bin/env X" shebangs, it resolves the program name to /bin/X,
// since we need to invoke the interpreter with "-c" (env doesn't support that).
//
// Examples:
//
//	"#!/bin/bash\necho hi"         → "/bin/bash"
//	"#!/bin/sh\necho hi"           → "/bin/sh"
//	"#!/usr/bin/bash\necho hi"     → "/usr/bin/bash"
//	"#!/usr/bin/env bash\necho hi" → "/bin/bash"
//	"echo hi"                      → "/bin/sh"
func ParseShebang(script string) string {
	if !strings.HasPrefix(script, "#!") {
		return "/bin/sh"
	}

	// Extract the first line
	firstLine := script
	if before, _, ok := strings.Cut(script, "\n"); ok {
		firstLine = before
	}

	// Remove the "#!" prefix and trim whitespace
	shebang := strings.TrimSpace(firstLine[2:])

	if shebang == "" {
		return "/bin/sh"
	}

	// Handle "#!/usr/bin/env X" → resolve to /bin/X
	const envPrefix = "/usr/bin/env "
	if strings.HasPrefix(shebang, envPrefix) {
		program := strings.TrimSpace(shebang[len(envPrefix):])
		if program == "" {
			return "/bin/sh"
		}
		return "/bin/" + program
	}

	// Use the shebang path directly (e.g., "/bin/bash", "/usr/bin/bash")
	// Take only the first token in case of flags like "#!/bin/bash -e"
	if idx := strings.IndexByte(shebang, ' '); idx != -1 {
		shebang = shebang[:idx]
	}

	return shebang
}

// maskNetworkWait stops systemd waiting for the network to be online. A
// machine cabled only to lab switches never gets an address, so the wait
// always times out after 120 s and holds back every service ordered after
// network-online.target (smbd: a 162 s samba install drops to 36 s). It runs
// before the author's commands so their installs never wait, and the mask is
// baked into a prebuilt image so its boots never wait either. Machines
// without systemd skip it. A var only so the recipe-hash test can change it.
var maskNetworkWait = "command -v systemctl >/dev/null 2>&1 && systemctl mask --quiet systemd-networkd-wait-online.service >/dev/null 2>&1 || true\n"

// ScriptAsRun is a setup or background script as a run executes it:
// with set -e unless the script sets it, so any failing command stops it
// rather than leave a broken environment behind, and a shebang naming the
// interpreter a run calls (ParseShebang: env resolved, no flags). A script
// without one stays without: a run and tt-backend both give it /bin/sh. A
// template build sends it so, and tt-backend runs it through that shebang,
// so a build and a run fail on the same lines. The network wait is masked
// before the author's commands (maskNetworkWait).
func ScriptAsRun(script string) string {
	shebang, body := "", script
	if strings.HasPrefix(script, "#!") {
		_, body, _ = strings.Cut(script, "\n")
		shebang = "#!" + ParseShebang(script) + "\n"
	}
	body = maskNetworkWait + body
	if !strings.Contains(body, "set -e") {
		body = "set -e\n" + body
	}
	return shebang + body
}
