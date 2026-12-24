package cmd

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"

	"github.com/cinc-project/cinc-cli/cli/remote"
)

// strangerRunner is a host known_hosts doesn't list until its key is added.
type strangerRunner struct {
	path string
	key  ssh.PublicKey
	runs int
	opts remote.SSHOptions
}

func (r *strangerRunner) Run(_ context.Context, target remote.Target, _ string, opts remote.SSHOptions) remote.CommandResult {
	r.opts = opts
	if data, _ := os.ReadFile(r.path); strings.Contains(string(data), target.Host) {
		r.runs++
		return remote.CommandResult{Host: target.Host}
	}
	return remote.CommandResult{
		Host: target.Host, ExitCode: 255, Reason: remote.ReasonUnknownHostKey,
		Error: target.Host + " isn't in your known_hosts file", Hint: "HINT-unknown",
		UnknownHostKey: remote.NewUnknownHostKey(r.path, target.Host, r.key),
	}
}

func bootstrapStranger(t *testing.T, tty bool, answer string) (r *strangerRunner, out, errOut string, err error) {
	t.Helper()
	swapTTY(t, tty)
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	key, err := ssh.NewPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	r = &strangerRunner{path: filepath.Join(t.TempDir(), "known_hosts"), key: key}
	useRunner(t, r)
	srv := bootstrapClientServer(t, new(bool))
	// Without a terminal, bootstrap needs a known_hosts file up front, which
	// the empty HOME lacks. The runner ignores the flag.
	args := []string{"node", "bootstrap", "web01.example.com", "--node-name", "web01",
		"--ssh-user", "ubuntu", "--config", writeCommandConfig(t, srv.URL)}
	if !tty {
		args = append(args, "--no-host-key-verify")
	}
	out, errOut, err = runNodeWithStdin(t, answer, args...)
	return r, out, errOut, err
}

func TestNodeBootstrapOffersToTrustAnUnknownHost(t *testing.T) {
	r, out, errOut, err := bootstrapStranger(t, true, "y\n")
	if err != nil {
		t.Fatalf("bootstrap: %v", err)
	}
	for _, want := range []string{
		"web01.example.com", ssh.FingerprintSHA256(r.key), "ED25519",
		"ssh-keygen -lf /etc/ssh/ssh_host_ed25519_key.pub", "[y/N]",
	} {
		if !strings.Contains(errOut, want) {
			t.Errorf("the prompt should show %q, got:\n%s", want, errOut)
		}
	}
	if r.runs == 0 {
		t.Error("bootstrap didn't go on after the host was trusted")
	}
	if !r.opts.NewKnownHosts {
		t.Error("a missing known_hosts should mean an unknown host, which we can offer to trust")
	}
	if want := "Bootstrapped node \"web01\" on web01.example.com\n"; out != want {
		t.Errorf("stdout = %q, want %q: prompts belong on stderr", out, want)
	}
}

func TestNodeBootstrapTrustsNothingWithoutAYes(t *testing.T) {
	for name, answer := range map[string]string{"enter": "\n", "no": "n\n", "end of input": ""} {
		t.Run(name, func(t *testing.T) {
			r, _, _, err := bootstrapStranger(t, true, answer)
			wantErrMentions(t, err, "HINT-unknown")
			if _, serr := os.Stat(r.path); serr == nil || r.runs != 0 {
				t.Error("the host was trusted without a yes")
			}
		})
	}
}

func TestNodeBootstrapNeverTrustsAHostWithoutATerminal(t *testing.T) {
	r, _, errOut, err := bootstrapStranger(t, false, "y\n")
	wantErrMentions(t, err, "HINT-unknown")
	if strings.Contains(errOut, "[y/N]") || r.runs != 0 {
		t.Errorf("prompted or connected without a terminal:\n%s", errOut)
	}
}
