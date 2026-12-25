package cmd

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/cinc-project/cinc-cli/cli/remote"
)

// bootstrapHost answers the check that runs before bootstrap touches
// anything, and then the bootstrap script, each with its own result.
type bootstrapHost struct {
	check, script remote.CommandResult
	ran           []string
	events        *[]string
}

func (h *bootstrapHost) Run(_ context.Context, target remote.Target, command string, _ remote.SSHOptions) remote.CommandResult {
	result, what := h.check, "check"
	if command == remote.BootstrapExec || command == remote.WindowsBootstrapExec {
		result, what = h.script, "script"
	}
	h.ran = append(h.ran, what)
	*h.events = append(*h.events, what)
	result.Host = target.Host
	return result
}

// bootstrapServer records the client requests it gets. nodeSaved is whether
// the node turns out to exist; deleteStatus is what a client delete answers.
func bootstrapServer(t *testing.T, nodeSaved bool, deleteStatus int, events *[]string) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	reply := func(w http.ResponseWriter, status int, body string) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}
	mux.HandleFunc("POST /organizations/acme/clients", func(w http.ResponseWriter, _ *http.Request) {
		*events = append(*events, "create")
		reply(w, http.StatusCreated, `{"uri":"http://x/clients/web01"}`)
	})
	mux.HandleFunc("DELETE /organizations/acme/clients/web01", func(w http.ResponseWriter, _ *http.Request) {
		*events = append(*events, "delete")
		if deleteStatus != http.StatusOK {
			reply(w, deleteStatus, `{"error":["missing delete permission"]}`)
			return
		}
		reply(w, http.StatusOK, `{"name":"web01"}`)
	})
	mux.HandleFunc("GET /organizations/acme/nodes/web01", func(w http.ResponseWriter, _ *http.Request) {
		if !nodeSaved {
			reply(w, http.StatusNotFound, `{"error":["node 'web01' not found"]}`)
			return
		}
		reply(w, http.StatusOK, `{"name":"web01","run_list":[]}`)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func runBootstrap(t *testing.T, host *bootstrapHost, nodeSaved bool, deleteStatus int, extra ...string) (events []string, out string, err error) {
	t.Helper()
	host.events = &events
	useRunner(t, host)
	srv := bootstrapServer(t, nodeSaved, deleteStatus, &events)
	args := append([]string{"node", "bootstrap", "web01.example.com", "--node-name", "web01",
		"--ssh-user", "ubuntu", "--config", writeCommandConfig(t, srv.URL), "--no-host-key-verify"}, extra...)
	out, err = runNode(t, args...)
	return events, out, err
}

func wantEvents(t *testing.T, got []string, want ...string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Errorf("events = %v, want %v", got, want)
	}
}

func TestNodeBootstrapChecksTheHostBeforeRegisteringIt(t *testing.T) {
	events, _, err := runBootstrap(t, &bootstrapHost{}, false, http.StatusOK)
	if err != nil {
		t.Fatal(err)
	}
	wantEvents(t, events, "check", "create", "script")
}

func TestNodeBootstrapLoginFailureRegistersNothing(t *testing.T) {
	events, _, err := runBootstrap(t, &bootstrapHost{check: remote.CommandResult{
		ExitCode: 255, Reason: remote.ReasonAuth, Error: `web01.example.com didn't accept the login for user "ubuntu"`, Hint: "HINT-auth",
	}}, false, http.StatusOK)
	wantErrMentions(t, err, "didn't accept the login", "HINT-auth", "Nothing was changed", "same command again")
	if strings.Contains(err.Error(), "client delete") {
		t.Errorf("nothing was registered, so there's nothing to delete:\n%s", err)
	}
	wantEvents(t, events, "check")
}

func TestNodeBootstrapNamesWhatTheHostLacks(t *testing.T) {
	for name, tc := range map[string]struct {
		stdout string
		wants  []string
	}{
		"curl":                 {"cinc-bootstrap-needs curl\n", []string{"curl", "Install"}},
		"two tools":            {"cinc-bootstrap-needs curl\ncinc-bootstrap-needs bash\n", []string{"curl and bash"}},
		"sudo password":        {"cinc-bootstrap-needs passwordless-sudo\n", []string{"sudo", `"ubuntu"`, "password", "NOPASSWD", "--sudo=false"}},
		"after a login banner": {"Welcome!\ncinc-bootstrap-needs curl\r\n", []string{"curl"}},
	} {
		t.Run(name, func(t *testing.T) {
			events, _, err := runBootstrap(t, &bootstrapHost{check: remote.CommandResult{Stdout: tc.stdout}}, false, http.StatusOK)
			wantErrMentions(t, err, append(tc.wants, "web01.example.com", "Nothing was changed")...)
			wantEvents(t, events, "check")
		})
	}
}

// TestNodeBootstrapCheckThatCannotRun covers a login that works but whose
// shell doesn't run our command, such as a restricted account.
func TestNodeBootstrapCheckThatCannotRun(t *testing.T) {
	events, _, err := runBootstrap(t, &bootstrapHost{check: remote.CommandResult{
		ExitCode: 1, Error: "Process exited with status 1", Stdout: "This account is currently not available.\n",
	}}, false, http.StatusOK)
	wantErrMentions(t, err, "status 1", "This account is currently not available.", "Nothing was changed")
	wantEvents(t, events, "check")
}

func TestNodeBootstrapFailedScriptRemovesItsClient(t *testing.T) {
	events, _, err := runBootstrap(t, &bootstrapHost{script: remote.CommandResult{
		ExitCode: 6, Error: "Process exited with status 6", Stderr: "curl: (6) Could not resolve host\n",
	}}, false, http.StatusOK)
	wantErrMentions(t, err, "status 6", "curl: (6)", "removed the client", "same command again")
	if strings.Contains(err.Error(), "client delete") {
		t.Errorf("the client is gone, so the user shouldn't be told to delete it:\n%s", err)
	}
	wantEvents(t, events, "check", "create", "script", "delete")
}

// TestNodeBootstrapFailedRunKeepsASavedNode: once the node is on the server,
// the host is registered and its key works. Only its first run failed, so
// deleting the client would break a node that a second run can fix.
func TestNodeBootstrapFailedRunKeepsASavedNode(t *testing.T) {
	events, _, err := runBootstrap(t, &bootstrapHost{script: remote.CommandResult{
		ExitCode: 1, Error: "Process exited with status 1", Stderr: "recipe blew up\n",
	}}, true, http.StatusOK)
	wantErrMentions(t, err, "recipe blew up", "registered", "sudo cinc-client", "cinc node delete web01", "cinc client delete web01")
	wantEvents(t, events, "check", "create", "script")
}

// TestNodeBootstrapLostConnectionKeepsTheClient: we stopped hearing from the
// host, but the script may still be running there with the client's key.
func TestNodeBootstrapLostConnectionKeepsTheClient(t *testing.T) {
	events, _, err := runBootstrap(t, &bootstrapHost{script: remote.CommandResult{
		ExitCode: 255, Error: "wait: remote command exited without exit status or exit signal",
	}}, false, http.StatusOK)
	wantErrMentions(t, err, "lost the connection", "may still be running", "cinc node show web01", "cinc client delete web01")
	wantEvents(t, events, "check", "create", "script")
}

func TestNodeBootstrapSecondLoginFailureRemovesItsClient(t *testing.T) {
	events, _, err := runBootstrap(t, &bootstrapHost{script: remote.CommandResult{
		ExitCode: 255, Reason: remote.ReasonRefused, Error: "web01.example.com refused the SSH connection", Hint: "HINT-refused",
	}}, true, http.StatusOK)
	wantErrMentions(t, err, "refused", "HINT-refused", "removed the client")
	wantEvents(t, events, "check", "create", "script", "delete")
}

func TestNodeBootstrapSaysSoWhenItCannotRemoveItsClient(t *testing.T) {
	events, _, err := runBootstrap(t, &bootstrapHost{script: remote.CommandResult{
		ExitCode: 1, Error: "Process exited with status 1", Stderr: "boom\n",
	}}, false, http.StatusForbidden)
	wantErrMentions(t, err, "boom", "couldn't remove", "cinc client delete web01")
	wantEvents(t, events, "check", "create", "script", "delete")
}

// interruptedHost is a host whose bootstrap script runs until it's stopped.
type interruptedHost struct {
	bootstrapHost
	interrupt func()
}

func (h *interruptedHost) Run(ctx context.Context, target remote.Target, command string, opts remote.SSHOptions) remote.CommandResult {
	result := h.bootstrapHost.Run(ctx, target, command, opts)
	if command == remote.BootstrapExec {
		h.interrupt()
		<-ctx.Done()
	}
	return result
}

func TestNodeBootstrapInterrupted(t *testing.T) {
	stopped := remote.CommandResult{ExitCode: 143, Error: "Process exited with status 143"}
	lost := remote.CommandResult{ExitCode: 255, Error: "wait: remote command exited without exit status or exit signal", MayBeRunning: true}
	for name, tc := range map[string]struct {
		script       remote.CommandResult
		nodeSaved    bool
		deleteStatus int
		wants        []string
		events       []string
	}{
		"stopped": {
			stopped, false, http.StatusOK,
			[]string{"interrupted", "removed the client", "same command again"}, []string{"check", "create", "script", "delete"},
		},
		"may be running": {
			lost, false, http.StatusOK,
			[]string{"removed the client", "may still be finishing"}, []string{"check", "create", "script", "delete"},
		},
		"already a node": {
			stopped, true, http.StatusOK,
			[]string{"already registered", "sudo cinc-client", "cinc node delete web01", "cinc client delete web01"}, []string{"check", "create", "script"},
		},
		"can't delete": {
			stopped, false, http.StatusForbidden,
			[]string{"couldn't remove", "cinc client delete web01"}, []string{"check", "create", "script", "delete"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			var events []string
			self, err := os.FindProcess(os.Getpid())
			if err != nil {
				t.Fatal(err)
			}
			if runtime.GOOS == "windows" {
				t.Skip("a process can't send itself Ctrl-C on Windows")
			}
			host := &interruptedHost{
				bootstrapHost: bootstrapHost{script: tc.script, events: &events},
				interrupt:     func() { _ = self.Signal(os.Interrupt) },
			}
			useRunner(t, host)
			srv := bootstrapServer(t, tc.nodeSaved, tc.deleteStatus, &events)
			_, errOut, err := runNodeWithStdin(t, "", "node", "bootstrap", "web01.example.com", "--node-name", "web01",
				"--ssh-user", "ubuntu", "--config", writeCommandConfig(t, srv.URL), "--no-host-key-verify")
			wantErrMentions(t, err, tc.wants...)
			wantEvents(t, events, tc.events...)
			if !strings.Contains(errOut, "Stopping") {
				t.Errorf("an interrupt should be acknowledged at once:\n%s", errOut)
			}
		})
	}
}

func TestNodeBootstrapClientAlreadyThere(t *testing.T) {
	var events []string
	useRunner(t, &bootstrapHost{events: &events})
	mux := http.NewServeMux()
	mux.HandleFunc("POST /organizations/acme/clients", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusConflict)
		_, _ = io.WriteString(w, `{"error":["Client already exists"]}`)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	_, err := runNode(t, "node", "bootstrap", "web01.example.com", "--node-name", "web01",
		"--ssh-user", "ubuntu", "--config", writeCommandConfig(t, srv.URL), "--no-host-key-verify")
	wantErrMentions(t, err, `already a client named "web01"`, "cinc client delete web01", "--node-name")
	wantEvents(t, events, "check")
}
