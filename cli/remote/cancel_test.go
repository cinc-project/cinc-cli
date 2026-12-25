package remote

import (
	"bytes"
	"context"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

// startLongCommandServer runs commands that never end by themselves. With
// obeys, a signal request ends them, as it does in OpenSSH 7.9 and later.
func startLongCommandServer(t *testing.T, obeys bool) (port int, started <-chan struct{}, signals <-chan string) {
	t.Helper()
	ed, _, _ := testHostKeys(t)
	signer, err := ssh.NewSignerFromSigner(ed)
	if err != nil {
		t.Fatal(err)
	}
	config := &ssh.ServerConfig{NoClientAuth: true}
	config.AddHostKey(signer)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	running, got := make(chan struct{}, 1), make(chan string, 1)
	serve := func(channel ssh.Channel, requests <-chan *ssh.Request) {
		defer func() { _ = channel.Close() }()
		go func() { _, _ = io.Copy(io.Discard, channel) }()
		for req := range requests {
			_ = req.Reply(true, nil)
			switch req.Type {
			case "exec":
				running <- struct{}{}
			case "signal":
				var payload struct{ Signal string }
				_ = ssh.Unmarshal(req.Payload, &payload)
				got <- payload.Signal
				if obeys {
					_, _ = channel.SendRequest("exit-status", false, []byte{0, 0, 0, 143})
					return
				}
			}
		}
	}
	go func() {
		conn, err := l.Accept()
		if err != nil {
			return
		}
		_, chans, reqs, err := ssh.NewServerConn(conn, config)
		if err != nil {
			return
		}
		go ssh.DiscardRequests(reqs)
		for ch := range chans {
			if channel, requests, err := ch.Accept(); err == nil {
				go serve(channel, requests)
			}
		}
	}()
	return l.Addr().(*net.TCPAddr).Port, running, got
}

func TestRunStopsTheCommandWhenCanceled(t *testing.T) {
	old := cancelGrace
	cancelGrace = 100 * time.Millisecond
	t.Cleanup(func() { cancelGrace = old })
	for name, obeys := range map[string]bool{"host stops it": true, "host ignores us": false} {
		t.Run(name, func(t *testing.T) {
			isolateHome(t)
			port, started, signals := startLongCommandServer(t, obeys)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			done := make(chan CommandResult, 1)
			go func() {
				done <- NativeRunner{}.Run(ctx, Target{Host: "127.0.0.1"}, "sleep 1000", SSHOptions{
					User: "tester", Password: "secret", Port: port, Timeout: 5 * time.Second,
				})
			}()
			<-started
			cancel()
			select {
			case result := <-done:
				if result.ExitCode == 0 {
					t.Error("a canceled command shouldn't count as a success")
				}
				if result.MayBeRunning == obeys {
					t.Errorf("MayBeRunning = %v when the host obeys: %v", result.MayBeRunning, obeys)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("Run ignored the cancellation")
			}
			if got := <-signals; got != "TERM" {
				t.Errorf("sent signal %q, want TERM", got)
			}
		})
	}
}

// TestBootstrapExecCleansUpWhenSignaled runs the wrapper as sshd does, in a
// process group of its own that gets the signal. The script it saves holds
// the node's private key, so it can't be left behind.
func TestBootstrapExecCleansUpWhenSignaled(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("runs the script that Unix hosts get")
	}
	dir := t.TempDir()
	cmd := exec.Command("sh", "-c", BootstrapExec)
	cmd.Env = append(os.Environ(), "TMPDIR="+dir)
	// The child says that it started, so the signal can't come before it does.
	cmd.Stdin = strings.NewReader("sh -c \"echo started; exec sleep 30\"; echo carried on\n")
	ownProcessGroup(cmd)
	var stdout bytes.Buffer
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	if _, err := io.CopyN(&stdout, pipe, int64(len("started\n"))); err != nil {
		t.Fatal(err)
	}
	begin := time.Now()
	terminateGroup(t, cmd)
	_, _ = io.Copy(&stdout, pipe)
	err = cmd.Wait()
	// The wrapper exits with 143. The login shell around it may have replaced
	// itself with the wrapper, or be ended by the signal, as dash is.
	if code := cmd.ProcessState.ExitCode(); err == nil || (code != 143 && code != -1) {
		t.Errorf("exit = %v, want status 143 or an end by the signal", err)
	}
	if time.Since(begin) > 10*time.Second || strings.Contains(stdout.String(), "carried on") {
		t.Errorf("the script went on after the signal:\n%s", stdout.String())
	}
	if left, _ := filepath.Glob(filepath.Join(dir, "*")); len(left) > 0 {
		t.Errorf("left behind: %v", left)
	}
}
