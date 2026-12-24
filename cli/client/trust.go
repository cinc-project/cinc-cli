package client

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	cinc "github.com/cinc-project/cinc-api"

	"github.com/cinc-project/cinc-cli/cli/config"
)

// CheckServer reports whether p's server answers, over a connection verified
// the way every command verifies it. Any HTTP answer passes: a server that
// was just installed may not have the profile's organization or client yet,
// and the profile's key may not have been fetched. The request isn't signed,
// so the key isn't read.
func CheckServer(ctx context.Context, p config.Profile) error {
	opts, err := trustOptions(p)
	if err != nil {
		return err
	}
	// The API client won't be built without a key, though Fetch never uses it.
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return err
	}
	// Following a redirect would check some other server.
	noRedirects := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	opts = append([]cinc.Option{cinc.WithHTTPClient(noRedirects), cinc.WithMaxRetries(0)}, opts...)
	c, err := cinc.NewClient(cinc.Config{ServerURL: p.ServerURL, Org: p.Org, ClientName: p.ClientName, Key: key}, opts...)
	if err != nil {
		return err
	}
	err = c.Fetch(ctx, c.ServerURL()+"/_status", func(io.Reader) error { return nil })
	// The transport's errors are url.Errors; anything else means it answered.
	var uerr *url.Error
	if errors.As(err, &uerr) {
		return err
	}
	return nil
}

// UntrustedCert is a server's self-signed certificate that the profile doesn't
// trust yet, and that trusting would make work.
type UntrustedCert struct {
	// Host is the server's host name, which the certificate is valid for.
	Host string
	Cert *x509.Certificate
	// Path is where Save writes it.
	Path string
	// server is the host and port the certificate is trusted for.
	server string
	// Changed is set when the profile already trusts a different certificate
	// for this server. The server may have a new one, or something else may
	// be answering for it.
	Changed bool
}

// Fingerprint is the certificate's SHA-256 fingerprint, written as
// `openssl x509 -fingerprint` prints it.
func (u *UntrustedCert) Fingerprint() string {
	sum := sha256.Sum256(u.Cert.Raw)
	return strings.ToUpper(strings.ReplaceAll(fmt.Sprintf("% x", sum), " ", ":"))
}

// Save trusts the certificate for its server alone, by writing it to the
// profile's trusted_certs directory.
func (u *UntrustedCert) Save() error {
	if err := u.save(); err != nil {
		return fmt.Errorf("we couldn't save the certificate to %s: %w. Check that you can write to that directory, then try again", u.Path, err)
	}
	return nil
}

func (u *UntrustedCert) save() error {
	dir := filepath.Dir(u.Path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	// Written aside and renamed, so a failure can't leave half a certificate
	// where a good one was. LoadTrustedCerts ignores the temporary name.
	f, err := os.CreateTemp(dir, ".trust-*.tmp")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(f.Name()) }()
	_, err = fmt.Fprintf(f, "%s%s\n", savedForPrefix, u.server)
	if err == nil {
		err = pem.Encode(f, &pem.Block{Type: "CERTIFICATE", Bytes: u.Cert.Raw})
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), u.Path)
}

// savedForPrefix starts the first line of a certificate Save wrote, and the
// server's host and port follow. PEM readers skip text before the certificate.
//
// Everything in trusted_certs is otherwise a CA for every server, and a
// self-signed certificate is usually marked as one, so its key could vouch
// for servers the user was never asked about. cinc-client and knife don't
// know this line and treat the file like any other.
const savedForPrefix = "# Trusted by cinc only for "

// savedFor returns the server a certificate file was saved for, or false for a
// file the user put there, which applies to every server.
func savedFor(data []byte) (server string, ok bool) {
	line, _, _ := strings.Cut(string(data), "\n")
	server, ok = strings.CutPrefix(line, savedForPrefix)
	return strings.TrimSpace(server), ok
}

// serverID is a server URL's host and port, in one spelling.
func serverID(serverURL string) string {
	u, err := url.Parse(serverURL)
	if err != nil {
		return ""
	}
	port := u.Port()
	if port == "" {
		port = "443"
	}
	return net.JoinHostPort(strings.ToLower(u.Hostname()), port)
}

// InspectUntrusted looks into an error CheckServer returned for p. When the
// server's certificate was refused only because it's self-signed, it returns
// that certificate, for the user to decide on. When trusting the certificate
// wouldn't help or would be the wrong fix, it returns an error that says so.
// Both are nil when the error isn't about a certificate.
//
// The certificate comes from the refused handshake, so no unverified
// connection is ever used.
func InspectUntrusted(p config.Profile, err error) (*UntrustedCert, error) {
	var certErr *tls.CertificateVerificationError
	if !errors.As(err, &certErr) || len(certErr.UnverifiedCertificates) == 0 {
		return nil, nil
	}
	server, perr := url.Parse(p.ServerURL)
	if perr != nil {
		return nil, perr
	}
	leaf, host := certErr.UnverifiedCertificates[0], server.Hostname()

	// Go reports an unknown signer ahead of either of these, so the error
	// alone would suggest trusting a certificate that still wouldn't work.
	if leaf.VerifyHostname(host) != nil {
		return nil, fmt.Errorf("the certificate %s sent is for %s, so we can't use it to verify %s. Use a name the certificate covers in the server URL, or give the server a certificate for %s",
			server.Host, certNames(leaf), host, host)
	}
	now := time.Now()
	if now.After(leaf.NotAfter) {
		return nil, fmt.Errorf("the certificate of %s expired on %s. The server needs a new one before we can connect", server.Host, leaf.NotAfter.Format(time.DateOnly))
	}
	if now.Before(leaf.NotBefore) {
		return nil, fmt.Errorf("the certificate of %s isn't valid until %s. Check that the clocks on this machine and the server are right", server.Host, leaf.NotBefore.Format(time.RFC3339))
	}

	dir, derr := p.TrustedCertsSaveDir()
	if derr != nil {
		return nil, derr
	}
	if !isSelfSigned(leaf) {
		return nil, fmt.Errorf("the certificate of %s was issued by a CA this machine doesn't trust (%q). Ask whoever runs the server for that CA's certificate and put it in %s, as a .crt or .pem file", server.Host, leaf.Issuer.String(), dir)
	}
	// Whatever else could be wrong with it, such as not being a server's
	// certificate.
	self := x509.NewCertPool()
	self.AddCert(leaf)
	if _, verr := leaf.Verify(x509.VerifyOptions{Roots: self, DNSName: host}); verr != nil {
		return nil, fmt.Errorf("the certificate of %s can't be used to verify it, even if we trust it: %w", server.Host, verr)
	}

	u := &UntrustedCert{Host: host, Cert: leaf, Path: filepath.Join(dir, certFileName(server)), server: serverID(p.ServerURL)}
	u.Changed = trustsAnother(u)
	return u, nil
}

// isSelfSigned reports whether cert is signed by its own key. (Its
// CheckSignatureFrom method would refuse a certificate that isn't a CA.)
func isSelfSigned(cert *x509.Certificate) bool {
	return bytes.Equal(cert.RawIssuer, cert.RawSubject) &&
		cert.CheckSignature(cert.SignatureAlgorithm, cert.RawTBSCertificate, cert.Signature) == nil
}

// certNames lists the names a certificate is valid for. They are quoted
// because the server chose them and they are headed for a terminal.
func certNames(cert *x509.Certificate) string {
	var names []string
	for _, n := range cert.DNSNames {
		names = append(names, fmt.Sprintf("%q", n))
	}
	for _, ip := range cert.IPAddresses {
		names = append(names, ip.String())
	}
	if len(names) == 0 {
		return "no host at all"
	}
	return strings.Join(names, ", ")
}

var notInFileName = regexp.MustCompile(`[^a-z0-9.-]+`)

// certFileName names the file a server's certificate is saved in. It is the
// host, and the port unless it's the usual one, because two servers' own
// names for themselves (the common name) can be the same.
func certFileName(server *url.URL) string {
	name := hostFileName(server)
	if port := server.Port(); port != "" && port != "443" {
		name += "_" + port
	}
	return name + ".crt"
}

// hostFileName is a host as part of a file name. An IPv6 address loses its
// colons, which not every file system takes.
func hostFileName(server *url.URL) string {
	return notInFileName.ReplaceAllString(strings.ToLower(server.Hostname()), "_")
}

// otherPortsFile matches the names certFileName gives servers on one host.
func otherPortsFile(name, host string) bool {
	rest, ok := strings.CutPrefix(name, notInFileName.ReplaceAllString(strings.ToLower(host), "_"))
	return ok && regexp.MustCompile(`^(_[0-9]+)?\.crt$`).MatchString(rest)
}

// trustsAnother reports whether u's directory already holds a self-signed
// certificate for the same server: one we saved, or one another tool did
// that is valid for its host. A certificate we saved for another port of the
// host belongs to a different server.
func trustsAnother(u *UntrustedCert) bool {
	if _, err := os.Stat(u.Path); err == nil {
		return true
	}
	dir := filepath.Dir(u.Path)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, e := range entries {
		if e.IsDir() || !isCertFileName(e.Name()) || otherPortsFile(e.Name(), u.Host) {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			continue
		}
		for block, rest := pem.Decode(data); block != nil; block, rest = pem.Decode(rest) {
			cert, err := x509.ParseCertificate(block.Bytes)
			if err == nil && isSelfSigned(cert) && cert.VerifyHostname(u.Host) == nil {
				return true
			}
		}
	}
	return false
}
