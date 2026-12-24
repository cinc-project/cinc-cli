package cmd

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// serverAdminServer answers as cinc-server-ng does on /_cinc/server_admins:
// the list includes the superuser, adding an existing admin is a 200 where a
// new one is a 201, and an unknown user or a non-member is a 404.
func serverAdminServer(t *testing.T, admins ...string) (*httptest.Server, *[]string) {
	t.Helper()
	var requests []string
	members := map[string]bool{}
	for _, a := range admins {
		members[a] = true
	}
	reply := func(w http.ResponseWriter, code int, body string) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		_, _ = io.WriteString(w, body)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests = append(requests, r.Method+" "+r.URL.EscapedPath())
		if r.URL.Path == "/_cinc/server_admins" && r.Method == http.MethodGet {
			users := []string{"pivotal"}
			for a := range members {
				users = append(users, a)
			}
			body, _ := json.Marshal(map[string][]string{"users": users})
			reply(w, 200, string(body))
			return
		}
		name, ok := strings.CutPrefix(r.URL.Path, "/_cinc/server_admins/")
		if !ok {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		switch {
		case r.Method == http.MethodPut && name == "ghost":
			reply(w, 404, `{"error":["User ghost was not found."]}`)
		case r.Method == http.MethodPut && members[name]:
			reply(w, 200, `{"username":"`+name+`"}`)
		case r.Method == http.MethodPut:
			members[name] = true
			reply(w, 201, `{"username":"`+name+`"}`)
		case r.Method == http.MethodDelete && name == "pivotal":
			reply(w, 400, `{"error":["You cannot remove the superuser pivotal from server-admins."]}`)
		case r.Method == http.MethodDelete && !members[name]:
			reply(w, 404, `{"error":["User `+name+` is not a member of server-admins so it cannot be removed."]}`)
		case r.Method == http.MethodDelete:
			delete(members, name)
			reply(w, 200, `{"username":"`+name+`"}`)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, &requests
}

func runServerAdmin(t *testing.T, srvURL string, args ...string) (string, error) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	root := newRootCmd()
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetErr(new(bytes.Buffer))
	root.SetArgs(append([]string{"server-admin", "--config", writeOrgConfig(t, srvURL)}, args...))
	err := root.Execute()
	return out.String(), err
}

func TestServerAdminListIsSorted(t *testing.T) {
	srv, _ := serverAdminServer(t, "alice")
	out, err := runServerAdmin(t, srv.URL, "list")
	if err != nil {
		t.Fatal(err)
	}
	if out != "alice\npivotal\n" {
		t.Errorf("list = %q", out)
	}
	out, err = runServerAdmin(t, srv.URL, "list", "--format", "json")
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	if err := json.Unmarshal([]byte(out), &names); err != nil || len(names) != 2 {
		t.Errorf("json list = %q (%v)", out, err)
	}
}

func TestServerAdminAddAndRemove(t *testing.T) {
	srv, requests := serverAdminServer(t)
	for _, step := range []struct{ verb, want string }{
		{"add", "Made \"alice\" a server admin\n"},
		{"add", "\"alice\" is already a server admin\n"},
		{"remove", "\"alice\" is no longer a server admin\n"},
	} {
		out, err := runServerAdmin(t, srv.URL, step.verb, "alice")
		if err != nil {
			t.Fatalf("%s: %v", step.verb, err)
		}
		if out != step.want {
			t.Errorf("%s printed %q, want %q", step.verb, out, step.want)
		}
	}
	want := "PUT /_cinc/server_admins/alice,PUT /_cinc/server_admins/alice,DELETE /_cinc/server_admins/alice"
	if got := strings.Join(*requests, ","); got != want {
		t.Errorf("requests = %s, want %s", got, want)
	}
}

// TestServerAdminMissingUser: a 404 for the user must not read as a server
// without server admins.
func TestServerAdminMissingUser(t *testing.T) {
	srv, _ := serverAdminServer(t)
	_, err := runServerAdmin(t, srv.URL, "add", "ghost")
	wantErrMentions(t, err, `"ghost"`, "cinc user list", "User ghost was not found")
	_, err = runServerAdmin(t, srv.URL, "remove", "bob")
	wantErrMentions(t, err, `"bob" isn't a server admin`, "cinc server-admin list")
	for _, e := range []error{err} {
		if strings.Contains(e.Error(), "chef-server-ctl") {
			t.Errorf("a missing user reads as an unsupported server:\n%s", e)
		}
	}
	_, err = runServerAdmin(t, srv.URL, "remove", "pivotal")
	wantErrMentions(t, err, "cannot remove the superuser pivotal")
}

// TestServerAdminOnAnotherServer: Chef Infra Server and Cinc Server have no
// such route, whatever the verb, and answer 404 for it.
func TestServerAdminOnAnotherServer(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(srv.Close)
	for _, tc := range []struct {
		args []string
		ctl  string
	}{
		{[]string{"list"}, "chef-server-ctl list-server-admins"},
		{[]string{"add", "alice"}, "chef-server-ctl grant-server-admin-permissions alice"},
		{[]string{"remove", "alice"}, "chef-server-ctl remove-server-admin-permissions alice"},
	} {
		_, err := runServerAdmin(t, srv.URL, tc.args...)
		wantErrMentions(t, err, "cinc-server-ng", tc.ctl)
	}
}

func TestServerAdminNeedsTheSuperuser(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusForbidden)
		_, _ = io.WriteString(w, `{"error":["missing create permission"]}`)
	}))
	t.Cleanup(srv.Close)
	_, err := runServerAdmin(t, srv.URL, "add", "alice")
	wantErrMentions(t, err, "superuser", "pivotal", "--profile", "missing create permission")
	if strings.Contains(err.Error(), "admin of the organization") {
		t.Errorf("sends the user to an org admin, who can't help:\n%s", err)
	}
}

// TestServerAdminRefusesANameThatIsAPath: "." and ".." survive
// percent-encoding, and "" names the collection.
func TestServerAdminRefusesANameThatIsAPath(t *testing.T) {
	srv, requests := serverAdminServer(t)
	for _, name := range []string{"", ".", ".."} {
		for _, verb := range []string{"add", "remove"} {
			_, err := runServerAdmin(t, srv.URL, verb, name)
			wantErrMentions(t, err, "user name")
		}
	}
	if len(*requests) != 0 {
		t.Errorf("sent %v", *requests)
	}
}
