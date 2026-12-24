package cmd

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/cinc-project/cinc-cli/cli/client"
	"github.com/cinc-project/cinc-cli/cli/config"
	"github.com/cinc-project/cinc-cli/cli/progname"
)

// checkServer connects to a profile's server at the end of setup. It is a
// package-level variable so tests can swap in a fake.
var checkServer = client.CheckServer

// setupCheckTimeout is how long setup waits for the server to answer.
const setupCheckTimeout = 5 * time.Second

// finishSetup reports the profile setup wrote and checks that its server can
// be reached, offering to trust a self-signed certificate, and that its client
// key can sign requests. A profile that doesn't work yet isn't a failure: it
// is written either way.
func finishSetup(cmd *cobra.Command, reader *bufio.Reader, cfgPath, profileName string) error {
	out := cmd.OutOrStdout()
	fmt.Fprintln(out)
	fmt.Fprintf(out, "Wrote credentials profile %q to %s\n", profileName, cfgPath)
	fmt.Fprintln(out)

	// Read back rather than passed in: an update keeps settings setup never
	// asks about, and trusted_certs_dir is one of them.
	cfg, err := config.Load(cfgPath)
	if err != nil {
		return err
	}
	p, err := cfg.Profile(profileName)
	if err != nil {
		return err
	}
	ready, err := connectForSetup(cmd, reader, p)
	if err != nil {
		return err
	}
	// Reaching the server says nothing about the key, since setup's request
	// isn't signed. The key may only be on its way, so this isn't a failure.
	if p.KeyPath != "" {
		if _, problem := clientKeyProblem(p); problem != "" {
			fmt.Fprintf(setupMessages(cmd), "Your profile is saved, but it won't work until its client key does: %s.\nThen run `%s config validate` to check it.\n",
				problem, progname.Get())
			ready = false
		}
	}
	if ready {
		fmt.Fprintln(out, "Cinc CLI is now configured and you're ready to go!")
	}
	return nil
}

// connectForSetup reports whether p is ready to use. When it isn't, it has
// told the user why and what to do.
func connectForSetup(cmd *cobra.Command, reader *bufio.Reader, p config.Profile) (ready bool, err error) {
	if p.ServerURL == "" || p.Org == "" || p.SkipsTLSVerify() {
		return true, nil
	}
	err = checkServerForSetup(cmd, p)
	if err == nil {
		return true, nil
	}

	again := fmt.Sprintf("`%s config create`", progname.Get())
	untrusted, problem := client.InspectUntrusted(p, err)
	out := setupMessages(cmd)
	switch {
	case problem != nil:
		fmt.Fprintf(out, "Your profile is saved, but it won't work yet: %v.\n", problem)
		return false, nil
	case untrusted == nil:
		fmt.Fprintf(out, "Your profile is saved, but it isn't working yet: %v.\nRun %s again if you need to change it.\n", describeSetupError(err), again)
		return false, nil
	case !stdinIsTTY():
		fmt.Fprintf(out, "Your profile is saved, but it won't work yet: %s uses a self-signed certificate we don't trust (SHA256 fingerprint %s). Run %s in a terminal to look at it and trust it, or copy the certificate from the server to %s.\n",
			untrusted.Host, untrusted.Fingerprint(), again, untrusted.Path)
		return false, nil
	}

	describeUntrusted(out, untrusted)
	answer, err := promptNoDefault(reader, out, fmt.Sprintf("Trust this certificate for %s? [y/N]", untrusted.Host))
	fmt.Fprintln(out)
	// End of input is Ctrl-D: a no, like Enter.
	if a := strings.ToLower(answer); err != nil || (a != "y" && a != "yes") {
		fmt.Fprintf(out, "OK, we didn't trust it. Your profile is saved, but commands will fail until you do. Run %s again whenever you're ready.\n", again)
		return false, nil
	}
	if err := untrusted.Save(); err != nil {
		return false, err
	}
	if err := checkServerForSetup(cmd, p); err != nil {
		fmt.Fprintf(out, "We saved the certificate to %s, but still couldn't connect: %v.\n", untrusted.Path, describeSetupError(err))
		return false, nil
	}
	fmt.Fprintf(out, "Trusted, and we can connect. The certificate is in %s.\n\n", untrusted.Path)
	return true, nil
}

// setupMessages is where setup says what is wrong with a profile. A script's
// output is its own, so what we have to say to it goes to stderr.
func setupMessages(cmd *cobra.Command) io.Writer {
	if stdinIsTTY() {
		return cmd.OutOrStdout()
	}
	return cmd.ErrOrStderr()
}

func checkServerForSetup(cmd *cobra.Command, p config.Profile) error {
	ctx := cmd.Context()
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithTimeout(ctx, setupCheckTimeout)
	defer cancel()
	return checkServer(ctx, p)
}

func describeSetupError(err error) error {
	if errors.Is(err, context.DeadlineExceeded) {
		return fmt.Errorf("the server didn't answer within %s", setupCheckTimeout)
	}
	return client.Explain(err)
}

// describeUntrusted shows the certificate and what trusting it risks, in
// terms of what the user stands to lose rather than how TLS works.
func describeUntrusted(out io.Writer, u *client.UntrustedCert) {
	if u.Changed {
		fmt.Fprintf(out, `WARNING: the certificate %s sent isn't the one you trusted before.

That's expected if someone reinstalled the server or gave it a new certificate.
If nobody did, something else may be answering in its place, so say no until
you've checked with whoever runs it.
`, u.Host)
	} else {
		fmt.Fprintf(out, `We reached %s, but it uses a self-signed certificate, so we can't
tell on our own that it's really your server. That's normal for a new Cinc
Server.
`, u.Host)
	}
	fmt.Fprintf(out, `
  Issued to:    %s
  Valid until:  %s
  Fingerprint:  SHA256 %s

If someone is intercepting your connection, this is their certificate, and
trusting it lets them read and change what you send, including passwords and
data bags. To be sure it's yours, check that this prints the same fingerprint
on the server:

  sudo openssl x509 -noout -fingerprint -sha256 -in /etc/cinc-server-ng/tls/server.crt

(That's where the cinc-server-ng packages keep it. Other servers differ.)

`, u.Host, u.Cert.NotAfter.Format(time.DateOnly), u.Fingerprint())
}
