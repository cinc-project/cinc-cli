package remote

import (
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"unicode/utf16"
)

// windowsPath is the PATH to find Cinc Client on. The installer adds itself to
// the machine's, but WinRM and sshd keep the one they started with. Reading it
// is also safer than guessing where Cinc Client is: any user can create a
// folder in C:\, but only an administrator can add one to this. Tests, which
// shouldn't change the machine, replace it.
var windowsPath = "[Environment]::GetEnvironmentVariable('Path', 'Machine')"

// CincClientCommand is the command that runs Cinc Client on a host once, as
// root or an administrator. Chef Infra Client is used where that's what's
// installed. The command works in every usual login shell.
func CincClientCommand(windows, whyRun bool) string {
	args := ""
	if whyRun {
		args = " --why-run"
	}
	if windows {
		return powershell(fmt.Sprintf(`$ProgressPreference = 'SilentlyContinue'
$env:Path = %s
$client = Get-Command cinc-client, chef-client -CommandType Application -ErrorAction SilentlyContinue | Select-Object -First 1
if (!$client) { [Console]::Error.WriteLine('Cinc Client is not installed on this host.'); exit 127 }
& $client.Path%s
exit $LASTEXITCODE`, windowsPath, args))
	}
	return fmt.Sprintf(`sh -c 'as=; [ "$(id -u)" = 0 ] || as="sudo -n"; `+
		`for c in cinc-client chef-client; do if command -v $c >/dev/null 2>&1; then exec $as $c%s; fi; done; `+
		`echo "Cinc Client is not installed on this host." >&2; exit 127'`, args)
}

// powershell is a command line that runs script. The script is encoded because
// the login shell may be cmd.exe or PowerShell, which quote differently. Without
// "-InputFormat None", PowerShell reads all of stdin itself, and waits for its
// end, which WinRM doesn't send.
func powershell(script string) string {
	var raw []byte
	for _, c := range utf16.Encode([]rune(script)) {
		raw = binary.LittleEndian.AppendUint16(raw, c)
	}
	return "powershell -NoProfile -NonInteractive -InputFormat None -OutputFormat Text -EncodedCommand " + base64.StdEncoding.EncodeToString(raw)
}
