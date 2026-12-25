package remote

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"html"
	"io"
	"net"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/masterzen/winrm"
)

// The ports Windows listens for WinRM on.
const (
	WinRMPort    = 5985
	WinRMTLSPort = 5986
)

const (
	// winRMResponseTimeout is how long one WinRM request may go unanswered.
	winRMResponseTimeout = 90 * time.Second
	// winRMPollTime is how long the host holds a request for output when there
	// is none. NTLM takes a single connection, so input, and the signal that
	// stops a command, have to wait for that.
	winRMPollTime = "PT5S"
	// winRMInputSize is how much input fits in one message once it's encoded.
	winRMInputSize = 100_000
)

// WinRMOptions configures connections to Windows hosts over WinRM.
type WinRMOptions struct {
	// User is a local account, or a domain one as DOMAIN\user.
	User     string
	Password string
	// Port defaults to WinRMPort, or WinRMTLSPort with TLS.
	Port int
	// TLS connects with HTTPS, which proves who the host is before logging in.
	// Without it, messages are still encrypted, but a host that isn't the one
	// that was meant can use the login to try to guess the password.
	TLS bool
	// CACert is PEM certificates to trust, instead of the system's, with TLS.
	CACert []byte
	// SkipVerify accepts any certificate.
	SkipVerify bool
	Timeout    time.Duration
}

func (o WinRMOptions) withDefaults() WinRMOptions {
	if o.Port == 0 {
		o.Port = WinRMPort
		if o.TLS {
			o.Port = WinRMTLSPort
		}
	}
	if o.Timeout == 0 {
		o.Timeout = 30 * time.Second
	}
	return o
}

// CheckWinRMOptions checks everything about opts that doesn't depend on which
// host is being reached, as CheckOptions does for SSH.
func CheckWinRMOptions(opts WinRMOptions) error {
	if opts.User == "" {
		return &Error{
			Reason:  ReasonConfig,
			Summary: "we need to know which user to log in to the Windows hosts as",
			Hint:    `Pass --winrm-user, such as --winrm-user Administrator, or --winrm-user 'DOMAIN\user' for a domain account.`,
		}
	}
	if opts.Password == "" {
		return &Error{
			Reason:  ReasonConfig,
			Summary: fmt.Sprintf("we need %s's password to log in to the Windows hosts", opts.User),
			Hint:    "Set it in the CINC_WINRM_PASSWORD environment variable, or run this in a terminal and we'll ask for it.",
		}
	}
	if len(opts.CACert) > 0 && !x509.NewCertPool().AppendCertsFromPEM(opts.CACert) {
		return &Error{Reason: ReasonConfig, Summary: "there's no PEM certificate in the --winrm-ca-file file"}
	}
	return nil
}

// WinRMRunner is a Runner for Windows hosts that connects over WinRM. Of the
// SSHOptions it is given it uses only Stdin and OnOutput. The command doesn't see
// the end of its input.
type WinRMRunner struct{ Options WinRMOptions }

// Run executes command, a cmd.exe command line, on target.
func (r WinRMRunner) Run(ctx context.Context, target Target, command string, opts SSHOptions) CommandResult {
	result := CommandResult{Host: target.Host}
	o := r.Options.withDefaults()

	// The WinRM library retries a host that doesn't answer for as long as a
	// command might run, so find out first whether there's anything there.
	conn, err := (&net.Dialer{Timeout: o.Timeout}).DialContext(ctx, "tcp", net.JoinHostPort(target.Host, strconv.Itoa(o.Port)))
	if err != nil {
		return failed(result, winRMConnectError(target.Host, o, err))
	}
	_ = conn.Close()

	client, err := winRMClient(target.Host, o)
	if err != nil {
		return failed(result, winRMSessionError(target.Host, o, err))
	}
	shell, err := client.CreateShell()
	if err != nil {
		return failed(result, winRMSessionError(target.Host, o, err))
	}
	defer func() { _ = shell.Close() }()
	if ctx.Err() != nil {
		return failed(result, &Error{Reason: ReasonSession, Summary: "we stopped before running anything there", Err: ctx.Err()})
	}
	client.Timeout = winRMPollTime
	// The library sees the end of a context only between two polls, and then
	// reports success, so stopping is up to us.
	cmd, err := shell.ExecuteWithContext(context.WithoutCancel(ctx), command)
	if err != nil {
		return failed(result, winRMSessionError(target.Host, o, err))
	}
	stop := sync.OnceValue(cmd.Close)
	stopped := make(chan struct{})
	unhook := context.AfterFunc(ctx, func() {
		defer close(stopped)
		_ = stop()
	})

	var stdout, stderr bytes.Buffer
	var out, errOut io.Writer = &stdout, &stderr
	flush := func() {}
	if opts.OnOutput != nil {
		var outLines, errLines *lineWriter
		outLines, errLines, flush = outputWriters(opts.OnOutput)
		out, errOut = io.MultiWriter(&stdout, outLines), io.MultiWriter(&stderr, errLines)
	}
	var wg sync.WaitGroup
	wg.Go(func() { _, _ = io.Copy(out, cmd.Stdout) })
	wg.Go(func() { _, _ = io.Copy(errOut, cmd.Stderr) })
	inputErr := sendInput(cmd, opts.Stdin)
	if inputErr != nil {
		_ = stop()
	}
	cmd.Wait()
	wg.Wait()
	flush()
	interrupted := !unhook()
	if interrupted {
		<-stopped
	}
	stopErr := stop()

	result.Stdout, result.Stderr = stdout.String(), stderr.String()
	err = cmd.Error()
	if err == nil {
		err = inputErr
	}
	switch {
	case interrupted:
		result.ExitCode = 255
		result.Error = "the command was interrupted"
		result.MayBeRunning = stopErr != nil
	case err != nil:
		result.ExitCode = 255
		result.Error = SanitizeText(fmt.Sprintf("lost the connection to %s while the command was running: %v", target.Host, err))
	case cmd.ExitCode() != 0:
		result.ExitCode = cmd.ExitCode()
		result.Error = fmt.Sprintf("Process exited with status %d", result.ExitCode)
	}
	return result
}

func sendInput(cmd *winrm.Command, input []byte) error {
	for chunk := range slices.Chunk(input, winRMInputSize) {
		if _, err := cmd.Stdin.Write(chunk); err != nil {
			return err
		}
	}
	return nil
}

// winRMTransport logs in with NTLM and encrypts each message with the key that
// the login agrees on. It refuses an answer that isn't encrypted with it, which
// only a host that knows the password can do. (The library's NewEncryption
// lets such answers through.) Tests, whose server can't do NTLM, replace it.
var winRMTransport = func() winrm.Transporter { return &winrm.ClientNTLM{} }

func winRMClient(host string, o WinRMOptions) (*winrm.Client, error) {
	endpoint := winrm.NewEndpoint(host, o.Port, o.TLS, o.SkipVerify, o.CACert, nil, nil, winRMResponseTimeout)
	endpoint.TLSConfig = &tls.Config{MinVersion: tls.VersionTLS12}
	params := *winrm.DefaultParameters
	params.TransportDecorator = winRMTransport
	return winrm.NewClientWithParameters(endpoint, o.User, o.Password, &params)
}

// winRMConnectError explains why no connection to host was made.
func winRMConnectError(host string, o WinRMOptions, err error) *Error {
	host = SanitizeLine(host)
	if dnsErr, ok := errors.AsType[*net.DNSError](err); ok && dnsErr.IsNotFound {
		// Nothing about a name that doesn't resolve is specific to SSH.
		return connectError(host, SSHOptions{}, err)
	}
	setup := `On the host, "Enable-PSRemoting -Force" in an administrator's PowerShell turns WinRM on and opens the firewall for it.`
	if o.TLS {
		setup = "With --winrm-ssl the host needs an HTTPS listener, which Windows doesn't set up by itself: \"winrm enumerate winrm/config/listener\" on the host shows the ones it has."
	}
	if connectionRefused(err) {
		return &Error{
			Reason:  ReasonRefused,
			Summary: fmt.Sprintf("%s refused the WinRM connection on port %d", host, o.Port),
			Hint:    fmt.Sprintf("The machine is up, but nothing is accepting WinRM connections on port %d. %s If it uses another port, pass it with --winrm-port.", o.Port, setup),
			Err:     err,
		}
	}
	if netErr, ok := errors.AsType[net.Error](err); ok && netErr.Timeout() {
		return &Error{
			Reason:  ReasonTimeout,
			Summary: fmt.Sprintf("timed out after %s connecting to %s on port %d", o.Timeout, host, o.Port),
			Hint:    fmt.Sprintf("%s didn't answer at all. It may be powered off, a firewall may be dropping the traffic, or the address may not be reachable from this machine. %s", host, setup),
			Err:     err,
		}
	}
	return &Error{
		Reason:  ReasonConnect,
		Summary: fmt.Sprintf("can't connect to %s on port %d: %v", host, o.Port, err),
		Err:     err,
	}
}

// loginRefused matches the errors for a refused login, which the library gives
// no type.
var loginRefused = regexp.MustCompile(`(http error|response error:|returned HTTP) 401\b`)

// faultText matches the sentence Windows puts in a refusal, such as "Access is
// denied."
var faultText = regexp.MustCompile(`(?s)<s:Text[^>]*>(.*?)</s:Text>`)

// winRMSessionError explains why host didn't start the command.
func winRMSessionError(host string, o WinRMOptions, err error) *Error {
	host = SanitizeLine(host)
	var unknownCA x509.UnknownAuthorityError
	var wrongName x509.HostnameError
	var badCert x509.CertificateInvalidError
	switch {
	case errors.As(err, &unknownCA), errors.As(err, &wrongName), errors.As(err, &badCert):
		return &Error{
			Reason:  ReasonCertificate,
			Summary: fmt.Sprintf("%s's certificate can't be trusted: %v", host, err),
			Hint:    "We stopped before logging in. If the certificate comes from your own CA, name the CA's certificate with --winrm-ca-file. On a network you trust completely, --no-winrm-cert-verify skips the check.",
			Err:     err,
		}
	case loginRefused.MatchString(err.Error()):
		return &Error{
			Reason:  ReasonAuth,
			Summary: fmt.Sprintf("%s didn't accept the login for user %q", host, o.User),
			Hint:    `Check the user name and password. A domain account is written DOMAIN\user, and the account has to be an administrator or in the Remote Management Users group. We log in with NTLM, which some domains turn off.`,
			Err:     err,
		}
	}
	what := err.Error()
	if fault, ok := errors.AsType[*winrm.ExecuteCommandError](err); ok {
		if m := faultText.FindStringSubmatch(fault.Body); m != nil {
			what = html.UnescapeString(strings.TrimSpace(m[1]))
		}
	}
	return &Error{
		Reason:  ReasonSession,
		Summary: fmt.Sprintf("%s answered on port %d, but wouldn't run the command over WinRM: %s", host, o.Port, what),
		Err:     err,
	}
}
