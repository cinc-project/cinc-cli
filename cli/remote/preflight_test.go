package remote

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
)

// TestBootstrapCheckReportsWhatIsMissing runs the real check under sh with a
// PATH holding only the stubs each case names.
func TestBootstrapCheckReportsWhatIsMissing(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh")
	}
	for name, tc := range map[string]struct {
		tools map[string]string
		sudo  bool
		want  []string
	}{
		"ready":                 {map[string]string{"curl": "exit 0", "bash": "exit 0", "sudo": "exit 0"}, true, nil},
		"no curl":               {map[string]string{"bash": "exit 0", "sudo": "exit 0"}, true, []string{"curl"}},
		"sudo wants a password": {map[string]string{"curl": "exit 0", "bash": "exit 0", "sudo": "exit 1"}, true, []string{NeedPasswordlessSudo}},
		"no sudo at all":        {map[string]string{"curl": "exit 0", "bash": "exit 0"}, true, []string{"sudo"}},
		"sudo not used":         {map[string]string{"curl": "exit 0", "bash": "exit 0"}, false, nil},
		"nothing":               {nil, true, []string{"curl", "bash", "sudo"}},
	} {
		t.Run(name, func(t *testing.T) {
			bin := t.TempDir()
			// The check itself is started through sh, as sshd would.
			if err := os.Symlink(sh, filepath.Join(bin, "sh")); err != nil {
				t.Fatal(err)
			}
			for tool, body := range tc.tools {
				if err := os.WriteFile(filepath.Join(bin, tool), []byte("#!"+sh+"\n"+body+"\n"), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			cmd := exec.Command(sh, "-c", BootstrapCheck(tc.sudo))
			cmd.Env = []string{"PATH=" + bin}
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("check failed: %v\n%s", err, out)
			}
			if got := MissingFromCheck(string(out)); !slices.Equal(got, tc.want) {
				t.Errorf("missing = %q, want %q\n%s", got, tc.want, out)
			}
		})
	}
}
