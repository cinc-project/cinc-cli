package cmd

import (
	"strings"
	"testing"
	"time"

	"github.com/cinc-project/cinc-cli/cli/remote"
)

func TestNodeBootstrapInterval(t *testing.T) {
	runner := &recordingRunner{result: remote.CommandResult{Stdout: "ok\n"}}
	useRunner(t, runner)
	srv := bootstrapClientServer(t, new(bool))
	out, err := runNode(t, "node", "bootstrap", "web01.example.com", "--node-name", "web01", "--ssh-user", "ubuntu",
		"--interval", "30m", "--config", writeCommandConfig(t, srv.URL), "--no-host-key-verify")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "Cinc Client will run there every 30m\n") {
		t.Errorf("stdout should confirm the schedule, got:\n%s", out)
	}
	script := string(runner.calls[len(runner.calls)-1].opts.Stdin)
	if !strings.Contains(script, "OnUnitActiveSec=1800s") {
		t.Errorf("the script doesn't schedule Cinc Client:\n%s", script)
	}
}

func TestNodeBootstrapRejectsAShortIntervalBeforeCreatingClient(t *testing.T) {
	runner := &recordingRunner{}
	useRunner(t, runner)
	created := false
	srv := bootstrapClientServer(t, &created)
	_, err := runNode(t, "node", "bootstrap", "web01.example.com", "--node-name", "web01", "--ssh-user", "ubuntu",
		"--interval", "30s", "--config", writeCommandConfig(t, srv.URL), "--no-host-key-verify")
	wantErrMentions(t, err, "--interval 30s", "--interval 30m")
	if created || len(runner.calls) != 0 {
		t.Error("a bad --interval should be refused before anything happens")
	}
}

func TestShortDuration(t *testing.T) {
	for d, want := range map[time.Duration]string{
		30 * time.Minute: "30m", time.Hour: "1h", 90 * time.Minute: "1h30m",
		90 * time.Second: "1m30s", 10 * time.Hour: "10h", 10 * time.Minute: "10m",
	} {
		if got := shortDuration(d); got != want {
			t.Errorf("shortDuration(%v) = %q, want %q", d, got, want)
		}
	}
}
