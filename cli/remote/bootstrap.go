package remote

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/cinc-project/cinc-cli/cli/progname"
	"github.com/cinc-project/cinc-cli/cli/rubylit"
)

const DefaultBootstrapURL = "https://omnitruck.cinc.sh/install.sh"

// BootstrapOptions describes the remote Cinc Client bootstrap script.
type BootstrapOptions struct {
	// Windows makes BootstrapCommand return PowerShell, for
	// WindowsBootstrapStdin and WindowsBootstrapExec. It doesn't hold the key,
	// and Sudo is ignored.
	Windows          bool
	NodeName         string
	ServerURL        string
	ClientKeyPEM     string
	RunList          []string
	Environment      string
	PolicyName       string
	PolicyGroup      string
	Sudo             bool
	BootstrapURL     string
	BootstrapVersion string
	// TrustedCerts are the CA certificates the CLI trusts for the server,
	// installed in the node's trusted_certs directory so cinc-client trusts
	// the same server.
	TrustedCerts []TrustedCert
	// SSLVerifyMode is the profile's ssl_verify_mode, written to client.rb
	// when set: :verify_peer or :verify_none.
	SSLVerifyMode string
	// Interval, when set, is how often a systemd timer, or on Windows a
	// scheduled task, runs Cinc Client after the first run.
	Interval time.Duration
}

// TrustedCert is one CA certificate file to install on the node.
type TrustedCert struct {
	// Name is the file name, such as ca.pem.
	Name string
	PEM  string
}

// nodeTrustedCertsDir is where bootstrap installs TrustedCerts, beside the
// client.rb and client.pem it writes, as knife does with
// /etc/chef/trusted_certs.
const nodeTrustedCertsDir = "/etc/cinc/trusted_certs"

// ValidateBootstrapOptions checks the values the bootstrap script embeds,
// apart from the client key. The command calls it before registering a
// client on the server, so a value the script would refuse doesn't leave a
// client behind.
func ValidateBootstrapOptions(opts BootstrapOptions) error {
	if opts.NodeName == "" {
		return fmt.Errorf("bootstrap needs a node name, the name the Cinc Server will know this machine by. Pass one with --node-name, such as --node-name web01.")
	}
	if opts.ServerURL == "" {
		return fmt.Errorf("bootstrap needs your Cinc Server's URL to write into the node's client.rb, and your profile doesn't set one. Set cinc_server_url in your profile, or run `%s config create`.", progname.Get())
	}
	// rubylit.Quote keeps these out of Ruby's reach, but the client.rb it builds
	// is delivered inside a shell heredoc one layer down. A newline can close
	// that heredoc early and turn the remainder into commands run through
	// sudo on the target, so reject it here rather than try to escape it.
	for _, field := range []struct{ name, value, fix string }{
		{"node name", opts.NodeName, "Pass a single-line name with --node-name."},
		{"server URL", opts.ServerURL, "Fix cinc_server_url in your profile."},
	} {
		if strings.ContainsAny(field.value, "\n\r") {
			return fmt.Errorf("the %s %q contains a line break (a newline), which bootstrap can't allow: the rest of the value would run as shell commands on the target. %s", field.name, field.value, field.fix)
		}
	}
	switch opts.SSLVerifyMode {
	case "", ":verify_peer", ":verify_none":
	default:
		return fmt.Errorf("ssl_verify_mode is %q, but bootstrap can only pass :verify_peer or :verify_none on to the node. Fix ssl_verify_mode in your profile.", opts.SSLVerifyMode)
	}
	if opts.Interval != 0 && opts.Interval < time.Minute {
		return fmt.Errorf("--interval %s is too short: Cinc Client can run once a minute at most. Every half hour is usual: --interval 30m.", opts.Interval)
	}
	for _, cert := range opts.TrustedCerts {
		if cert.Name == "" || cert.Name == "." || cert.Name == ".." || strings.ContainsAny(cert.Name, "/\\\n\r") {
			return fmt.Errorf("bootstrap can't copy the trusted certificate %q to the node, because that isn't a plain file name. Rename the file in your trusted_certs_dir.", cert.Name)
		}
	}
	if opts.Windows {
		return validateWindowsBootstrap(opts)
	}
	return nil
}

// BootstrapExec is the command bootstrap asks sshd to run. The script from
// BootstrapCommand goes to its stdin (SSHOptions.Stdin), never into the
// command itself: sshd runs the command as `$SHELL -c <command>`, so its
// text is a process argument any local user on the target can read for the
// whole install and first cinc-client run, and the script holds the node's
// private key.
//
// It saves stdin to a file only the login user can read, runs that file with
// sh, and removes it on exit, keeping the script's exit status. A signal goes
// to the script as well, which ends it, and then to the trap: without one, the
// shell would die without removing the file. Running a
// file rather than `sh -s` leaves stdin at EOF for the script's own
// commands, so none of them can swallow the rest of the script. The command
// is single-quoted for the login shell and uses no syntax of its own, so it
// works the same whether that shell is sh, bash, zsh, fish or csh.
const BootstrapExec = `sh -c 'umask 077; as=; ` + runStdin + `'`

// runStdin is the part of BootstrapExec and ServerExec that saves stdin to a file
// and runs it, with $as in front.
//
// sshd signals the whole process group, but it can't signal what runs as root
// through sudo, so on a signal this does that, with sudo. The script runs in the
// background because a shell sees to a signal only when nothing is running in the
// foreground.
const runStdin = `f=$(mktemp) || exit 1; trap "rm -f \"$f\"" EXIT; ` +
	`stop() { trap "" HUP INT TERM; g=$(ps -o pgid= -p $$ 2>/dev/null || cut -d" " -f5 /proc/$$/stat); ` +
	`sudo -n kill -s TERM -- -$((g)) >/dev/null 2>&1; wait; exit 143; }; ` +
	`trap stop HUP INT TERM; cat >"$f" && { $as sh "$f" </dev/null & wait $!; }`

// stepMarker starts the lines the bootstrap script prints to say what it is
// about to do.
const stepMarker = "cinc-bootstrap: "

// BootstrapStep returns the step a line of the script's output announces, or
// false for any other output.
func BootstrapStep(line string) (step string, ok bool) {
	return strings.CutPrefix(line, stepMarker)
}

func announce(step string) string { return "echo " + shellQuote(stepMarker+step) }

// BootstrapCommand builds the shell script run on the target. It holds the
// node's private key: send it as the stdin of BootstrapExec, never as the
// command.
func BootstrapCommand(opts BootstrapOptions) (string, error) {
	if err := ValidateBootstrapOptions(opts); err != nil {
		return "", err
	}
	if opts.ClientKeyPEM == "" {
		return "", fmt.Errorf("bootstrap needs the new client's private key to install on the node, and none was given.")
	}
	if opts.BootstrapURL == "" {
		opts.BootstrapURL = DefaultBootstrapURL
		if opts.Windows {
			opts.BootstrapURL = DefaultWindowsBootstrapURL
		}
	}
	if opts.Environment == "" {
		opts.Environment = "_default"
	}
	firstBoot, err := firstBootJSON(opts)
	if err != nil {
		return "", err
	}
	if opts.Windows {
		return windowsBootstrapScript(opts, string(firstBoot)), nil
	}
	clientRB := clientRB(opts, "/etc/cinc/client.pem", nodeTrustedCertsDir)
	prefix := ""
	if opts.Sudo {
		prefix = "sudo "
	}
	installArgs := ""
	if opts.BootstrapVersion != "" {
		installArgs = " -v " + shellQuote(opts.BootstrapVersion)
	}
	writeKey, err := writeFileCommand(prefix, "/etc/cinc/client.pem", opts.ClientKeyPEM)
	if err != nil {
		return "", err
	}
	writeClientRB, err := writeFileCommand(prefix, "/etc/cinc/client.rb", clientRB)
	if err != nil {
		return "", err
	}
	writeFirstBoot, err := writeFileCommand(prefix, "/etc/cinc/first-boot.json", string(firstBoot))
	if err != nil {
		return "", err
	}
	commands := []string{"set -e"}
	if opts.Interval != 0 {
		commands = append(commands, needsSystemd)
	}
	commands = append(commands,
		// The installer is downloaded to a file and then run, rather than
		// piped into a shell. A pipeline reports only the exit status of its
		// last command, so `curl ... | bash` hides a failed download from
		// `set -e`: the script would carry on and run a cinc-client that was
		// never installed. curl -f turns an HTTP error into a failure instead
		// of saving the error page as the "installer".
		//
		// Trust assumption is unchanged: the target executes whatever
		// opts.BootstrapURL serves (HTTPS omnitruck by default), so it trusts
		// that host and its TLS chain, as with any Chef/Cinc bootstrap.
		`CINC_INSTALLER="$(mktemp)"`,
		`trap 'rm -f "$CINC_INSTALLER"' EXIT`,
		announce("Downloading the Cinc Client installer"),
		"curl -fsSL "+shellQuote(opts.BootstrapURL)+` -o "$CINC_INSTALLER"`,
		announce("Installing Cinc Client"),
		prefix+`bash "$CINC_INSTALLER"`+installArgs,
		announce("Configuring Cinc Client"),
		prefix+"mkdir -p /etc/cinc",
		// Create the private key 0600 *before* writing, so it is never
		// world-readable on the target (tee would otherwise create it with the
		// remote umask, typically 0644, until the chmod ran).
		prefix+"install -m 0600 /dev/null /etc/cinc/client.pem",
		writeKey,
		prefix+"chmod 0600 /etc/cinc/client.pem",
		writeClientRB,
		writeFirstBoot,
	)
	if len(opts.TrustedCerts) > 0 {
		commands = append(commands, prefix+"mkdir -p "+nodeTrustedCertsDir)
		for _, cert := range opts.TrustedCerts {
			write, err := writeFileCommand(prefix, nodeTrustedCertsDir+"/"+cert.Name, cert.PEM)
			if err != nil {
				return "", err
			}
			commands = append(commands, write)
		}
	}
	commands = append(commands,
		announce("Running Cinc Client for the first time"),
		prefix+"cinc-client -j /etc/cinc/first-boot.json",
	)
	if opts.Interval != 0 {
		schedule, err := scheduleCommands(prefix, opts.Interval)
		if err != nil {
			return "", err
		}
		commands = append(commands, announce("Scheduling Cinc Client"))
		commands = append(commands, schedule...)
	}
	return strings.Join(commands, "\n"), nil
}

func firstBootJSON(opts BootstrapOptions) ([]byte, error) {
	doc := map[string]any{}
	// A Policyfile-managed node and a run-list/environment-managed node are two
	// mutually exclusive management modes — cinc-client/chef-client aborts the
	// first run if policy_name/policy_group are set alongside chef_environment.
	// The --environment flag defaults to "_default", so emit chef_environment
	// only when the node isn't policy-managed.
	policyManaged := opts.PolicyName != "" || opts.PolicyGroup != ""
	if len(opts.RunList) > 0 {
		doc["run_list"] = opts.RunList
	}
	if opts.Environment != "" && !policyManaged {
		doc["chef_environment"] = opts.Environment
	}
	if opts.PolicyName != "" {
		doc["policy_name"] = opts.PolicyName
	}
	if opts.PolicyGroup != "" {
		doc["policy_group"] = opts.PolicyGroup
	}
	return json.MarshalIndent(doc, "", "  ")
}

func clientRB(opts BootstrapOptions, keyPath, trustedCertsDir string) string {
	// Cinc Client signs its requests with SHA-1 (protocol 1.1) unless told
	// otherwise. 1.3 is SHA-256. Every server that got this far supports it:
	// cinc signs its own requests with 1.3, the one registering this node
	// included.
	rb := fmt.Sprintf("chef_server_url %s\nnode_name %s\nclient_key %s\nauthentication_protocol_version '1.3'\n",
		rubylit.Quote(opts.ServerURL), rubylit.Quote(opts.NodeName), rubylit.Quote(keyPath))
	if len(opts.TrustedCerts) > 0 {
		rb += "trusted_certs_dir " + rubylit.Quote(trustedCertsDir) + "\n"
	}
	// ValidateBootstrapOptions allows only these two symbols, so the value
	// is written as a Ruby symbol as is.
	switch opts.SSLVerifyMode {
	case ":verify_peer":
		rb += "ssl_verify_mode :verify_peer\n"
	case ":verify_none":
		rb += "ssl_verify_mode :verify_none\n"
	}
	return rb
}

// heredocDelimiter terminates every file the bootstrap script writes. A line
// in the body equal to it would close the heredoc early and leave the rest of
// the body to be executed as shell, so writeFileCommand refuses that content
// outright. Callers validate their own inputs; this is the backstop that
// makes the heredoc safe regardless.
const heredocDelimiter = "CINC_EOF"

func writeFileCommand(prefix, path, content string) (string, error) {
	for line := range strings.SplitSeq(content, "\n") {
		if strings.TrimRight(line, "\r") == heredocDelimiter {
			return "", fmt.Errorf("refusing to write %s: its content contains a %s line, which would end the heredoc early", path, heredocDelimiter)
		}
	}
	return "cat <<'" + heredocDelimiter + "' | " + prefix + "tee " + shellQuote(path) + " >/dev/null\n" + content + "\n" + heredocDelimiter, nil
}

func shellQuote(s string) string {
	if s == "" {
		return "''"
	}
	return "'" + strings.ReplaceAll(s, "'", "'\"'\"'") + "'"
}
