package remote

import "strings"

// checkMarker starts each line BootstrapCheck prints about something the host
// lacks. A login shell may print a banner of its own around them.
const checkMarker = "cinc-bootstrap-needs "

// NeedPasswordlessSudo is what MissingFromCheck reports for a host that has
// sudo but won't let the login user run it without a password.
const NeedPasswordlessSudo = "passwordless-sudo"

// BootstrapCheck is a command that reports what the bootstrap script needs
// and the host lacks. It changes nothing on the host, so bootstrap can run it
// before registering anything. MissingFromCheck reads its output.
//
// Like BootstrapExec it is single-quoted for whatever login shell sshd
// starts. It asks sudo for bash because that is what the script runs with it:
// sudoers may allow some commands and not others.
func BootstrapCheck(sudo bool) string {
	script := `for t in curl bash; do command -v "$t" >/dev/null 2>&1 || echo "` + checkMarker + `$t"; done; `
	if sudo {
		script += `if ! command -v sudo >/dev/null 2>&1; then echo "` + checkMarker + `sudo"; ` +
			`elif command -v bash >/dev/null 2>&1; then sudo -n bash -c : >/dev/null 2>&1 || echo "` + checkMarker + NeedPasswordlessSudo + `"; fi; `
	}
	return "sh -c '" + script + "exit 0'"
}

// MissingFromCheck returns what BootstrapCheck's output says the host lacks:
// the names of tools, or NeedPasswordlessSudo.
func MissingFromCheck(output string) []string {
	var missing []string
	for line := range strings.Lines(output) {
		if need, ok := strings.CutPrefix(strings.TrimRight(line, "\r\n"), checkMarker); ok {
			missing = append(missing, need)
		}
	}
	return missing
}
