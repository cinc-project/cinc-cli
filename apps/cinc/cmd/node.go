package cmd

import (
	"bufio"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"iter"
	"maps"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"text/tabwriter"
	"time"

	cinc "github.com/cinc-project/cinc-api"
	"github.com/spf13/cobra"

	"github.com/cinc-project/cinc-cli/cli/client"
	"github.com/cinc-project/cinc-cli/cli/components"
	"github.com/cinc-project/cinc-cli/cli/config"
	"github.com/cinc-project/cinc-cli/cli/printer"
	"github.com/cinc-project/cinc-cli/cli/progname"
	"github.com/cinc-project/cinc-cli/cli/remote"
)

var nodeRemoteRunner remote.Runner = remote.NativeRunner{}

// newNodeCmd builds the `cinc node` command group.
func newNodeCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "node",
		Short: "Manage nodes on the Cinc Server",
	}
	cmd.AddCommand(newNodeListCmd())
	cmd.AddCommand(newNodeShowCmd())
	cmd.AddCommand(newNodeCreateCmd())
	cmd.AddCommand(newNodeEditCmd())
	cmd.AddCommand(newNodeDeleteCmd())
	cmd.AddCommand(newNodeSSHCmd())
	cmd.AddCommand(newNodeRunCmd())
	cmd.AddCommand(newNodeBootstrapCmd())
	cmd.AddCommand(newNodeRunListCmd())
	cmd.AddCommand(newNodeTagCmd())
	cmd.AddCommand(newNodeStatusCmd())
	cmd.AddCommand(newNodeEnvironmentSetCmd())
	cmd.AddCommand(newNodePolicySetCmd())
	cmd.AddCommand(newACLCmd("node", cinc.ACLNodes))
	return cmd
}

// newNodeCreateCmd builds the `cinc node create <name>` command. By default it
// POSTs a minimal node carrying the name, an empty run list, and the optional
// --environment / --run-list values. With --file the full node JSON is read
// from disk; a file naming a different node is refused (see checkFileName),
// and one with no name gets the positional name.
func newNodeCreateCmd() *cobra.Command {
	var (
		environment string
		runList     string
		policyName  string
		policyGroup string
		inputFile   string
	)
	cmd := &cobra.Command{
		Use:   "create <name>",
		Short: "Create a node on the server",
		Example: `Create a node with a starting environment and run-list.
cinc node create web01 --environment prod --run-list 'recipe[base],role[web]'

Create a Policyfile-managed node pinned to a policy group.
cinc node create web01 --policy-group prod --policy-name base

Create a node from a JSON file.
cinc node create web01 --file web01.json`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if (policyName == "") != (policyGroup == "") {
				return fmt.Errorf("--policy-name and --policy-group must be provided together")
			}
			// A node is managed either by a run-list/environment or by a
			// Policyfile, never both — they are two incompatible methods.
			if policyName != "" && (cmd.Flags().Changed("run-list") || cmd.Flags().Changed("environment")) {
				return fmt.Errorf("--policy-name/--policy-group cannot be combined with --run-list or --environment (use a run-list/environment or a Policyfile, not both)")
			}
			if err := validateRunList(splitCSV(runList)); err != nil {
				return err
			}
			format, err := resolveFormat(cmd)
			if err != nil {
				return err
			}
			c, err := resolveClient(cmd)
			if err != nil {
				return err
			}
			node := cinc.Node{Name: args[0]}
			if inputFile != "" {
				if node, err = readJSONFile[cinc.Node](inputFile); err != nil {
					return err
				}
				if err := checkFileName(inputFile, "node", "name", node.Name, args[0]); err != nil {
					return err
				}
				node.Name = args[0]
			}
			if environment != "" {
				node.Environment = environment
			}
			if cmd.Flags().Changed("run-list") {
				node.RunList = splitCSV(runList)
			}
			if policyName != "" {
				node.PolicyName = policyName
				node.PolicyGroup = policyGroup
			}
			if _, err := c.Nodes.Create(cmd.Context(), &node); err != nil {
				return err
			}
			return reportResult(cmd, format, node, "Created node %q\n", node.Name)
		},
	}
	cmd.Flags().StringVarP(&environment, "environment", "E", "", "chef_environment for the new node")
	cmd.Flags().StringVar(&runList, "run-list", "", "comma-separated run list for the new node")
	cmd.Flags().StringVar(&policyName, "policy-name", "", "policy name for a Policyfile-managed node (requires --policy-group)")
	cmd.Flags().StringVar(&policyGroup, "policy-group", "", "policy group for a Policyfile-managed node (requires --policy-name)")
	cmd.Flags().StringVar(&inputFile, "file", "", "read the full node JSON from this file instead of using flags")
	return cmd
}

// newNodeEditCmd builds the `cinc node edit <name>` command. It fetches the
// node, opens it in the node edit form, and PUTs the result back unless
// nothing changed. The path arg pins the node name. `--file` replaces the
// node with the JSON read from disk, for scripted use, and is refused if it
// names a different node.
func newNodeEditCmd() *cobra.Command {
	var inputFile string
	cmd := &cobra.Command{
		Use:   "edit <name>",
		Short: "Edit a node on the server",
		Example: `Open a node's JSON in your editor and save changes back.
cinc node edit web01`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			format, err := resolveFormat(cmd)
			if err != nil {
				return err
			}
			c, err := resolveClient(cmd)
			if err != nil {
				return err
			}
			name := args[0]

			if inputFile == "" {
				saved, changed, err := c.Nodes.Modify(cmd.Context(), name, func(n *cinc.Node) error {
					edited, changed, err := editNodeForm(n)
					if err != nil || !changed {
						return err
					}
					*n = *edited
					n.Name = name
					return nil
				})
				if err != nil {
					return err
				}
				if !changed {
					return reportResult(cmd, format, saved, "Node %q unchanged\n", name)
				}
				return reportResult(cmd, format, saved, "Updated node %q\n", name)
			}

			updated, err := readJSONFile[cinc.Node](inputFile)
			if err != nil {
				return err
			}
			if err := checkFileName(inputFile, "node", "name", updated.Name, name); err != nil {
				return err
			}
			updated.Name = name
			saved, _, err := c.Nodes.Update(cmd.Context(), &updated)
			if err != nil {
				return err
			}
			return reportResult(cmd, format, saved, "Updated node %q\n", name)
		},
	}
	cmd.Flags().StringVar(&inputFile, "file", "", "read the updated node JSON from this file instead of launching the editor")
	return cmd
}

type nodeSSHFlags struct {
	user         string
	password     string
	identityFile string
	agentSocket  string
	port         int
	timeout      time.Duration
	useAgent     bool
	verifyHost   bool
	noVerifyHost bool
	skipSearch   bool
	attribute    string
	concurrency  int
	exitOnError  bool
}

func newNodeSSHCmd() *cobra.Command {
	flags := nodeSSHFlags{port: 22, timeout: 30 * time.Second, useAgent: true, verifyHost: true, attribute: "fqdn", concurrency: 10}
	cmd := &cobra.Command{
		Use:   "ssh [search-query] [command]",
		Short: "Run an SSH command on nodes",
		Example: `Run a command on every node matching a search query.
cinc node ssh 'role:web' 'sudo systemctl restart nginx' --ssh-user ubuntu

Run a command on an explicit list of hosts, skipping search.
cinc node ssh 'web01 web02' uptime --ssh-user ubuntu --skip-search`,
		Args: cobra.MaximumNArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			format, err := resolveFormat(cmd)
			if err != nil {
				return err
			}
			query, sshCommand := argAt(args, 0), argAt(args, 1)
			if err := promptNodeSSH(cmd, &query, &sshCommand, &flags); err != nil {
				return err
			}
			// Checked once, up front: a bad key file or missing known_hosts
			// would otherwise fail every host the same way, after the search.
			if err := remote.CheckOptions(remoteOptions(flags)); err != nil {
				return err
			}
			targets, unreachable, err := nodeSSHTargets(cmd, query, flags)
			if err != nil {
				return err
			}
			results := remote.RunMany(cmd.Context(), nodeRemoteRunner, targets, sshCommand, remoteOptions(flags), flags.concurrency, flags.exitOnError)
			if format == printer.FormatJSON {
				if err := printer.New(cmd.OutOrStdout(), format).Value(results); err != nil {
					return err
				}
			} else {
				printRemoteResults(cmd, results)
			}
			return remoteFailureError("node ssh", results, format == printer.FormatJSON, unreachable, flags.attribute)
		},
	}
	addNodeSSHFlags(cmd, &flags)
	cmd.Flags().BoolVar(&flags.skipSearch, "skip-search", false, "skip Cinc Server search and treat search query as a space-separated host list")
	cmd.Flags().StringVar(&flags.attribute, "attribute", "fqdn", "node attribute used as the SSH host")
	cmd.Flags().IntVar(&flags.concurrency, "concurrency", 10, "maximum concurrent SSH sessions")
	cmd.Flags().BoolVar(&flags.exitOnError, "exit-on-error", false, "stop launching new SSH sessions after the first failure")
	return cmd
}

type nodeBootstrapFlags struct {
	nodeSSHFlags
	winRMFlags
	protocol         string
	nodeName         string
	runList          string
	environment      string
	policyName       string
	policyGroup      string
	sudo             bool
	bootstrapVersion string
	bootstrapURL     string
	interval         time.Duration
	verbose          bool
	dryRun           bool
}

func newNodeBootstrapCmd() *cobra.Command {
	flags := nodeBootstrapFlags{
		port: 22, timeout: 30 * time.Second, useAgent: true, verifyHost: true,
		environment:  "_default",
		sudo:         true,
		bootstrapURL: remote.DefaultBootstrapURL,
	}
	cmd := &cobra.Command{
		Use:   "bootstrap [target]",
		Short: "Bootstrap a node with Cinc Client over SSH or WinRM",
		Long: `Install Cinc Client on a host over SSH, or WinRM for Windows, register the host
with the Cinc Server as a node, and run Cinc Client once.

To log in over SSH, we use the key in --ssh-identity-file if you name one, and otherwise
your SSH agent and the usual keys in ~/.ssh (id_ed25519, id_ecdsa, id_rsa), or
--ssh-password. If the host isn't in your known_hosts file, we show you its key
and ask whether to trust it; without a terminal to ask on, it has to be there
already. The host needs curl, and has to let the SSH user run sudo without a
password.

For a Windows host, pass --winrm-user, and we connect over WinRM. The user has to
be an administrator. We ask for the password, or take it from the
CINC_WINRM_PASSWORD environment variable. WinRM messages are always encrypted,
but only --winrm-ssl checks who the host is before logging in, so use that on a
network you don't trust.

We check all of that before changing anything. If the install fails, or you
interrupt it with Ctrl-C, we remove the client we registered, so you can run the
same command again.

We say what each step is as it starts. Pass --verbose to follow everything the
host prints, including the first Cinc Client run.

With --interval, a systemd timer keeps running Cinc Client after that first
run, or on Windows a scheduled task. A cookbook that uses the
chef_client_systemd_timer or chef_client_scheduled_task resource takes it over.
Without --interval, Cinc Client doesn't run again until something starts
it.`,
		Example: `Bootstrap a host with a first-run run-list.
cinc node bootstrap web01.example.com --ssh-user ubuntu --run-list 'recipe[base]'

Bootstrap a host managed by a Policyfile policy group.
cinc node bootstrap web01.example.com --ssh-user ubuntu --policy-name base --policy-group prod

Bootstrap a host and keep running Cinc Client on it every half hour.
cinc node bootstrap web01.example.com --ssh-user ubuntu --run-list 'recipe[base]' --interval 30m

Bootstrap a Windows host.
cinc node bootstrap win01.example.com --winrm-user Administrator --run-list 'recipe[base]'`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			// Resolved up front, before anything with a side effect: bootstrap
			// creates a client on the server and installs software on the
			// target, and a rejected --format should not cost the user either.
			format, err := resolveFormat(cmd)
			if err != nil {
				return err
			}
			target := argAt(args, 0)
			if err := checkProtocol(cmd, flags.protocol, &flags.winRMFlags); err != nil {
				return err
			}
			if flags.protocol == "auto" && flags.user != "" && flags.winrm.User != "" {
				return errors.New("--ssh-user is for SSH and --winrm-user is for WinRM. Pass just one, or say which to use with --protocol.")
			}
			windows := flags.usesWinRM()
			if windows && !cmd.Flags().Changed("bootstrap-url") {
				flags.bootstrapURL = remote.DefaultWindowsBootstrapURL
			}
			// Shared by every prompt, so none loses input another has read.
			reader := bufio.NewReader(cmd.InOrStdin())
			if err := promptNodeBootstrap(cmd, reader, &target, &flags); err != nil {
				return err
			}
			if flags.nodeName == "" {
				flags.nodeName = target
			}
			if err := validateBootstrapFlags(target, flags, cmd.Flags().Changed("environment")); err != nil {
				return err
			}
			profile, err := resolveProfile(cmd)
			if err != nil {
				return err
			}
			// The bootstrap script hard-codes the server URL into the client.rb
			// it writes, so the profile must actually name a server. A real run
			// gets this from resolveClient below, but a dry run never calls it
			// and would otherwise print a script pointing at "/organizations/".
			if err := profile.Validate(); err != nil {
				return err
			}
			trustedCerts, err := bootstrapTrustedCerts(profile)
			if err != nil {
				return err
			}
			bootstrapOpts := remote.BootstrapOptions{
				Windows:          windows,
				NodeName:         flags.nodeName,
				ServerURL:        cinc.FormatServerURL(profile.ServerURL, profile.Org),
				RunList:          splitCSV(flags.runList),
				Environment:      flags.environment,
				PolicyName:       flags.policyName,
				PolicyGroup:      flags.policyGroup,
				Sudo:             flags.sudo,
				BootstrapURL:     flags.bootstrapURL,
				BootstrapVersion: flags.bootstrapVersion,
				TrustedCerts:     trustedCerts,
				SSLVerifyMode:    profile.SSLVerifyMode,
				Interval:         flags.interval,
			}
			// Everything that can be checked is checked before the client is
			// created, so most failures have nothing to clean up.
			var c *cinc.Client
			scriptCtx, errOut := cmd.Context(), &lockedWriter{w: cmd.ErrOrStderr()}
			loginUser, check, runOpts := flags.user, remote.BootstrapCheck(flags.sudo), bootstrapSSHOptions(flags)
			run := func(ctx context.Context, command string) (remote.CommandResult, error) {
				return runOnNewHost(ctx, cmd, reader, target, command, runOpts)
			}
			if err := remote.ValidateBootstrapOptions(bootstrapOpts); err != nil {
				return err
			}
			if !flags.dryRun {
				if windows {
					if err := winRMLogin(cmd, reader, &flags.winRMFlags); err != nil {
						return err
					}
					loginUser, check = flags.winrm.User, remote.WindowsBootstrapCheck()
					runner := newWinRMRunner(flags.winrm)
					run = func(ctx context.Context, command string) (remote.CommandResult, error) {
						return runner.Run(ctx, remote.Target{Host: target, Windows: true}, command, runOpts), nil
					}
				} else if err := remote.CheckOptions(runOpts); err != nil {
					return err
				}
				if c, err = resolveClient(cmd); err != nil {
					return err
				}
				// Most bootstraps that fail do so because of the host, so find
				// out before the server knows anything about this one.
				fmt.Fprintf(cmd.ErrOrStderr(), "%s: Connecting\n", remote.SanitizeLine(target))
				result, err := run(cmd.Context(), check)
				if err != nil {
					return err
				}
				if err := bootstrapCheckError(target, loginUser, result, windows); err != nil {
					return err
				}
				privateKey, publicKey, err := cinc.GenerateKeyPair()
				if err != nil {
					return fmt.Errorf("couldn't generate a private key for the new client %q on this machine: %w. Nothing was sent to the server, so it's safe to try again.", flags.nodeName, err)
				}
				bootstrapOpts.ClientKeyPEM = privateKey
				req := &cinc.APIClient{Name: flags.nodeName}
				req.PublicKey = publicKey
				ctx, done := interruptible(cmd.Context(), errOut, target,
					"Stopping, and removing the client we registered. Interrupt again to quit without that.")
				defer done()
				scriptCtx = ctx
				// Not cut short by an interrupt: without the server's answer
				// we couldn't tell our client from one that was there before.
				if _, _, err := c.Clients.Create(cmd.Context(), req); err != nil {
					if errors.Is(err, cinc.ErrConflict) {
						return bootstrapClientExistsError(flags.nodeName)
					}
					return err
				}
			} else {
				bootstrapOpts.ClientKeyPEM = "DRY-RUN-CLIENT-KEY"
			}
			bootstrapCommand, err := remote.BootstrapCommand(bootstrapOpts)
			if err != nil {
				return err
			}
			if flags.dryRun {
				fmt.Fprintln(cmd.OutOrStdout(), bootstrapCommand)
				return nil
			}
			// The script carries the node's private key, so it goes on
			// stdin; see remote.BootstrapExec.
			runScript := remote.BootstrapExec
			runOpts.Stdin = []byte(bootstrapCommand)
			if windows {
				runScript, runOpts.Stdin = remote.WindowsBootstrapExec, remote.WindowsBootstrapStdin(bootstrapCommand, bootstrapOpts.ClientKeyPEM)
			}
			runOpts.OnOutput = bootstrapProgress(errOut, target, flags.verbose)
			result, err := run(scriptCtx, runScript)
			if err != nil {
				return err
			}
			if result.ExitCode != 0 {
				interrupted := scriptCtx.Err() != nil
				cleanup := cleanUpBootstrap(cmd.Context(), c, flags.nodeName, result, interrupted)
				if interrupted {
					return bootstrapInterruptedError(target, flags.nodeName, result, cleanup, windows)
				}
				return bootstrapFailedError(target, flags.nodeName, result, cleanup, windows)
			}
			if format == printer.FormatJSON {
				return printer.New(cmd.OutOrStdout(), format).Value(result)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Bootstrapped node %q on %s\n", flags.nodeName, target)
			if flags.interval != 0 {
				fmt.Fprintf(cmd.OutOrStdout(), "Cinc Client will run there every %s\n", shortDuration(flags.interval))
			}
			return nil
		},
	}
	addNodeSSHFlags(cmd, &flags.nodeSSHFlags)
	addWinRMFlags(cmd, &flags.winRMFlags)
	cmd.Flags().StringVar(&flags.protocol, "protocol", "auto", "how to connect: ssh, winrm, or auto for WinRM if you pass --winrm-user and SSH if not")
	cmd.Flags().StringVar(&flags.nodeName, "node-name", "", "node name to configure on the Cinc Server (default target host)")
	cmd.Flags().StringVar(&flags.runList, "run-list", "", "comma-separated first run-list")
	cmd.Flags().StringVar(&flags.environment, "environment", "_default", "first run environment")
	cmd.Flags().StringVar(&flags.policyName, "policy-name", "", "policyfile name for first run")
	cmd.Flags().StringVar(&flags.policyGroup, "policy-group", "", "policy group for first run")
	cmd.Flags().BoolVar(&flags.sudo, "sudo", true, "run bootstrap commands through sudo")
	cmd.Flags().StringVar(&flags.bootstrapVersion, "bootstrap-version", "", "Cinc Client version to install")
	cmd.Flags().StringVar(&flags.bootstrapURL, "bootstrap-url", remote.DefaultBootstrapURL, "Cinc install script URL (default with WinRM: "+remote.DefaultWindowsBootstrapURL+")")
	cmd.Flags().DurationVar(&flags.interval, "interval", 0, "keep running Cinc Client this often, such as 30m, with a systemd timer or a scheduled task (default: run it once)")
	cmd.Flags().BoolVarP(&flags.verbose, "verbose", "v", false, "show everything the host prints, not just each step")
	cmd.Flags().BoolVar(&flags.dryRun, "dry-run", false, "print the bootstrap script without creating a client or connecting")
	return cmd
}

func (f nodeBootstrapFlags) usesWinRM() bool {
	return f.protocol == "winrm" || (f.protocol == "auto" && f.winrm.User != "")
}

// bootstrapSSHOptions is remoteOptions for bootstrap, which on a terminal
// offers to trust a host it hasn't seen (see runOnNewHost).
func bootstrapSSHOptions(flags nodeBootstrapFlags) remote.SSHOptions {
	opts := remoteOptions(flags.nodeSSHFlags)
	opts.NewKnownHosts = stdinIsTTY()
	return opts
}

// runOnNewHost runs command on target. A host being bootstrapped is often
// brand new, so if known_hosts doesn't list it and there's a terminal, it
// shows the host's key and asks whether to trust it. The question comes
// between two connections: sshd would hang up on one left waiting for it.
func runOnNewHost(ctx context.Context, cmd *cobra.Command, reader *bufio.Reader, target, command string, opts remote.SSHOptions) (remote.CommandResult, error) {
	result := nodeRemoteRunner.Run(ctx, remote.Target{Host: target}, command, opts)
	key := result.UnknownHostKey
	if key == nil || !stdinIsTTY() {
		return result, nil
	}
	out, host := cmd.ErrOrStderr(), remote.SanitizeLine(target)
	fmt.Fprintf(out, `You haven't connected to %s from here before, so we can't tell on our own
that it's really your machine.

  Host key:  %s %s

If someone is intercepting your connection, this is their key, and trusting it
lets them collect your login. To be sure it's yours, check that this shows the
same fingerprint on the host, for example from its console:

  ssh-keygen -lf %s

`, host, key.Type(), key.Fingerprint(), key.HostFile())
	answer, err := promptNoDefault(reader, out, fmt.Sprintf("Trust %s and add its key to %s? [y/N]", host, key.KnownHosts()))
	fmt.Fprintln(out)
	// End of input is Ctrl-D: a no, like Enter.
	if a := strings.ToLower(answer); err != nil || (a != "y" && a != "yes") {
		return result, nil
	}
	if err := key.Trust(); err != nil {
		return result, err
	}
	return nodeRemoteRunner.Run(ctx, remote.Target{Host: target}, command, opts), nil
}

// interruptible returns a context that ends when the user interrupts the
// command or closes the terminal, for a step that has to be undone then. The
// first signal prints stopping on out; a second one quits at once.
// Call done when the step is over.
func interruptible(parent context.Context, out io.Writer, target, stopping string) (ctx context.Context, done func()) {
	signals := []os.Signal{os.Interrupt, syscall.SIGTERM, syscall.SIGHUP}
	// Under nohup, closing the terminal isn't meant to stop anything.
	signals = slices.DeleteFunc(signals, signal.Ignored)
	ctx, release := signal.NotifyContext(parent, signals...)
	told := make(chan struct{})
	untell := context.AfterFunc(ctx, func() {
		defer close(told)
		release()
		fmt.Fprintf(out, "%s: %s\n", remote.SanitizeLine(target), stopping)
	})
	return ctx, func() {
		if !untell() {
			<-told
		}
		release()
	}
}

// lockedWriter is a writer that several goroutines can share.
type lockedWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (l *lockedWriter) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.Write(p)
}

// shortDuration writes d without the zero units Duration.String adds: 30m
// rather than 30m0s.
func shortDuration(d time.Duration) string {
	s := d.String()
	if strings.HasSuffix(s, "m0s") {
		s = strings.TrimSuffix(s, "0s")
	}
	if strings.HasSuffix(s, "h0m") {
		s = strings.TrimSuffix(s, "0m")
	}
	return s
}

// bootstrapProgress reports the bootstrap script's steps on out as they
// start, or with verbose everything the host prints. A run takes from half a
// minute to as long as the first run-list needs.
func bootstrapProgress(out io.Writer, target string, verbose bool) func(line string) {
	host := remote.SanitizeLine(target)
	return func(line string) {
		if step, ok := remote.BootstrapStep(line); ok {
			line = step
		} else if !verbose {
			return
		}
		fmt.Fprintf(out, "%s: %s\n", host, remote.SanitizeLine(line))
	}
}

// bootstrapTrustedCerts reads the certificates the CLI trusts for this
// profile's server, the ones it loaded from the trusted_certs_dir, for
// bootstrap to install on the node. Otherwise a node registered with a
// server behind a private CA would fail TLS on its first cinc-client run.
func bootstrapTrustedCerts(profile config.Profile) ([]remote.TrustedCert, error) {
	trusted, err := client.TrustedCertsFor(profile)
	if err != nil || trusted == nil {
		return nil, err
	}
	certs := make([]remote.TrustedCert, 0, len(trusted.Loaded))
	for _, name := range trusted.Loaded {
		path := filepath.Join(trusted.Dir, name)
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("we couldn't read the trusted certificate %s to copy it to the node: %v. Check the file's permissions; bootstrap hasn't done anything yet.", path, err)
		}
		certs = append(certs, remote.TrustedCert{Name: name, PEM: strings.TrimRight(string(data), "\n")})
	}
	return certs, nil
}

// newNodeListCmd builds the `cinc node list` command.
func newNodeListCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "List nodes on the server",
		Example: `List every node registered on the server.
cinc node list`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			format, err := resolveFormat(cmd)
			if err != nil {
				return err
			}
			c, err := resolveClient(cmd)
			if err != nil {
				return err
			}
			names, err := listNames(cmd.Context(), c.Nodes.List)
			if err != nil {
				return err
			}
			return printer.New(cmd.OutOrStdout(), format).List(names)
		},
	}
}

// newNodeShowCmd builds the `cinc node show <name>` command.
func newNodeShowCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "show <name>",
		Short: "Show a node",
		Example: `Show a node's headline details: name, platform, run-list, environment, and policy.
cinc node show web01

Show the full node object, including all attributes, as JSON.
cinc node show web01 --format json`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			format, err := resolveFormat(cmd)
			if err != nil {
				return err
			}
			c, err := resolveClient(cmd)
			if err != nil {
				return err
			}
			node, _, err := c.Nodes.Get(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			if format == printer.FormatJSON {
				return printer.New(cmd.OutOrStdout(), format).Value(node)
			}
			return writeNodeShowHuman(cmd, node)
		},
	}
}

// writeNodeShowHuman renders a node as a teammate-friendly summary: the node
// name (bold on a terminal) followed by its headline key/value pairs. The full
// object — including the large automatic attribute tree — is available via
// --format json; here we surface only what someone scanning a node cares about.
func writeNodeShowHuman(cmd *cobra.Command, node *cinc.Node) error {
	out := cmd.OutOrStdout()
	name := node.Name
	if boldEnabled(out) {
		name = "\x1b[1m" + name + "\x1b[0m"
	}
	fmt.Fprintln(out, name)

	tw := tabwriter.NewWriter(out, 0, 2, 2, ' ', 0)
	// Optional rows only appear when the node actually carries the value.
	optional := func(label, value string) {
		if value != "" {
			fmt.Fprintf(tw, "%s\t%s\n", label, value)
		}
	}
	optional("Platform", node.AttributeString("platform"))
	optional("Platform Version", node.AttributeString("platform_version"))

	runList := "(none)"
	if len(node.RunList) > 0 {
		runList = strings.Join(node.RunList, ", ")
	}
	fmt.Fprintf(tw, "Run List\t%s\n", runList)

	fmt.Fprintf(tw, "Environment\t%s\n", node.EnvironmentName())

	optional("Policy Name", node.PolicyName)
	optional("Policy Group", node.PolicyGroup)
	return tw.Flush()
}

// newNodeDeleteCmd builds the `cinc node delete <name>` command.
func newNodeDeleteCmd() *cobra.Command {
	return addYesFlag(&cobra.Command{
		Use:   "delete <name>",
		Short: "Delete a node from the server",
		Example: `Delete a node from the server.
cinc node delete web01`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			format, err := resolveFormat(cmd)
			if err != nil {
				return err
			}
			c, err := resolveClient(cmd)
			if err != nil {
				return err
			}
			name := args[0]
			if _, err := c.Nodes.Delete(cmd.Context(), name); err != nil {
				return err
			}
			return reportResult(cmd, format, deletedJSON(name), "Deleted node %q\n", name)
		},
	}, nil, "")
}

func addNodeSSHFlags(cmd *cobra.Command, flags *nodeSSHFlags) {
	cmd.Flags().StringVar(&flags.user, "ssh-user", "", "SSH user")
	cmd.Flags().StringVar(&flags.password, "ssh-password", "", "SSH password")
	cmd.Flags().StringVar(&flags.identityFile, "ssh-identity-file", "", "SSH private key to log in with (default: your SSH agent, then ~/.ssh/id_ed25519, id_ecdsa and id_rsa)")
	cmd.Flags().StringVar(&flags.agentSocket, "ssh-agent-socket", "", "SSH agent socket path")
	cmd.Flags().IntVar(&flags.port, "ssh-port", 22, "SSH port")
	cmd.Flags().DurationVar(&flags.timeout, "ssh-timeout", 30*time.Second, "SSH connection timeout")
	cmd.Flags().BoolVar(&flags.useAgent, "ssh-agent", true, "use SSH agent authentication")
	cmd.Flags().BoolVar(&flags.verifyHost, "host-key-verify", true, "verify SSH host keys using known_hosts")
	cmd.Flags().BoolVar(&flags.noVerifyHost, "no-host-key-verify", false, "disable SSH host key verification")
}

// promptNodeSSH asks for whatever node ssh still lacks, then explains
// anything still missing. It asks only on a terminal: in a script, stdin
// belongs to the caller (often a `while read host` loop), and an answer read
// from it would be a line meant for something else. Prompts go to stderr so
// stdout stays the command's output.
func promptNodeSSH(cmd *cobra.Command, query, sshCommand *string, flags *nodeSSHFlags) error {
	if !stdinIsTTY() {
		return nodeSSHMissingError(*query, *sshCommand, flags.user)
	}
	reader := bufio.NewReader(cmd.InOrStdin())
	out := cmd.ErrOrStderr()
	var err error
	if *query == "" {
		*query, err = components.PromptWithDefault(reader, out, "Search query or host list", *query)
		if err != nil {
			return err
		}
	}
	if *sshCommand == "" {
		*sshCommand, err = components.PromptWithDefault(reader, out, "SSH command", *sshCommand)
		if err != nil {
			return err
		}
	}
	if flags.user == "" {
		flags.user, err = components.PromptWithDefault(reader, out, "SSH user", flags.user)
		if err != nil {
			return err
		}
	}
	return nodeSSHMissingError(*query, *sshCommand, flags.user)
}

// promptNodeBootstrap asks for whatever node bootstrap still lacks, then
// explains anything still missing. Like promptNodeSSH it asks only on a
// terminal, on stderr. Without one the node is named after the host, as
// --node-name documents, rather than after a line read from stdin.
func promptNodeBootstrap(cmd *cobra.Command, reader *bufio.Reader, target *string, flags *nodeBootstrapFlags) error {
	// The WinRM user is asked for later, with its password.
	loginUser := func() string {
		if flags.usesWinRM() {
			return "winrm"
		}
		return flags.user
	}
	if !stdinIsTTY() {
		if flags.nodeName == "" {
			flags.nodeName = *target
		}
		return nodeBootstrapMissingError(*target, loginUser(), flags.nodeName)
	}
	out := cmd.ErrOrStderr()
	var err error
	if *target == "" {
		*target, err = components.PromptWithDefault(reader, out, "Target host", *target)
		if err != nil {
			return err
		}
	}
	if loginUser() == "" {
		flags.user, err = components.PromptWithDefault(reader, out, "SSH user", flags.user)
		if err != nil {
			return err
		}
	}
	if flags.nodeName == "" {
		flags.nodeName, err = components.PromptWithDefault(reader, out, "Node name", *target)
		if err != nil {
			return err
		}
	}
	return nodeBootstrapMissingError(*target, loginUser(), flags.nodeName)
}

// nodeSSHTargets resolves the hosts to connect to. With search, a matched
// node that has no usable --attribute value (one that never converged has no
// fqdn) is skipped with a warning on stderr rather than stopping the run, as
// knife ssh does; it comes back in unreachable, by name, so the run can still
// fail naming it. It is an error only when no matched node can be reached.
func nodeSSHTargets(cmd *cobra.Command, query string, flags nodeSSHFlags) (targets []remote.Target, unreachable []string, err error) {
	if flags.skipSearch {
		hosts := strings.Fields(query)
		targets := make([]remote.Target, 0, len(hosts))
		for _, host := range hosts {
			targets = append(targets, remote.Target{Host: host})
		}
		return targets, nil, nil
	}
	return searchTargets(cmd, query, expandNodeSSHQuery(query), flags.attribute)
}

// searchTargets returns the hosts of the nodes that the query expanded finds,
// taking each one's address from attribute, and the names of the nodes that
// don't have it. query is what the user typed. Name "platform" in also to
// learn which hosts run Windows.
func searchTargets(cmd *cobra.Command, query, expanded, attribute string, also ...string) (targets []remote.Target, unreachable []string, err error) {
	c, err := resolveClient(cmd)
	if err != nil {
		return nil, nil, err
	}
	var reasons []string
	for node, err := range searchNodesPartial(cmd.Context(), c, expanded, append([]string{attribute}, also...)...) {
		if err != nil {
			return nil, nil, err
		}
		host, err := nodeSSHHost(node, attribute)
		if err != nil {
			unreachable = append(unreachable, node.Name)
			reasons = append(reasons, err.Error())
			continue
		}
		platform, _ := node.Scalar("platform")
		targets = append(targets, remote.Target{Host: host, Node: node.Name, Windows: platform == "windows"})
	}
	if len(targets) == 0 {
		if len(unreachable) > 0 {
			return nil, nil, unreachableNodesError(query, attribute, reasons)
		}
		return nil, nil, noHostsError(query, expanded)
	}
	for _, reason := range reasons {
		fmt.Fprintf(cmd.ErrOrStderr(), "Skipping: %s.\n", remote.SanitizeLine(reason))
	}
	return targets, unreachable, nil
}

// searchNodesPartial searches the node index for just the node name and the
// given attributes, rather than whole nodes, whose automatic attributes alone
// often run past 100 KB each. Each attribute may be a dotted path such as
// cloud.public_hostname.
//
// The server projects from the node's merged attributes (automatic over
// override over normal over default), so each value in a row's Data is
// already the one Chef's read precedence picks, keyed by the path asked for.
// An attribute the node doesn't have comes back as null.
//
// The row's name comes from its URL. The projection still asks for "name",
// which the library falls back to if a server's URL doesn't end in the node
// name, and which keeps the projection non-empty for --attribute name.
func searchNodesPartial(ctx context.Context, c *cinc.Client, query string, attrs ...string) iter.Seq2[*cinc.PartialNode, error] {
	paths := []string{"name"}
	for _, attr := range attrs {
		if !slices.Contains(paths, attr) {
			paths = append(paths, attr)
		}
	}
	return c.Search.PartialNodes(ctx, query, paths)
}

func expandNodeSSHQuery(query string) string {
	if strings.Contains(query, ":") {
		return query
	}
	return "tags:*" + query + "* OR roles:*" + query + "* OR fqdn:*" + query + "* OR addresses:*" + query + "*"
}

// nodeSSHHost reads the SSH host attribute from a partial search row. attr is
// the projected path, possibly dotted such as cloud.public_hostname, whose
// value the server has already resolved by Chef's read precedence. "name" is
// the node's own name, which isn't an attribute.
func nodeSSHHost(node *cinc.PartialNode, attr string) (string, error) {
	if attr == "name" {
		return node.Name, nil
	}
	value, ok := node.Value(attr)
	if !ok || value == nil {
		return "", fmt.Errorf("node %q has no %q attribute to connect to", node.Name, attr)
	}
	host, ok := node.Scalar(attr)
	if !ok {
		return "", fmt.Errorf("node %q's %q attribute isn't a single value we can connect to%s", node.Name, attr, nestedAttributeHint(attr, value))
	}
	if host == "" {
		return "", fmt.Errorf("node %q's %q attribute is empty, so there's no host to connect to", node.Name, attr)
	}
	return host, nil
}

// nestedAttributeHint suggests dotted paths into an attribute that holds an
// object, e.g. "; try --attribute cloud.public_hostname".
func nestedAttributeHint(attr string, value any) string {
	m, ok := value.(map[string]any)
	if !ok || len(m) == 0 {
		return ""
	}
	keys := slices.Sorted(maps.Keys(m))
	if len(keys) > 3 {
		keys = keys[:3]
	}
	paths := make([]string, len(keys))
	for i, k := range keys {
		paths[i] = attr + "." + k
	}
	return "; it holds an object, so name a key inside it, such as --attribute " + strings.Join(paths, " or ")
}

func remoteOptions(flags nodeSSHFlags) remote.SSHOptions {
	return remote.SSHOptions{
		User: flags.user, Password: flags.password, IdentityFile: flags.identityFile, AgentSocket: flags.agentSocket,
		Port: flags.port, Timeout: flags.timeout, UseAgent: flags.useAgent, VerifyHost: flags.verifyHost && !flags.noVerifyHost,
	}
}

func printRemoteResults(cmd *cobra.Command, results []remote.CommandResult) {
	for _, result := range results {
		// The host is whatever the node reported about itself; keep its
		// terminal escapes off the screen. The command's own output is
		// passed through as is, as ssh does.
		host := remote.SanitizeLine(result.Host)
		writePrefixedLines(cmd.OutOrStdout(), host, result.Stdout)
		writePrefixedLines(cmd.OutOrStdout(), host, result.Stderr)
		if result.Error != "" && result.Stdout == "" && result.Stderr == "" {
			fmt.Fprintf(cmd.OutOrStdout(), "%s\t%s\n", host, remote.SanitizeLine(result.Error))
		}
	}
}

func writePrefixedLines(out interface{ Write([]byte) (int, error) }, host, text string) {
	for line := range strings.SplitSeq(strings.TrimRight(text, "\n"), "\n") {
		if line != "" {
			fmt.Fprintf(out, "%s\t%s\n", host, line)
		}
	}
}

func validateBootstrapFlags(target string, flags nodeBootstrapFlags, environmentChanged bool) error {
	prog := progname.Get()
	pinned := "A Policyfile-managed node is pinned by two things: the policy it runs (--policy-name) and the policy group that picks which revision of that policy it gets (--policy-group), such as prod or staging."
	switch {
	case flags.policyName != "" && flags.policyGroup == "":
		return fmt.Errorf("--policy-name %s needs a --policy-group too. %s For example:\n  %s node bootstrap %s --ssh-user %s --policy-name %s --policy-group prod",
			remote.QuoteArg(flags.policyName), pinned, prog, remote.QuoteArg(target), remote.QuoteArg(flags.user), remote.QuoteArg(flags.policyName))
	case flags.policyGroup != "" && flags.policyName == "":
		return fmt.Errorf("--policy-group %s needs a --policy-name too. %s For example:\n  %s node bootstrap %s --ssh-user %s --policy-name base --policy-group %s",
			remote.QuoteArg(flags.policyGroup), pinned, prog, remote.QuoteArg(target), remote.QuoteArg(flags.user), remote.QuoteArg(flags.policyGroup))
	}
	// A node is managed either by a run-list/environment or by a Policyfile,
	// never both: they are two incompatible methods. (--environment defaults
	// to "_default", so only reject an explicitly set value.)
	if flags.policyName != "" && flags.runList != "" {
		return fmt.Errorf("--run-list can't be combined with --policy-name and --policy-group. A node gets its recipes either from a run-list or from a Policyfile, never both, and the policy %q already carries its own run-list. Drop --run-list to bootstrap with the policy, or drop --policy-name and --policy-group to use the run-list.", flags.policyName)
	}
	if flags.policyName != "" && environmentChanged {
		return fmt.Errorf("--environment can't be combined with --policy-name and --policy-group. Environments are for nodes managed by a run-list; a Policyfile-managed node is pinned by its policy group (%q here) instead. Drop --environment to bootstrap with the policy, or drop --policy-name and --policy-group to use an environment and a run-list.", flags.policyGroup)
	}
	return nil
}

// nodeSSHMissingError names whatever node ssh still lacks after prompting,
// with an example built from the parts that were given.
func nodeSSHMissingError(query, sshCommand, user string) error {
	var missing []string
	if query == "" {
		missing = append(missing, "a search query or host list (which nodes to connect to)")
	}
	if sshCommand == "" {
		missing = append(missing, "a command to run on them")
	}
	if user == "" {
		missing = append(missing, "a user to log in as (--ssh-user)")
	}
	if len(missing) == 0 {
		return nil
	}
	prog := progname.Get()
	msg := fmt.Sprintf("node ssh needs %s. For example:\n  %s node ssh %s %s --ssh-user %s",
		remote.JoinWords(missing), prog,
		remote.QuoteArg(cmp.Or(query, "role:web")), remote.QuoteArg(cmp.Or(sshCommand, "uptime")), remote.QuoteArg(cmp.Or(user, "ubuntu")))
	if query == "" {
		msg += fmt.Sprintf(`

The first argument is a Cinc search query, such as role:web, name:web01, or platform:ubuntu. To list hosts yourself instead of searching, add --skip-search:
  %s node ssh 'web01.example.com web02.example.com' uptime --ssh-user ubuntu --skip-search`, prog)
	}
	return errors.New(msg)
}

// nodeBootstrapMissingError names whatever node bootstrap still lacks after
// prompting.
func nodeBootstrapMissingError(target, user, nodeName string) error {
	var missing []string
	if target == "" {
		missing = append(missing, "the host to bootstrap")
	}
	if user == "" {
		missing = append(missing, "a user to log in as (--ssh-user)")
	}
	if nodeName == "" && target != "" {
		missing = append(missing, "a node name (--node-name)")
	}
	if len(missing) == 0 {
		return nil
	}
	msg := fmt.Sprintf("node bootstrap needs %s. For example:\n  %s node bootstrap %s --ssh-user %s",
		remote.JoinWords(missing), progname.Get(), remote.QuoteArg(cmp.Or(target, "web01.example.com")), remote.QuoteArg(cmp.Or(user, "ubuntu")))
	if target == "" {
		msg += "\n\nThe host is the machine to set up, by name or IP address. Bootstrap logs in to it over SSH, installs Cinc Client, and registers it with your Cinc Server as a node, named after the host unless you pass --node-name."
	}
	return errors.New(msg)
}

// pickAttributeHint is the next step for nodes without a usable --attribute.
const pickAttributeHint = "Pick another attribute with --attribute, such as --attribute ipaddress, or use --attribute name to connect by node name."

// unreachableNodesError explains a node ssh search whose every match lacks a
// usable --attribute value, giving each node's reason.
func unreachableNodesError(query, attribute string, reasons []string) error {
	var b strings.Builder
	fmt.Fprintf(&b, "%s matched %q, but none has a %s value we can connect to:", nodeCount(len(reasons)), remote.SanitizeLine(query), attribute)
	for _, reason := range reasons[:min(len(reasons), 10)] {
		fmt.Fprintf(&b, "\n  %s", reason)
	}
	if len(reasons) > 10 {
		fmt.Fprintf(&b, "\n  and %d more", len(reasons)-10)
	}
	fmt.Fprintf(&b, "\n%s", pickAttributeHint)
	return errors.New(remote.SanitizeText(b.String()))
}

func nodeCount(n int) string {
	if n == 1 {
		return "1 node"
	}
	return fmt.Sprintf("%d nodes", n)
}

// noHostsError explains a node ssh search that matched no nodes.
func noHostsError(query, expanded string) error {
	prog := progname.Get()
	query, expanded = remote.SanitizeLine(query), remote.SanitizeLine(expanded)
	if query == expanded {
		return fmt.Errorf(`no nodes matched %q, so there's nothing to connect to.

Queries are field:value pairs, such as role:web, name:web01, or platform:ubuntu, and * matches anything (name:web*). See what a query finds before running anything with:
  %s search node %s`, query, prog, remote.QuoteArg(query))
	}
	return fmt.Errorf(`no nodes matched %q, so there's nothing to connect to.

A word without a colon is a shortcut: it matches nodes whose tags, roles, fqdn, or IP addresses contain it, so we searched for:
  %s
To search one field instead, use field:value, such as role:web or name:web01. See what a query finds before running anything with:
  %s search node role:web
If %s is a host name rather than a search, add --skip-search to connect to it directly.`, query, expanded, prog, query)
}

// remoteFailureError summarizes a node ssh or node run. Each host's one-line error
// is already printed beside its output; this explains each kind of problem
// once, naming the hosts it hit, so a fleet failing the same way doesn't
// repeat the same explanation hundreds of times. unreachable names the
// matched nodes skipped for having no usable attribute value; any of them
// fails the run too.
func remoteFailureError(command string, results []remote.CommandResult, jsonOutput bool, unreachable []string, attribute string) error {
	var (
		failed, exited, skipped []string
		reasons                 []string
		byReason                = map[string][]remote.CommandResult{}
	)
	for _, r := range results {
		switch {
		case r.Skipped:
			skipped = append(skipped, r.Host)
		case r.ExitCode != 0:
			failed = append(failed, r.Host)
			if r.Reason == "" {
				exited = append(exited, r.Host)
				continue
			}
			if _, seen := byReason[r.Reason]; !seen {
				reasons = append(reasons, r.Reason)
			}
			byReason[r.Reason] = append(byReason[r.Reason], r)
		}
	}
	if len(failed) == 0 && len(unreachable) == 0 {
		return nil
	}
	var b strings.Builder
	if len(unreachable) > 0 {
		fmt.Fprintf(&b, "%s skipped %s with no %s value to connect to: %s. %s", command, nodeCount(len(unreachable)), attribute, hostList(unreachable), pickAttributeHint)
		if len(failed) == 0 {
			fmt.Fprintf(&b, " The command ran on the %s that had one.", hostCount(len(results)))
			return errors.New(remote.SanitizeText(b.String()))
		}
		b.WriteString("\n\n")
	}
	where := "Each host's output is above, with the host name at the start of every line."
	if jsonOutput {
		where = "Each host's result is in the JSON above."
	}
	fmt.Fprintf(&b, "%s failed on %d of %s: %s. %s", command, len(failed), hostCount(len(results)), hostList(failed), where)
	for _, reason := range reasons {
		hit := byReason[reason]
		first := hit[0]
		fmt.Fprintf(&b, "\n\n%s: %s", first.Host, first.Error)
		if first.Hint != "" {
			fmt.Fprintf(&b, "\n%s", first.Hint)
		}
		if len(hit) > 1 {
			others := make([]string, 0, len(hit)-1)
			for _, r := range hit[1:] {
				others = append(others, r.Host)
			}
			fmt.Fprintf(&b, "\nThe same problem hit %s: %s.", hostCount(len(others)), hostList(others))
		}
	}
	if len(exited) > 0 {
		fmt.Fprintf(&b, "\n\nThe command ran but exited with an error on %s; its output above shows why.", hostList(exited))
	}
	if len(skipped) > 0 {
		fmt.Fprintf(&b, "\n\n%s weren't tried, because --exit-on-error stops starting new hosts after the first failure.", hostCount(len(skipped)))
	}
	return errors.New(remote.SanitizeText(b.String()))
}

func hostCount(n int) string {
	if n == 1 {
		return "1 host"
	}
	return fmt.Sprintf("%d hosts", n)
}

// hostList names up to ten hosts, then says how many more there were.
func hostList(hosts []string) string {
	const shown = 10
	hosts = slices.Clone(hosts)
	for i, h := range hosts {
		hosts[i] = remote.SanitizeLine(h)
	}
	if len(hosts) <= shown {
		return strings.Join(hosts, ", ")
	}
	return fmt.Sprintf("%s, and %d more", strings.Join(hosts[:shown], ", "), len(hosts)-shown)
}

// bootstrapCheckError explains why bootstrap can't go ahead on target, from
// the result of remote.BootstrapCheck, or returns nil if it can.
func bootstrapCheckError(target, user string, result remote.CommandResult, windows bool) error {
	target = remote.SanitizeLine(target)
	const unchanged = "Nothing was changed on the host or on your Cinc Server, so once that's fixed you can run the same command again."
	if result.Reason != "" {
		msg := fmt.Sprintf("bootstrap couldn't run on %s: %s", target, result.Error)
		if result.Hint != "" {
			msg += "\n\n" + result.Hint
		}
		return errors.New(remote.SanitizeText(msg + "\n\n" + unchanged))
	}
	if result.ExitCode != 0 && windows {
		return errors.New(remote.SanitizeText(fmt.Sprintf("we logged in to %s, but couldn't run PowerShell there: %s\n\n%s", target, scriptFailure(result), unchanged)))
	}
	if result.ExitCode != 0 {
		return errors.New(remote.SanitizeText(fmt.Sprintf("we logged in to %s, but couldn't run a command there: %s\n\nCheck that %q has a normal login shell on that machine. %s",
			target, scriptFailure(result), user, unchanged)))
	}
	var tools []string
	var problems []string
	var sudoPassword bool
	for _, need := range remote.MissingFromCheck(result.Stdout) {
		if dir, ok := strings.CutPrefix(need, remote.NeedSafeDir); ok {
			problems = append(problems, fmt.Sprintf("Cinc Client uses the folder %s, but on %s someone who isn't an administrator owns or can change something in it, or it has a link to another place. They could change what Cinc Client runs. Look at what's in it, then delete or rename it.", dir, target))
			continue
		}
		switch need {
		case remote.NeedPasswordlessSudo:
			sudoPassword = true
		case remote.NeedAdministrator:
			problems = append(problems, fmt.Sprintf("Installing Cinc Client takes an administrator, and %q doesn't have those rights on %s. Pass one with --winrm-user. If it's a local account that is one, run \"Enable-PSRemoting -Force\" on the host, which gives it its full rights over WinRM.", user, target))
		default:
			tools = append(tools, need)
		}
	}
	if len(tools) > 0 {
		problems = append(problems, fmt.Sprintf("Bootstrap needs %s, which %s doesn't have. Install what's missing with its package manager.", remote.JoinWords(tools), target))
	}
	if sudoPassword {
		problems = append(problems, fmt.Sprintf(`Bootstrap installs Cinc Client with sudo, but sudo on %s won't let %q run commands without a password, and we can't type one there. Give the account passwordless sudo, for example with this line in a file under /etc/sudoers.d:
  %s ALL=(ALL) NOPASSWD:ALL
Or log in as root, and pass --sudo=false.`, target, user, user))
	}
	if len(problems) == 0 {
		return nil
	}
	return errors.New(remote.SanitizeText(fmt.Sprintf("%s isn't ready to bootstrap.\n\n%s\n\n%s", target, strings.Join(problems, "\n\n"), unchanged)))
}

// bootstrapCleanup is what became of the client a failed bootstrap registered.
type bootstrapCleanup int

const (
	// clientRemoved: deleted again, so a retry starts clean.
	clientRemoved bootstrapCleanup = iota
	// clientNotRemoved: it's in the way of a retry, but we couldn't delete it.
	clientNotRemoved
	// clientInUse: the node is on the server, so the host is registered and
	// the client is its working identity.
	clientInUse
	// clientUnknown: we lost contact, and the host may be using the client.
	clientUnknown
)

// bootstrapClientExistsError explains that the node's client is there already,
// which for bootstrap usually means an earlier one got partway.
func bootstrapClientExistsError(nodeName string) error {
	return errors.New(remote.SanitizeText(fmt.Sprintf(`there's already a client named %q on your Cinc Server, so the host may be set up already. We haven't changed anything on it.

If the client is left over from an earlier try, delete it and run the same command again:
  %s client delete %s
If it belongs to another machine, pick a different name with --node-name.`, nodeName, progname.Get(), remote.QuoteArg(nodeName))))
}

// bootstrapInterruptedError says what an interrupted bootstrap left behind.
func bootstrapInterruptedError(target, nodeName string, result remote.CommandResult, cleanup bootstrapCleanup, windows bool) error {
	prog, target, name := progname.Get(), remote.SanitizeLine(target), remote.QuoteArg(nodeName)
	msg := fmt.Sprintf("the bootstrap of %s was interrupted.", target)
	switch cleanup {
	case clientRemoved:
		msg += " We removed the client we'd registered for it on your Cinc Server, so you can run the same command again."
	case clientInUse:
		msg += fmt.Sprintf(` The node had already registered, so we left %q on your Cinc Server. To finish its first run, run this on the host:
  %s
To start over instead, delete the node and its client, then bootstrap again:
  %s node delete %s
  %s client delete %s`, nodeName, firstRunCommand(windows), prog, name, prog, name)
	default:
		msg += fmt.Sprintf(` We couldn't remove the client we'd registered for it on your Cinc Server, and a retry fails while it exists, so delete it first:
  %s client delete %s`, prog, name)
	}
	if result.MayBeRunning {
		msg += fmt.Sprintf("\n\n%s hasn't confirmed that it stopped, so the step it was on may still be finishing there. Give it a minute before you try again.", target)
	}
	return errors.New(remote.SanitizeText(msg))
}

// firstRunCommand finishes a bootstrap whose first run failed.
func firstRunCommand(windows bool) string {
	if windows {
		return `cinc-client -j ` + remote.WindowsConfigDir + `\first-boot.json`
	}
	return "sudo cinc-client -j /etc/cinc/first-boot.json"
}

// cleanUpBootstrap deletes the client a failed or interrupted bootstrap
// registered, unless the host may have a use for it. After an interrupt the
// user doesn't want the host to go on, so only a saved node keeps its client.
func cleanUpBootstrap(ctx context.Context, c *cinc.Client, nodeName string, result remote.CommandResult, interrupted bool) bootstrapCleanup {
	// A Reason means the script never started, so there's no node to find.
	if result.Reason == "" {
		if !interrupted && !scriptExited(result) {
			return clientUnknown
		}
		_, _, err := c.Nodes.Get(ctx, nodeName)
		if err == nil {
			return clientInUse
		}
		if !errors.Is(err, cinc.ErrNotFound) {
			return clientNotRemoved
		}
	}
	if _, err := c.Clients.Delete(ctx, nodeName); err != nil {
		return clientNotRemoved
	}
	return clientRemoved
}

// scriptExited reports whether the remote command ran to an exit status, as
// opposed to the connection ending first.
func scriptExited(result remote.CommandResult) bool {
	return strings.HasPrefix(result.Error, "Process exited with status")
}

// scriptFailure describes a remote command that failed, with the end of what
// it printed.
func scriptFailure(result remote.CommandResult) string {
	msg := fmt.Sprintf("it exited with status %d", result.ExitCode)
	if result.Error != "" && !scriptExited(result) {
		msg = result.Error
	}
	if tail := lastLines(remote.SanitizeText(cmp.Or(result.Stderr, result.Stdout)), 15); tail != "" {
		msg += ". The last lines it printed:\n" + tail
	}
	return msg
}

// bootstrapFailedError explains a failed bootstrap and what is left to do
// about the client it had registered.
func bootstrapFailedError(target, nodeName string, result remote.CommandResult, cleanup bootstrapCleanup, windows bool) error {
	prog := progname.Get()
	target = remote.SanitizeLine(target)
	name := remote.QuoteArg(nodeName)
	var msg string
	switch {
	case result.Reason != "":
		msg = fmt.Sprintf("bootstrap couldn't run on %s: %s", target, result.Error)
		if result.Hint != "" {
			msg += "\n\n" + result.Hint
		}
		msg += fmt.Sprintf("\n\nNothing was installed on %s.", target)
	case cleanup == clientUnknown:
		msg = fmt.Sprintf("we lost the connection to %s while the bootstrap script was running: %s", target, scriptFailure(result))
	default:
		msg = fmt.Sprintf("bootstrap failed on %s: the script that installs and runs Cinc Client didn't finish; %s", target, scriptFailure(result))
	}
	switch cleanup {
	case clientRemoved:
		msg += "\n\nWe removed the client we'd registered for it on your Cinc Server, so once that's fixed you can run the same command again."
	case clientNotRemoved:
		msg += fmt.Sprintf(`

We'd registered a client named %q for it on your Cinc Server, and couldn't remove it again. A retry fails while it exists, so delete it first:
  %s client delete %s`, nodeName, prog, name)
	case clientInUse:
		msg += fmt.Sprintf(`

The node is registered: %q is on your Cinc Server, and Cinc Client is installed on the host. Only its first run failed, so fix what it reported and run it again there:
  %s
To start over instead, delete the node and its client, then bootstrap again:
  %s node delete %s
  %s client delete %s`, nodeName, firstRunCommand(windows), prog, name, prog, name)
	case clientUnknown:
		msg += fmt.Sprintf(`

The script may still be running there, so we left the client we'd registered for it, %q, on your Cinc Server. Give it a few minutes, then see if the node turned up:
  %s node show %s
If it didn't, delete the client before you bootstrap again:
  %s client delete %s`, nodeName, prog, name, prog, name)
	}
	return errors.New(remote.SanitizeText(msg))
}

// lastLines returns the last n non-empty lines of text, indented.
func lastLines(text string, n int) string {
	var lines []string
	for line := range strings.SplitSeq(strings.TrimRight(text, "\n"), "\n") {
		if strings.TrimSpace(line) != "" {
			lines = append(lines, "  "+line)
		}
	}
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}

// gatherCSVArgs flattens args that may each be a single entry or a
// comma-separated list of entries into one ordered slice.
func gatherCSVArgs(args []string) []string {
	var out []string
	for _, arg := range args {
		out = append(out, splitCSV(arg)...)
	}
	return out
}

// splitCSV splits a comma-separated list, trimming each entry and dropping
// empty ones. It returns nil for an empty string.
func splitCSV(s string) []string {
	if s == "" {
		return nil
	}
	parts := strings.Split(s, ",")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

func argAt(args []string, i int) string {
	if i >= len(args) {
		return ""
	}
	return args[i]
}
