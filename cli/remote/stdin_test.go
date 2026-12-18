package remote

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

// recordingSSHServer is an in-process SSH server that records the exec
// string and everything sent on the session's stdin, then exits 0.
type recordingSSHServer struct {
	port  int
	mu    sync.Mutex
	exec  string
	stdin string
	done  chan struct{}
}

func startRecordingSSHServer(t *testing.T) *recordingSSHServer {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	config := &ssh.ServerConfig{
		PasswordCallback: func(ssh.ConnMetadata, []byte) (*ssh.Permissions, error) { return nil, nil },
	}
	config.AddHostKey(signer)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	s := &recordingSSHServer{port: l.Addr().(*net.TCPAddr).Port, done: make(chan struct{})}
	go func() {
		conn, err := l.Accept()
		if err != nil {
			return
		}
		sc, chans, reqs, err := ssh.NewServerConn(conn, config)
		if err != nil {
			_ = conn.Close()
			return
		}
		defer func() { _ = sc.Close() }()
		go ssh.DiscardRequests(reqs)
		for ch := range chans {
			channel, requests, err := ch.Accept()
			if err != nil {
				continue
			}
			for req := range requests {
				if req.Type != "exec" {
					_ = req.Reply(false, nil)
					continue
				}
				var payload struct{ Command string }
				_ = ssh.Unmarshal(req.Payload, &payload)
				_ = req.Reply(true, nil)
				stdin, _ := io.ReadAll(channel)
				s.mu.Lock()
				s.exec, s.stdin = payload.Command, string(stdin)
				s.mu.Unlock()
				var status [4]byte
				_, _ = channel.SendRequest("exit-status", false, status[:])
				_ = channel.Close()
				close(s.done)
				return
			}
		}
	}()
	return s
}

// TestRunSendsStdinToTheCommand pins that SSHOptions.Stdin reaches the
// remote command's standard input rather than its command line, which any
// local user on the target can read with ps.
func TestRunSendsStdinToTheCommand(t *testing.T) {
	isolateHome(t)
	srv := startRecordingSSHServer(t)
	result := NativeRunner{}.Run(context.Background(), Target{Host: "127.0.0.1"}, "sh -s", SSHOptions{
		User: "tester", Password: "secret", Port: srv.port, Timeout: 5 * time.Second,
		Stdin: []byte("echo secret-payload\n"),
	})
	if result.ExitCode != 0 {
		t.Fatalf("Run = %+v", result)
	}
	select {
	case <-srv.done:
	case <-time.After(5 * time.Second):
		t.Fatal("server never saw the exec")
	}
	srv.mu.Lock()
	defer srv.mu.Unlock()
	if srv.exec != "sh -s" {
		t.Errorf("exec = %q, want %q", srv.exec, "sh -s")
	}
	if srv.stdin != "echo secret-payload\n" {
		t.Errorf("stdin = %q, want the payload", srv.stdin)
	}
}

func bootstrapTestOptions() BootstrapOptions {
	return BootstrapOptions{
		NodeName:     "web01",
		ServerURL:    "https://cinc.example.test/organizations/acme",
		ClientKeyPEM: "-----BEGIN RSA PRIVATE KEY-----\nsecret\n-----END RSA PRIVATE KEY-----",
		Sudo:         true,
	}
}

// TestBootstrapExecKeepsTheKeyOffTheCommandLine pins that the bootstrap's
// exec string, which sshd hands to the login shell as an argument for the
// whole run, carries no part of the script, so the client key never shows in
// ps or /proc/<pid>/cmdline on the target.
func TestBootstrapExecKeepsTheKeyOffTheCommandLine(t *testing.T) {
	script, err := BootstrapCommand(bootstrapTestOptions())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(script, "secret") {
		t.Fatalf("script should still install the key:\n%s", script)
	}
	if strings.Contains(BootstrapExec, "secret") || strings.Contains(BootstrapExec, "PRIVATE KEY") {
		t.Errorf("BootstrapExec carries the key: %s", BootstrapExec)
	}
}

// TestBootstrapExecRunsTheScriptFromStdin runs BootstrapExec through each
// login shell available here, as sshd would run it, with a script on stdin.
// The script must run from a file only its owner can read, keep its exit
// status, and leave no file behind, whatever the user's login shell is.
func TestBootstrapExecRunsTheScriptFromStdin(t *testing.T) {
	script := `echo "$0"
ls -l "$0" | cut -c1-10
read line || echo "stdin is at EOF"
exit 3
`
	ran := 0
	for _, shell := range []string{"sh", "bash", "zsh", "fish", "csh"} {
		path, err := exec.LookPath(shell)
		if err != nil {
			continue
		}
		ran++
		t.Run(shell, func(t *testing.T) {
			cmd := exec.Command(path, "-c", BootstrapExec)
			cmd.Stdin = strings.NewReader(script)
			var stdout, stderr bytes.Buffer
			cmd.Stdout, cmd.Stderr = &stdout, &stderr
			err := cmd.Run()
			var exitErr *exec.ExitError
			if !errors.As(err, &exitErr) || exitErr.ExitCode() != 3 {
				t.Fatalf("exit = %v, want status 3; stderr:\n%s", err, stderr.String())
			}
			lines := strings.Split(strings.TrimSpace(stdout.String()), "\n")
			if len(lines) != 3 {
				t.Fatalf("stdout = %q", stdout.String())
			}
			if lines[1] != "-rw-------" {
				t.Errorf("script file mode = %q, want -rw-------", lines[1])
			}
			if lines[2] != "stdin is at EOF" {
				t.Errorf("the script's commands should see an empty stdin, got %q", lines[2])
			}
			if _, err := os.Stat(lines[0]); !os.IsNotExist(err) {
				t.Errorf("script file %s was left behind (stat err %v)", lines[0], err)
			}
		})
	}
	if ran == 0 {
		t.Skip("no shell to run BootstrapExec with")
	}
}
