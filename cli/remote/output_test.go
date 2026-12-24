package remote

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"io"
	"net"
	"slices"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

func TestLineWriterReportsWholeLines(t *testing.T) {
	var got []string
	w := &lineWriter{emit: func(line string) { got = append(got, line) }}
	for _, chunk := range []string{"one\ntw", "o\r\n", "", "\nthree"} {
		if n, err := w.Write([]byte(chunk)); n != len(chunk) || err != nil {
			t.Fatalf("Write(%q) = %d, %v", chunk, n, err)
		}
	}
	if want := []string{"one", "two", ""}; !slices.Equal(got, want) {
		t.Errorf("before the end: %q, want %q", got, want)
	}
	w.flush()
	w.flush()
	if want := []string{"one", "two", "", "three"}; !slices.Equal(got, want) {
		t.Errorf("after the end: %q, want %q", got, want)
	}
}

// TestLineWriterBoundsALineThatNeverEnds: the host decides what it sends, so
// a stream without newlines must not pile up a second time in memory.
func TestLineWriterBoundsALineThatNeverEnds(t *testing.T) {
	var lines int
	w := &lineWriter{emit: func(string) { lines++ }}
	_, _ = w.Write(make([]byte, 3*maxLine))
	if lines != 3 || len(w.pending) != 0 {
		t.Errorf("emitted %d lines and kept %d bytes, want 3 and 0", lines, len(w.pending))
	}
}

// startTalkingSSHServer prints a line, then waits for heard to be closed
// before it prints the rest and exits.
func startTalkingSSHServer(t *testing.T, heard <-chan struct{}) int {
	t.Helper()
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(key)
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
			channel, requests, err := ch.Accept()
			if err != nil {
				return
			}
			for req := range requests {
				_ = req.Reply(req.Type == "exec", nil)
				if req.Type != "exec" {
					continue
				}
				_, _ = io.WriteString(channel, "first\n")
				<-heard
				_, _ = io.WriteString(channel, "last")
				_, _ = channel.SendRequest("exit-status", false, make([]byte, 4))
				_ = channel.Close()
				break
			}
		}
	}()
	return l.Addr().(*net.TCPAddr).Port
}

// TestRunReportsOutputAsItArrives hangs until its timeout if Run holds output
// back until the command ends, because the command waits to be heard.
func TestRunReportsOutputAsItArrives(t *testing.T) {
	isolateHome(t)
	heard := make(chan struct{})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var lines []string
	result := NativeRunner{}.Run(ctx, Target{Host: "127.0.0.1"}, "true", SSHOptions{
		User: "tester", Password: "x", Port: startTalkingSSHServer(t, heard), Timeout: 5 * time.Second,
		OnOutput: func(line string) {
			if lines = append(lines, line); len(lines) == 1 {
				close(heard)
			}
		},
	})
	if result.ExitCode != 0 || result.Stdout != "first\nlast" {
		t.Fatalf("run: %+v", result)
	}
	if want := []string{"first", "last"}; !slices.Equal(lines, want) {
		t.Errorf("reported %q, want %q", lines, want)
	}
}
