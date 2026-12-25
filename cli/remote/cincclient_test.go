package remote

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// TestCincClientCommand runs the command with stand-ins for the programs it
// looks for, in the shell of the system the tests run on.
func TestCincClientCommand(t *testing.T) {
	windows := runtime.GOOS == "windows"
	ext, script := "", "#!/bin/sh\necho \"%s $*\"\nexit 3\n"
	if windows {
		ext, script = ".bat", "@echo %s %%*\r\n@exit /b 3\r\n"
	}
	for name, tc := range map[string]struct {
		installed []string
		whyRun    bool
		wants     []string
		exit      int
	}{
		"cinc":            {[]string{"cinc-client", "chef-client"}, false, []string{"cinc-client"}, 3},
		"chef":            {[]string{"chef-client"}, false, []string{"chef-client"}, 3},
		"why-run":         {[]string{"cinc-client"}, true, []string{"cinc-client", "--why-run"}, 3},
		"neither of them": {nil, false, nil, -1},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			programs := tc.installed
			if !windows {
				// sudo runs what it's given, after its -n.
				sudo := "#!/bin/sh\n[ \"$1\" = -n ] || exit 9\nshift\nexec \"$@\"\n"
				if err := os.WriteFile(filepath.Join(dir, "sudo"), []byte(sudo), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			for _, p := range programs {
				if err := os.WriteFile(filepath.Join(dir, p+ext), []byte(strings.Replace(script, "%s", p, 1)), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			if windows {
				t.Setenv("PATH", dir+";"+os.Getenv("SystemRoot")+`\System32`)
			} else {
				t.Setenv("PATH", dir+":/usr/bin:/bin")
			}
			out, code := runShell(t, CincClientCommand(windows, tc.whyRun))
			if (tc.exit >= 0 && code != tc.exit) || (tc.exit < 0 && code == 0) {
				t.Errorf("exit = %d, want %d:\n%s", code, tc.exit, out)
			}
			for _, want := range tc.wants {
				if !strings.Contains(out, want) {
					t.Errorf("missing %q in:\n%s", want, out)
				}
			}
			if tc.exit < 0 && !windows && !strings.Contains(out, "not installed") {
				t.Errorf("it should say Cinc Client isn't there:\n%s", out)
			}
		})
	}
}

// runShell runs command as a login shell gets it from sshd or WinRM.
func runShell(t *testing.T, command string) (string, int) {
	t.Helper()
	cmd := shellCommand(command)
	out, _ := cmd.CombinedOutput()
	if cmd.ProcessState == nil {
		t.Fatalf("couldn't run %q", command)
	}
	return string(out), cmd.ProcessState.ExitCode()
}
