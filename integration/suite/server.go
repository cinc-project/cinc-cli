package suite

import (
	"path/filepath"
	"strings"
	"testing"
)

// serverFamily covers `cinc server`.
var serverFamily = family{cases: []testCase{
	{"server/create-refused", []string{"server create"}, testServerCreateRefused},
}}

// testServerCreateRefused checks that a host that can't have a server is left
// alone, and so is this machine. Installing one takes a real Linux host with
// systemd.
func testServerCreateRefused(t *testing.T, _ Target, c *cli) {
	s := startSSHServer(t, "cinc-server-fact package deb\ncinc-server-fact machine x86_64\n")
	key := filepath.Join(t.TempDir(), "alice.pem")
	args := []string{"server", "create", "127.0.0.1", "--org", "acme", "--user", "alice", "--profile", "new", "--key-file", key, "--no-console"}
	wantFailure(t, c.fail(append(args, s.sshArgs()...)...), "systemd", "haven't changed anything")
	stdins := s.receivedStdin()
	if len(stdins) != 1 || strings.Contains(stdins[0], "cinc-server-ng setup") {
		t.Errorf("the host got more than the check: %q", stdins)
	}
	if files, _ := filepath.Glob(key); len(files) > 0 {
		t.Error("a key was made for a server that isn't there")
	}
}
