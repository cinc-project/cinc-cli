package cmd

import (
	"context"
	"strings"
	"testing"

	"github.com/cinc-project/cinc-cli/cli/remote"
)

// talkingRunner prints lines while it runs.
type talkingRunner struct{ lines []string }

func (r talkingRunner) Run(_ context.Context, target remote.Target, _ string, opts remote.SSHOptions) remote.CommandResult {
	for _, line := range r.lines {
		if opts.OnOutput != nil {
			opts.OnOutput(line)
		}
	}
	return remote.CommandResult{Host: target.Host, Stdout: strings.Join(r.lines, "\n")}
}

func TestNodeBootstrapShowsProgressOnStderr(t *testing.T) {
	useRunner(t, talkingRunner{lines: []string{
		"cinc-bootstrap: Installing Cinc Client", "Unpacking \x1b[2Jcinc",
	}})
	srv := bootstrapClientServer(t, new(bool))
	for name, tc := range map[string]struct {
		flags []string
		want  string
	}{
		"steps":   {nil, "web01.example.com: Connecting\nweb01.example.com: Installing Cinc Client\n"},
		"verbose": {[]string{"-v"}, "web01.example.com: Connecting\nweb01.example.com: Installing Cinc Client\nweb01.example.com: Unpacking cinc\n"},
	} {
		t.Run(name, func(t *testing.T) {
			args := append([]string{"node", "bootstrap", "web01.example.com", "--node-name", "web01", "--ssh-user", "ubuntu",
				"--config", writeCommandConfig(t, srv.URL), "--no-host-key-verify"}, tc.flags...)
			out, errOut, err := runNodeWithStdin(t, "", args...)
			if err != nil {
				t.Fatal(err)
			}
			if errOut != tc.want {
				t.Errorf("stderr = %q, want %q", errOut, tc.want)
			}
			if want := "Bootstrapped node \"web01\" on web01.example.com\n"; out != want {
				t.Errorf("stdout = %q, want %q", out, want)
			}
		})
	}
}
