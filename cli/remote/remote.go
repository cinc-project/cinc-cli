// Package remote implements SSH-based remote command execution for node
// workflows.
package remote

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	sshconfig "github.com/kevinburke/ssh_config"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"
	"golang.org/x/crypto/ssh/knownhosts"
)

var sshConfigGet = sshconfig.GetStrict

// Target identifies one remote host.
type Target struct {
	Host string `json:"host"`
	// Node is the name of the node the host was found from, if any.
	Node string `json:"-"`
	// Windows is whether the host runs Windows, as far as we know.
	Windows bool `json:"-"`
}

// SSHOptions configures native SSH connections.
type SSHOptions struct {
	User         string
	Password     string
	IdentityFile string
	AgentSocket  string
	Port         int
	Timeout      time.Duration
	UseAgent     bool
	VerifyHost   bool
	// NewKnownHosts treats a missing known_hosts file as an empty one, for a
	// caller that offers to trust the host (see CommandResult.UnknownHostKey).
	NewKnownHosts bool
	// Stdin, when set, is sent to the remote command's standard input. Use
	// it for anything secret: the command string itself becomes an argument
	// of the shell sshd starts, readable by every local user on the target
	// through ps or /proc/<pid>/cmdline for as long as the command runs.
	Stdin []byte
	// OnOutput, when set, gets each line the command prints, on stdout or
	// stderr, as it arrives. Calls never overlap for one host. The line is
	// as the host sent it: see SanitizeLine before printing it.
	OnOutput func(line string)
}

// CommandResult is the result of one command on one host.
type CommandResult struct {
	Host     string `json:"host"`
	Stdout   string `json:"stdout,omitempty"`
	Stderr   string `json:"stderr,omitempty"`
	ExitCode int    `json:"exit_code"`
	Error    string `json:"error,omitempty"`
	// Skipped marks a host the command was never attempted on, because
	// --exit-on-error stopped the run first. It is not a failure: the host
	// was not asked to do anything, so nothing is known about it.
	Skipped bool `json:"skipped,omitempty"`
	// Reason classifies a failure that happened before the command could
	// run, such as an unknown host key or a refused connection; it is one of
	// the Reason constants. It is empty when the command itself ran.
	Reason string `json:"reason,omitempty"`
	// Hint explains Reason: why it happens and what to do about it. Error
	// holds the one-line summary.
	Hint string `json:"hint,omitempty"`
	// UnknownHostKey is set with ReasonUnknownHostKey. A caller can show it
	// to the user, trust it, and run the command again.
	UnknownHostKey *UnknownHostKey `json:"-"`
	// MayBeRunning is set when the context ended before the command did, and
	// the host didn't confirm in time that the command had stopped.
	MayBeRunning bool `json:"-"`
}

// Runner executes a command on a target.
type Runner interface {
	Run(ctx context.Context, target Target, command string, opts SSHOptions) CommandResult
}

// NativeRunner is a Runner backed by golang.org/x/crypto/ssh.
type NativeRunner struct{}

// cancelGrace is how long Run waits for the host to end a command it was
// told to stop.
var cancelGrace = 10 * time.Second

// Run executes command on target through SSH. When ctx ends first, it asks the
// host to stop the command, so an interrupted one doesn't carry on by itself.
// A failure before the command
// could run comes back with Reason and Hint set, explaining it.
func (NativeRunner) Run(ctx context.Context, target Target, command string, opts SSHOptions) CommandResult {
	result := CommandResult{Host: target.Host}
	var err error
	opts, err = applyOpenSSHConfig(target.Host, opts)
	if err != nil {
		return failed(result, err)
	}
	config, closeAgent, err := clientConfig(opts)
	if err != nil {
		return failed(result, err)
	}
	// Held open for the duration of the session: the agent signs during the
	// handshake, and releasing it here keeps a fleet-wide run from exhausting
	// the process file descriptor limit one host at a time.
	defer closeAgent()
	// Remember the key the server offers, so a host key error can show its
	// fingerprint for the user to check.
	var presented ssh.PublicKey
	verify := config.HostKeyCallback
	config.HostKeyCallback = func(hostname string, remote net.Addr, key ssh.PublicKey) error {
		presented = key
		return verify(hostname, remote, key)
	}
	host := net.JoinHostPort(target.Host, strconv.Itoa(config.port))
	dialer := net.Dialer{Timeout: config.Timeout}
	conn, err := dialer.DialContext(ctx, "tcp", host)
	if err != nil {
		return failed(result, connectError(target.Host, opts.withDefaults(), err))
	}
	defer func() { _ = conn.Close() }()
	// The handshake and login don't take a context.
	stopClosing := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stopClosing()
	if opts.VerifyHost {
		config.HostKeyAlgorithms = hostKeyAlgorithms(verify, host, conn.RemoteAddr())
	}
	sshConn, chans, reqs, err := ssh.NewClientConn(conn, host, config.ClientConfig)
	if err != nil {
		explained := handshakeError(target.Host, opts.withDefaults(), config.knownHosts, presented, config.offered, err)
		if explained.Reason == ReasonUnknownHostKey && presented != nil {
			result.UnknownHostKey = NewUnknownHostKey(config.knownHosts, knownhosts.Normalize(host), presented)
		}
		return failed(result, explained)
	}
	client := ssh.NewClient(sshConn, chans, reqs)
	defer func() { _ = client.Close() }()
	session, err := client.NewSession()
	if err != nil {
		return failed(result, &Error{
			Reason:  ReasonSession,
			Summary: fmt.Sprintf("logged in to %s, but couldn't start a session to run the command: %v", target.Host, err),
			Err:     err,
		})
	}
	defer func() { _ = session.Close() }()
	var stdout, stderr bytes.Buffer
	session.Stdout = &stdout
	session.Stderr = &stderr
	flush := func() {}
	if opts.OnOutput != nil {
		var outLines, errLines *lineWriter
		outLines, errLines, flush = outputWriters(opts.OnOutput)
		session.Stdout = io.MultiWriter(&stdout, outLines)
		session.Stderr = io.MultiWriter(&stderr, errLines)
	}
	if opts.Stdin != nil {
		session.Stdin = bytes.NewReader(opts.Stdin)
	}
	if !stopClosing() {
		return failed(result, context.Cause(ctx))
	}
	if err = session.Start(command); err == nil {
		result.MayBeRunning, err = waitOrStop(ctx, client, session)
	}
	flush()
	result.Stdout = stdout.String()
	result.Stderr = stderr.String()
	if err == nil {
		return result
	}
	if exitErr, ok := errors.AsType[*ssh.ExitError](err); ok {
		result.ExitCode = exitErr.ExitStatus()
		result.Error = err.Error()
		return result
	}
	result.ExitCode = 255
	result.Error = err.Error()
	return result
}

// waitOrStop waits for session's command. If ctx ends first it has the host
// stop the command, and reports whether the command may still be running.
func waitOrStop(ctx context.Context, client *ssh.Client, session *ssh.Session) (mayBeRunning bool, err error) {
	done := make(chan error, 1)
	go func() { done <- session.Wait() }()
	select {
	case err = <-done:
		return false, err
	case <-ctx.Done():
	}
	// sshd signals the command's whole process group. One that's too old to
	// (before OpenSSH 7.9) ignores this.
	_ = session.Signal(ssh.SIGTERM)
	select {
	case err = <-done:
		return false, err
	case <-time.After(cancelGrace):
		_ = client.Close()
		return true, <-done
	}
}

// failed records err on result as a failure before the command ran.
func failed(result CommandResult, err error) CommandResult {
	result.ExitCode = 255
	if e, ok := errors.AsType[*Error](err); ok {
		result.Reason, result.Error, result.Hint = e.Reason, SanitizeText(e.Summary), SanitizeText(e.Hint)
		return result
	}
	result.Error = SanitizeText(err.Error())
	return result
}

// withDefaults fills in the port and timeout used when none is set.
func (o SSHOptions) withDefaults() SSHOptions {
	if o.Port == 0 {
		o.Port = 22
	}
	if o.Timeout == 0 {
		o.Timeout = 30 * time.Second
	}
	return o
}

// CheckOptions checks everything about opts that doesn't depend on which
// host is being reached: a user is set, the identity file is a usable
// private key, and known_hosts can be read when host keys are verified.
// Callers run it before doing anything with a side effect, so a typo in
// --ssh-identity-file doesn't surface only after work has started, and
// doesn't repeat once per host.
func CheckOptions(opts SSHOptions) error {
	if opts.User == "" {
		return missingUserError()
	}
	if opts.IdentityFile != "" {
		if _, err := loadSigner(opts.IdentityFile); err != nil {
			return err
		}
	}
	if _, _, err := hostKeyCallback(opts); err != nil {
		return err
	}
	return nil
}

func applyOpenSSHConfig(host string, opts SSHOptions) (SSHOptions, error) {
	if !opts.UseAgent || opts.AgentSocket != "" {
		return opts, nil
	}
	identityAgent, err := sshConfigGet(host, "IdentityAgent")
	if err != nil {
		return opts, sshConfigError(host, err)
	}
	if strings.EqualFold(identityAgent, "none") {
		opts.UseAgent = false
		return opts, nil
	}
	if identityAgent != "" {
		opts.AgentSocket = identityAgent
	}
	return opts, nil
}

// RunMany executes command across targets, limiting concurrency and preserving
// the input order in the returned results.
//
// With exitOnError, the first non-zero exit stops further launches. Commands
// already running are left to finish, which is what the flag promises, and
// every host that never ran comes back marked Skipped rather than failed.
func RunMany(ctx context.Context, runner Runner, targets []Target, command string, opts SSHOptions, concurrency int, exitOnError bool) []CommandResult {
	if concurrency < 1 {
		concurrency = 1
	}
	results := make([]CommandResult, len(targets))
	jobs := make(chan int)
	var wg sync.WaitGroup
	// A plain flag rather than a cancelled context: cancelling would also
	// abort sessions that had already started, which is not what
	// "stop launching new SSH sessions" means.
	var stopLaunching atomic.Bool
	for i := 0; i < concurrency; i++ {
		wg.Go(func() {
			for idx := range jobs {
				if stopLaunching.Load() || ctx.Err() != nil {
					results[idx] = CommandResult{Host: targets[idx].Host, Skipped: true}
					continue
				}
				result := runner.Run(ctx, targets[idx], command, opts)
				results[idx] = result
				if exitOnError && result.ExitCode != 0 {
					stopLaunching.Store(true)
				}
			}
		})
	}
	for i := range targets {
		jobs <- i
	}
	close(jobs)
	wg.Wait()
	return results
}

// sshClientConfig is an ssh.ClientConfig plus what an error message needs
// to explain a failed connection.
type sshClientConfig struct {
	*ssh.ClientConfig
	port int
	// knownHosts is the known_hosts file host keys are checked against.
	knownHosts string
	// offered describes, in words, each login method we will try.
	offered []string
}

// clientConfig assembles the SSH client configuration. The returned cleanup
// releases the agent connection the auth methods hold; it is always non-nil
// and safe to defer.
func clientConfig(opts SSHOptions) (*sshClientConfig, func(), error) {
	noop := func() {}
	if opts.User == "" {
		return nil, noop, missingUserError()
	}
	opts = opts.withDefaults()
	auth, offered, cleanup, err := authMethods(opts)
	if err != nil {
		return nil, noop, err
	}
	if len(auth) == 0 {
		cleanup()
		return nil, noop, noAuthMethodError(opts)
	}
	hostKeyCallback, knownHosts, err := hostKeyCallback(opts)
	if err != nil {
		cleanup()
		return nil, noop, err
	}
	return &sshClientConfig{
		ClientConfig: &ssh.ClientConfig{
			User:            opts.User,
			Auth:            auth,
			HostKeyCallback: hostKeyCallback,
			Timeout:         opts.Timeout,
		},
		port:       opts.Port,
		knownHosts: knownHosts,
		offered:    offered,
	}, cleanup, nil
}

// loadSigner reads and parses a private key file.
func loadSigner(path string) (ssh.Signer, error) {
	path = expandHome(path)
	key, err := os.ReadFile(path)
	if err != nil {
		return nil, identityReadError(path, err)
	}
	signer, err := ssh.ParsePrivateKey(key)
	if err != nil {
		return nil, identityParseError(path, key, err)
	}
	return signer, nil
}

// authMethods builds the authentication methods for one connection, and a
// description of each for error messages. The agent method holds an open
// unix socket for as long as authentication may need it, so the returned
// cleanup closes it; it is always non-nil and safe to defer.
func authMethods(opts SSHOptions) ([]ssh.AuthMethod, []string, func(), error) {
	var (
		methods []ssh.AuthMethod
		offered []string
		conns   []net.Conn
	)
	cleanup := func() {
		for _, conn := range conns {
			_ = conn.Close()
		}
	}
	if opts.IdentityFile != "" {
		signer, err := loadSigner(opts.IdentityFile)
		if err != nil {
			cleanup()
			return nil, nil, func() {}, err
		}
		methods = append(methods, ssh.PublicKeys(signer))
		offered = append(offered, "the key in "+expandHome(opts.IdentityFile))
	}
	// Every key goes in one method: x/crypto tries only the first method of
	// each kind, so a second one holding public keys would never be used.
	var sources []func() ([]ssh.Signer, error)
	if opts.UseAgent {
		// Only the first agent that answers is used. Every key an agent holds
		// costs one authentication attempt, so offering several agents can
		// exhaust sshd's MaxAuthTries (6 by default) before the remaining
		// methods are ever tried.
		for _, sock := range agentSocketCandidates(opts.AgentSocket) {
			conn, err := net.Dial("unix", sock)
			if err != nil {
				continue
			}
			conns = append(conns, conn)
			sources = append(sources, agent.NewClient(conn).Signers)
			offered = append(offered, "the keys in your ssh-agent ("+sock+")")
			break
		}
	}
	// A key the user named is the one to use. Otherwise try the ones ssh
	// would, after the agent's, as ssh does.
	if opts.IdentityFile == "" {
		signers, paths, _ := defaultKeys()
		if len(signers) > 0 {
			sources = append(sources, func() ([]ssh.Signer, error) { return signers, nil })
		}
		for _, path := range paths {
			offered = append(offered, "the key in "+path)
		}
	}
	if len(sources) > 0 {
		methods = append(methods, ssh.PublicKeysCallback(func() ([]ssh.Signer, error) { return gatherSigners(sources) }))
	}
	if opts.Password != "" {
		methods = append(methods, ssh.Password(opts.Password), ssh.KeyboardInteractive(func(_ string, _ string, questions []string, _ []bool) ([]string, error) {
			answers := make([]string, len(questions))
			for i := range answers {
				answers[i] = opts.Password
			}
			return answers, nil
		}))
		offered = append(offered, "the password from --ssh-password")
	}
	return methods, offered, cleanup, nil
}

// defaultKeyNames are the keys in ~/.ssh that are tried when the user names
// none, newest kind first.
var defaultKeyNames = []string{"id_ed25519", "id_ecdsa", "id_rsa"}

// defaultKeys loads the user's default SSH keys and says where each came
// from. locked lists those we can't use because they need a passphrase; one
// that is missing or isn't a private key is skipped, since nobody asked for it.
func defaultKeys() (signers []ssh.Signer, paths, locked []string) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, nil, nil
	}
	for _, name := range defaultKeyNames {
		path := filepath.Join(home, ".ssh", name)
		data, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		signer, err := ssh.ParsePrivateKey(data)
		if _, ok := errors.AsType[*ssh.PassphraseMissingError](err); ok {
			locked = append(locked, path)
			continue
		}
		if err == nil {
			signers = append(signers, signer)
			paths = append(paths, path)
		}
	}
	return signers, paths, locked
}

// gatherSigners collects the keys from every source, each key once: a key is
// often both in the agent and in ~/.ssh, and each one offered uses up one of
// the few attempts sshd allows. A source that fails is skipped while another
// has keys.
func gatherSigners(sources []func() ([]ssh.Signer, error)) ([]ssh.Signer, error) {
	var (
		all  []ssh.Signer
		errs []error
	)
	seen := map[string]bool{}
	for _, source := range sources {
		signers, err := source()
		if err != nil {
			errs = append(errs, err)
			continue
		}
		for _, signer := range signers {
			if id := string(signer.PublicKey().Marshal()); !seen[id] {
				seen[id] = true
				all = append(all, signer)
			}
		}
	}
	if len(all) == 0 {
		return nil, errors.Join(errs...)
	}
	return all, nil
}

// agentSocketCandidates lists agent sockets in the order they should be
// tried. Only the first one that answers is used, so the order decides which
// agent signs: the explicit --ssh-agent-socket first, then the agent the
// environment names, and finally the well-known 1Password paths as a fallback
// for when 1Password is running but has not exported SSH_AUTH_SOCK.
func agentSocketCandidates(explicit string) []string {
	var paths []string
	seen := map[string]struct{}{}
	add := func(path string) {
		path = expandHome(path)
		if path == "" {
			return
		}
		if _, ok := seen[path]; ok {
			return
		}
		seen[path] = struct{}{}
		paths = append(paths, path)
	}
	add(explicit)
	add(os.Getenv("SSH_AUTH_SOCK"))
	if home, err := os.UserHomeDir(); err == nil {
		add(filepath.Join(home, ".1password", "agent.sock"))
		add(filepath.Join(home, "Library", "Group Containers", "2BUA8C4S2C.com.1password", "t", "agent.sock"))
	}
	return paths
}

// hostKeyCallback checks host keys against ~/.ssh/known_hosts, or accepts
// any key when verify is off. It also returns the known_hosts path, for
// error messages.
func hostKeyCallback(opts SSHOptions) (ssh.HostKeyCallback, string, error) {
	if !opts.VerifyHost {
		return ssh.InsecureIgnoreHostKey(), "", nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, "", homeDirError(err)
	}
	path := filepath.Join(home, ".ssh", "known_hosts")
	callback, err := knownhosts.New(path)
	if opts.NewKnownHosts && errors.Is(err, fs.ErrNotExist) {
		callback, err = knownhosts.New()
	}
	if err != nil {
		return nil, "", knownHostsLoadError(path, err)
	}
	return callback, path, nil
}

// probeHostKey is a key no host has. Offering it to the known_hosts
// callback makes the callback list the keys it does know for the host.
var probeHostKey = func() ssh.PublicKey {
	key, err := ssh.NewPublicKey(ed25519.PublicKey(make([]byte, ed25519.PublicKeySize)))
	if err != nil {
		panic(err)
	}
	return key
}()

// hostKeyAlgorithms returns the host key algorithms to ask the server for, in
// order: first those of the keys known_hosts lists for this host, so the
// server presents a key we can check, then the rest, so a server that no
// longer has any of those keys still shows one and fails as a changed host
// key rather than as a failed negotiation. This is what ssh does. A server
// usually has several host keys and OpenSSH records only the one it
// negotiated, typically Ed25519; x/crypto on its own asks for ECDSA and RSA
// first, so the server would show a key known_hosts doesn't list, which reads
// as a changed host key where `ssh` succeeds.
func hostKeyAlgorithms(callback ssh.HostKeyCallback, host string, remote net.Addr) []string {
	var algos []string
	add := func(algo string) {
		if !slices.Contains(algos, algo) {
			algos = append(algos, algo)
		}
	}
	if keyErr, ok := errors.AsType[*knownhosts.KeyError](callback(host, remote, probeHostKey)); ok {
		for _, known := range keyErr.Want {
			switch known.Key.Type() {
			case ssh.KeyAlgoRSA:
				// An RSA key signs with any of these; prefer SHA-2, as ssh does.
				add(ssh.KeyAlgoRSASHA512)
				add(ssh.KeyAlgoRSASHA256)
				add(ssh.KeyAlgoRSA)
			default:
				add(known.Key.Type())
			}
		}
	}
	for _, algo := range openSSHHostKeyOrder() {
		add(algo)
	}
	return algos
}

// openSSHHostKeyOrder is every host key algorithm we support, in the order
// ssh prefers them. A host we don't know then shows the key ssh would show,
// so its fingerprint can be compared with one from ssh.
func openSSHHostKeyOrder() []string {
	supported := ssh.SupportedAlgorithms().HostKeys
	var algos []string
	// Certificates come first, for a host known only through a
	// @cert-authority line.
	for _, algo := range supported {
		if strings.HasSuffix(algo, "-cert-v01@openssh.com") {
			algos = append(algos, algo)
		}
	}
	algos = append(algos, ssh.KeyAlgoED25519,
		ssh.KeyAlgoECDSA256, ssh.KeyAlgoECDSA384, ssh.KeyAlgoECDSA521,
		ssh.KeyAlgoRSASHA512, ssh.KeyAlgoRSASHA256)
	algos = append(algos, supported...)
	// SHA-1, for servers too old for anything else, as x/crypto also does
	// when it isn't given a list.
	return append(algos, ssh.InsecureAlgorithms().HostKeys...)
}

func expandHome(path string) string {
	if path == "~" || strings.HasPrefix(path, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			if path == "~" {
				return home
			}
			return filepath.Join(home, strings.TrimPrefix(path, "~/"))
		}
	}
	return path
}
