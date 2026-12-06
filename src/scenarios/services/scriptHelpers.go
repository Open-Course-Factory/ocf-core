package services

import "strings"

// insertAfterShebang puts a directive at the top of a script body, after the
// shebang when there is one. Inserting before "#!" would demote the shebang to
// an ordinary comment and silently change the interpreter.
func insertAfterShebang(script string, line string) string {
	if strings.HasPrefix(script, "#!") {
		if idx := strings.IndexByte(script, '\n'); idx != -1 {
			return script[:idx+1] + line + "\n" + script[idx+1:]
		}
	}
	return line + "\n" + script
}

// scriptAsRunExecutes is a setup or background script as a run executes it:
// with set -e unless the script sets it, so any failing command stops it
// rather than leave a broken environment behind, and a shebang naming the
// interpreter a run calls (parseShebang: env resolved, no flags). A script
// without one stays without: a run and tt-backend both give it /bin/sh. A
// template build sends it so, and tt-backend runs it through that shebang,
// so a build and a run fail on the same lines.
// maskNetworkWait stops systemd waiting for the network to be online. A
// machine cabled only to lab switches never gets an address, so the wait
// always times out after 120 s and holds back every service ordered after
// network-online.target (smbd: a 162 s samba install drops to 36 s). It runs
// before the author's commands so their installs never wait, and the mask is
// baked into a prebuilt image so its boots never wait either. Machines
// without systemd skip it.
const maskNetworkWait = "command -v systemctl >/dev/null 2>&1 && systemctl mask --quiet systemd-networkd-wait-online.service >/dev/null 2>&1 || true\n"

func scriptAsRunExecutes(script string) string {
	shebang, body := "", script
	if strings.HasPrefix(script, "#!") {
		_, body, _ = strings.Cut(script, "\n")
		shebang = "#!" + parseShebang(script) + "\n"
	}
	body = maskNetworkWait + body
	if !strings.Contains(body, "set -e") {
		body = "set -e\n" + body
	}
	return shebang + body
}

// injectForceFlag exports FORCE=1 into a background script's environment.
// Step scripts guard their work behind idempotency markers so an advance can be
// replayed safely; FORCE=1 is the agreed opt-out that tells a script to redo
// work it already marked done. The container exec API carries no environment,
// so the export has to live in the script text.
func injectForceFlag(script string) string {
	return insertAfterShebang(script, "export FORCE=1")
}

// truncateLog truncates log output to a reasonable length for structured logging.
func truncateLog(s string) string {
	const maxLen = 500
	if len(s) <= maxLen {
		return s
	}
	return s[:maxLen] + "... (truncated)"
}
