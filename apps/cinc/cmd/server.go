package cmd

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	cinc "github.com/cinc-project/cinc-api"
	"github.com/spf13/cobra"

	"github.com/cinc-project/cinc-cli/cli/client"
	"github.com/cinc-project/cinc-cli/cli/components"
	"github.com/cinc-project/cinc-cli/cli/config"
	"github.com/cinc-project/cinc-cli/cli/printer"
	"github.com/cinc-project/cinc-cli/cli/progname"
	"github.com/cinc-project/cinc-cli/cli/remote"
)

// Tests replace these, which reach out to the network.
var (
	findPackage = remote.FindPackage
	lookupHost  = net.DefaultResolver.LookupHost
	connectNew  = connectToNewServer
)

func newServerCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "server",
		Short: "Set up a Cinc Server",
	}
	cmd.AddCommand(newServerCreateCmd())
	return cmd
}

type serverCreateFlags struct {
	nodeSSHFlags
	org, orgUser, email     string
	userPassword            string
	keyFile                 string
	serverName              string
	version, consoleVersion string
	console, noConsole      bool
	verbose                 bool
}

func newServerCreateCmd() *cobra.Command {
	var flags serverCreateFlags
	cmd := &cobra.Command{
		Use:   "create [user@]<host>",
		Short: "Install a Cinc Server on a host, ready to use from here",
		Long: `Install cinc-server-ng on a Linux host over SSH, create an organization and a
user who manages it, and set up a profile here that uses it. Then every cinc
command works, and "cinc node bootstrap" adds your first node.

We ask whether you want the web console on the same host too. It's served on port
8443, and you log in to it with the user's name and password. In a script, pass
--console with --user-password, or --no-console.

The host needs Debian 12 or later, Ubuntu 22.04 or later, or release 8 or later
of Red Hat Enterprise Linux, Rocky or Alma, and access to the internet. We log in
as root, or as a user that can run sudo without a password. If a firewall is
running on the host, we open port 443, and 8443 for the console. A firewall your
cloud provider runs is up to you.

This machine and your nodes reach the server by the name you give here. If they
know it by another one, pass that with --server-name.

The user's private key is made on this machine, and saved as ~/.cinc/<user>.pem.
The server gets a self-signed certificate. We fetch it over SSH and trust it here,
so there's nothing to compare. With --no-host-key-verify, SSH doesn't prove
that, so we ask you first.

If something fails, fix it and run the same command again. It carries on from
where it stopped.`,
		Example: `Set up a server, and answer what else we need to know.
cinc server create root@chef.example.com

Set up a server with the web console without being asked anything.
cinc server create root@chef.example.com --org myorg --user alice --console --user-password 'pick-a-good-one'`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error { return runServerCreate(cmd, argAt(args, 0), &flags) },
	}
	addNodeSSHFlags(cmd, &flags.nodeSSHFlags)
	cmd.Flags().StringVar(&flags.org, "org", "", "short name of the organization to create, used in its URL")
	cmd.Flags().StringVar(&flags.orgUser, "user", "", "name of the user to create, who manages the organization")
	cmd.Flags().StringVar(&flags.email, "email", "", "the user's email address")
	cmd.Flags().StringVar(&flags.userPassword, "user-password", "", "the user's password, for the web console (we ask for it if omitted)")
	cmd.Flags().StringVar(&flags.keyFile, "key-file", "", "where to save the user's private key (default ~/.cinc/<user>.pem)")
	cmd.Flags().StringVar(&flags.serverName, "server-name", "", "host name or IP address that you and your nodes reach the server at (default: the host)")
	cmd.Flags().StringVar(&flags.version, "server-version", "", "version of cinc-server-ng to install (default: the latest, or the one that's installed)")
	cmd.Flags().BoolVar(&flags.console, "console", false, "install the web console too")
	cmd.Flags().BoolVar(&flags.noConsole, "no-console", false, "don't install the web console, and don't ask")
	cmd.Flags().StringVar(&flags.consoleVersion, "console-version", "", "version of the web console to install (default: the latest, or the one that's installed)")
	cmd.Flags().BoolVarP(&flags.verbose, "verbose", "v", false, "show everything the host prints, not just each step")
	cmd.MarkFlagsMutuallyExclusive("console", "no-console")
	return cmd
}

// serverCreated is what the command prints with --format json.
type serverCreated struct {
	URL          string `json:"url"`
	Organization string `json:"organization"`
	User         string `json:"user"`
	KeyFile      string `json:"key_file"`
	Profile      string `json:"profile"`
	ConsoleURL   string `json:"console_url,omitempty"`
}

func runServerCreate(cmd *cobra.Command, host string, flags *serverCreateFlags) error {
	format, err := resolveFormat(cmd)
	if err != nil {
		return err
	}
	ctx, errOut := cmd.Context(), &lockedWriter{w: cmd.ErrOrStderr()}
	reader := bufio.NewReader(cmd.InOrStdin())
	if user, h, ok := strings.Cut(host, "@"); ok {
		if flags.user != "" && flags.user != user {
			return fmt.Errorf("%s and --ssh-user %s name different users to log in as. Pass just one.", host, flags.user)
		}
		flags.user, host = user, h
	}
	if err := promptServerCreate(cmd, reader, &host, flags); err != nil {
		return err
	}
	name := cmp.Or(flags.serverName, host)
	if err := checkServerCreate(ctx, name, flags); err != nil {
		return err
	}
	profile, cfgPath, ours, err := newServerProfile(cmd, name, flags)
	if err != nil {
		return err
	}
	profileName := profileNameForCommand(cmd)
	sshOpts := remoteOptions(flags.nodeSSHFlags)
	sshOpts.NewKnownHosts = stdinIsTTY()
	if err := remote.CheckOptions(sshOpts); err != nil {
		return err
	}

	// From here on, the host is involved. This part doesn't change it.
	shown := remote.SanitizeLine(host)
	fmt.Fprintf(errOut, "%s: Connecting\n", shown)
	sshOpts.Stdin = []byte(remote.ServerCheck)
	result, err := runOnNewHost(ctx, cmd, reader, host, remote.ServerExec, sshOpts)
	if err != nil {
		return err
	}
	facts := remote.ParseServerFacts(result.Stdout)
	if err := serverCheckError(shown, flags.user, result, facts); err != nil {
		return err
	}
	var serverPkg, consolePkg *remote.Package
	if !facts.ServerInstalled || flags.version != "" {
		if serverPkg, err = findPackage(ctx, "cinc-server-ng", flags.version, facts); err != nil {
			return unchangedOnHost(err)
		}
	}
	if consolePkg, err = chooseConsole(cmd, reader, flags, facts); err != nil {
		return err
	}
	setPassword := flags.userPassword != ""
	if !setPassword {
		// Every user has one, but only the web console asks for it.
		flags.userPassword = rand.Text()
	}
	key, err := serverUserKey(profile.KeyPath, ours)
	if err != nil {
		return err
	}
	// Saved before the server is there, so that a second run knows its key.
	err = config.UpdateProfile(cfgPath, profileName, func(p *config.Profile) error {
		p.ServerURL, p.Org, p.RawServerURL = profile.ServerURL, profile.Org, profile.RawServerURL
		p.ClientName, p.KeyPath = profile.ClientName, profile.KeyPath
		return nil
	})
	if err != nil {
		return err
	}

	script, err := remote.ServerScript(remote.ServerOptions{
		Package: serverPkg, Name: name, Org: flags.org, User: flags.orgUser, Email: flags.email,
		Password: flags.userPassword, UserKeyPEM: key,
	})
	if err != nil {
		return err
	}
	scriptCtx, done := interruptible(ctx, errOut, host, "Stopping. Interrupt again to quit at once.")
	defer done()
	sshOpts.OnOutput = bootstrapProgress(errOut, host, flags.verbose)
	sshOpts.Stdin = []byte(script)
	result = nodeRemoteRunner.Run(scriptCtx, remote.Target{Host: host}, remote.ServerExec, sshOpts)
	if result.ExitCode != 0 {
		return serverScriptError(scriptCtx, "setting up the server", shown, result)
	}

	c, err := connectNew(cmd, reader, cfgPath, profileName, remote.ServerCertificate(result.Stdout), sshOpts.VerifyHost)
	if err != nil {
		return err
	}
	created := serverCreated{
		URL: cinc.FormatServerURL(profile.ServerURL, profile.Org), Organization: flags.org, User: flags.orgUser,
		KeyFile: profile.KeyPath, Profile: profileName,
	}

	if flags.console {
		// An earlier run may have created the user with another password.
		if strings.Contains(result.Stdout, "user "+flags.orgUser+" already exists") && setPassword {
			if _, err := c.Users.SetPassword(ctx, flags.orgUser, flags.userPassword); err != nil {
				return fmt.Errorf("the server is ready, but we couldn't set %s's password for the web console: %w", flags.orgUser, err)
			}
		}
		sshOpts.Stdin = []byte(remote.ConsoleScript(consolePkg))
		result = nodeRemoteRunner.Run(scriptCtx, remote.Target{Host: host}, remote.ServerExec, sshOpts)
		if result.ExitCode != 0 {
			return fmt.Errorf("the server is ready to use, but %w", serverScriptError(scriptCtx, "adding the web console", shown, result))
		}
		created.ConsoleURL = profile.ServerURL + ":8443"
	}

	if format == printer.FormatJSON {
		return printer.New(cmd.OutOrStdout(), format).Value(created)
	}
	printServerCreated(cmd, created)
	return nil
}

func printServerCreated(cmd *cobra.Command, s serverCreated) {
	out, prog := cmd.OutOrStdout(), progname.Get()
	profileFlag := ""
	if s.Profile != "default" {
		profileFlag = " --profile " + remote.QuoteArg(s.Profile)
	}
	fmt.Fprintf(out, `
Your Cinc Server is ready.

  Server:        %s
  Signed in as:  %s, an admin of %s (profile %q)
  Private key:   %s
`, s.URL, s.User, s.Organization, s.Profile, s.KeyFile)
	if s.ConsoleURL != "" {
		fmt.Fprintf(out, `  Web console:   %s

Log in to the web console as %s, with the password you chose. Your browser will
warn you about the certificate, because it's self-signed.
`, s.ConsoleURL, s.User)
	}
	fmt.Fprintf(out, `
Keep the private key safe: there's no other copy. Next, add a node:

  %s node bootstrap <host> --ssh-user <user> --interval 30m%s
`, prog, profileFlag)
}

// promptServerCreate asks for what's missing if there's a terminal, and says
// what is still missing after that.
func promptServerCreate(cmd *cobra.Command, reader *bufio.Reader, host *string, flags *serverCreateFlags) error {
	for _, q := range []struct {
		value             *string
		label, def, usage string
	}{
		{host, "Host to install the server on", "", "the host to install it on"},
		{&flags.user, "SSH user", "root", "the user to log in there as (--ssh-user, or user@host)"},
		{&flags.org, "Organization to create (a short name)", "", "a name for your organization (--org)"},
		{&flags.orgUser, "Your user name on the server", defaultClientName(), "your user name on the server (--user)"},
	} {
		if *q.value == "" && stdinIsTTY() {
			var err error
			if *q.value, err = components.PromptWithDefault(reader, cmd.ErrOrStderr(), q.label, q.def); err != nil {
				return err
			}
		}
		if *q.value == "" {
			return fmt.Errorf("to set up a server we need %s. For example:\n  %s server create root@chef.example.com --org myorg --user alice", q.usage, progname.Get())
		}
	}
	return nil
}

var (
	serverOrgName  = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,254}$`)
	serverUserName = regexp.MustCompile(`^[a-z0-9][a-z0-9_.-]*$`)
	serverHostName = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9.-]*[A-Za-z0-9])?$`)
)

// checkServerCreate refuses what the server would, before anything is
// installed.
func checkServerCreate(ctx context.Context, name string, flags *serverCreateFlags) error {
	switch {
	case !serverOrgName.MatchString(flags.org):
		return fmt.Errorf("the organization can't be named %q. Use lowercase letters, digits, - and _, such as myorg.", flags.org)
	case !serverUserName.MatchString(flags.orgUser):
		return fmt.Errorf("the user can't be named %q. Use lowercase letters, digits, -, _ and dots, such as alice.", flags.orgUser)
	case flags.orgUser == "pivotal":
		return errors.New("pivotal is the server's superuser, which it creates by itself. Pick another --user for everyday work.")
	case flags.userPassword != "" && len(flags.userPassword) < 6:
		return errors.New("the user's password needs at least 6 characters.")
	}
	if net.ParseIP(name) != nil {
		return nil
	}
	if !serverHostName.MatchString(name) {
		return fmt.Errorf("%q isn't a host name or an IP address. Pass the one that you and your nodes will reach the server at with --server-name.", name)
	}
	if _, err := lookupHost(ctx, name); err != nil {
		return fmt.Errorf("this machine can't find the address of %s, and it needs to, to use the server: %w. Add the name to your DNS or, if you only use it in your SSH configuration, pass the server's real name or IP address with --server-name. We haven't changed anything.", name, err)
	}
	return nil
}

// newServerProfile is the profile for the new server, and whether an earlier
// run saved it already. An existing one for another server isn't replaced.
func newServerProfile(cmd *cobra.Command, name string, flags *serverCreateFlags) (p config.Profile, cfgPath string, ours bool, err error) {
	if cfgPath, err = configPathForCommand(cmd); err != nil {
		return p, "", false, err
	}
	if cfgPath, err = config.ExpandHome(cfgPath); err != nil {
		return p, "", false, err
	}
	keyPath, err := absClientKey(cmp.Or(flags.keyFile, defaultClientKey(flags.orgUser)))
	if err != nil {
		return p, "", false, err
	}
	if config.IsKeyContents(keyPath) {
		return p, "", false, errors.New("--key-file has to be a path to save the new user's private key to, not a key. We haven't changed anything.")
	}
	if p, err = config.NewProfile(cinc.FormatServerURL(remote.ServerURL(name), flags.org), flags.orgUser, keyPath, "", ""); err != nil {
		return p, "", false, err
	}
	// A file that can't be read is an error now rather than after the install.
	cfg, err := config.Load(cfgPath)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return p, "", false, err
	}
	if err == nil {
		profileName := profileNameForCommand(cmd)
		if old, ok := cfg.Profiles[profileName]; ok {
			if old.ServerURL != p.ServerURL || old.Org != p.Org || old.ClientName != p.ClientName {
				return p, "", false, fmt.Errorf("you already have a profile named %q in %s, and it's for something else. Pick a name for the new server's with --profile, such as --profile %s. We haven't changed anything.", profileName, cfgPath, flags.org)
			}
			if config.IsKeyContents(old.KeyPath) {
				return p, "", false, fmt.Errorf("your profile %q in %s has the private key itself as its client_key. Save the key to a file and set client_key to its path, or pick another name for the new server's profile with --profile. We haven't changed anything.", profileName, cfgPath)
			}
			oldKey, err := old.ResolveKeyPath(old.KeyPath)
			if err != nil {
				return p, "", false, err
			}
			if flags.keyFile == "" && oldKey != "" {
				p.KeyPath = oldKey
			}
			ours = p.KeyPath == oldKey
		}
	}
	// The key goes to the new server, so it can't be one that another trusts.
	if _, err := os.Stat(p.KeyPath); err == nil && !ours {
		return p, "", false, fmt.Errorf("there's already a key at %s, which may be for another server. Pass --key-file with a path to save the new user's key to, such as --key-file ~/.cinc/%s-%s.pem. We haven't changed anything.", p.KeyPath, flags.org, flags.orgUser)
	}
	return p, cfgPath, ours, nil
}

func unchangedOnHost(err error) error {
	return fmt.Errorf("%w. We haven't changed anything on the host", err)
}

// serverCheckError explains why a server can't be set up on host, or returns
// nil if it can.
func serverCheckError(host, user string, result remote.CommandResult, facts remote.ServerFacts) error {
	const unchanged = "\n\nWe haven't changed anything on the host. Once that's fixed, run the same command again."
	fail := func(format string, a ...any) error {
		return errors.New(remote.SanitizeText(fmt.Sprintf(format, a...) + unchanged))
	}
	switch {
	case result.Reason != "":
		msg := fmt.Sprintf("we couldn't connect to %s: %s", host, result.Error)
		if result.Hint != "" {
			msg += "\n\n" + result.Hint
		}
		return fail("%s", msg)
	case slices.Contains(remote.MissingFromCheck(result.Stdout), remote.NeedPasswordlessSudo):
		return fail("installing a server takes root, and %q can't run sudo on %s without a password. Log in as root, or give the account passwordless sudo, for example with a file in /etc/sudoers.d that has:\n  %s ALL=(ALL) NOPASSWD:ALL", user, host, user)
	case result.ExitCode != 0:
		return fail("we logged in to %s, but couldn't run a command there: %s", host, scriptFailure(result))
	case facts.Package == "":
		return fail("%s has neither apt nor dnf, so there's no package for it.", host)
	case facts.Arch != "amd64" && facts.Arch != "arm64":
		return fail("there are packages for x86_64 and aarch64 machines, and %s is %s.", host, cmp.Or(facts.Arch, "neither"))
	case !facts.Systemd:
		return fail("%s isn't running systemd, which runs the server. (Containers usually aren't.)", host)
	case slices.Contains(facts.Busy, "443"):
		return fail("another program on %s is using port 443, which the server needs. \"sudo ss -ltnp\" on the host shows which one.", host)
	}
	return nil
}

// serverScriptError explains a script that failed, or that the user stopped.
func serverScriptError(ctx context.Context, doing, host string, result remote.CommandResult) error {
	if ctx.Err() == nil {
		return errors.New(remote.SanitizeText(fmt.Sprintf("%s on %s didn't work: %s\n\nOnce that's fixed, run the same command again. It carries on from where it stopped.", doing, host, scriptFailure(result))))
	}
	msg := fmt.Sprintf("%s on %s was interrupted. To carry on from where it stopped, run the same command again.", doing, host)
	if result.MayBeRunning {
		msg += fmt.Sprintf(" %s hasn't confirmed that it stopped, so give it a minute first.", host)
	}
	return errors.New(remote.SanitizeText(msg))
}

// chooseConsole settles whether to install the web console, and asks for the
// password that logs in to it. The package is nil if there's nothing to
// install.
func chooseConsole(cmd *cobra.Command, reader *bufio.Reader, flags *serverCreateFlags, facts remote.ServerFacts) (*remote.Package, error) {
	if flags.noConsole || (!flags.console && !stdinIsTTY()) {
		return nil, nil
	}
	errOut := cmd.ErrOrStderr()
	var pkg *remote.Package
	if !facts.ConsoleInstalled || flags.consoleVersion != "" {
		var err error
		pkg, err = findPackage(cmd.Context(), "cinc-console", flags.consoleVersion, facts)
		if err != nil && flags.console {
			return nil, unchangedOnHost(fmt.Errorf("we can't add the web console: %w", err))
		} else if err != nil {
			fmt.Fprintf(errOut, "\nWe'll set up the server without the web console: %v.\nTo add it later, run this command again.\n\n", err)
			return nil, nil
		}
	}
	busy := slices.Contains(facts.Busy, "8443")
	if busy && flags.console {
		return nil, errors.New("another program on the host is using port 8443, which the web console needs. Stop it, or pass --no-console. We haven't changed anything on the host.")
	} else if busy {
		fmt.Fprint(errOut, "\nWe'll set up the server without the web console, because another program is using its port, 8443.\n\n")
		return nil, nil
	}
	if !flags.console {
		answer, err := components.PromptWithDefault(reader, errOut, "Do you want the web console too? (y/n)", "y")
		if err != nil {
			return nil, err
		}
		if a := strings.ToLower(answer); a != "y" && a != "yes" {
			return nil, nil
		}
		flags.console = true
	}
	if flags.userPassword == "" && stdinIsTTY() {
		var err error
		flags.userPassword, err = components.PromptPassword(cmd.InOrStdin(), errOut, fmt.Sprintf("Choose a password for %s, to log in to the web console with", flags.orgUser))
		if err != nil {
			return nil, err
		}
	}
	if len(flags.userPassword) < 6 {
		return nil, errors.New("the web console needs a password of at least 6 characters for the user. Type one when we ask, or pass it with --user-password. We haven't changed anything on the host.")
	}
	return pkg, nil
}

// serverUserKey returns the user's private key. If an earlier run for this
// server made it, that's the one at path, and it's how the server's setup
// knows that the user is ours. Otherwise it makes one. It's on disk before the
// server has the user, so a failure can't lose it.
func serverUserKey(path string, ours bool) (string, error) {
	if raw, err := os.ReadFile(path); err == nil && ours {
		if _, problem := clientKeyProblem(config.Profile{KeyPath: path}); problem != "" {
			return "", fmt.Errorf("we can't use the key that your profile has for this server: %s.", problem)
		}
		return string(raw), nil
	} else if err == nil {
		return "", fmt.Errorf("a key appeared at %s in the meantime. Pass another path with --key-file.", path)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	private, _, err := cinc.GenerateKeyPair()
	if err != nil {
		return "", fmt.Errorf("we couldn't make a private key: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return "", err
	}
	if err := checkKeyFileDest("--key-file", path); err != nil {
		return "", err
	}
	if err := writeKeyFile(path, private); err != nil {
		return "", fmt.Errorf("we couldn't save the user's private key to %s: %w", path, err)
	}
	return private, nil
}

// connectToNewServer checks that the new profile works from here. certPEM is
// the server's certificate as SSH brought it, so if that's what the server
// shows us, there's no need to ask whether to trust it. That takes hostVerified:
// if SSH didn't check the host's key, the certificate could be anyone's.
func connectToNewServer(cmd *cobra.Command, reader *bufio.Reader, cfgPath, profileName, certPEM string, hostVerified bool) (*cinc.Client, error) {
	cfg, err := config.Load(cfgPath)
	if err != nil {
		return nil, err
	}
	p, err := cfg.Profile(profileName)
	if err != nil {
		return nil, err
	}
	const saved = "The server is installed and your profile is saved"
	if err := checkServerForSetup(cmd, p); err != nil {
		untrusted, problem := client.InspectUntrusted(p, err)
		block, _ := pem.Decode([]byte(certPEM))
		switch {
		case problem != nil:
			return nil, fmt.Errorf("%s, but it won't work yet: %w", saved, problem)
		case untrusted == nil:
			return nil, fmt.Errorf("%s, but we can't reach it from here: %w.\n\nIf it's behind a firewall, such as your cloud provider's, let port 443 through (and 8443 for the web console). Then run the same command again", saved, describeSetupError(err))
		case block == nil || !bytes.Equal(block.Bytes, untrusted.Cert.Raw):
			return nil, fmt.Errorf("%s, but something else answers at %s: its certificate isn't the one on the host. Check that the name leads to the host, or pass the right one with --server-name", saved, p.ServerURL)
		}
		if !hostVerified {
			if err := trustUnverified(cmd, reader, untrusted, saved); err != nil {
				return nil, err
			}
		}
		if err := untrusted.Save(); err != nil {
			return nil, err
		}
		if err := checkServerForSetup(cmd, p); err != nil {
			return nil, fmt.Errorf("%s, but we can't connect to it: %w", saved, describeSetupError(err))
		}
	}
	c, err := client.New(p)
	if err != nil {
		return nil, err
	}
	if _, _, err := c.Users.Get(cmd.Context(), p.ClientName); err != nil {
		return nil, fmt.Errorf("%s, but the server didn't accept our first request: %w", saved, err)
	}
	return c, nil
}

// trustUnverified asks whether to trust the certificate of a server whose SSH
// host key wasn't checked, and returns an error unless the answer is yes.
func trustUnverified(cmd *cobra.Command, reader *bufio.Reader, u *client.UntrustedCert, saved string) error {
	if stdinIsTTY() {
		out := cmd.ErrOrStderr()
		describeUntrusted(out, u)
		answer, err := promptNoDefault(reader, out, fmt.Sprintf("Trust this certificate for %s? [y/N]", u.Host))
		fmt.Fprintln(out)
		if a := strings.ToLower(answer); err == nil && (a == "y" || a == "yes") {
			return nil
		}
	}
	return fmt.Errorf("%s, but we haven't trusted the server's certificate (SHA256 fingerprint %s). With --no-host-key-verify, we can't tell that it's really your server's. Add the host to your known_hosts file and run the same command again without --no-host-key-verify, or run it in a terminal to look at the certificate and trust it", saved, u.Fingerprint())
}
