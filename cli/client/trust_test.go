package client

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"io"
	"log"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cinc-project/cinc-cli/cli/config"
)

// certOpts describes a test server's certificate. The zero value is
// self-signed, for 127.0.0.1, and valid now.
type certOpts struct {
	ip     string
	ends   time.Duration
	signer *tls.Certificate
	leaf   bool // CA:FALSE
}

func makeCert(t *testing.T, o certOpts) tls.Certificate {
	t.Helper()
	if o.ip == "" {
		o.ip = "127.0.0.1"
	}
	if o.ends == 0 {
		o.ends = time.Hour
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	serial, err := rand.Int(rand.Reader, big.NewInt(1<<62))
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: serial, Subject: pkix.Name{CommonName: "cert-" + serial.String()},
		NotBefore: time.Now().Add(-48 * time.Hour), NotAfter: time.Now().Add(o.ends),
		BasicConstraintsValid: true, IsCA: !o.leaf, IPAddresses: []net.IP{net.ParseIP(o.ip)},
	}
	parent, signKey := tmpl, any(key)
	if o.signer != nil {
		if parent, err = x509.ParseCertificate(o.signer.Certificate[0]); err != nil {
			t.Fatal(err)
		}
		signKey = o.signer.PrivateKey
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, parent, &key.PublicKey, signKey)
	if err != nil {
		t.Fatal(err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
}

func certServer(t *testing.T, cert tls.Certificate, h http.HandlerFunc) *httptest.Server {
	t.Helper()
	srv := httptest.NewUnstartedServer(h)
	srv.Config.ErrorLog = log.New(io.Discard, "", 0)
	srv.TLS = &tls.Config{Certificates: []tls.Certificate{cert}}
	srv.StartTLS()
	t.Cleanup(srv.Close)
	return srv
}

func notFound(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNotFound) }

// trustProfile is a profile with no usable key: a new user may not have
// fetched it yet, and whether to trust the server doesn't depend on it.
func trustProfile(serverURL string) config.Profile {
	return config.Profile{ServerURL: serverURL, Org: "acme", ClientName: "tim", KeyPath: "/does/not/exist.pem"}
}

func TestCheckServerAcceptsAnyAnswer(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	for _, code := range []int{200, 302, 401, 404, 503} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Location", "https://elsewhere.invalid/")
			w.WriteHeader(code)
		}))
		if err := CheckServer(context.Background(), trustProfile(srv.URL)); err != nil {
			t.Errorf("a %d is an answer, but CheckServer = %v", code, err)
		}
		srv.Close()
	}
}

func TestCheckServerReportsAServerThatIsDown(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	srv := httptest.NewServer(http.HandlerFunc(notFound))
	srv.Close()
	p := trustProfile(srv.URL)
	err := CheckServer(context.Background(), p)
	if err == nil {
		t.Fatal("CheckServer passed a server that is down")
	}
	if u, problem := InspectUntrusted(p, err); u != nil || problem != nil {
		t.Errorf("InspectUntrusted = %v, %v for a server that is down, want nothing", u, problem)
	}
}

func TestTrustSelfSignedCertificate(t *testing.T) {
	for name, opts := range map[string]certOpts{"CA:TRUE": {}, "CA:FALSE": {leaf: true}} {
		t.Run(name, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			cert := makeCert(t, opts)
			srv := certServer(t, cert, notFound)
			p := trustProfile(srv.URL)

			err := CheckServer(context.Background(), p)
			u, problem := InspectUntrusted(p, err)
			if u == nil || problem != nil {
				t.Fatalf("InspectUntrusted(%v) = %v, %v; want a certificate to offer", err, u, problem)
			}
			sum := sha256.Sum256(cert.Certificate[0])
			want := strings.ToUpper(strings.ReplaceAll(fmt.Sprintf("% x", sum), " ", ":"))
			if u.Fingerprint() != want {
				t.Errorf("Fingerprint = %s, want %s, as openssl prints it", u.Fingerprint(), want)
			}
			if u.Changed {
				t.Error("Changed is set for a server never trusted before")
			}
			if _, err := os.Stat(filepath.Join(home, ".cinc")); err == nil {
				t.Error("inspecting a certificate wrote to disk before anyone agreed to trust it")
			}
			if err := u.Save(); err != nil {
				t.Fatal(err)
			}
			if filepath.Dir(u.Path) != filepath.Join(home, ".cinc", "trusted_certs") {
				t.Errorf("saved to %s, want ~/.cinc/trusted_certs", u.Path)
			}
			if err := CheckServer(context.Background(), p); err != nil {
				t.Errorf("CheckServer after trusting = %v", err)
			}
		})
	}
}

// ~/.cinc/trusted_certs hides ~/.chef/trusted_certs, so creating it would
// drop every certificate a knife user already trusts.
func TestTrustSavesBesideKnifesCertificates(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir := filepath.Join(home, ".chef", "trusted_certs")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	srv := certServer(t, makeCert(t, certOpts{}), notFound)
	p := trustProfile(srv.URL)
	u, _ := InspectUntrusted(p, CheckServer(context.Background(), p))
	if u == nil {
		t.Fatal("no certificate offered")
	}
	if err := u.Save(); err != nil {
		t.Fatal(err)
	}
	if filepath.Dir(u.Path) != dir {
		t.Errorf("saved to %s, want it in %s", u.Path, dir)
	}
	if _, err := os.Stat(filepath.Join(home, ".cinc", "trusted_certs")); err == nil {
		t.Error("created ~/.cinc/trusted_certs, which hides ~/.chef/trusted_certs")
	}
}

func TestInspectUntrustedRefusesWhatTrustWouldNotFix(t *testing.T) {
	ca := makeCert(t, certOpts{})
	for name, tc := range map[string]struct {
		opts certOpts
		want []string
	}{
		"another host": {certOpts{ip: "10.0.0.1"}, []string{"127.0.0.1", "10.0.0.1"}},
		"expired":      {certOpts{ends: -time.Hour}, []string{"expired"}},
		"private CA":   {certOpts{signer: &ca, leaf: true}, []string{"CA", "trusted_certs"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("HOME", t.TempDir())
			srv := certServer(t, makeCert(t, tc.opts), notFound)
			p := trustProfile(srv.URL)
			u, problem := InspectUntrusted(p, CheckServer(context.Background(), p))
			if u != nil || problem == nil {
				t.Fatalf("InspectUntrusted = %v, %v; want only an explanation", u, problem)
			}
			for _, want := range tc.want {
				if !strings.Contains(problem.Error(), want) {
					t.Errorf("explanation %q should mention %q", problem, want)
				}
			}
		})
	}
}

// A certificate that differs from the one trusted for this server is what an
// interception looks like, whichever tool saved the old one.
func TestInspectUntrustedNoticesAChangedCertificate(t *testing.T) {
	for _, name := range []string{"", "saved_by_knife.crt"} {
		t.Run("old file "+name, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			srv := certServer(t, makeCert(t, certOpts{}), notFound)
			p := trustProfile(srv.URL)
			old := makeCert(t, certOpts{})
			dir := filepath.Join(home, ".cinc", "trusted_certs")
			if name == "" {
				u, _ := InspectUntrusted(p, CheckServer(context.Background(), p))
				name = filepath.Base(u.Path)
			}
			writePEM(t, filepath.Join(dir, name), old)
			u, problem := InspectUntrusted(p, CheckServer(context.Background(), p))
			if u == nil || problem != nil || !u.Changed {
				t.Fatalf("InspectUntrusted = %+v, %v; want a changed certificate", u, problem)
			}
		})
	}
}

// Another server on the same host has its own certificate; that isn't a
// change to this one's.
func TestInspectUntrustedIgnoresAnotherPortsCertificate(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	first := trustProfile(certServer(t, makeCert(t, certOpts{}), notFound).URL)
	u, _ := InspectUntrusted(first, CheckServer(context.Background(), first))
	if err := u.Save(); err != nil {
		t.Fatal(err)
	}
	second := trustProfile(certServer(t, makeCert(t, certOpts{}), notFound).URL)
	u2, _ := InspectUntrusted(second, CheckServer(context.Background(), second))
	if u2 == nil || u2.Changed || u2.Path == u.Path {
		t.Errorf("second server = %+v, want its own file and Changed unset (first was %s)", u2, u.Path)
	}
}

// The prompt promises trust for one server. A self-signed certificate is
// usually a CA too, so without that limit its key could vouch for any server.
func TestTrustedCertificateCannotVouchForAnotherServer(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	cert := makeCert(t, certOpts{})
	trusted := trustProfile(certServer(t, cert, notFound).URL)
	u, _ := InspectUntrusted(trusted, CheckServer(context.Background(), trusted))
	if u == nil {
		t.Fatal("no certificate offered")
	}
	if err := u.Save(); err != nil {
		t.Fatal(err)
	}
	if err := CheckServer(context.Background(), trusted); err != nil {
		t.Fatalf("the trusted server itself: %v", err)
	}

	other := trustProfile(certServer(t, makeCert(t, certOpts{signer: &cert, leaf: true}), notFound).URL)
	if err := CheckServer(context.Background(), other); err == nil {
		t.Error("a certificate trusted for one server vouched for another")
	}
	if tc, err := TrustedCertsFor(other); err != nil || len(tc.Loaded)+len(tc.Skipped) != 0 {
		t.Errorf("TrustedCertsFor(other) = %+v, %v; want the file left out, not reported as broken", tc, err)
	}

	// A CA the user put there themselves still covers every server.
	writePEM(t, filepath.Join(home, ".cinc", "trusted_certs", "company-ca.crt"), cert)
	if err := CheckServer(context.Background(), other); err != nil {
		t.Errorf("a CA added by hand should cover every server: %v", err)
	}
}

func TestCertFileName(t *testing.T) {
	for raw, want := range map[string]string{
		"https://chef.example.com":      "chef.example.com.crt",
		"https://chef.example.com:443":  "chef.example.com.crt",
		"https://Chef.Example.com:8443": "chef.example.com_8443.crt",
		"https://[::1]:8443":            "_1_8443.crt",
	} {
		u, err := url.Parse(raw)
		if err != nil {
			t.Fatal(err)
		}
		if got := certFileName(u); got != want {
			t.Errorf("certFileName(%s) = %q, want %q", raw, got, want)
		}
	}
}

func writePEM(t *testing.T, path string, cert tls.Certificate) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	data := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert.Certificate[0]})
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
}
