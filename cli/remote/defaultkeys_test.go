package remote

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"
	"golang.org/x/crypto/ssh/knownhosts"
)

// writeKey saves a new private key as ~/.ssh/<name> and returns its public
// half. passphrase "" leaves it unprotected.
func writeKey(t *testing.T, home, name, passphrase string) ssh.PublicKey {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	var block *pem.Block
	if passphrase == "" {
		block, err = ssh.MarshalPrivateKey(priv, "")
	} else {
		block, err = ssh.MarshalPrivateKeyWithPassphrase(priv, "", []byte(passphrase))
	}
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(home, ".ssh"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".ssh", name), pem.EncodeToMemory(block), 0o600); err != nil {
		t.Fatal(err)
	}
	key, err := ssh.NewPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	return key
}

// startKeySSHServer accepts only the given public key, and returns its port
// and host key.
func startKeySSHServer(t *testing.T, accept ssh.PublicKey) (int, ssh.PublicKey) {
	t.Helper()
	_, hostKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(hostKey)
	if err != nil {
		t.Fatal(err)
	}
	config := &ssh.ServerConfig{PublicKeyCallback: func(_ ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
		if string(key.Marshal()) == string(accept.Marshal()) {
			return nil, nil
		}
		return nil, fmt.Errorf("unknown key")
	}}
	config.AddHostKey(signer)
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
	return l.Addr().(*net.TCPAddr).Port, signer.PublicKey()
}

func runKeyLogin(port int, opts SSHOptions) CommandResult {
	opts.User, opts.Port, opts.Timeout = "tester", port, 5*time.Second
	return NativeRunner{}.Run(context.Background(), Target{Host: "127.0.0.1"}, "true", opts)
}

func TestRunTriesTheDefaultKeys(t *testing.T) {
	for _, name := range []string{"id_ed25519", "id_ecdsa", "id_rsa"} {
		t.Run(name, func(t *testing.T) {
			home := isolateHome(t)
			port, _ := startKeySSHServer(t, writeKey(t, home, name, ""))
			if result := runKeyLogin(port, SSHOptions{}); result.ExitCode != 0 {
				t.Fatalf("~/.ssh/%s should have logged in: %+v", name, result)
			}
		})
	}
}

// TestRunTriesTheDefaultKeysAfterTheAgents: x/crypto tries only the first
// auth method of each kind, so keys offered as a second public key method
// would never be tried while an agent is running.
func TestRunTriesTheDefaultKeysAfterTheAgents(t *testing.T) {
	home := isolateHome(t)
	port, _ := startKeySSHServer(t, writeKey(t, home, "id_ed25519", ""))

	_, other, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	ring := agent.NewKeyring()
	if err := ring.Add(agent.AddedKey{PrivateKey: other}); err != nil {
		t.Fatal(err)
	}
	sock := filepath.Join(shortTempDir(t), "agent.sock")
	l, err := net.Listen("unix", sock)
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
			go func() { _ = agent.ServeAgent(ring, conn) }()
		}
	}()
	if result := runKeyLogin(port, SSHOptions{UseAgent: true, AgentSocket: sock}); result.ExitCode != 0 {
		t.Fatalf("the agent's key is refused, so ~/.ssh/id_ed25519 should be tried next: %+v", result)
	}
}

// TestRunUsesOnlyTheNamedIdentityFile: naming a key means that key.
func TestRunUsesOnlyTheNamedIdentityFile(t *testing.T) {
	home := isolateHome(t)
	port, _ := startKeySSHServer(t, writeKey(t, home, "id_ed25519", ""))
	writeKey(t, home, "deploy", "")
	result := runKeyLogin(port, SSHOptions{IdentityFile: filepath.Join(home, ".ssh", "deploy")})
	if result.Reason != ReasonAuth {
		t.Fatalf("Reason = %q, want %q: %+v", result.Reason, ReasonAuth, result)
	}
}

func TestRunExplainsAPassphraseProtectedDefaultKey(t *testing.T) {
	home := isolateHome(t)
	port, _ := startKeySSHServer(t, writeKey(t, home, "id_ed25519", "hunter2"))
	result := runKeyLogin(port, SSHOptions{})
	if result.Reason != ReasonConfig {
		t.Fatalf("Reason = %q, want %q: %+v", result.Reason, ReasonConfig, result)
	}
	wantAll(t, "hint", result.Hint, "passphrase", "ssh-add "+filepath.Join(home, ".ssh", "id_ed25519"))
}

func TestRunReturnsAnUnknownHostsKeyToTrust(t *testing.T) {
	home := isolateHome(t)
	port, hostKey := startKeySSHServer(t, writeKey(t, home, "id_ed25519", ""))

	// A known_hosts without a final newline must not have our line glued on.
	other := writeKey(t, home, "other", "")
	path := writeKnownHosts(t, home, knownhosts.Line([]string{"elsewhere.example.com"}, other))
	opts := SSHOptions{VerifyHost: true}
	result := runKeyLogin(port, opts)
	if result.Reason != ReasonUnknownHostKey || result.UnknownHostKey == nil {
		t.Fatalf("want the unknown host key back: %+v", result)
	}
	if got, want := result.UnknownHostKey.Fingerprint(), ssh.FingerprintSHA256(hostKey); got != want {
		t.Fatalf("fingerprint = %s, want %s", got, want)
	}
	if err := result.UnknownHostKey.Trust(); err != nil {
		t.Fatal(err)
	}
	if result := runKeyLogin(port, opts); result.ExitCode != 0 {
		t.Fatalf("the host is trusted now, so this should connect: %+v", result)
	}
	if _, err := knownhosts.New(path); err != nil {
		t.Fatalf("known_hosts no longer parses: %v", err)
	}
}

func TestTrustCreatesKnownHosts(t *testing.T) {
	home := isolateHome(t)
	port, _ := startKeySSHServer(t, writeKey(t, home, "id_ed25519", ""))
	path := filepath.Join(home, ".ssh", "known_hosts")
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	opts := SSHOptions{VerifyHost: true, NewKnownHosts: true}
	result := runKeyLogin(port, opts)
	if result.UnknownHostKey == nil {
		t.Fatalf("a missing known_hosts means an unknown host: %+v", result)
	}
	if err := result.UnknownHostKey.Trust(); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("known_hosts mode = %v, want 0600", info.Mode().Perm())
	}
	if result := runKeyLogin(port, opts); result.ExitCode != 0 {
		t.Fatalf("should connect: %+v", result)
	}
}

// TestRunNeverOffersToTrustAChangedKey: a changed key may be an attack, so
// it is not something to say yes to at a prompt.
func TestRunNeverOffersToTrustAChangedKey(t *testing.T) {
	home := isolateHome(t)
	port, _ := startKeySSHServer(t, writeKey(t, home, "id_ed25519", ""))
	other := writeKey(t, home, "other", "")
	writeKnownHosts(t, home, knownhosts.Line([]string{knownhosts.Normalize(fmt.Sprintf("127.0.0.1:%d", port))}, other)+"\n")
	result := runKeyLogin(port, SSHOptions{VerifyHost: true})
	if result.Reason != ReasonHostKeyMismatch || result.UnknownHostKey != nil {
		t.Fatalf("want a mismatch with nothing to trust: %+v", result)
	}
}
