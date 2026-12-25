package cmd

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/cinc-project/cinc-cli/cli/components"
	"github.com/cinc-project/cinc-cli/cli/printer"
	"github.com/cinc-project/cinc-cli/cli/progname"
	"github.com/cinc-project/cinc-cli/cli/remote"
)

// newWinRMRunner makes the runner for Windows hosts. Tests replace it.
var newWinRMRunner = func(opts remote.WinRMOptions) remote.Runner { return remote.WinRMRunner{Options: opts} }

type nodeRunFlags struct {
	nodeSSHFlags
	winRMFlags
	protocol string
	whyRun   bool
}

// winRMFlags are the flags for logging in to Windows hosts.
type winRMFlags struct {
	winrm       remote.WinRMOptions
	winrmCAFile string
}

func addWinRMFlags(cmd *cobra.Command, flags *winRMFlags) {
	cmd.Flags().StringVar(&flags.winrm.User, "winrm-user", "", `WinRM user, such as Administrator or DOMAIN\user`)
	cmd.Flags().StringVar(&flags.winrm.Password, "winrm-password", "", "WinRM password (default: $CINC_WINRM_PASSWORD, or we ask)")
	cmd.Flags().IntVar(&flags.winrm.Port, "winrm-port", 0, "WinRM port (default 5985, or 5986 with --winrm-ssl)")
	cmd.Flags().BoolVar(&flags.winrm.TLS, "winrm-ssl", false, "connect to WinRM over HTTPS, and check the host's certificate")
	cmd.Flags().StringVar(&flags.winrmCAFile, "winrm-ca-file", "", "PEM file of the CA to trust with --winrm-ssl (default: the CAs this system trusts)")
	cmd.Flags().BoolVar(&flags.winrm.SkipVerify, "no-winrm-cert-verify", false, "accept any certificate with --winrm-ssl")
}

// checkProtocol checks --protocol and the WinRM flags.
func checkProtocol(cmd *cobra.Command, protocol string, flags *winRMFlags) error {
	switch protocol {
	case "auto", "ssh", "winrm":
	default:
		return fmt.Errorf("--protocol has to be auto, ssh or winrm, not %q", protocol)
	}
	if !flags.winrm.TLS {
		for _, name := range []string{"winrm-ca-file", "no-winrm-cert-verify"} {
			if cmd.Flags().Changed(name) {
				return fmt.Errorf("--%s is about the host's certificate, and there's only one with --winrm-ssl. Add that, or leave --%s out.", name, name)
			}
		}
	}
	if flags.winrmCAFile != "" {
		pem, err := os.ReadFile(flags.winrmCAFile)
		if err != nil {
			return fmt.Errorf("we couldn't read the --winrm-ca-file: %w", err)
		}
		flags.winrm.CACert = pem
	}
	return nil
}

// winRMLogin makes sure there's a user and password for WinRM, asking for
// what's missing if there's a terminal.
func winRMLogin(cmd *cobra.Command, reader *bufio.Reader, flags *winRMFlags) (err error) {
	o := &flags.winrm
	if o.User == "" && stdinIsTTY() {
		if o.User, err = components.PromptWithDefault(reader, cmd.ErrOrStderr(), "WinRM user", ""); err != nil {
			return err
		}
	}
	if o.Password == "" {
		o.Password = os.Getenv("CINC_WINRM_PASSWORD")
	}
	if o.Password == "" && o.User != "" && stdinIsTTY() {
		if o.Password, err = components.PromptPassword(cmd.InOrStdin(), cmd.ErrOrStderr(), "WinRM password for "+o.User); err != nil {
			return err
		}
	}
	return remote.CheckWinRMOptions(*o)
}

func newNodeRunCmd() *cobra.Command {
	var flags nodeRunFlags
	cmd := &cobra.Command{
		Use:   "run <node|search-query>...",
		Short: "Run Cinc Client on nodes now",
		Long: `Run Cinc Client on nodes now, instead of waiting for their next scheduled run.

Name the nodes, or give one search query, such as role:web. Each line a node
prints is shown as it arrives, with the host name in front.

We connect to Windows nodes over WinRM and to all others over SSH, going by the
platform each node last reported. To use one of them for every node, pass
--protocol. With --skip-search we don't know the platform, so we use SSH unless
you pass --protocol winrm.

Over SSH, the user has to be root or able to run sudo without a password. Over
WinRM, it has to be an administrator. We ask for the WinRM password, or take it
from the CINC_WINRM_PASSWORD environment variable.

WinRM messages are always encrypted, but only --winrm-ssl checks who the host is
before logging in. Without it, an impostor can use the login to try to guess the
password, so on a network you don't trust, use --winrm-ssl.`,
		Example: `Run Cinc Client on one node.
cinc node run web01 --ssh-user ubuntu

Run it on every node in a policy group, 20 at a time.
cinc node run policy_group:prod --ssh-user ubuntu --concurrency 20

See what a run would change on a Windows node, without changing anything.
cinc node run win01 --winrm-user Administrator --why-run`,
		Args: cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			format, err := resolveFormat(cmd)
			if err != nil {
				return err
			}
			if err := checkNodeRunFlags(cmd, args, &flags); err != nil {
				return err
			}
			targets, unreachable, err := nodeRunTargets(cmd, args, flags)
			if err != nil {
				return err
			}
			if err := nodeRunLogins(cmd, targets, &flags); err != nil {
				return err
			}
			runner := &nodeRunRunner{ssh: nodeRemoteRunner, winrm: newWinRMRunner(flags.winrm), flags: flags}
			if format != printer.FormatJSON {
				out := &lockedWriter{w: cmd.OutOrStdout()}
				runner.onOutput = func(host, line string) { fmt.Fprintf(out, "%s\t%s\n", remote.SanitizeLine(host), line) }
			}
			results := remote.RunMany(cmd.Context(), runner, targets, "", remoteOptions(flags.nodeSSHFlags), flags.concurrency, flags.exitOnError)
			if format == printer.FormatJSON {
				if err := printer.New(cmd.OutOrStdout(), format).Value(results); err != nil {
					return err
				}
			}
			if err := remoteFailureError("node run", results, format == printer.FormatJSON, unreachable, flags.attribute); err != nil {
				return err
			}
			if format != printer.FormatJSON {
				fmt.Fprintf(cmd.ErrOrStderr(), "Cinc Client finished on %s\n", hostCount(len(results)))
			}
			return nil
		},
	}
	addNodeSSHFlags(cmd, &flags.nodeSSHFlags)
	cmd.Flags().StringVar(&flags.protocol, "protocol", "auto", "how to connect: ssh, winrm, or auto to go by each node's platform")
	cmd.Flags().BoolVar(&flags.whyRun, "why-run", false, "show what Cinc Client would change, without changing anything")
	addWinRMFlags(cmd, &flags.winRMFlags)
	cmd.Flags().BoolVar(&flags.skipSearch, "skip-search", false, "treat the arguments as host names to connect to, not as nodes on the Cinc Server")
	cmd.Flags().StringVar(&flags.attribute, "attribute", "fqdn", "node attribute used as the host to connect to")
	cmd.Flags().IntVar(&flags.concurrency, "concurrency", 10, "how many nodes to run on at the same time")
	cmd.Flags().BoolVar(&flags.exitOnError, "exit-on-error", false, "stop starting runs on more nodes after the first failure")
	return cmd
}

// checkNodeRunFlags checks what can be checked before the search.
func checkNodeRunFlags(cmd *cobra.Command, args []string, flags *nodeRunFlags) error {
	if len(args) == 0 {
		return fmt.Errorf("node run needs the nodes to run Cinc Client on: their names, or a search query. For example:\n  %[1]s node run web01 --ssh-user ubuntu\n  %[1]s node run role:web --ssh-user ubuntu", progname.Get())
	}
	return checkProtocol(cmd, flags.protocol, &flags.winRMFlags)
}

// nodeRunTargets finds the hosts to run on. Unlike the search in node ssh, a
// word is the exact name of a node, as it is in the other node commands: this
// changes nodes, so web1 mustn't also mean web10.
func nodeRunTargets(cmd *cobra.Command, args []string, flags nodeRunFlags) (targets []remote.Target, unreachable []string, err error) {
	if flags.skipSearch {
		for _, arg := range args {
			for _, host := range strings.Fields(arg) {
				targets = append(targets, remote.Target{Host: host, Windows: flags.protocol == "winrm"})
			}
		}
		if len(targets) == 0 {
			return nil, nil, errors.New("--skip-search needs at least one host name to connect to")
		}
		return targets, nil, nil
	}
	query, names := args[0], []string(nil)
	if !strings.Contains(query, ":") || len(args) > 1 {
		names = slices.Compact(slices.Sorted(slices.Values(args)))
		terms := make([]string, 0, len(names))
		for _, name := range names {
			if strings.ContainsAny(name, ": \t") {
				return nil, nil, fmt.Errorf("%q isn't a node name. Give either one search query, in quotes if it has spaces, or any number of node names.", name)
			}
			terms = append(terms, "name:"+name)
		}
		query = strings.Join(terms, " OR ")
	}
	targets, unreachable, err = searchTargets(cmd, query, query, flags.attribute, "platform")
	if err != nil {
		return nil, nil, err
	}
	var missing []string
	for _, name := range names {
		found := strings.ContainsAny(name, "*?") || slices.Contains(unreachable, name) ||
			slices.ContainsFunc(targets, func(t remote.Target) bool { return t.Node == name })
		if !found {
			missing = append(missing, name)
		}
	}
	if len(missing) > 0 {
		return nil, nil, fmt.Errorf("there's no node named %s on your Cinc Server, so we haven't run Cinc Client anywhere. See the ones there are with `%s node list`. A node that was just created can take a few seconds to show up in a search.",
			remote.JoinWords(missing), progname.Get())
	}
	return targets, unreachable, nil
}

func (f nodeRunFlags) usesWinRM(t remote.Target) bool {
	return f.protocol == "winrm" || (f.protocol == "auto" && t.Windows)
}

// nodeRunLogins makes sure there's a way to log in with each protocol that
// targets need, asking for what's missing if there's a terminal.
func nodeRunLogins(cmd *cobra.Command, targets []remote.Target, flags *nodeRunFlags) error {
	reader := bufio.NewReader(cmd.InOrStdin())
	if slices.ContainsFunc(targets, func(t remote.Target) bool { return !flags.usesWinRM(t) }) {
		if flags.user == "" && stdinIsTTY() {
			var err error
			if flags.user, err = components.PromptWithDefault(reader, cmd.ErrOrStderr(), "SSH user", ""); err != nil {
				return err
			}
		}
		if err := remote.CheckOptions(remoteOptions(flags.nodeSSHFlags)); err != nil {
			return err
		}
	}
	if slices.ContainsFunc(targets, flags.usesWinRM) {
		// A node says for itself that it runs Windows, and one that isn't to be
		// trusted could say so to be sent a login. So it takes the user's word,
		// not just an answer to a question.
		if flags.protocol == "auto" && flags.winrm.User == "" {
			var hosts []string
			for _, t := range targets {
				if t.Windows {
					hosts = append(hosts, remote.SanitizeLine(t.Host))
				}
			}
			return fmt.Errorf("these hosts report that they run Windows, so we'd log in to them over WinRM: %s. If that's right, pass --winrm-user. To use SSH for every node, pass --protocol ssh. We haven't run Cinc Client anywhere.", strings.Join(hosts, ", "))
		}
		if err := winRMLogin(cmd, reader, &flags.winRMFlags); err != nil {
			return err
		}
	}
	return nil
}

// nodeRunRunner runs Cinc Client on each target, over the protocol and with
// the command that suit it.
type nodeRunRunner struct {
	ssh, winrm remote.Runner
	flags      nodeRunFlags
	// onOutput, when set, gets each line a host prints.
	onOutput func(host, line string)
}

func (r *nodeRunRunner) Run(ctx context.Context, target remote.Target, _ string, opts remote.SSHOptions) remote.CommandResult {
	if r.onOutput != nil {
		opts.OnOutput = func(line string) { r.onOutput(target.Host, line) }
	}
	runner := r.ssh
	if r.flags.usesWinRM(target) {
		runner = r.winrm
		target.Windows = true
	}
	return runner.Run(ctx, target, remote.CincClientCommand(target.Windows, r.flags.whyRun), opts)
}
