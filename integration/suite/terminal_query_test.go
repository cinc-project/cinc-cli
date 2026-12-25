//go:build unix

package suite

import (
	"bytes"
	"io"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/creack/pty"
)

// TestPlainCommandsDoNotQueryTerminal runs commands that draw no TUI on a
// terminal that never answers, as under `docker exec -t`. A library that
// asks the terminal for its background colour at startup makes every cinc
// command wait there for an answer, 5 seconds with bubbletea v1. It needs
// no server.
func TestPlainCommandsDoNotQueryTerminal(t *testing.T) {
	c := &cli{t: t, bin: cincBinary(t), home: t.TempDir()}
	for _, args := range [][]string{{"version"}, {"node", "--help"}} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			cmd := exec.Command(c.bin, args...)
			cmd.Dir = c.home
			cmd.Env = append(c.baseEnv(), "TERM=xterm-256color")
			start := time.Now()
			ptmx, err := pty.StartWithSize(cmd, &pty.Winsize{Rows: 30, Cols: 100})
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = ptmx.Close() }()
			// The read ends with an error on Linux once the process exits,
			// so what it returned is all there is to check.
			out, _ := io.ReadAll(ptmx)
			if err := cmd.Wait(); err != nil {
				t.Fatalf("%v: %q", err, out)
			}
			if len(out) == 0 {
				t.Fatal("the command printed nothing")
			}
			// Under the 5 seconds a query waits, with room for a slow machine.
			if took := time.Since(start); took > 4*time.Second {
				t.Errorf("took %s", took)
			}
			for name, query := range map[string]string{
				"background color": "\x1b]11;?",
				"cursor position":  "\x1b[6n",
			} {
				if bytes.Contains(out, []byte(query)) {
					t.Errorf("queried the terminal's %s: %q", name, out)
				}
			}
		})
	}
}
