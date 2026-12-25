package remote

import (
	"encoding/base64"
	"fmt"
	"strings"
	"time"
)

// DefaultWindowsBootstrapURL is the installer for Windows hosts.
const DefaultWindowsBootstrapURL = "https://omnitruck.cinc.sh/install.ps1"

// NeedAdministrator is what MissingFromCheck reports for a Windows host where
// the user can't install software.
const NeedAdministrator = "administrator"

// WindowsConfigDir is where Cinc Client keeps its settings on Windows.
const WindowsConfigDir = `C:\cinc`

// maxWindowsInterval is the longest that a scheduled task can wait.
const maxWindowsInterval = 31 * 24 * time.Hour

// windowsInstallDir is where the installer puts Cinc Client.
const windowsInstallDir = `C:\cinc-project`

// testUnsafe is a PowerShell function that says whether someone who isn't an
// administrator can have had a hand in a folder. Any user can create one in
// C:\, keeps control of it, and can fill it with files that Cinc Client would
// run. It looks at who owns the folder and what's in it, all the way down if
// $deep is set, and for links that lead elsewhere. With $deep, it also looks for
// files that others can change, other than those that bootstrap replaces.
const testUnsafe = `function Test-Unsafe($path, $deep) {
if (!(Test-Path -LiteralPath $path)) { return $false }
$trusted = 'S-1-5-18', 'S-1-5-32-544', 'S-1-3-0', 'S-1-5-80-956008885-3418522649-1831038044-1853292631-2271478464', [Security.Principal.WindowsIdentity]::GetCurrent().User.Value
$sid = [Security.Principal.SecurityIdentifier]
foreach ($item in @(Get-Item -LiteralPath $path -Force) + @(Get-ChildItem -LiteralPath $path -Force -Recurse:$deep)) {
if ($item.Attributes -band [IO.FileAttributes]::ReparsePoint) { return $true }
$acl = Get-Acl -LiteralPath $item.FullName
if ($trusted -notcontains $acl.GetOwner($sid).Value) { return $true }
if (!$deep -or $item.PSIsContainer -or ("$path\client.rb", "$path\client.pem", "$path\first-boot.json" -contains $item.FullName)) { continue }
foreach ($rule in $acl.GetAccessRules($true, $true, $sid)) {
if ($rule.AccessControlType -eq 'Allow' -and ([int]$rule.FileSystemRights -band 0x500D0006) -and $trusted -notcontains $rule.IdentityReference.Value) { return $true }
}
}
return $false
}
`

// NeedSafeDir starts what MissingFromCheck reports for a folder that fails
// testUnsafe. The folder's path follows.
const NeedSafeDir = "safe-folder "

// WindowsBootstrapCheck is BootstrapCheck for a Windows host.
func WindowsBootstrapCheck() string {
	return powershell(`$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue'
$me = New-Object Security.Principal.WindowsPrincipal([Security.Principal.WindowsIdentity]::GetCurrent())
if (!$me.IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)) { '` + checkMarker + NeedAdministrator + `'; exit 0 }
` + testUnsafe + `if (Test-Unsafe '` + WindowsConfigDir + `' $true) { '` + checkMarker + NeedSafeDir + WindowsConfigDir + `' }
if (Test-Unsafe '` + windowsInstallDir + `' $false) { '` + checkMarker + NeedSafeDir + windowsInstallDir + `' }
exit 0`)
}

// WindowsBootstrapExec is BootstrapExec for a Windows host: it runs the script
// that WindowsBootstrapStdin prepared. Printing a line first makes the host
// answer the request for output that's waiting, which the script is sent after.
var WindowsBootstrapExec = powershell(`$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue'
[Console]::Out.WriteLine('` + stepMarker + `Starting')
` + readLine("script") + `
& ([scriptblock]::Create($script))`)

// readLine is PowerShell that reads one line of WindowsBootstrapStdin into a
// variable.
func readLine(name string) string {
	return "$line = [Console]::In.ReadLine()\n" +
		"if (!$line -or !$line.EndsWith('.')) { [Console]::Error.WriteLine('The bootstrap " + name + " did not arrive in full.'); exit 1 }\n" +
		"$" + name + " = [Text.Encoding]::UTF8.GetString([Convert]::FromBase64String($line.TrimEnd('.')))"
}

// WindowsBootstrapStdin is the input for WindowsBootstrapExec: the script, and
// the node's private key for it to read. The key isn't in the script, because
// Windows can be set to log every script that runs.
//
// Each is one line of plain characters, so that the host's code page doesn't
// matter, nor when it sees the end of its input. The period at the end shows
// that all of the line arrived.
func WindowsBootstrapStdin(script, keyPEM string) []byte {
	line := func(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) + ".\r\n" }
	return []byte(line(script) + line(keyPEM))
}

// psQuote quotes s for PowerShell, which also ends a string at a curly quote.
func psQuote(s string) string {
	var b strings.Builder
	b.WriteByte('\'')
	for _, r := range s {
		if strings.ContainsRune("'\u2018\u2019\u201a\u201b", r) {
			b.WriteRune(r)
		}
		b.WriteRune(r)
	}
	b.WriteByte('\'')
	return b.String()
}

func validateWindowsBootstrap(opts BootstrapOptions) error {
	if opts.Interval > maxWindowsInterval || opts.Interval%time.Second != 0 {
		return fmt.Errorf("--interval %s doesn't work on Windows: a scheduled task repeats after a whole number of seconds, and at least every 31 days.", opts.Interval)
	}
	for _, cert := range opts.TrustedCerts {
		if strings.ContainsAny(cert.Name, `:*?"<>|`) {
			return fmt.Errorf("bootstrap can't copy the trusted certificate %q to the node, because Windows doesn't allow that file name. Rename the file in your trusted_certs_dir.", cert.Name)
		}
	}
	return nil
}

// windowsBootstrapScript is the PowerShell that BootstrapCommand returns for a
// Windows host. It reads the node's private key from its input.
func windowsBootstrapScript(opts BootstrapOptions, firstBoot string) string {
	say := func(step string) string { return "[Console]::Out.WriteLine(" + psQuote(stepMarker+step) + ")" }
	// A file that's already there may let others read it, so it's replaced.
	writeExpr := func(name, content string) string {
		path := psQuote(WindowsConfigDir + `\` + name)
		return "if (Test-Path -LiteralPath " + path + ") { Remove-Item -LiteralPath " + path + " -Force }\n" +
			"[IO.File]::WriteAllText(" + path + ", " + content + ")"
	}
	write := func(name, content string) string { return writeExpr(name, psQuote(content)) }
	// $acl lets in only administrators and the system, and whom others adds.
	makeDir := func(path, others string) string {
		return "$acl = New-Object Security.AccessControl.DirectorySecurity\n" +
			"$acl.SetSecurityDescriptorSddlForm('O:BAG:BAD:PAI(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)" + others + "')\n" +
			"[void][IO.Directory]::CreateDirectory('" + path + "', $acl)"
	}
	refuse := func(path, deep string) string {
		return "if (Test-Unsafe '" + path + "' " + deep + ") { throw 'Someone who is not an administrator can change what is in " + path + ".' }"
	}
	install := "Install-Project -project cinc"
	if opts.BootstrapVersion != "" {
		install += " -version " + psQuote(opts.BootstrapVersion)
	}
	lines := []string{
		"$ErrorActionPreference = 'Stop'",
		"$ProgressPreference = 'SilentlyContinue'",
		"try {",
		readLine("key"),
		// Made here if it's missing, so that nobody else can make it before the
		// installer does. Users can read it, as they can other programs.
		makeDir(windowsInstallDir, "(A;OICI;0x1200a9;;;BU)"),
		testUnsafe + refuse(windowsInstallDir, "$false"),
		"[Net.ServicePointManager]::SecurityProtocol = [Net.ServicePointManager]::SecurityProtocol -bor [Net.SecurityProtocolType]::Tls12",
		say("Downloading the Cinc Client installer"),
		"$installer = (New-Object Net.WebClient).DownloadString(" + psQuote(opts.BootstrapURL) + ")",
		say("Installing Cinc Client"),
		". ([scriptblock]::Create($installer)) | Out-Null",
		// The installer reports with Write-Host, which PowerShell would also
		// add to stderr as XML, after any error.
		install + " 6>&1 | Out-Host",
		say("Configuring Cinc Client"),
		refuse(WindowsConfigDir, "$true"),
		// Only administrators and the system, before the key goes in. Then
		// it's checked again, because nobody can add anything any more.
		makeDir(WindowsConfigDir, ""),
		"Set-Acl -LiteralPath '" + WindowsConfigDir + "' -AclObject $acl",
		"if (Get-ChildItem -LiteralPath '" + WindowsConfigDir + "' -Force) { $out = icacls.exe '" + WindowsConfigDir + `\*' /reset /T /Q; if ($LASTEXITCODE -ne 0) { throw "Resetting the permissions in ` + WindowsConfigDir + ` failed: $out" } }`,
		refuse(WindowsConfigDir, "$true"),
		writeExpr("client.pem", "$key"),
		write("client.rb", clientRB(opts, "C:/cinc/client.pem", "C:/cinc/trusted_certs")),
		write("first-boot.json", firstBoot),
	}
	if len(opts.TrustedCerts) > 0 {
		lines = append(lines, "[void][IO.Directory]::CreateDirectory('"+WindowsConfigDir+`\trusted_certs')`)
		for _, cert := range opts.TrustedCerts {
			lines = append(lines, write(`trusted_certs\`+cert.Name, cert.PEM))
		}
	}
	lines = append(lines,
		say("Running Cinc Client for the first time"),
		"$env:Path = "+windowsPath,
		"$client = Get-Command cinc-client -CommandType Application -ErrorAction SilentlyContinue | Select-Object -First 1",
		"if (!$client) { throw 'Cinc Client is not on the PATH after installing it.' }",
		"& $client.Path -c '"+WindowsConfigDir+`\client.rb' -j '`+WindowsConfigDir+`\first-boot.json'`,
		"if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }",
	)
	if opts.Interval != 0 {
		lines = append(lines, say("Scheduling Cinc Client"), windowsSchedule(opts.Interval))
	}
	return strings.Join(append(lines,
		"exit 0",
		"} catch {",
		"[Console]::Error.WriteLine($_.ToString())",
		"exit 1",
		"}"), "\n")
}

// windowsSchedule is scheduleCommands for a Windows host. The task has the name
// that Cinc Client's chef_client_scheduled_task resource gives it, so a
// cookbook that uses it takes this schedule over.
func windowsSchedule(interval time.Duration) string {
	return fmt.Sprintf(`[void][IO.Directory]::CreateDirectory('%[1]s\log')
$action = New-ScheduledTaskAction -Execute "$env:SystemRoot\System32\cmd.exe" -Argument ('/s /c ""{0}" -L %[1]s\log\client.log -c %[1]s\client.rb"' -f $client.Path)
$every = New-TimeSpan -Seconds %[2]d
$trigger = New-ScheduledTaskTrigger -Once -At (Get-Date).Add($every) -RepetitionInterval $every -RandomDelay (New-TimeSpan -Seconds %[3]d)
$system = New-ScheduledTaskPrincipal -UserId 'S-1-5-18' -LogonType ServiceAccount -RunLevel Highest
$settings = New-ScheduledTaskSettingsSet -StartWhenAvailable -AllowStartIfOnBatteries -DontStopIfGoingOnBatteries
[void](Register-ScheduledTask -TaskName 'cinc-client' -Action $action -Trigger $trigger -Principal $system -Settings $settings -Force)`,
		WindowsConfigDir, int(interval.Seconds()), int(min(maxSplay, interval/2).Seconds()))
}
