package suite

import (
	"errors"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"

	"charm.land/cvt"
	"github.com/creack/pty"
)

// tui is the cinc binary running on a pseudo-terminal, for driving
// `cinc explore` the way a person at a keyboard would.
type tui struct {
	t    *testing.T
	ptmx *os.File
	cmd  *exec.Cmd
	done chan error

	mu   sync.Mutex
	term *cvt.Emulator // what the program has drawn; writes and reads of the screen hold mu
}

// tuiTimeout bounds how long a TUI step may take to show its result.
const tuiTimeout = 20 * time.Second

// startTUI runs the binary on a 200x50 pseudo-terminal, with the case's
// HOME and environment, and stops it when the case ends.
func (c *cli) startTUI(args ...string) *tui {
	c.t.Helper()
	cmd := exec.Command(c.bin, args...)
	cmd.Dir = c.home
	cmd.Env = append(append(c.baseEnv(), c.env...), "TERM=xterm-256color")
	ptmx, err := pty.StartWithSize(cmd, &pty.Winsize{Rows: 50, Cols: 200})
	if err != nil {
		c.t.Fatalf("start cinc %s on a pty: %v", strings.Join(args, " "), err)
	}
	u := &tui{t: c.t, ptmx: ptmx, cmd: cmd, done: make(chan error, 1), term: cvt.NewEmulator(200, 50)}
	// The terminal's replies to the program's queries. Without a reader the
	// emulator blocks on the first one.
	go func() { _, _ = io.Copy(ptmx, u.term) }()
	go func() {
		buf := make([]byte, 4096)
		for {
			n, err := ptmx.Read(buf)
			if n > 0 {
				u.mu.Lock()
				_, _ = u.term.Write(buf[:n])
				u.mu.Unlock()
			}
			if err != nil {
				return
			}
		}
	}()
	go func() { u.done <- cmd.Wait() }()
	c.t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = ptmx.Close()
		_ = u.term.Close()
	})
	return u
}

// screen returns the text on the terminal. The program redraws only the cells
// that change, so its raw output does not hold the words a person reads.
func (u *tui) screen() string {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.term.String()
}

// send types each of keys in turn.
func (u *tui) send(keys ...string) {
	u.t.Helper()
	for _, k := range keys {
		if _, err := io.WriteString(u.ptmx, k); err != nil {
			u.t.Fatalf("write %q to the pty: %v", k, err)
		}
	}
}

// waitFor waits until want is on the screen.
func (u *tui) waitFor(want string) {
	u.t.Helper()
	deadline := time.Now().Add(tuiTimeout)
	for !strings.Contains(u.screen(), want) {
		if time.Now().After(deadline) {
			u.t.Fatalf("explore never drew %q; the screen shows:\n%s", want, u.screen())
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// selected is how explore draws the highlighted row of a list or menu.
func selected(label string) string { return "▶ " + label }

// quit presses q and waits for a clean exit.
func (u *tui) quit() {
	u.t.Helper()
	u.send("q")
	select {
	case err := <-u.done:
		if ee, ok := errors.AsType[*exec.ExitError](err); ok {
			u.t.Fatalf("explore exited %d after q:\n%s", ee.ExitCode(), u.screen())
		} else if err != nil {
			u.t.Fatalf("explore: %v", err)
		}
	case <-time.After(tuiTimeout):
		u.t.Fatalf("explore did not exit after q:\n%s", u.screen())
	}
}
