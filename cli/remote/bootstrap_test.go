package remote

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestBootstrapCommandBuildsCincClientScript(t *testing.T) {
	cmd, err := BootstrapCommand(BootstrapOptions{
		NodeName:         "web01",
		ServerURL:        "https://cinc.example.test/organizations/acme",
		ClientKeyPEM:     "PRIVATE KEY",
		RunList:          []string{"recipe[apt]"},
		Environment:      "prod",
		Sudo:             true,
		BootstrapURL:     DefaultBootstrapURL,
		BootstrapVersion: "18",
	})
	if err != nil {
		t.Fatalf("BootstrapCommand: %v", err)
	}
	for _, want := range []string{
		"curl -fsSL 'https://omnitruck.cinc.sh/install.sh' -o",
		"sudo bash \"$CINC_INSTALLER\" -v '18'",
		"sudo mkdir -p /etc/cinc",
		"sudo install -m 0600 /dev/null /etc/cinc/client.pem",
		"chef_server_url 'https://cinc.example.test/organizations/acme'",
		"node_name 'web01'",
		"\nauthentication_protocol_version '1.3'\n",
		"PRIVATE KEY",
		"\"chef_environment\": \"prod\"",
		"\"recipe[apt]\"",
		"sudo cinc-client -j /etc/cinc/first-boot.json",
	} {
		if !strings.Contains(cmd, want) {
			t.Fatalf("command missing %q:\n%s", want, cmd)
		}
	}
}

// TestBootstrapCommandStopsWhenTheInstallerCannotBeFetched pins that a failed
// download aborts the bootstrap. `curl ... | bash` reports only bash's status,
// so under plain `set -e` a 404 or a TLS failure was swallowed and the script
// carried on to run a cinc-client that had never been installed.
func TestBootstrapCommandStopsWhenTheInstallerCannotBeFetched(t *testing.T) {
	cmd, err := BootstrapCommand(BootstrapOptions{
		NodeName:     "web01",
		ServerURL:    "https://cinc.example.test/organizations/acme",
		ClientKeyPEM: "PRIVATE KEY",
		Sudo:         true,
	})
	if err != nil {
		t.Fatalf("BootstrapCommand: %v", err)
	}
	if strings.Contains(cmd, "| sudo bash") || strings.Contains(cmd, "| bash") {
		t.Errorf("installer is still piped into a shell, so its exit status is lost:\n%s", cmd)
	}
	// -f makes curl fail on an HTTP error rather than saving the error page.
	if !strings.Contains(cmd, "curl -fsSL") {
		t.Errorf("curl should use -f so HTTP errors are failures:\n%s", cmd)
	}
	if !strings.Contains(cmd, "set -e") {
		t.Errorf("script should still abort on the first failing command:\n%s", cmd)
	}
}

// The downloaded installer is removed even when a later step fails.
func TestBootstrapCommandCleansUpTheInstaller(t *testing.T) {
	cmd, err := BootstrapCommand(BootstrapOptions{
		NodeName:     "web01",
		ServerURL:    "https://cinc.example.test/organizations/acme",
		ClientKeyPEM: "PRIVATE KEY",
	})
	if err != nil {
		t.Fatalf("BootstrapCommand: %v", err)
	}
	if !strings.Contains(cmd, "trap") || !strings.Contains(cmd, "rm -f") {
		t.Errorf("script should remove the downloaded installer on exit:\n%s", cmd)
	}
}

// firstBoot extracts and decodes the first-boot.json payload embedded in the
// generated bootstrap script so tests can assert on the actual JSON keys.
func firstBoot(t *testing.T, opts BootstrapOptions) map[string]any {
	t.Helper()
	data, err := firstBootJSON(opts)
	if err != nil {
		t.Fatalf("firstBootJSON: %v", err)
	}
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatalf("decode first-boot.json: %v", err)
	}
	return doc
}

// A Policyfile-managed node is mutually exclusive with chef_environment;
// cinc-client/chef-client treats setting both as a conflict. The bootstrap
// --environment flag defaults to "_default", so a policy bootstrap must drop
// chef_environment from first-boot.json entirely.
func TestFirstBootJSONOmitsEnvironmentForPolicyBootstrap(t *testing.T) {
	doc := firstBoot(t, BootstrapOptions{
		NodeName:    "web01",
		ServerURL:   "https://cinc.example.test/organizations/acme",
		PolicyName:  "base",
		PolicyGroup: "prod",
		Environment: "_default", // the flag default that leaks the conflict
	})
	if _, ok := doc["chef_environment"]; ok {
		t.Fatalf("policy bootstrap first-boot.json must not set chef_environment: %v", doc)
	}
	if doc["policy_name"] != "base" || doc["policy_group"] != "prod" {
		t.Fatalf("policy fields missing or wrong: %v", doc)
	}
}

// client.rb is evaluated as Ruby on the target. Ruby double-quoted strings
// interpolate #{...}, so values must be emitted as single-quoted literals to
// avoid arbitrary code execution from a node name / server URL.
func TestClientRBDoesNotInterpolateRuby(t *testing.T) {
	rb := clientRB(BootstrapOptions{
		NodeName:  `web#{exec("id")}01`,
		ServerURL: "https://cinc.example.test/organizations/acme",
	}, "/etc/cinc/client.pem", nodeTrustedCertsDir)
	if !strings.Contains(rb, `node_name 'web#{exec("id")}01'`) {
		t.Fatalf("node_name should be a single-quoted literal, got:\n%s", rb)
	}
	if strings.Contains(rb, `node_name "`) {
		t.Fatalf("node_name must not be an interpolating double-quoted string:\n%s", rb)
	}
}

// Single-quoted Ruby literals still need backslash and single-quote escaping.
func TestClientRBEscapesQuotesAndBackslashes(t *testing.T) {
	rb := clientRB(BootstrapOptions{
		NodeName:  `it's\ok`,
		ServerURL: "https://x/organizations/o",
	}, "/etc/cinc/client.pem", nodeTrustedCertsDir)
	if !strings.Contains(rb, `node_name 'it\'s\\ok'`) {
		t.Fatalf("node_name escaping wrong, got:\n%s", rb)
	}
}

// rubylit.Quote stops a node name interpolating Ruby, but the client.rb it
// produces is then delivered inside a shell heredoc. A newline in the node
// name (or the profile's server URL) can close that heredoc early and turn the
// rest of the value into commands, which run through sudo on the target. The
// quoting above operates one layer up and cannot see this.
func TestBootstrapCommandRejectsNewlinesInValues(t *testing.T) {
	breakout := "web01\nCINC_EOF\nid > /tmp/pwned\ncat <<'CINC_EOF' | sudo tee /dev/null\nx"
	cases := []struct {
		name string
		opts BootstrapOptions
	}{
		{"node name", BootstrapOptions{
			NodeName:     breakout,
			ServerURL:    "https://cinc.example.test/organizations/acme",
			ClientKeyPEM: "key",
		}},
		{"server URL", BootstrapOptions{
			NodeName:     "web01",
			ServerURL:    "https://cinc.example.test/organizations/acme\nCINC_EOF\nid > /tmp/pwned",
			ClientKeyPEM: "key",
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cmd, err := BootstrapCommand(tc.opts)
			if err == nil {
				t.Fatalf("BootstrapCommand accepted a newline in the %s; generated script:\n%s", tc.name, cmd)
			}
			if !strings.Contains(err.Error(), "newline") {
				t.Errorf("error = %v, want it to name the newline as the problem", err)
			}
		})
	}
}

// Belt and braces for the heredoc itself: whatever the callers validate, a
// body that contains the terminator must never be emitted as a heredoc.
func TestWriteFileCommandRejectsDelimiterInContent(t *testing.T) {
	if _, err := writeFileCommand("sudo ", "/etc/cinc/client.rb", "harmless\nCINC_EOF\nid\n"); err == nil {
		t.Error("writeFileCommand accepted content containing its own heredoc terminator")
	}
	if _, err := writeFileCommand("sudo ", "/etc/cinc/client.rb", "harmless\n"); err != nil {
		t.Errorf("ordinary content should still be accepted: %v", err)
	}
}

// A run-list bootstrap (no policy) keeps chef_environment as before.
func TestFirstBootJSONKeepsEnvironmentForRunListBootstrap(t *testing.T) {
	doc := firstBoot(t, BootstrapOptions{
		NodeName:    "web01",
		ServerURL:   "https://cinc.example.test/organizations/acme",
		RunList:     []string{"recipe[apt]"},
		Environment: "prod",
	})
	if doc["chef_environment"] != "prod" {
		t.Fatalf("run-list bootstrap should keep chef_environment: %v", doc)
	}
}

// TestValidateBootstrapOptionsChecksBeforeAnyKeyExists lets the command
// reject a bad node name before it registers a client on the server: a
// client created for a name the script then refuses is left behind.
func TestValidateBootstrapOptionsChecksBeforeAnyKeyExists(t *testing.T) {
	ok := BootstrapOptions{NodeName: "web01", ServerURL: "https://cinc.example.com/organizations/acme"}
	if err := ValidateBootstrapOptions(ok); err != nil {
		t.Fatalf("ValidateBootstrapOptions rejected a valid node with no key yet: %v", err)
	}

	bad := ok
	bad.NodeName = "web01\nrm -rf /"
	err := ValidateBootstrapOptions(bad)
	if err == nil {
		t.Fatal("ValidateBootstrapOptions accepted a node name with a newline")
	}
	for _, want := range []string{"node name", "line break", "--node-name"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error should mention %q, got:\n%s", want, err)
		}
	}

	if err := ValidateBootstrapOptions(BootstrapOptions{ServerURL: ok.ServerURL}); err == nil || !strings.Contains(err.Error(), "--node-name") {
		t.Errorf("a missing node name should point at --node-name, got: %v", err)
	}
}

func TestQuoteArgOnlyQuotesWhenNeeded(t *testing.T) {
	for in, want := range map[string]string{
		"web01.example.com": "web01.example.com",
		"role:web":          "role:web",
		"recipe[base]":      "'recipe[base]'",
		"uptime -p":         "'uptime -p'",
		"it's":              `'it'"'"'s'`,
		"":                  "''",
	} {
		if got := QuoteArg(in); got != want {
			t.Errorf("QuoteArg(%q) = %s, want %s", in, got, want)
		}
	}
}

const testCACert = "-----BEGIN CERTIFICATE-----\nMIIB\n-----END CERTIFICATE-----"

// TestBootstrapCommandInstallsTrustedCerts pins that the node trusts what
// the CLI trusts: the profile's trusted certificates are copied into
// /etc/cinc/trusted_certs and client.rb points there. Without them, a node
// bootstrapped against a server with a private CA is registered and then
// fails TLS on its first cinc-client run.
func TestBootstrapCommandInstallsTrustedCerts(t *testing.T) {
	script, err := BootstrapCommand(BootstrapOptions{
		NodeName:     "web01",
		ServerURL:    "https://cinc.example.test/organizations/acme",
		ClientKeyPEM: "PRIVATE KEY",
		Sudo:         true,
		TrustedCerts: []TrustedCert{{Name: "ca.pem", PEM: testCACert}},
	})
	if err != nil {
		t.Fatalf("BootstrapCommand: %v", err)
	}
	for _, want := range []string{
		"sudo mkdir -p /etc/cinc/trusted_certs",
		"sudo tee '/etc/cinc/trusted_certs/ca.pem'",
		testCACert,
		"trusted_certs_dir '/etc/cinc/trusted_certs'",
	} {
		if !strings.Contains(script, want) {
			t.Errorf("script missing %q:\n%s", want, script)
		}
	}
	// The certificates must be in place before cinc-client first runs.
	if strings.Index(script, testCACert) > strings.Index(script, "cinc-client -j") {
		t.Errorf("certificates are written after the first cinc-client run:\n%s", script)
	}
}

func TestBootstrapCommandWithoutTrustedCertsWritesNone(t *testing.T) {
	script, err := BootstrapCommand(BootstrapOptions{
		NodeName:     "web01",
		ServerURL:    "https://cinc.example.test/organizations/acme",
		ClientKeyPEM: "PRIVATE KEY",
	})
	if err != nil {
		t.Fatalf("BootstrapCommand: %v", err)
	}
	if strings.Contains(script, "trusted_certs") {
		t.Errorf("no certificates to trust, but the script mentions trusted_certs:\n%s", script)
	}
}

// A certificate file name lands in a shell command on the target; one that
// isn't a plain file name is refused rather than escaped.
func TestBootstrapCommandRejectsOddCertNames(t *testing.T) {
	for _, name := range []string{"../client.pem", "a/b.pem", "", ".", "..", "ca\n.pem"} {
		_, err := BootstrapCommand(BootstrapOptions{
			NodeName:     "web01",
			ServerURL:    "https://cinc.example.test/organizations/acme",
			ClientKeyPEM: "PRIVATE KEY",
			TrustedCerts: []TrustedCert{{Name: name, PEM: testCACert}},
		})
		if err == nil {
			t.Errorf("certificate name %q was accepted", name)
		}
	}
}

// TestClientRBCarriesSSLVerifyMode: the profile's ssl_verify_mode carries
// over to the node.
func TestClientRBCarriesSSLVerifyMode(t *testing.T) {
	for _, tc := range []struct {
		mode    string
		want    []string
		notWant []string
	}{
		{"", nil, []string{"ssl_verify_mode"}},
		{":verify_peer", []string{"ssl_verify_mode :verify_peer\n"}, nil},
		{":verify_none", []string{"ssl_verify_mode :verify_none\n"}, nil},
	} {
		rb := clientRB(BootstrapOptions{NodeName: "web01", ServerURL: "https://x/organizations/o", SSLVerifyMode: tc.mode}, "/etc/cinc/client.pem", nodeTrustedCertsDir)
		for _, want := range tc.want {
			if !strings.Contains(rb, want) {
				t.Errorf("mode %q: client.rb missing %q:\n%s", tc.mode, want, rb)
			}
		}
		for _, notWant := range tc.notWant {
			if strings.Contains(rb, notWant) {
				t.Errorf("mode %q: client.rb should not contain %q:\n%s", tc.mode, notWant, rb)
			}
		}
	}
}

func TestValidateBootstrapOptionsRejectsUnknownSSLVerifyMode(t *testing.T) {
	err := ValidateBootstrapOptions(BootstrapOptions{
		NodeName: "web01", ServerURL: "https://x/organizations/o", SSLVerifyMode: "verify_none; system('id')",
	})
	if err == nil {
		t.Fatal("an ssl_verify_mode that isn't :verify_peer or :verify_none was accepted")
	}
}
