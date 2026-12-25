package cmd

import (
	"bufio"
	"context"
	"encoding/pem"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	cinc "github.com/cinc-project/cinc-api"
	"github.com/spf13/cobra"

	"github.com/cinc-project/cinc-cli/cli/client"
	"github.com/cinc-project/cinc-cli/cli/config"
	"github.com/cinc-project/cinc-cli/cli/remote"
)

const goodHost = "cinc-server-fact package deb\ncinc-server-fact machine x86_64\ncinc-server-fact systemd yes\n"

// scriptedRunner answers the check with facts, and the scripts after it with
// results.
type scriptedRunner struct {
	facts   string
	results []remote.CommandResult
	scripts []string
}

func (r *scriptedRunner) Run(_ context.Context, target remote.Target, command string, opts remote.SSHOptions) remote.CommandResult {
	if command != remote.ServerExec {
		return remote.CommandResult{ExitCode: 1, Error: "unexpected command " + command}
	}
	r.scripts = append(r.scripts, string(opts.Stdin))
	if len(r.scripts) == 1 {
		return remote.CommandResult{Host: target.Host, Stdout: r.facts}
	}
	if i := len(r.scripts) - 2; i < len(r.results) {
		return r.results[i]
	}
	return remote.CommandResult{Host: target.Host}
}

// serverCreateSetup fakes the host, the releases and the new server. consoleErr
// is what looking for the console's package says.
func serverCreateSetup(t *testing.T, consoleErr error) (*scriptedRunner, string) {
	t.Helper()
	r := &scriptedRunner{facts: goodHost}
	useRunner(t, r)
	oldFind, oldLookup, oldConnect := findPackage, lookupHost, connectNew
	t.Cleanup(func() { findPackage, lookupHost, connectNew = oldFind, oldLookup, oldConnect })
	findPackage = func(_ context.Context, project, version string, _ remote.ServerFacts) (*remote.Package, error) {
		if project == "cinc-console" && consoleErr != nil {
			return nil, consoleErr
		}
		return &remote.Package{Version: "v9.9.9", File: project + ".deb", URL: "https://example.com/" + project + ".deb", SHA256: "abc"}, nil
	}
	lookupHost = func(_ context.Context, name string) ([]string, error) {
		if name == "nowhere" {
			return nil, errors.New("no such host")
		}
		return []string{"10.0.0.5"}, nil
	}
	connectNew = func(*cobra.Command, *bufio.Reader, string, string, string, bool) (*cinc.Client, error) {
		return nil, nil
	}
	return r, t.TempDir()
}

func serverCreate(t *testing.T, dir string, args ...string) (string, error) {
	t.Helper()
	return runNode(t, append([]string{
		"server", "create", "--config", filepath.Join(dir, "credentials"), "--key-file", filepath.Join(dir, "alice.pem"),
		"--no-host-key-verify", "--ssh-password", "x",
	}, args...)...)
}

func TestServerCreate(t *testing.T) {
	r, dir := serverCreateSetup(t, nil)
	args := []string{"root@chef.example.com", "--org", "myorg", "--user", "alice", "--console", "--user-password", "secret99"}
	out, err := serverCreate(t, dir, args...)
	if err != nil {
		t.Fatal(err)
	}
	wantAll := func(what, got string, wants ...string) {
		t.Helper()
		for _, want := range wants {
			if !strings.Contains(got, want) {
				t.Errorf("%s: missing %q in:\n%s", what, want, got)
			}
		}
	}
	wantAll("output", out, "https://chef.example.com/organizations/myorg", "https://chef.example.com:8443", "node bootstrap")
	if strings.Contains(out, "secret99") {
		t.Error("the output has the password")
	}
	if len(r.scripts) != 3 {
		t.Fatalf("ran %d scripts, want the check, the server and the console", len(r.scripts))
	}
	key, err := os.ReadFile(filepath.Join(dir, "alice.pem"))
	if err != nil {
		t.Fatal(err)
	}
	wantAll("server script", r.scripts[1], strings.TrimSpace(string(key)), "secret99", "cinc-server-ng.deb")
	wantAll("console script", r.scripts[2], "cinc-console.deb")
	cfg, err := config.Load(filepath.Join(dir, "credentials"))
	if err != nil {
		t.Fatal(err)
	}
	if p := cfg.Profiles["default"]; p.ServerURL != "https://chef.example.com" || p.Org != "myorg" || p.ClientName != "alice" || p.KeyPath != filepath.Join(dir, "alice.pem") {
		t.Errorf("profile = %+v", p)
	}

	// Again, as after a failure: same key, and nothing to install.
	*r = scriptedRunner{facts: goodHost + "cinc-server-fact server installed\ncinc-server-fact console installed\n"}
	if _, err := serverCreate(t, dir, args...); err != nil {
		t.Fatal(err)
	}
	wantAll("second server script", r.scripts[1], strings.TrimSpace(string(key)))
	if strings.Contains(r.scripts[1]+r.scripts[2], ".deb'") {
		t.Error("the second run installed a package again")
	}
}

func TestServerCreateFailures(t *testing.T) {
	ok := []string{"root@chef.example.com", "--org", "myorg", "--user", "alice"}
	console := append([]string{"--console", "--user-password", "secret99"}, ok...)
	failed := remote.CommandResult{ExitCode: 1, Error: "Process exited with status 1", Stderr: "dnf is on fire\n"}
	for name, tc := range map[string]struct {
		args    []string
		facts   string
		results []remote.CommandResult
		noPkg   bool
		wants   []string
		scripts int
	}{
		"no organization":  {args: ok[:1], wants: []string{"--org"}},
		"bad organization": {args: []string{"root@h", "--org", "My Org", "--user", "alice"}, wants: []string{"My Org", "lowercase"}},
		"superuser":        {args: []string{"root@h", "--org", "o", "--user", "pivotal"}, wants: []string{"superuser"}},
		"two ssh users":    {args: append([]string{"--ssh-user", "ops"}, ok...), wants: []string{"--ssh-user", "Pass just one"}},
		"unknown name":     {args: append([]string{"--server-name", "nowhere"}, ok...), wants: []string{"nowhere", "--server-name", "haven't changed anything"}},
		"short password":   {args: append([]string{"--user-password", "x"}, ok...), wants: []string{"6 characters"}},
		"no sudo":          {args: ok, facts: "cinc-bootstrap-needs passwordless-sudo\n", wants: []string{"sudo", "NOPASSWD"}, scripts: 1},
		"no packages for":  {args: ok, facts: "cinc-server-fact machine x86_64\n", wants: []string{"neither apt nor dnf"}, scripts: 1},
		"architecture":     {args: ok, facts: strings.Replace(goodHost, "x86_64", "riscv64", 1), wants: []string{"riscv64"}, scripts: 1},
		"container":        {args: ok, facts: strings.Replace(goodHost, "cinc-server-fact systemd yes\n", "", 1), wants: []string{"systemd"}, scripts: 1},
		"port 443":         {args: ok, facts: goodHost + "cinc-server-fact busy 443\n", wants: []string{"443", "haven't changed anything"}, scripts: 1},
		"port 8443":        {args: console, facts: goodHost + "cinc-server-fact busy 8443\n", wants: []string{"8443", "--no-console"}, scripts: 1},
		"no console yet":   {args: console, noPkg: true, wants: []string{"web console", "no package", "haven't changed anything"}, scripts: 1},
		"no password":      {args: append([]string{"--console"}, ok...), wants: []string{"--user-password"}, scripts: 1},
		"install fails":    {args: ok, results: []remote.CommandResult{failed}, wants: []string{"dnf is on fire", "same command again"}, scripts: 2},
		"console fails":    {args: console, results: []remote.CommandResult{{}, failed}, wants: []string{"server is ready", "dnf is on fire"}, scripts: 3},
	} {
		t.Run(name, func(t *testing.T) {
			var consoleErr error
			if tc.noPkg {
				consoleErr = remote.ErrNoPackage
			}
			r, dir := serverCreateSetup(t, consoleErr)
			r.results = tc.results
			if tc.facts != "" {
				r.facts = tc.facts
			}
			_, err := serverCreate(t, dir, tc.args...)
			wantErrMentions(t, err, tc.wants...)
			if len(r.scripts) != tc.scripts {
				t.Errorf("ran %d scripts, want %d", len(r.scripts), tc.scripts)
			}
		})
	}
}

// The key goes to the host, so it mustn't be one that another server trusts,
// and a profile for another server mustn't be lost.
func TestServerCreateKeepsWhatIsThere(t *testing.T) {
	args := []string{"root@chef.example.com", "--org", "myorg", "--user", "alice"}
	t.Run("key", func(t *testing.T) {
		r, dir := serverCreateSetup(t, nil)
		if err := os.WriteFile(filepath.Join(dir, "alice.pem"), []byte("another server's"), 0o600); err != nil {
			t.Fatal(err)
		}
		_, err := serverCreate(t, dir, args...)
		wantErrMentions(t, err, "already a key", "--key-file")
		if len(r.scripts) > 0 {
			t.Error("something ran on the host")
		}
	})
	t.Run("profile", func(t *testing.T) {
		r, dir := serverCreateSetup(t, nil)
		const other = "[default]\nchef_server_url = \"https://other.example.com/organizations/myorg\"\nclient_name = \"alice\"\nclient_key = \"/x.pem\"\n"
		if err := os.WriteFile(filepath.Join(dir, "credentials"), []byte(other), 0o600); err != nil {
			t.Fatal(err)
		}
		_, err := serverCreate(t, dir, args...)
		wantErrMentions(t, err, "already have a profile", "--profile")
		if len(r.scripts) > 0 {
			t.Error("something ran on the host")
		}
	})
	const profile = "[default]\nchef_server_url = \"https://chef.example.com/organizations/myorg\"\nclient_name = \"alice\"\nclient_key = "
	t.Run("key in the profile", func(t *testing.T) {
		r, dir := serverCreateSetup(t, nil)
		if err := os.WriteFile(filepath.Join(dir, "credentials"), []byte(profile+"\"\"\"-----BEGIN PRIVATE KEY-----\nSECRET\n\"\"\"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		_, err := serverCreate(t, dir, args...)
		wantErrMentions(t, err, "client_key", "--profile")
		if err != nil && strings.Contains(err.Error(), "SECRET") {
			t.Errorf("the error shows the key: %v", err)
		}
		if len(r.scripts) > 0 {
			t.Error("something ran on the host")
		}
	})
	t.Run("key beside the profile", func(t *testing.T) {
		r, dir := serverCreateSetup(t, nil)
		private, _, err := cinc.GenerateKeyPair()
		if err != nil {
			t.Fatal(err)
		}
		if err := errors.Join(
			os.WriteFile(filepath.Join(dir, "credentials"), []byte(profile+"\"alice.pem\"\n"), 0o600),
			os.WriteFile(filepath.Join(dir, "alice.pem"), []byte(private), 0o600),
		); err != nil {
			t.Fatal(err)
		}
		if _, err := serverCreate(t, dir, args...); err != nil {
			t.Fatal(err)
		}
		if len(r.scripts) != 2 || !strings.Contains(r.scripts[1], strings.TrimSpace(private)) {
			t.Error("the profile's key wasn't used")
		}
	})
}

// A certificate is only trusted without asking if it's the one SSH brought.
func TestConnectToNewServer(t *testing.T) {
	old := checkServer
	checkServer = client.CheckServer
	defer func() { checkServer = old }()
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"username":"alice"}`))
	}))
	defer srv.Close()
	own := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw}))
	for name, tc := range map[string]struct {
		cert       string
		unverified bool
		answer     string // on a terminal, unless it's empty
		want       string
	}{
		"the same certificate": {cert: own},
		"another one":          {cert: strings.Replace(own, "MII", "MIJ", 1), want: "something else answers"},
		"none":                 {want: "something else answers"},
		"unverified host":      {cert: own, unverified: true, want: "--no-host-key-verify"},
		"unverified, said no":  {cert: own, unverified: true, answer: "n\n", want: "haven't trusted"},
		"unverified, said yes": {cert: own, unverified: true, answer: "y\n"},
		"unverified, mismatch": {unverified: true, answer: "y\n", want: "something else answers"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("HOME", t.TempDir())
			dir := t.TempDir()
			cfg, key := filepath.Join(dir, "credentials"), filepath.Join(dir, "alice.pem")
			private, _, err := cinc.GenerateKeyPair()
			if err != nil {
				t.Fatal(err)
			}
			if err := writeKeyFile(key, private); err != nil {
				t.Fatal(err)
			}
			p, err := config.NewProfile(srv.URL+"/organizations/myorg", "alice", key, "", "")
			if err != nil {
				t.Fatal(err)
			}
			if err := config.WriteProfile(cfg, "default", p); err != nil {
				t.Fatal(err)
			}
			cmd := newRootCmd()
			cmd.SetContext(context.Background())
			oldTTY := stdinIsTTY
			stdinIsTTY = func() bool { return tc.answer != "" }
			defer func() { stdinIsTTY = oldTTY }()
			_, err = connectToNewServer(cmd, bufio.NewReader(strings.NewReader(tc.answer)), cfg, "default", tc.cert, !tc.unverified)
			if tc.want == "" && err != nil {
				t.Error(err)
			} else if tc.want != "" {
				wantErrMentions(t, err, tc.want)
				if files, _ := filepath.Glob(filepath.Join(dir, "trusted_certs", "*")); len(files) > 0 {
					t.Errorf("trusted it anyway: %v", files)
				}
			}
		})
	}
}
