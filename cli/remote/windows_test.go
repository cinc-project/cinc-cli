package remote

import (
	"encoding/base64"
	"slices"
	"strings"
	"testing"
	"time"
)

func windowsTestOptions() BootstrapOptions {
	opts := bootstrapTestOptions()
	opts.Windows = true
	return opts
}

func TestWindowsBootstrapScript(t *testing.T) {
	opts := windowsTestOptions()
	opts.BootstrapVersion = "18.1.0"
	opts.RunList = []string{"recipe[base]"}
	opts.Interval = 30 * time.Minute
	opts.TrustedCerts = []TrustedCert{{Name: "ca.crt", PEM: "THE CA"}}
	script, err := BootstrapCommand(opts)
	if err != nil {
		t.Fatal(err)
	}
	wantAll(t, "the script", script,
		DefaultWindowsBootstrapURL, "-version '18.1.0'", `WriteAllText('C:\cinc\client.pem', $key)`,
		"client_key ''C:/cinc/client.pem''", "authentication_protocol_version ''1.3''", "trusted_certs_dir ''C:/cinc/trusted_certs''", `trusted_certs\ca.crt', 'THE CA')`,
		"recipe[base]", "-Seconds 1800", "-Seconds 300", "-TaskName 'cinc-client'")
	// Windows can log scripts.
	if strings.Contains(script, "PRIVATE KEY") || strings.Contains(script, "secret") {
		t.Errorf("the script has the node's key:\n%s", script)
	}
	if strings.Contains(script, "sudo") || strings.Contains(script, "/etc/cinc") {
		t.Errorf("the script is for Linux:\n%s", script)
	}
	acl, key := strings.Index(script, "Set-Acl"), strings.Index(script, "client.pem'")
	if acl < 0 || acl > key {
		t.Error("the key is written before others are kept out of its folder")
	}

	opts.Interval = 0
	if script, err = BootstrapCommand(opts); err != nil || strings.Contains(script, "ScheduledTask") {
		t.Errorf("a schedule nobody asked for (%v)", err)
	}
}

func TestWindowsBootstrapRefuses(t *testing.T) {
	for want, change := range map[string]func(*BootstrapOptions){
		"--interval": func(o *BootstrapOptions) { o.Interval = 32 * 24 * time.Hour },
		"a:b.crt":    func(o *BootstrapOptions) { o.TrustedCerts = []TrustedCert{{Name: "a:b.crt"}} },
	} {
		opts := windowsTestOptions()
		change(&opts)
		if err := ValidateBootstrapOptions(opts); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("err = %v, want one about %s", err, want)
		}
	}
}

// Any of these quotes ends a PowerShell string, and what follows would run.
func TestPSQuote(t *testing.T) {
	if got, want := psQuote("a'b\u2019c\u201ad $(x)"), "'a''b\u2019\u2019c\u201a\u201ad $(x)'"; got != want {
		t.Errorf("psQuote = %s, want %s", got, want)
	}
}

func TestWindowsBootstrapExec(t *testing.T) {
	for name, command := range map[string]string{"exec": WindowsBootstrapExec, "check": WindowsBootstrapCheck()} {
		// The most that cmd.exe takes.
		if len(command) > 8191 {
			t.Errorf("%s is %d characters", name, len(command))
		}
	}
	var got []string
	for line := range strings.Lines(string(WindowsBootstrapStdin("é\nx", "key\n"))) {
		raw, err := base64.StdEncoding.DecodeString(strings.TrimSuffix(line, ".\r\n"))
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, string(raw))
	}
	if !slices.Equal(got, []string{"é\nx", "key\n"}) {
		t.Errorf("stdin = %q", got)
	}
}
