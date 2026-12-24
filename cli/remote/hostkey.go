package remote

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

// UnknownHostKey is the key offered by a host that known_hosts doesn't list.
// There is none for a host whose key changed: that may be an attack, so it
// takes more than a yes at a prompt.
type UnknownHostKey struct {
	// path is the known_hosts file Trust adds the key to, and address the
	// host as that file spells it.
	path, address string
	key           ssh.PublicKey
}

// NewUnknownHostKey is the key offered by address ("host" or "[host]:port"),
// which Trust adds to the known_hosts file at path.
func NewUnknownHostKey(path, address string, key ssh.PublicKey) *UnknownHostKey {
	return &UnknownHostKey{path: path, address: address, key: key}
}

// Fingerprint is the key's SHA-256 fingerprint, as ssh and ssh-keygen show it.
func (k *UnknownHostKey) Fingerprint() string { return ssh.FingerprintSHA256(k.key) }

// Type is the kind of key as ssh-keygen names it, such as ED25519.
func (k *UnknownHostKey) Type() string { return strings.ToUpper(k.kind()) }

// HostFile is where sshd usually keeps the public half on the host, for
// checking the fingerprint there.
func (k *UnknownHostKey) HostFile() string { return "/etc/ssh/ssh_host_" + k.kind() + "_key.pub" }

// KnownHosts is the file Trust adds the key to.
func (k *UnknownHostKey) KnownHosts() string { return k.path }

func (k *UnknownHostKey) kind() string {
	switch t := k.key.Type(); {
	case strings.HasPrefix(t, "ecdsa-"):
		return "ecdsa"
	default:
		return strings.TrimPrefix(t, "ssh-")
	}
}

// Trust adds the key to known_hosts, creating the file if there is none.
func (k *UnknownHostKey) Trust() error {
	if err := k.trust(); err != nil {
		return fmt.Errorf("we couldn't add the host's key to %s: %w", k.path, err)
	}
	return nil
}

func (k *UnknownHostKey) trust() error {
	if err := os.MkdirAll(filepath.Dir(k.path), 0o700); err != nil {
		return err
	}
	existing, err := os.ReadFile(k.path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	line := knownhosts.Line([]string{k.address}, k.key) + "\n"
	if len(existing) > 0 && !bytes.HasSuffix(existing, []byte("\n")) {
		line = "\n" + line
	}
	f, err := os.OpenFile(k.path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = f.WriteString(line)
	return errors.Join(err, f.Close())
}
