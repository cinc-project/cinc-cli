package cmd

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"io"
	"log"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cinc-project/cinc-cli/cli/client"
	"github.com/cinc-project/cinc-cli/cli/config"
)

// selfSignedServer is a new Cinc Server: self-signed, and with no
// organization yet, so everything is a 404.
func selfSignedServer(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewUnstartedServer(http.NotFoundHandler())
	srv.Config.ErrorLog = log.New(io.Discard, "", 0)
	srv.StartTLS()
	t.Cleanup(srv.Close)
	return srv
}

// runSetup runs `config create` against serverURL with the real server
// check, answering its prompts with stdin.
func runSetup(t *testing.T, tty bool, stdin string, args ...string) (stdout, stderr string) {
	t.Helper()
	prev := checkServer
	checkServer = client.CheckServer
	t.Cleanup(func() { checkServer = prev })
	swapTTY(t, tty)
	root := newRootCmd()
	var out, errOut bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&errOut)
	root.SetIn(strings.NewReader(stdin))
	root.SetArgs(append([]string{"config", "create"}, args...))
	if err := root.Execute(); err != nil {
		t.Fatalf("config create: %v\n%s%s", err, out.String(), errOut.String())
	}
	return out.String(), errOut.String()
}

func setupFlags(t *testing.T, serverURL string) []string {
	t.Helper()
	return setupFlagsWithKey(serverURL, writeTestKey(t))
}

func setupFlagsWithKey(serverURL, key string) []string {
	return []string{"--server-url", serverURL + "/organizations/acme", "--client-name", "tim", "--client-key", key}
}

// TestSetupIsNotReadyWithoutAKey: every request is signed, so a profile whose
// key is missing or isn't a key fails on the first command. It is still
// saved, since the key may only be on its way.
func TestSetupIsNotReadyWithoutAKey(t *testing.T) {
	notAKey := filepath.Join(t.TempDir(), "notes.pem")
	if err := os.WriteFile(notAKey, []byte("not a key"), 0o600); err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(t.TempDir(), "tim.pem")
	srv := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(srv.Close)
	for name, tc := range map[string]struct{ key, want string }{
		"missing":    {missing, "there's no file at " + missing},
		"not a key":  {notAKey, "we can't use " + notAKey},
		"inline key": {"-----BEGIN RSA PRIVATE KEY-----", "client_key holds key text"},
	} {
		for _, tty := range []bool{true, false} {
			for _, extra := range [][]string{nil, {"--ssl-verify-mode", "verify_none"}} {
				t.Run(fmt.Sprintf("%s/tty=%v/%v", name, tty, extra), func(t *testing.T) {
					home := t.TempDir()
					t.Setenv("HOME", home)
					out, stderr := runSetup(t, tty, "", append(setupFlagsWithKey(srv.URL, tc.key), extra...)...)
					if strings.Contains(out+stderr, "ready to go") {
						t.Errorf("setup says it's ready without a key:\n%s", out)
					}
					wantAllIn(t, out, "Wrote credentials profile")
					told := stderr
					if tty {
						told = out
					}
					wantAllIn(t, told, "Your profile is saved", tc.want, "cinc config validate")
					if _, err := os.Stat(filepath.Join(home, ".cinc", "credentials")); err != nil {
						t.Errorf("the profile should be saved: %v", err)
					}
				})
			}
		}
	}
}

func savedCerts(t *testing.T, home string) []string {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(home, ".cinc", "trusted_certs", "*"))
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func wantAllIn(t *testing.T, got string, wants ...string) {
	t.Helper()
	for _, want := range wants {
		if !strings.Contains(got, want) {
			t.Errorf("output is missing %q:\n%s", want, got)
		}
	}
}

func TestSetupTrustsASelfSignedServerWhenTold(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	srv := selfSignedServer(t)
	out, _ := runSetup(t, true, "y\n", setupFlags(t, srv.URL)...)
	wantAllIn(t, out, "self-signed", "Fingerprint", "intercepting", "openssl x509", "[y/N]", "ready to go")
	if files := savedCerts(t, home); len(files) != 1 {
		t.Fatalf("trusted_certs holds %v, want one certificate", files)
	}
	// Nothing left to ask the second time.
	out, _ = runSetup(t, true, "", setupFlags(t, srv.URL)...)
	if strings.Contains(out, "self-signed") || !strings.Contains(out, "ready to go") {
		t.Errorf("setup asked again about a trusted server:\n%s", out)
	}
}

func TestSetupDoesNotTrustWithoutAYes(t *testing.T) {
	for name, answer := range map[string]string{"no": "n\n", "Enter": "\n", "end of input": "", "something else": "sure\n"} {
		t.Run(name, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			out, _ := runSetup(t, true, answer, setupFlags(t, selfSignedServer(t).URL)...)
			if files := savedCerts(t, home); len(files) != 0 {
				t.Errorf("answering %q saved %v", answer, files)
			}
			if strings.Contains(out, "ready to go") {
				t.Errorf("setup says it's ready with a server it can't talk to:\n%s", out)
			}
			wantAllIn(t, out, "Wrote credentials profile", "cinc config create")
			if _, err := os.Stat(filepath.Join(home, ".cinc", "credentials")); err != nil {
				t.Errorf("declining should keep the profile: %v", err)
			}
		})
	}
}

func TestSetupNeverTrustsWithoutATerminal(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	out, stderr := runSetup(t, false, "y\n", setupFlags(t, selfSignedServer(t).URL)...)
	if files := savedCerts(t, home); len(files) != 0 {
		t.Errorf("a script saved %v without anyone agreeing", files)
	}
	if strings.Contains(out, "[y/N]") {
		t.Errorf("asked a question with no terminal:\n%s", out)
	}
	wantAllIn(t, stderr, "self-signed", "SHA256", "trusted_certs")
}

// The question comes after the interactive prompts, from the same input.
func TestInteractiveSetupTrustsASelfSignedServer(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	srv := selfSignedServer(t)
	answers := []string{"", "lab", "", "tim", "/keys/tim.pem", srv.URL, "acme", "y"}
	out, _ := runSetup(t, true, strings.Join(answers, "\n")+"\n")
	if strings.Contains(out, "SSL verify mode") {
		t.Errorf("setup should not ask about SSL verify mode:\n%s", out)
	}
	if files := savedCerts(t, home); len(files) != 1 {
		t.Errorf("trusted_certs holds %v, want one certificate\n%s", files, out)
	}
}

func TestSetupWarnsWhenATrustedCertificateChanged(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	srv := selfSignedServer(t)
	runSetup(t, true, "y\n", setupFlags(t, srv.URL)...)
	files := savedCerts(t, home)
	if len(files) != 1 {
		t.Fatal(files)
	}
	// Stand in for the certificate this server used to have.
	if err := os.WriteFile(files[0], []byte(otherCertPEM(t)), 0o600); err != nil {
		t.Fatal(err)
	}
	out, _ := runSetup(t, true, "n\n", setupFlags(t, srv.URL)...)
	wantAllIn(t, out, "WARNING", "isn't the one you trusted")
}

func TestSetupSaysWhenTheServerIsUnreachable(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	srv := selfSignedServer(t)
	srv.Close()
	out, _ := runSetup(t, true, "", setupFlags(t, srv.URL)...)
	wantAllIn(t, out, "Wrote credentials profile", "couldn't connect")
	if strings.Contains(out, "ready to go") {
		t.Errorf("setup says it's ready with a server that's down:\n%s", out)
	}
}

func TestSetupSkipsTheCheckWhenVerificationIsOff(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	out, _ := runSetup(t, true, "", append(setupFlags(t, selfSignedServer(t).URL), "--ssl-verify-mode", "verify_none")...)
	if strings.Contains(out, "Fingerprint") {
		t.Errorf("asked to trust a certificate the profile doesn't check:\n%s", out)
	}
}

func TestFirstRunSetupTrustsASelfSignedServer(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	prev := checkServer
	checkServer = client.CheckServer
	t.Cleanup(func() { checkServer = prev })
	swapTTY(t, true)
	srv := selfSignedServer(t)
	cfgPath := filepath.Join(home, ".cinc", "credentials")
	c := fakeCmd("", "", strings.Join([]string{"", "", "", "tim", "/keys/tim.pem", srv.URL, "acme", "y"}, "\n")+"\n", new(bytes.Buffer))
	if err := realRunFirstRunConfigure(c, cfgPath); err != nil {
		t.Fatal(err)
	}
	if files := savedCerts(t, home); len(files) != 1 {
		t.Errorf("trusted_certs holds %v, want one certificate", files)
	}
	if _, err := config.Load(cfgPath); err != nil {
		t.Error(err)
	}
}

// otherCertPEM is a certificate no test server uses.
func otherCertPEM(t *testing.T) string {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(7), NotBefore: time.Now(), NotAfter: time.Now().Add(time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
}
