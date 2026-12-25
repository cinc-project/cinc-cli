package cmd

import (
	"net/http"
	"testing"

	"github.com/cinc-project/cinc-cli/cli/remote"
)

func runWinRMBootstrap(t *testing.T, host *bootstrapHost, nodeSaved bool, extra ...string) (events []string, o remote.WinRMOptions, err error) {
	t.Helper()
	host.events = &events
	useRunner(t, nil) // SSH mustn't be used
	old := newWinRMRunner
	newWinRMRunner = func(opts remote.WinRMOptions) remote.Runner { o = opts; return host }
	t.Cleanup(func() { newWinRMRunner = old })
	t.Setenv("CINC_WINRM_PASSWORD", "from-env")
	srv := bootstrapServer(t, nodeSaved, http.StatusOK, &events)
	_, err = runNode(t, append([]string{"node", "bootstrap", "win01.example.com", "--node-name", "web01", "--config", writeCommandConfig(t, srv.URL)}, extra...)...)
	return events, o, err
}

func TestNodeBootstrapWinRM(t *testing.T) {
	events, o, err := runWinRMBootstrap(t, &bootstrapHost{}, false, "--winrm-user", "Administrator", "--winrm-ssl")
	if err != nil {
		t.Fatal(err)
	}
	wantEvents(t, events, "check", "create", "script")
	if o.User != "Administrator" || o.Password != "from-env" || !o.TLS {
		t.Errorf("options = %+v", o)
	}
}

func TestNodeBootstrapWinRMFailures(t *testing.T) {
	user := []string{"--winrm-user", "ops"}
	failed := remote.CommandResult{ExitCode: 1, Error: "Process exited with status 1", Stderr: "no luck\r\n"}
	for name, tc := range map[string]struct {
		args      []string
		host      bootstrapHost
		nodeSaved bool
		wants     []string
		events    []string
	}{
		"both users":    {args: append([]string{"--ssh-user", "x"}, user...), wants: []string{"--protocol"}},
		"bad protocol":  {args: []string{"--protocol", "telnet"}, wants: []string{"auto, ssh or winrm"}},
		"no user":       {args: []string{"--protocol", "winrm"}, wants: []string{"--winrm-user"}},
		"interval":      {args: append([]string{"--interval", "1000h"}, user...), wants: []string{"31 days"}},
		"not an admin":  {args: user, host: bootstrapHost{check: remote.CommandResult{Stdout: "cinc-bootstrap-needs administrator\r\n"}}, wants: []string{`"ops"`, "administrator", "Nothing was changed"}, events: []string{"check"}},
		"config folder": {args: user, host: bootstrapHost{check: remote.CommandResult{Stdout: "cinc-bootstrap-needs safe-folder C:\\cinc\r\n"}}, wants: []string{`C:\cinc`}, events: []string{"check"}},
		"script fails":  {args: user, host: bootstrapHost{script: failed}, wants: []string{"no luck", "removed the client"}, events: []string{"check", "create", "script", "delete"}},
		"first run fails": {args: user, host: bootstrapHost{script: failed}, nodeSaved: true,
			wants: []string{`  cinc-client -j C:\cinc\first-boot.json`}, events: []string{"check", "create", "script"}},
	} {
		t.Run(name, func(t *testing.T) {
			events, _, err := runWinRMBootstrap(t, &tc.host, tc.nodeSaved, tc.args...)
			wantErrMentions(t, err, tc.wants...)
			wantEvents(t, events, tc.events...)
		})
	}
}
