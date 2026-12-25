package remote

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"fmt"
	"net"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

// startMultiKeySSHServer is startTestSSHServer with one host key per given
// private key, as a real sshd has (typically RSA, ECDSA and Ed25519).
func startMultiKeySSHServer(t *testing.T, keys ...crypto.Signer) (int, []ssh.Signer) {
	t.Helper()
	config := &ssh.ServerConfig{
		PasswordCallback: func(conn ssh.ConnMetadata, password []byte) (*ssh.Permissions, error) {
			if conn.User() == "tester" && string(password) == "secret" {
				return nil, nil
			}
			return nil, fmt.Errorf("password rejected")
		},
	}
	var signers []ssh.Signer
	for _, key := range keys {
		signer, err := ssh.NewSignerFromSigner(key)
		if err != nil {
			t.Fatal(err)
		}
		config.AddHostKey(signer)
		signers = append(signers, signer)
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	go func() {
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			go serveTestSSHConn(conn, config)
		}
	}()
	return l.Addr().(*net.TCPAddr).Port, signers
}

func testHostKeys(t *testing.T) (ed, ec, rs crypto.Signer) {
	t.Helper()
	_, edKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	ecKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	rsaKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	return edKey, ecKey, rsaKey
}

// TestRunAcceptsAnyKnownHostKeyType pins host key checking against a server
// with several host keys when known_hosts holds only one of them, which is
// what OpenSSH usually records. Left to itself x/crypto asks for ECDSA or
// RSA ahead of Ed25519, so it got a key known_hosts didn't list and called
// it a mismatch, where `ssh` to the same host succeeds.
func TestRunAcceptsAnyKnownHostKeyType(t *testing.T) {
	ed, ec, rs := testHostKeys(t)
	port, signers := startMultiKeySSHServer(t, rs, ec, ed)
	addr := knownhosts.Normalize(fmt.Sprintf("127.0.0.1:%d", port))
	for i, name := range []string{"rsa", "ecdsa", "ed25519"} {
		t.Run(name, func(t *testing.T) {
			home := isolateHome(t)
			writeKnownHosts(t, home, knownhosts.Line([]string{addr}, signers[i].PublicKey())+"\n")
			result := NativeRunner{}.Run(context.Background(), Target{Host: "127.0.0.1"}, "true", SSHOptions{
				User: "tester", Password: "secret", Port: port, Timeout: 5 * time.Second, VerifyHost: true,
			})
			if result.ExitCode != 0 {
				t.Fatalf("known_hosts lists the server's %s key, so the connection should succeed: %+v", name, result)
			}
		})
	}
}

// TestRunStillRejectsAChangedHostKey: limiting the key types asked for must
// not turn a real mismatch into a pass.
func TestRunStillRejectsAChangedHostKey(t *testing.T) {
	ed, _, _ := testHostKeys(t)
	port, _ := startMultiKeySSHServer(t, ed)
	other, _, _ := testHostKeys(t)
	otherSigner, err := ssh.NewSignerFromSigner(other)
	if err != nil {
		t.Fatal(err)
	}
	home := isolateHome(t)
	addr := knownhosts.Normalize(fmt.Sprintf("127.0.0.1:%d", port))
	writeKnownHosts(t, home, knownhosts.Line([]string{addr}, otherSigner.PublicKey())+"\n")
	result := NativeRunner{}.Run(context.Background(), Target{Host: "127.0.0.1"}, "true", SSHOptions{
		User: "tester", Password: "secret", Port: port, Timeout: 5 * time.Second, VerifyHost: true,
	})
	if result.Reason != ReasonHostKeyMismatch {
		t.Fatalf("Reason = %q, want %q: %+v", result.Reason, ReasonHostKeyMismatch, result)
	}
}

// TestRunRejectsAHostThatDroppedItsKnownKeyType: known_hosts holds an RSA
// key but the server now has only Ed25519. That is a changed host key, as
// ssh reports it, not a failure to agree on an algorithm.
func TestRunRejectsAHostThatDroppedItsKnownKeyType(t *testing.T) {
	ed, _, rs := testHostKeys(t)
	port, _ := startMultiKeySSHServer(t, ed)
	rsaSigner, err := ssh.NewSignerFromSigner(rs)
	if err != nil {
		t.Fatal(err)
	}
	home := isolateHome(t)
	addr := knownhosts.Normalize(fmt.Sprintf("127.0.0.1:%d", port))
	writeKnownHosts(t, home, knownhosts.Line([]string{addr}, rsaSigner.PublicKey())+"\n")
	result := NativeRunner{}.Run(context.Background(), Target{Host: "127.0.0.1"}, "true", SSHOptions{
		User: "tester", Password: "secret", Port: port, Timeout: 5 * time.Second, VerifyHost: true,
	})
	if result.Reason != ReasonHostKeyMismatch {
		t.Fatalf("Reason = %q, want %q: %+v", result.Reason, ReasonHostKeyMismatch, result)
	}
}

// TestRunShowsAnUnknownHostTheKeySSHWouldShow: we tell the user to compare the
// fingerprint with another source, usually ssh, so a host with several keys has
// to show the same one here as there.
func TestRunShowsAnUnknownHostTheKeySSHWouldShow(t *testing.T) {
	ed, ec, rs := testHostKeys(t)
	for _, tc := range []struct {
		name string
		keys []crypto.Signer
		want string
	}{
		{"ed25519 first", []crypto.Signer{rs, ec, ed}, "ED25519"},
		{"then ecdsa", []crypto.Signer{rs, ec}, "ECDSA"},
		{"then rsa", []crypto.Signer{rs}, "RSA"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			port, _ := startMultiKeySSHServer(t, tc.keys...)
			writeKnownHosts(t, isolateHome(t), "")
			result := NativeRunner{}.Run(context.Background(), Target{Host: "127.0.0.1"}, "true", SSHOptions{
				User: "tester", Password: "secret", Port: port, Timeout: 5 * time.Second, VerifyHost: true,
			})
			if result.UnknownHostKey == nil {
				t.Fatalf("the host isn't in known_hosts, so we should get its key: %+v", result)
			}
			if got := result.UnknownHostKey.Type(); got != tc.want {
				t.Errorf("host key = %s, want %s, the one ssh shows", got, tc.want)
			}
		})
	}
}
