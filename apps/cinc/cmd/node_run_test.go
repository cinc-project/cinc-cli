package cmd

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/cinc-project/cinc-cli/cli/remote"
)

// nodeRunSetup is a server whose searches find web01 (Debian) and win01
// (Windows), and a runner for each protocol.
func nodeRunSetup(t *testing.T) (ssh, winrm *recordingRunner, winrmOpts *remote.WinRMOptions, query *string, cfgPath string) {
	t.Helper()
	ssh, winrm = &recordingRunner{}, &recordingRunner{}
	useRunner(t, ssh)
	old := newWinRMRunner
	winrmOpts = new(remote.WinRMOptions)
	newWinRMRunner = func(o remote.WinRMOptions) remote.Runner { *winrmOpts = o; return winrm }
	t.Cleanup(func() { newWinRMRunner = old })
	query = new(string)
	mux := http.NewServeMux()
	mux.HandleFunc("/organizations/acme/search/node", func(w http.ResponseWriter, r *http.Request) {
		*query = r.URL.Query().Get("q")
		rows := []string{}
		for _, n := range []struct{ name, platform string }{{"web01", "debian"}, {"win01", "windows"}} {
			if *query == "role:web" || slices.Contains(strings.Split(*query, " OR "), "name:"+n.name) {
				rows = append(rows, `{"url":"http://x/nodes/`+n.name+`","data":{"name":"`+n.name+`","fqdn":"`+n.name+`.example.com","platform":"`+n.platform+`"}}`)
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"total":`+string(rune('0'+len(rows)))+`,"start":0,"rows":[`+strings.Join(rows, ",")+`]}`)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	t.Setenv("CINC_WINRM_PASSWORD", "from-env")
	return ssh, winrm, winrmOpts, query, writeCommandConfig(t, srv.URL)
}

func hostsOf(r *recordingRunner) []string {
	hosts := []string{}
	for _, c := range r.calls {
		hosts = append(hosts, c.target.Host)
	}
	slices.Sort(hosts)
	return hosts
}

func TestNodeRunPicksTheProtocol(t *testing.T) {
	const web, win = "web01.example.com", "win01.example.com"
	for name, tc := range map[string]struct {
		args       []string
		query      string
		ssh, winrm []string
	}{
		"by platform":    {[]string{"role:web"}, "role:web", []string{web}, []string{win}},
		"by name":        {[]string{"web01"}, "name:web01", []string{web}, nil},
		"several names":  {[]string{"win01", "web01"}, "name:web01 OR name:win01", []string{web}, []string{win}},
		"all ssh":        {[]string{"role:web", "--protocol", "ssh"}, "role:web", []string{web, win}, nil},
		"all winrm":      {[]string{"role:web", "--protocol", "winrm"}, "role:web", nil, []string{web, win}},
		"hosts":          {[]string{"a", "b c", "--skip-search"}, "", []string{"a", "b", "c"}, nil},
		"hosts by winrm": {[]string{"a", "--skip-search", "--protocol", "winrm"}, "", nil, []string{"a"}},
	} {
		t.Run(name, func(t *testing.T) {
			ssh, winrm, opts, query, cfg := nodeRunSetup(t)
			args := append([]string{"node", "run", "--config", cfg, "--ssh-user", "ubuntu", "--winrm-user", "Administrator", "--no-host-key-verify", "--why-run"}, tc.args...)
			if _, err := runNode(t, args...); err != nil {
				t.Fatal(err)
			}
			if *query != tc.query {
				t.Errorf("query = %q, want %q", *query, tc.query)
			}
			if got := hostsOf(ssh); !slices.Equal(got, tc.ssh) {
				t.Errorf("over SSH: %v, want %v", got, tc.ssh)
			}
			if got := hostsOf(winrm); !slices.Equal(got, tc.winrm) {
				t.Errorf("over WinRM: %v, want %v", got, tc.winrm)
			}
			for _, call := range winrm.calls {
				if call.command != remote.CincClientCommand(true, true) {
					t.Errorf("WinRM command = %q", call.command)
				}
				if opts.User != "Administrator" || opts.Password != "from-env" {
					t.Errorf("WinRM login = %+v", *opts)
				}
			}
			for _, call := range ssh.calls {
				// win01 over SSH still needs the Windows command.
				if call.command != remote.CincClientCommand(call.target.Host == win, true) {
					t.Errorf("SSH command on %s = %q", call.target.Host, call.command)
				}
			}
		})
	}
}

func TestNodeRunErrors(t *testing.T) {
	for name, tc := range map[string]struct {
		args  []string
		wants []string
	}{
		"no nodes":          {nil, []string{"cinc node run web01"}},
		"unknown name":      {[]string{"web01", "typo", "--ssh-user", "u"}, []string{"no node named typo", "haven't run"}},
		"query and name":    {[]string{"role:web", "web01"}, []string{"one search query"}},
		"bad protocol":      {[]string{"web01", "--protocol", "telnet"}, []string{"telnet", "winrm"}},
		"no ssh user":       {[]string{"web01"}, []string{"--ssh-user"}},
		"no winrm user":     {[]string{"win01"}, []string{"win01.example.com", "--winrm-user", "--protocol ssh"}},
		"CA without TLS":    {[]string{"win01", "--winrm-ca-file", "x"}, []string{"--winrm-ssl"}},
		"nothing to search": {[]string{"", "--skip-search"}, []string{"host name"}},
	} {
		t.Run(name, func(t *testing.T) {
			ssh, winrm, _, _, cfg := nodeRunSetup(t)
			_, err := runNode(t, append([]string{"node", "run", "--config", cfg, "--no-host-key-verify"}, tc.args...)...)
			wantErrMentions(t, err, tc.wants...)
			if len(ssh.calls)+len(winrm.calls) > 0 {
				t.Error("something ran in spite of the error")
			}
		})
	}
}

func TestNodeRunReportsAFailure(t *testing.T) {
	ssh, _, _, _, cfg := nodeRunSetup(t)
	ssh.result = remote.CommandResult{ExitCode: 1, Error: "Process exited with status 1", Stdout: "boom\n"}
	out, err := runNode(t, "node", "run", "web01", "--ssh-user", "u", "--config", cfg, "--no-host-key-verify", "--format", "json")
	wantErrMentions(t, err, "node run failed on 1 of 1 host", "web01.example.com")
	var results []remote.CommandResult
	if jsonErr := json.Unmarshal([]byte(out), &results); jsonErr != nil || len(results) != 1 || results[0].ExitCode != 1 {
		t.Errorf("JSON = %v, %v:\n%s", results, jsonErr, out)
	}
}
