package remote

import "fmt"

// CincClientCommand is the command that runs Cinc Client on a host once, as
// root or an administrator. Chef Infra Client is used where that's what's
// installed. The command works in every usual login shell.
func CincClientCommand(windows, whyRun bool) string {
	args := ""
	if whyRun {
		args = " --why-run"
	}
	if windows {
		// The installer adds itself to PATH, but a service that was already
		// running, as WinRM and sshd were, keeps the old one until it restarts.
		return fmt.Sprintf(`cmd /c "set PATH=%%PATH%%;C:\cinc-project\cinc\bin;C:\opscode\chef\bin& where cinc-client >nul 2>nul & if errorlevel 1 (chef-client%[1]s) else (cinc-client%[1]s)"`, args)
	}
	return fmt.Sprintf(`sh -c 'as=; [ "$(id -u)" = 0 ] || as="sudo -n"; `+
		`for c in cinc-client chef-client; do if command -v $c >/dev/null 2>&1; then exec $as $c%s; fi; done; `+
		`echo "Cinc Client is not installed on this host." >&2; exit 127'`, args)
}
