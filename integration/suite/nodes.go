package suite

import (
	"bytes"
	"cmp"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	cinc "github.com/cinc-project/cinc-api"
)

var nodeFamily = family{cases: []testCase{
	{"nodes/lifecycle", []string{"node create", "node show", "node list", "node edit", "node delete"}, testNodeLifecycle},
	{"nodes/create-with-policy", []string{"node create"}, testNodeCreateWithPolicy},
	{"nodes/create-from-file", []string{"node create"}, testNodeCreateFromFile},
	{"nodes/file-name-mismatch", []string{"node create", "node edit"}, testNodeFileNameMismatch},
	{"nodes/not-found", []string{"node show", "node delete", "node run-list list", "node tag list"}, testNodeNotFound},
	{"nodes/edit-missing", []string{"node edit"}, testNodeEditMissing},
	{"nodes/already-exists", []string{"node create"}, testNodeAlreadyExists},
	{"nodes/run-list", []string{"node run-list set", "node run-list add", "node run-list remove", "node run-list list"}, testNodeRunList},
	{"nodes/run-list-invalid", []string{"node run-list set", "node run-list add", "node create"}, testNodeRunListInvalid},
	{"nodes/tags", []string{"node tag add", "node tag list", "node tag remove", "node tag set"}, testNodeTags},
	{"nodes/status", []string{"node status"}, testNodeStatus},
	{"nodes/environment-set", []string{"node environment-set"}, testNodeEnvironmentSet},
	{"nodes/policy-set", []string{"node policy-set"}, testNodePolicySet},
	{"nodes/format-json", []string{"node create", "node edit", "node environment-set", "node policy-set", "node delete"}, testNodeFormatJSON},
	{"nodes/ssh-skip-search", []string{"node ssh"}, testNodeSSHSkipSearch},
	{"nodes/ssh-search", []string{"node ssh"}, testNodeSSHSearch},
	{"nodes/run", []string{"node run"}, testNodeRun},
	{"nodes/ssh-search-merged-attribute", []string{"node ssh"}, testNodeSSHSearchMergedAttribute},
	{"nodes/ssh-search-missing-attribute", []string{"node ssh"}, testNodeSSHSearchMissingAttribute},
	{"nodes/bootstrap", []string{"node bootstrap"}, testNodeBootstrap},
	{"nodes/bootstrap-host-not-ready", []string{"node bootstrap"}, testNodeBootstrapHostNotReady},
	{"nodes/bootstrap-retry", []string{"node bootstrap"}, testNodeBootstrapRetry},
	{"nodes/bootstrap-interrupt", []string{"node bootstrap"}, testNodeBootstrapInterrupt},
	{"nodes/bootstrap-trust-host", []string{"node bootstrap"}, testNodeBootstrapTrustHost},
	{"nodes/bootstrap-progress", []string{"node bootstrap"}, testNodeBootstrapProgress},
	{"nodes/bootstrap-winrm", []string{"node bootstrap", "node run"}, testNodeBootstrapWinRM},
	{"nodes/bootstrap-policy", []string{"node bootstrap"}, testNodeBootstrapPolicy},
}}

// createNode creates a node with the given extra flags and registers its
// cleanup.
func createNode(c *cli, name string, flags ...string) {
	c.t.Helper()
	c.run(append([]string{"node", "create", name}, flags...)...)
	c.cleanup("node", "delete", name)
}

// createEnvironment creates an environment and registers its cleanup.
func createEnvironment(c *cli, name string) {
	c.t.Helper()
	c.run("environment", "create", name)
	c.cleanup("environment", "delete", name)
}

func showNode(c *cli, name string) cinc.Node {
	c.t.Helper()
	var n cinc.Node
	c.json(&n, "node", "show", name)
	return n
}

func testNodeLifecycle(t *testing.T, _ Target, c *cli) {
	name := uniqueName(t, "node")
	out := c.run("node", "create", name, "--environment", "_default", "--run-list", "recipe[base],recipe[app]")
	c.cleanup("node", "delete", name)
	wantEqual(t, "create output", out, fmt.Sprintf("Created node %q\n", name))

	n := showNode(c, name)
	wantEqual(t, "name", n.Name, name)
	wantEqual(t, "environment", n.Environment, "_default")
	wantSlice(t, "run list", n.RunList, []string{"recipe[base]", "recipe[app]"})

	human := c.run("node", "show", name)
	if first, _, _ := strings.Cut(human, "\n"); first != name {
		t.Errorf("node show first line = %q, want the node name:\n%s", first, human)
	}
	for _, want := range []string{"Run List", "Environment", "_default", "recipe[base]"} {
		if !strings.Contains(human, want) {
			t.Errorf("node show missing %q:\n%s", want, human)
		}
	}

	if list := strings.Fields(c.run("node", "list")); !slices.Contains(list, name) {
		t.Errorf("node list does not include %s: %v", name, list)
	}
	var names []string
	c.json(&names, "node", "list")
	if !slices.Contains(names, name) {
		t.Errorf("node list --format json does not include %s: %v", name, names)
	}

	env := uniqueName(t, "env")
	createEnvironment(c, env)
	file := writeJSON(t, cinc.Node{Name: name, Environment: env, RunList: []string{"role[web]"}})
	wantEqual(t, "edit output", c.run("node", "edit", name, "--file", file), fmt.Sprintf("Updated node %q\n", name))
	n = showNode(c, name)
	wantEqual(t, "environment after edit", n.Environment, env)
	wantSlice(t, "run list after edit", n.RunList, []string{"role[web]"})

	wantEqual(t, "delete output", c.run("node", "delete", name), fmt.Sprintf("Deleted node %q\n", name))
	wantNotFound(t, c.fail("node", "show", name))
	if list := strings.Fields(c.run("node", "list")); slices.Contains(list, name) {
		t.Errorf("node list still includes deleted %s", name)
	}
}

func testNodeCreateWithPolicy(t *testing.T, _ Target, c *cli) {
	name := uniqueName(t, "node")
	createNode(c, name, "--policy-group", "prod", "--policy-name", "appserver")
	n := showNode(c, name)
	wantEqual(t, "policy_name", n.PolicyName, "appserver")
	wantEqual(t, "policy_group", n.PolicyGroup, "prod")
}

// testNodeCreateFromFile creates a node from a full JSON document, including
// attributes the flags cannot set, and checks the server kept them.
// testNodeFileNameMismatch checks that a --file naming another node is
// refused, so `node edit web --file db.json` can't write db over web. A file
// with no name is accepted under the argument's name.
func testNodeFileNameMismatch(t *testing.T, _ Target, c *cli) {
	name := uniqueName(t, "node")
	other := uniqueName(t, "node")
	c.cleanup("node", "delete", other)
	c.cleanup("node", "delete", name)
	file := writeJSON(t, cinc.Node{Name: other, RunList: []string{"recipe[other]"}})

	wantFileNameRefused(t, c.fail("node", "create", name, "--file", file), other, name)
	wantNotFound(t, c.fail("node", "show", name))
	wantNotFound(t, c.fail("node", "show", other))

	c.run("node", "create", name, "--file", writeJSON(t, map[string]any{"run_list": []string{"recipe[base]"}}))
	wantFileNameRefused(t, c.fail("node", "edit", name, "--file", file), other, name)
	wantSlice(t, "run list after a refused edit", showNode(c, name).RunList, []string{"recipe[base]"})
}

func testNodeCreateFromFile(t *testing.T, _ Target, c *cli) {
	name := uniqueName(t, "node")
	file := writeJSON(t, map[string]any{
		"name":             name,
		"chef_environment": "_default",
		"run_list":         []string{"recipe[base]"},
		"normal":           map[string]any{"app": map[string]any{"port": 8080}},
		"default":          map[string]any{"tz": "UTC"},
	})
	c.run("node", "create", name, "--file", file)
	c.cleanup("node", "delete", name)

	var n map[string]any
	c.json(&n, "node", "show", name)
	normal, _ := n["normal"].(map[string]any)
	app, _ := normal["app"].(map[string]any)
	if app["port"] != float64(8080) {
		t.Errorf("normal.app.port = %v, want 8080 (node: %v)", app["port"], n)
	}
	def, _ := n["default"].(map[string]any)
	if def["tz"] != "UTC" {
		t.Errorf("default.tz = %v, want UTC (node: %v)", def["tz"], n)
	}
}

func testNodeNotFound(t *testing.T, _ Target, c *cli) {
	ghost := uniqueName(t, "ghost")
	wantNotFound(t, c.fail("node", "show", ghost))
	wantNotFound(t, c.fail("node", "delete", ghost))
	wantNotFound(t, c.fail("node", "run-list", "list", ghost))
	wantNotFound(t, c.fail("node", "tag", "list", ghost))
}

// testNodeEditMissing checks that editing a node that does not exist fails
// and does not create it.
func testNodeEditMissing(t *testing.T, _ Target, c *cli) {
	ghost := uniqueName(t, "ghost")
	c.cleanup("node", "delete", ghost)
	file := writeJSON(t, cinc.Node{Name: ghost, Environment: "_default"})
	wantNotFound(t, c.fail("node", "edit", ghost, "--file", file))
	wantNotFound(t, c.fail("node", "show", ghost))
}

func testNodeAlreadyExists(t *testing.T, _ Target, c *cli) {
	name := uniqueName(t, "node")
	createNode(c, name)
	r := c.fail("node", "create", name)
	if !strings.Contains(strings.ToLower(r.stderr), "already exists") {
		t.Errorf("creating an existing node should say it already exists: %s", r)
	}
}

func testNodeRunList(t *testing.T, _ Target, c *cli) {
	name := uniqueName(t, "node")
	createNode(c, name)

	c.run("node", "run-list", "set", name, "recipe[base],role[web]")
	wantSlice(t, "after set", showNode(c, name).RunList, []string{"recipe[base]", "role[web]"})

	c.run("node", "run-list", "add", name, "recipe[ntp]")
	wantSlice(t, "after add", showNode(c, name).RunList, []string{"recipe[base]", "role[web]", "recipe[ntp]"})

	out := c.run("node", "run-list", "remove", name, "role[web]")
	if !strings.Contains(out, "recipe[base]") || strings.Contains(out, "role[web]") {
		t.Errorf("remove output = %q, want role[web] gone", out)
	}
	wantSlice(t, "after remove", showNode(c, name).RunList, []string{"recipe[base]", "recipe[ntp]"})

	listed := c.run("node", "run-list", "list", name)
	if !strings.Contains(listed, "recipe[base]") || !strings.Contains(listed, "recipe[ntp]") {
		t.Errorf("run-list list = %q, want both remaining entries", listed)
	}
	var entries []string
	c.json(&entries, "node", "run-list", "list", name)
	wantSlice(t, "run-list list --format json", entries, []string{"recipe[base]", "recipe[ntp]"})
}

// testNodeRunListInvalid checks that a malformed run-list entry is refused
// with a message naming it, and that nothing changes on the server.
func testNodeRunListInvalid(t *testing.T, _ Target, c *cli) {
	name := uniqueName(t, "node")
	createNode(c, name)
	c.run("node", "run-list", "set", name, "recipe[base]")

	for _, verb := range []string{"add", "set"} {
		wantStderr(t, c.fail("node", "run-list", verb, name, "role[web"), `"role[web"`)
		wantSlice(t, "run list after an invalid "+verb, showNode(c, name).RunList, []string{"recipe[base]"})
	}

	ghost := uniqueName(t, "node")
	wantStderr(t, c.fail("node", "create", ghost, "--run-list", "recipe[base],role[web"), `"role[web"`)
	wantNotFound(t, c.fail("node", "show", ghost))
}

func testNodeTags(t *testing.T, _ Target, c *cli) {
	name := uniqueName(t, "node")
	createNode(c, name)
	tags := func() []string {
		t.Helper()
		var got []string
		c.json(&got, "node", "tag", "list", name)
		slices.Sort(got)
		return got
	}

	// Removing a tag from a node with no tags changes nothing, so it sends
	// no PUT: a full-node save could overwrite a concurrent chef-client run.
	// (chef-zero stores a new node with "tags": [], the others with none.)
	normalAttrs := func() string {
		t.Helper()
		var n map[string]any
		c.json(&n, "node", "show", name)
		return fmt.Sprint(n["normal"])
	}
	before := normalAttrs()
	if out := c.run("node", "tag", "remove", name, "ghost"); !strings.Contains(out, "nothing to change") {
		t.Errorf("tag remove on an untagged node = %q, want nothing to change", out)
	}
	wantEqual(t, "normal attributes after removing a tag from an untagged node", normalAttrs(), before)

	c.run("node", "tag", "add", name, "prod,primary")
	wantSlice(t, "after add", tags(), []string{"primary", "prod"})
	if human := c.run("node", "tag", "list", name); !strings.Contains(human, "prod") || !strings.Contains(human, "primary") {
		t.Errorf("tag list = %q, want both tags", human)
	}

	c.run("node", "tag", "remove", name, "primary")
	wantSlice(t, "after remove", tags(), []string{"prod"})
	if out := c.run("node", "tag", "remove", name, "ghost"); !strings.Contains(out, "nothing to change") {
		t.Errorf("tag remove of an absent tag = %q, want nothing to change", out)
	}
	wantSlice(t, "after removing an absent tag", tags(), []string{"prod"})

	c.run("node", "tag", "set", name, "alpha,beta")
	wantSlice(t, "after set", tags(), []string{"alpha", "beta"})

	// Tags live in the node's normal attributes, where chef-client reads them.
	var n map[string]any
	c.json(&n, "node", "show", name)
	normal, _ := n["normal"].(map[string]any)
	if got := fmt.Sprint(normal["tags"]); got != "[alpha beta]" {
		t.Errorf("normal.tags = %s, want [alpha beta]", got)
	}
}

// testNodeStatus checks one node that has never checked in and one that
// checked in recently.
func testNodeStatus(t *testing.T, _ Target, c *cli) {
	never := uniqueName(t, "node")
	createNode(c, never)
	recent := uniqueName(t, "node")
	file := writeJSON(t, map[string]any{
		"name":             recent,
		"chef_environment": "_default",
		"automatic": map[string]any{
			"ohai_time": float64(time.Now().Add(-5 * time.Minute).Unix()),
			"fqdn":      recent + ".example.test",
			"platform":  "ubuntu",
		},
		// Set below automatic, so the report shows it only if the search
		// reads the node's merged attributes.
		"normal": map[string]any{"ipaddress": "10.9.8.7"},
	})
	c.run("node", "create", recent, "--file", file)
	c.cleanup("node", "delete", recent)

	// node status reads every node through search, which erchef indexes
	// asynchronously.
	eventually(t, searchTimeout, func() error {
		out := c.run("node", "status")
		for line := range strings.SplitSeq(out, "\n") {
			switch {
			case strings.Contains(line, never) && !strings.Contains(line, "never"):
				return fmt.Errorf("%s should show as never checked in: %q", never, line)
			case strings.Contains(line, recent) && !strings.Contains(line, "m ago"):
				return fmt.Errorf("%s should show a check-in minutes ago: %q", recent, line)
			case strings.Contains(line, recent) && !strings.Contains(line, "10.9.8.7"):
				return fmt.Errorf("%s should show its normal-level ipaddress: %q", recent, line)
			}
		}
		if !strings.Contains(out, never) || !strings.Contains(out, recent) {
			return fmt.Errorf("node status is missing a node:\n%s", out)
		}
		return nil
	})
}

func testNodeEnvironmentSet(t *testing.T, _ Target, c *cli) {
	name := uniqueName(t, "node")
	createNode(c, name)
	env := uniqueName(t, "env")
	createEnvironment(c, env)

	out := c.run("node", "environment-set", name, env)
	if !strings.Contains(out, fmt.Sprintf("node %q environment to %q", name, env)) {
		t.Errorf("environment-set output = %q", out)
	}
	wantEqual(t, "environment", showNode(c, name).Environment, env)
}

func testNodePolicySet(t *testing.T, _ Target, c *cli) {
	name := uniqueName(t, "node")
	createNode(c, name)
	out := c.run("node", "policy-set", name, "prod", "appserver")
	if !strings.Contains(out, fmt.Sprintf("node %q to policy %q in group %q", name, "appserver", "prod")) {
		t.Errorf("policy-set output = %q", out)
	}
	n := showNode(c, name)
	wantEqual(t, "policy_name", n.PolicyName, "appserver")
	wantEqual(t, "policy_group", n.PolicyGroup, "prod")
}

func testNodeSSHSkipSearch(t *testing.T, _ Target, c *cli) {
	s := startSSHServer(t, "hello from ssh\n")
	out := c.run(append([]string{"node", "ssh", "127.0.0.1", "echo hello", "--skip-search"}, s.sshArgs()...)...)
	wantEqual(t, "output", out, "127.0.0.1\thello from ssh\n")
	wantSlice(t, "commands", s.received(), []string{"echo hello"})
}

// testNodeSSHSearch finds the host through search, using a node whose fqdn
// is the local SSH server's address.
func testNodeSSHSearch(t *testing.T, _ Target, c *cli) {
	s := startSSHServer(t, "hello from search\n")
	name := uniqueName(t, "node")
	file := writeJSON(t, map[string]any{
		"name":             name,
		"chef_environment": "_default",
		"automatic":        map[string]any{"fqdn": "127.0.0.1"},
	})
	c.run("node", "create", name, "--file", file)
	c.cleanup("node", "delete", name)

	eventually(t, searchTimeout, func() error {
		r := c.exec(runOpts{}, append([]string{"node", "ssh", "name:" + name, "uptime"}, s.sshArgs()...)...)
		if r.exitCode != 0 || !strings.Contains(r.stdout, "hello from search") {
			return fmt.Errorf("node ssh by search: %s", r)
		}
		return nil
	})
	wantEqual(t, "command", s.received()[0], "uptime")
}

// testNodeSSHSearchMergedAttribute reads the host from a dotted --attribute
// whose value is split across precedence levels: the override address must
// win over the default one, and an automatic sibling key must not hide it.
// testNodeRun checks that a name means that node and no other, and that the
// command sent runs Cinc Client.
func testNodeRun(t *testing.T, _ Target, c *cli) {
	s := startSSHServer(t, "Infra Phase complete\n")
	name := uniqueName(t, "node")
	for _, n := range []string{name, name + "0"} {
		file := writeJSON(t, map[string]any{
			"name":             n,
			"chef_environment": "_default",
			"automatic":        map[string]any{"fqdn": "127.0.0.1", "platform": "debian"},
		})
		c.run("node", "create", n, "--file", file)
		c.cleanup("node", "delete", n)
	}
	eventually(t, searchTimeout, func() error {
		r := c.exec(runOpts{}, append([]string{"node", "run", name}, s.sshArgs()...)...)
		if r.exitCode != 0 || r.stdout != "127.0.0.1\tInfra Phase complete\n" || !strings.Contains(r.stderr, "finished on 1 host") {
			return fmt.Errorf("node run by name: %s", r)
		}
		return nil
	})
	if got := s.received()[0]; !strings.Contains(got, "cinc-client") {
		t.Errorf("node run sent %q", got)
	}
	wantFailure(t, c.fail(append([]string{"node", "run", name, name + "-typo"}, s.sshArgs()...)...), "no node named "+name+"-typo")
}

func testNodeSSHSearchMergedAttribute(t *testing.T, _ Target, c *cli) {
	s := startSSHServer(t, "hello from merged\n")
	name := uniqueName(t, "node")
	file := writeJSON(t, map[string]any{
		"name":             name,
		"chef_environment": "_default",
		"default":          map[string]any{"cloud": map[string]any{"public_hostname": "default-loses.invalid"}},
		"override":         map[string]any{"cloud": map[string]any{"public_hostname": "127.0.0.1"}},
		"automatic":        map[string]any{"cloud": map[string]any{"provider": "ec2"}},
	})
	c.run("node", "create", name, "--file", file)
	c.cleanup("node", "delete", name)

	eventually(t, searchTimeout, func() error {
		r := c.exec(runOpts{}, append([]string{"node", "ssh", "name:" + name, "uptime", "--attribute", "cloud.public_hostname"}, s.sshArgs()...)...)
		if r.exitCode != 0 || r.stdout != "127.0.0.1\thello from merged\n" {
			return fmt.Errorf("node ssh by merged attribute: %s", r)
		}
		return nil
	})
}

// testNodeSSHSearchMissingAttribute matches two nodes, one of which has no
// fqdn (it never converged, so it has no automatic attributes, and the
// partial search returns null for it). node ssh must still run on the other,
// warn about the one it skipped, and fail naming it.
func testNodeSSHSearchMissingAttribute(t *testing.T, _ Target, c *cli) {
	s := startSSHServer(t, "hello from the reachable node\n")
	reachable := uniqueName(t, "node")
	file := writeJSON(t, map[string]any{
		"name":             reachable,
		"chef_environment": "_default",
		"automatic":        map[string]any{"fqdn": "127.0.0.1"},
	})
	c.run("node", "create", reachable, "--file", file)
	c.cleanup("node", "delete", reachable)
	unconverged := uniqueName(t, "node")
	createNode(c, unconverged)

	query := "name:" + reachable + " OR name:" + unconverged
	var r result
	eventually(t, searchTimeout, func() error {
		r = c.exec(runOpts{}, append([]string{"node", "ssh", query, "uptime"}, s.sshArgs()...)...)
		if !strings.Contains(r.stdout, "hello from the reachable node") || !strings.Contains(r.stderr, unconverged) {
			return fmt.Errorf("node ssh across a node without fqdn: %s", r)
		}
		return nil
	})
	if r.exitCode == 0 {
		t.Errorf("node ssh skipped a node but exited 0: %s", r)
	}
	for _, want := range []string{unconverged, "fqdn", "--attribute"} {
		if !strings.Contains(r.stderr, want) {
			t.Errorf("stderr should mention %q: %s", want, r)
		}
	}
	if strings.Contains(r.stderr, reachable) {
		t.Errorf("stderr should not report the node that ran: %s", r)
	}
	wantSlice(t, "commands", s.received(), []string{"uptime"})
}

func testNodeBootstrap(t *testing.T, tgt Target, c *cli) {
	s := startSSHServer(t, "bootstrap ok\n")
	name := uniqueName(t, "boot")
	c.cleanup("node", "delete", name)
	c.cleanup("client", "delete", name)

	out := c.run(append([]string{"node", "bootstrap", "127.0.0.1", "--node-name", name}, s.sshArgs()...)...)
	wantEqual(t, "output", out, fmt.Sprintf("Bootstrapped node %q on 127.0.0.1\n", name))

	cmds := s.received()
	if len(cmds) == 0 {
		t.Fatal("bootstrap ran no command over SSH")
	}
	// The script holds the node's private key, so it must arrive on stdin:
	// the command itself is a process argument on the target, readable by
	// any local user through ps.
	if command := strings.Join(cmds, "\n"); strings.Contains(command, "PRIVATE KEY") {
		t.Errorf("bootstrap put the private key in the SSH command, where ps shows it:\n%s", command)
	}
	script := strings.Join(s.receivedStdin(), "\n")
	for _, want := range []string{
		"curl -fsSL 'https://omnitruck.cinc.sh/install.sh' -o",
		"node_name '" + name + "'",
		c.orgURL(c.tgt.Org),
		"cinc-client -j /etc/cinc/first-boot.json",
		"BEGIN RSA PRIVATE KEY",
	} {
		if !strings.Contains(script, want) {
			t.Errorf("bootstrap script missing %q:\n%s", want, script)
		}
	}
	// On a TLS target the CLI trusts the server through the CA the suite put
	// in ~/.cinc/trusted_certs. The node must trust it too, or its first
	// cinc-client run fails TLS.
	if tgt.CACertPath != "" {
		ca, err := os.ReadFile(tgt.CACertPath)
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{
			"tee '/etc/cinc/trusted_certs/ca.pem'",
			strings.TrimSpace(string(ca)),
			"trusted_certs_dir '/etc/cinc/trusted_certs'",
		} {
			if !strings.Contains(script, want) {
				t.Errorf("bootstrap against a TLS server doesn't hand the node its CA, missing %q:\n%s", want, script)
			}
		}
	}
	// Validatorless bootstrap: the CLI creates the node's client on the
	// server and ships its key in the script.
	var client map[string]any
	c.json(&client, "client", "show", name)
	if client["name"] != name && client["clientname"] != name {
		t.Errorf("client show after bootstrap = %v, want client %s", client, name)
	}
}

// testNodeBootstrapWinRM bootstraps a Windows host for real, which takes this
// machine to be one: CI sets CINC_TEST_WINRM_* on its Windows machine. Anywhere
// else, it only checks that a host that can't be reached changes nothing.
func testNodeBootstrapWinRM(t *testing.T, _ Target, c *cli) {
	name := uniqueName(t, "win")
	c.cleanup("node", "delete", name, "--config", c.credentialsPath())
	c.cleanup("client", "delete", name, "--config", c.credentialsPath())
	host, user := os.Getenv("CINC_TEST_WINRM_HOST"), os.Getenv("CINC_TEST_WINRM_USER")
	c.env = append(c.env, "CINC_WINRM_PASSWORD="+cmp.Or(os.Getenv("CINC_TEST_WINRM_PASSWORD"), "x"))
	args := []string{"node", "bootstrap", cmp.Or(host, "127.0.0.1"), "--winrm-user", cmp.Or(user, "Administrator"),
		"--node-name", name, "--config", c.credentialsPath()}

	r := c.fail(append(args, "--winrm-port", "1")...)
	wantFailure(t, r, "port 1")
	wantFailure(t, r, "Nothing was changed")
	if r := c.exec(runOpts{}, "client", "show", name, "--config", c.credentialsPath()); !isNotFound(r) {
		t.Errorf("bootstrap registered a client for a host it couldn't reach: %s", r)
	}
	if host == "" {
		return
	}

	r = c.fail(append(args, "--bootstrap-version", "0.0.1")...)
	wantFailure(t, r, "Failed to download")
	wantFailure(t, r, "removed the client")
	if strings.Contains(r.stderr, "CLIXML") || strings.Contains(r.stderr, "<Obj") {
		t.Errorf("the error has PowerShell's XML in it: %s", r)
	}

	out := c.exec(runOpts{}, append(args, "--interval", "30m", "--verbose")...)
	if out.exitCode != 0 {
		t.Fatalf("bootstrap failed: %s", out)
	}
	t.Logf("bootstrap: %s", out)
	if strings.Contains(out.stderr, "CLIXML") {
		t.Error("the output has PowerShell's XML in it")
	}
	c.run("node", "show", name, "--config", c.credentialsPath())
	for what, tc := range map[string]struct{ script, want string }{
		"the key's readers": {`((Get-Acl C:\cinc\client.pem).Access | ForEach-Object { $_.IdentityReference.Translate([Security.Principal.SecurityIdentifier]).Value } | Sort-Object -Unique) -join ' '`, "S-1-5-18 S-1-5-32-544"},
		"the schedule":      {`(Get-ScheduledTask -TaskName cinc-client).Triggers[0].Repetition.Interval`, "PT30M"},
		"the scheduled run": {`Start-ScheduledTask -TaskName cinc-client; foreach ($i in 1..60) { Start-Sleep 2; $task = Get-ScheduledTask -TaskName cinc-client; if ($task.State -eq 'Ready') { break } }; ($task | Get-ScheduledTaskInfo).LastTaskResult`, "0"},
	} {
		cmd := exec.Command("powershell", "-NoProfile", "-Command", tc.script)
		// PowerShell 7, which CI runs this from, sets it to modules that
		// Windows PowerShell can't load.
		cmd.Env = slices.DeleteFunc(os.Environ(), func(kv string) bool { return strings.HasPrefix(strings.ToLower(kv), "psmodulepath=") })
		b, err := cmd.CombinedOutput()
		if got := strings.TrimSpace(string(b)); err != nil || got != tc.want {
			t.Errorf("%s: %q, want %q (%v)", what, got, tc.want, err)
		}
	}
	c.run("node", "run", host, "--skip-search", "--protocol", "winrm", "--winrm-user", user, "--config", c.credentialsPath())
}

// testNodeBootstrapHostNotReady checks that a host bootstrap can't work on
// is found out before anything is registered for it.
func testNodeBootstrapHostNotReady(t *testing.T, _ Target, c *cli) {
	s := startSSHServer(t, "cinc-bootstrap-needs curl\n")
	name := uniqueName(t, "boot")
	c.cleanup("client", "delete", name)

	r := c.fail(append([]string{"node", "bootstrap", "127.0.0.1", "--node-name", name}, s.sshArgs()...)...)
	if !strings.Contains(r.stderr, "curl") {
		t.Errorf("bootstrap should name curl: %s", r)
	}
	if r := c.fail("client", "show", name); !hasStatus(r.stderr, 404) {
		t.Errorf("bootstrap registered a client for a host it couldn't set up: %s", r)
	}
	if script := strings.Join(s.receivedStdin(), ""); script != "" {
		t.Errorf("bootstrap sent its script to a host that isn't ready:\n%s", script)
	}
}

// testNodeBootstrapRetry checks that a failed bootstrap can simply be run
// again: the first one takes its client off the server.
func testNodeBootstrapRetry(t *testing.T, _ Target, c *cli) {
	s := startSSHServer(t, "")
	s.failNext()
	name := uniqueName(t, "boot")
	c.cleanup("client", "delete", name)
	args := append([]string{"node", "bootstrap", "127.0.0.1", "--node-name", name}, s.sshArgs()...)

	c.fail(args...)
	if r := c.fail("client", "show", name); !hasStatus(r.stderr, 404) {
		t.Errorf("the failed bootstrap left its client behind: %s", r)
	}
	c.run(args...)
	c.run("client", "show", name)
}

// testNodeBootstrapInterrupt checks that Ctrl-C stops the host's script and
// takes the client off the server, so the same command works again.
func testNodeBootstrapInterrupt(t *testing.T, _ Target, c *cli) {
	if runtime.GOOS == "windows" {
		t.Skip("one process can't send another Ctrl-C on Windows")
	}
	s := startSSHServer(t, "")
	started := s.hangNext()
	name := uniqueName(t, "boot")
	c.cleanup("client", "delete", name)
	args := append([]string{"node", "bootstrap", "127.0.0.1", "--node-name", name}, s.sshArgs()...)

	cmd := exec.Command(c.bin, args...)
	cmd.Dir = c.home
	cmd.Env = append(c.baseEnv(), c.env...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-time.After(30 * time.Second):
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		t.Fatalf("the bootstrap script never started:\n%s", stderr.String())
	}
	if err := cmd.Process.Signal(os.Interrupt); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Wait(); err == nil || !strings.Contains(stderr.String(), "same command again") {
		t.Errorf("an interrupted bootstrap should fail and say what's next: %v\n%s", err, stderr.String())
	}
	if r := c.fail("client", "show", name); !hasStatus(r.stderr, 404) {
		t.Errorf("the interrupted bootstrap left its client behind: %s", r)
	}
	c.run(args...)
}

// testNodeBootstrapTrustHost checks the question asked about a host that
// known_hosts, which this HOME doesn't even have, can't vouch for. The second
// bootstrap must not ask again.
func testNodeBootstrapTrustHost(t *testing.T, _ Target, c *cli) {
	s := startSSHServer(t, "")
	args := slices.DeleteFunc(s.sshArgs(), func(a string) bool { return a == "--no-host-key-verify" })
	first, second := uniqueName(t, "boot"), uniqueName(t, "boot")
	c.cleanup("client", "delete", first)
	c.cleanup("client", "delete", second)

	r := c.execTTY(lines("y"), append([]string{"node", "bootstrap", "127.0.0.1", "--node-name", first}, args...)...)
	if r.exitCode != 0 || !strings.Contains(r.stdout+r.stderr, "Host key:  RSA SHA256:") {
		t.Fatalf("bootstrap should show the host key and go on after a yes: %s", r)
	}
	c.run(append([]string{"node", "bootstrap", "127.0.0.1", "--node-name", second}, args...)...)
}

// testNodeBootstrapProgress checks that the host's steps show up on stderr,
// and the rest of its output only with --verbose.
func testNodeBootstrapProgress(t *testing.T, _ Target, c *cli) {
	s := startSSHServer(t, "cinc-bootstrap: Installing Cinc Client\nUnpacking\n")
	for _, verbose := range []bool{false, true} {
		name := uniqueName(t, "boot")
		c.cleanup("client", "delete", name)
		r := c.exec(runOpts{}, append([]string{"node", "bootstrap", "127.0.0.1", "--node-name", name,
			fmt.Sprintf("--verbose=%t", verbose)}, s.sshArgs()...)...)
		if r.exitCode != 0 || !strings.Contains(r.stderr, "127.0.0.1: Installing Cinc Client\n") {
			t.Errorf("bootstrap should report the step: %s", r)
		}
		if strings.Contains(r.stderr, "Unpacking") != verbose {
			t.Errorf("host output shown = %t, want %t: %s", !verbose, verbose, r)
		}
	}
}

func testNodeBootstrapPolicy(t *testing.T, _ Target, c *cli) {
	s := startSSHServer(t, "bootstrap ok\n")
	name := uniqueName(t, "boot")
	c.cleanup("node", "delete", name)
	c.cleanup("client", "delete", name)

	c.run(append([]string{"node", "bootstrap", "127.0.0.1", "--node-name", name,
		"--policy-name", "appserver", "--policy-group", "prod", "--interval", "30m"}, s.sshArgs()...)...)
	script := strings.Join(s.receivedStdin(), "\n")
	for _, want := range []string{`"policy_name": "appserver"`, `"policy_group": "prod"`, "OnUnitActiveSec=1800s"} {
		if !strings.Contains(script, want) {
			t.Errorf("policy bootstrap script missing %q:\n%s", want, script)
		}
	}
	if strings.Contains(script, "chef_environment") {
		t.Errorf("policy bootstrap must not set chef_environment:\n%s", script)
	}
}

// testNodeFormatJSON checks that the mutating node commands honor --format
// json: each prints the node as the server now holds it (a delete prints its
// name), never a sentence.
func testNodeFormatJSON(t *testing.T, _ Target, c *cli) {
	name := uniqueName(t, "node")
	var n cinc.Node
	c.json(&n, "node", "create", name, "--environment", "_default", "--run-list", "recipe[base]")
	c.cleanup("node", "delete", name)
	wantEqual(t, "create name", n.Name, name)
	wantSlice(t, "create run list", n.RunList, []string{"recipe[base]"})

	n = cinc.Node{}
	c.json(&n, "node", "edit", name, "--file", writeJSON(t, map[string]any{"name": name, "chef_environment": "_default", "run_list": []string{"recipe[app]"}}))
	wantEqual(t, "edit name", n.Name, name)
	wantSlice(t, "edit run list", n.RunList, []string{"recipe[app]"})

	env := uniqueName(t, "env")
	createEnvironment(c, env)
	for range 2 { // the second run changes nothing and still prints the node
		n = cinc.Node{}
		c.json(&n, "node", "environment-set", name, env)
		wantEqual(t, "environment-set environment", n.Environment, env)
	}

	n = cinc.Node{}
	c.json(&n, "node", "policy-set", name, "prod", "base")
	wantEqual(t, "policy-set group", n.PolicyGroup, "prod")
	wantEqual(t, "policy-set name", n.PolicyName, "base")

	var deleted map[string]any
	c.json(&deleted, "node", "delete", name)
	wantEqual(t, "delete name", fmt.Sprint(deleted["name"]), name)
	wantEqual(t, "delete deleted", fmt.Sprint(deleted["deleted"]), "true")
}
