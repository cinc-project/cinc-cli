package remote

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

func TestParseServerFacts(t *testing.T) {
	got := ParseServerFacts("Welcome!\ncinc-server-fact package deb\ncinc-server-fact machine aarch64\r\ncinc-server-fact systemd yes\ncinc-server-fact console installed\ncinc-server-fact busy 443\n")
	want := ServerFacts{Package: "deb", Arch: "arm64", Systemd: true, ConsoleInstalled: true, Busy: []string{"443"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("facts = %+v, want %+v", got, want)
	}
}

func TestServerScriptsAreValidShell(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("scripts for Linux hosts")
	}
	pkg := &Package{Version: "v1.2.3", File: "x.deb", URL: "https://example.com/x.deb", SHA256: "abc"}
	server, err := ServerScript(ServerOptions{
		Package: pkg, Name: "chef.example.com", Org: "acme", User: "alice", Email: "o'neil@example.com",
		Password: `it's $(touch /tmp/no) "quoted"`, UserKeyPEM: "THE KEY\n",
	})
	if err != nil {
		t.Fatal(err)
	}
	for name, script := range map[string]string{
		"exec": ServerExec, "check": ServerCheck, "server": server, "console": ConsoleScript(pkg), "installed console": ConsoleScript(nil),
	} {
		cmd := exec.Command("sh", "-n")
		cmd.Stdin = strings.NewReader(script)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Errorf("%s: %v\n%s", name, err, out)
		}
	}
	for _, want := range []string{
		"altname='DNS:chef.example.com'", "--url 'https://chef.example.com'", "\nTHE KEY\nCINC_EOF\n",
		"<<'CINC_EOF'\nit's $(touch /tmp/no) \"quoted\"\nCINC_EOF\n", `'o'"'"'neil@example.com'`, "add_release 'https://example.com/x.deb' 'x.deb' 'abc'",
	} {
		if !strings.Contains(server, want) {
			t.Errorf("missing %q in:\n%s", want, server)
		}
	}
	if _, err := ServerScript(ServerOptions{Password: heredocDelimiter}); err == nil {
		t.Error("a password that ends the heredoc was accepted")
	}
}

func TestServerScriptForAnAddress(t *testing.T) {
	for name, wants := range map[string][]string{
		"10.0.0.5": {"'IP:10.0.0.5'", "'https://10.0.0.5'"},
		"fd00::1":  {"'IP:fd00::1'", "'https://[fd00::1]'"},
	} {
		script, err := ServerScript(ServerOptions{Name: name, Org: "acme", User: "alice"})
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range wants {
			if !strings.Contains(script, want) {
				t.Errorf("%s: missing %s", name, want)
			}
		}
		if strings.Contains(script, "add_release '") {
			t.Errorf("%s: installs something without a package", name)
		}
	}
}

func TestServerCertificate(t *testing.T) {
	out := "noise\n" + certificateBegin + "\n-----BEGIN CERTIFICATE-----\nx\n-----END CERTIFICATE-----\n" + certificateEnd + "\n"
	if got := ServerCertificate(out); got != "-----BEGIN CERTIFICATE-----\nx\n-----END CERTIFICATE-----\n" {
		t.Errorf("certificate = %q", got)
	}
	if got := ServerCertificate("noise"); got != "" {
		t.Errorf("certificate = %q, want none", got)
	}
}

func TestFindPackage(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/thing/releases/latest":
			http.Redirect(w, r, "/thing/releases/tag/v2.0.0", http.StatusFound)
		case "/thing/releases/tag/v2.0.0":
		case "/thing/releases/download/v2.0.0/SHA256SUMS":
			_, _ = w.Write([]byte("aaa  thing_v2.0.0_linux_amd64.deb\nbbb *thing_v2.0.0_linux_arm64.rpm\n"))
		case "/broken/releases/latest":
			w.WriteHeader(http.StatusBadGateway)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	old := ReleasesURL
	ReleasesURL = srv.URL
	defer func() { ReleasesURL = old }()

	for _, version := range []string{"", "2.0.0", "v2.0.0"} {
		p, err := FindPackage(context.Background(), "thing", version, ServerFacts{Package: "rpm", Arch: "arm64"})
		if err != nil {
			t.Fatal(err)
		}
		if p.SHA256 != "bbb" || p.Version != "v2.0.0" || p.URL != srv.URL+"/thing/releases/download/v2.0.0/thing_v2.0.0_linux_arm64.rpm" {
			t.Errorf("version %q: %+v", version, p)
		}
	}
	for name, tc := range map[string]struct {
		project, version, pkg string
		none                  bool
	}{
		"not for this host": {"thing", "", "deb", true},
		"no packages":       {"thing", "v1.0.0", "rpm", true},
		"not a version":     {"thing", "../../evil", "rpm", false},
		"server error":      {"broken", "", "rpm", false},
	} {
		_, err := FindPackage(context.Background(), tc.project, tc.version, ServerFacts{Package: tc.pkg, Arch: "arm64"})
		if err == nil || errors.Is(err, ErrNoPackage) != tc.none {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}
