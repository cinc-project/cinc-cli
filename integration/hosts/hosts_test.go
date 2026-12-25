package hosts

import (
	"bufio"
	"bytes"
	"crypto/tls"
	"errors"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// machine is the host the tests change, and the cinc binary that does it.
type machine struct {
	host, user, key, knownHosts string
	bin, home                   string
}

func newMachine(t *testing.T) *machine {
	t.Helper()
	m := &machine{
		host: os.Getenv("CINC_TEST_SSH_HOST"), user: os.Getenv("CINC_TEST_SSH_USER"),
		key: os.Getenv("CINC_TEST_SSH_KEY"), knownHosts: os.Getenv("CINC_TEST_SSH_KNOWN_HOSTS"),
		bin: os.Getenv("CINC_BIN"), home: t.TempDir(),
	}
	if m.host == "" {
		t.Skip("CINC_TEST_SSH_HOST isn't set. See start-vm.sh, and don't use a machine you want to keep.")
	}
	if m.bin == "" {
		m.bin = filepath.Join(t.TempDir(), "cinc")
		if out, err := exec.Command("go", "build", "-C", "../..", "-o", m.bin, "./apps/cinc").CombinedOutput(); err != nil {
			t.Fatalf("building cinc: %v\n%s", err, out)
		}
	}
	known, err := os.ReadFile(m.knownHosts)
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(
		os.Mkdir(filepath.Join(m.home, ".ssh"), 0o700),
		os.WriteFile(filepath.Join(m.home, ".ssh", "known_hosts"), known, 0o600),
	); err != nil {
		t.Fatal(err)
	}
	return m
}

func (m *machine) command(args ...string) *exec.Cmd {
	cmd := exec.Command(m.bin, args...)
	cmd.Dir = m.home
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "HOME=") && !strings.HasPrefix(kv, "CINC_") && !strings.HasPrefix(kv, "SSH_") {
			cmd.Env = append(cmd.Env, kv)
		}
	}
	cmd.Env = append(cmd.Env, "HOME="+m.home)
	return cmd
}

// overSSH adds the flags that log in to the machine.
func (m *machine) overSSH(args ...string) []string {
	return append(args, "--ssh-user", m.user, "--ssh-identity-file", m.key)
}

// cinc runs cinc, and returns everything it printed.
func (m *machine) cinc(args ...string) (string, error) {
	out, err := m.command(args...).CombinedOutput()
	return string(out), err
}

func (m *machine) mustCinc(t *testing.T, args ...string) string {
	t.Helper()
	out, err := m.cinc(args...)
	if err != nil {
		t.Fatalf("cinc %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return out
}

// interruptAt runs cinc and presses Ctrl-C when it says it's at step.
func (m *machine) interruptAt(t *testing.T, step string, args ...string) string {
	t.Helper()
	cmd := m.command(args...)
	stderr, err := cmd.StderrPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	interrupted := false
	lines := bufio.NewScanner(io.TeeReader(stderr, &out))
	for lines.Scan() {
		if !interrupted && strings.Contains(lines.Text(), step) {
			interrupted = true
			// Well into the step, rather than between two.
			time.Sleep(2 * time.Second)
			if err := cmd.Process.Signal(os.Interrupt); err != nil {
				t.Fatal(err)
			}
		}
	}
	err = cmd.Wait()
	if !interrupted {
		t.Fatalf("it never got to %q: %v\n%s", step, err, out.String())
	}
	if err == nil {
		t.Fatalf("it succeeded after an interrupt at %q:\n%s", step, out.String())
	}
	return out.String()
}

// on runs a command on the machine itself.
func (m *machine) on(t *testing.T, command string) string {
	t.Helper()
	out, err := exec.Command("ssh", "-i", m.key, "-o", "UserKnownHostsFile="+m.knownHosts, "-o", "BatchMode=yes", "-o", "LogLevel=ERROR",
		m.user+"@"+m.host, command+" 2>&1").Output()
	if err != nil {
		t.Errorf("on the machine, %s: %v\n%s", command, err, out)
	}
	return strings.TrimSpace(string(out))
}

func wantContains(t *testing.T, out string, wants ...string) {
	t.Helper()
	for _, want := range wants {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
}

// TestLinuxHost takes a fresh machine from nothing to a Cinc Server with a node
// that runs Cinc Client on a schedule: the same machine, which saves a second.
// The steps build on each other, so it stops at the first that fails.
func TestLinuxHost(t *testing.T) {
	m := newMachine(t)
	step := func(name string, run func(t *testing.T)) {
		if !t.Run(name, run) {
			t.FailNow()
		}
	}

	step("the machine is a fair test", func(t *testing.T) {
		if m.on(t, "if command -v getenforce >/dev/null; then getenforce; fi") == "" {
			return // not a Red Hat system
		}
		if got := m.on(t, "getenforce; systemctl is-active firewalld"); got != "Enforcing\nactive" {
			t.Errorf("SELinux and firewalld: %q", got)
		}
	})

	create := m.overSSH("server", "create", m.host, "--org", "acme", "--user", "alice", "--user-password", "correct-horse")
	// An interrupt has to end what runs as root too, or the next try finds the
	// package manager busy.
	allStopped := func(t *testing.T) {
		t.Helper()
		if got := m.on(t, "pgrep -af '[L]ock::Timeout=300|[d]nf install|[i]nstall.sh|/tmp/tmp[.]' || true"); got != "" {
			t.Errorf("still running after the interrupt:\n%s", got)
		}
	}
	step("server create, interrupted", func(t *testing.T) {
		if out := m.interruptAt(t, "Installing cinc-server-ng", append(create, "--no-console")...); strings.Contains(out, "hasn't confirmed") {
			t.Errorf("the machine didn't stop in time:\n%s", out)
		}
		allStopped(t)
	})
	console := true
	step("server create", func(t *testing.T) {
		out, err := m.cinc(append(create, "--console")...)
		if err != nil && strings.Contains(out, "no package") {
			// True of every console release up to v0.18.0.
			t.Log("the latest web console has no packages, so this tests the server alone")
			console = false
			out, err = m.cinc(append(create, "--no-console")...)
		}
		if err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		wantContains(t, out, "https://"+m.host)
		m.mustCinc(t, "config", "validate")
		wantContains(t, m.mustCinc(t, "user", "show", "alice"), "alice")
	})
	step("server create again", func(t *testing.T) {
		flag := "--no-console"
		if console {
			flag = "--console"
		}
		m.mustCinc(t, append(create, flag)...)
		m.mustCinc(t, "node", "list")
	})
	step("the web console answers", func(t *testing.T) {
		if !console {
			t.Skip("it isn't installed")
		}
		client := &http.Client{Timeout: 20 * time.Second, Transport: &http.Transport{
			// It has the server's certificate, which the steps above check.
			TLSClientConfig: &tls.Config{InsecureSkipVerify: true}, //nolint:gosec // a test machine
		}}
		resp, err := client.Get("https://" + m.host + ":8443/")
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Errorf("status %s", resp.Status)
		}
	})

	bootstrap := m.overSSH("node", "bootstrap", m.host)
	noClient := func(t *testing.T) {
		t.Helper()
		if out := m.mustCinc(t, "client", "list"); strings.Contains(out, m.host) {
			t.Errorf("it left its client behind:\n%s", out)
		}
	}
	step("node bootstrap that fails", func(t *testing.T) {
		out, err := m.cinc(append(bootstrap, "--bootstrap-version", "0.0.1")...)
		if err == nil {
			t.Fatalf("it installed a version that doesn't exist:\n%s", out)
		}
		wantContains(t, out, "removed the client")
		noClient(t)
	})
	step("node bootstrap, interrupted", func(t *testing.T) {
		wantContains(t, m.interruptAt(t, "Installing Cinc Client", bootstrap...), "was interrupted")
		noClient(t)
		allStopped(t)
	})
	step("node bootstrap", func(t *testing.T) {
		m.mustCinc(t, append(bootstrap, "--interval", "30m")...)
		m.mustCinc(t, "node", "show", m.host)
		if got := m.on(t, "sudo stat -c '%a %U' /etc/cinc/client.pem"); got != "600 root" {
			t.Errorf("the node's key: %s", got)
		}
	})
	step("the scheduled run", func(t *testing.T) {
		if got := m.on(t, "systemctl is-enabled cinc-client.timer; systemctl is-active cinc-client.timer"); got != "enabled\nactive" {
			t.Errorf("the timer: %q", got)
		}
		m.on(t, "sudo systemctl start cinc-client.service")
	})
	step("node run", func(t *testing.T) {
		// Finds the node by name, and connects to the fqdn that it reported.
		wantContains(t, m.mustCinc(t, m.overSSH("node", "run", m.host)...), "Cinc Client finished on 1 host")
	})
	step("nothing is left in /tmp", func(t *testing.T) {
		if got := m.on(t, "sudo grep -rlE 'PRIVATE KEY|correct-horse' /tmp /var/tmp || true"); got != "" {
			t.Errorf("secrets in %s", got)
		}
	})
}
