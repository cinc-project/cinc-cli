package suite

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// First-run cases for a Chef user moving to cinc: ~/.chef/credentials exists
// and first-run setup offers to migrate it. They sit in cliFamily beside the
// migration cases in behaviour.go.

// migrateOnFirstRun accepts setup and the migration on a terminal, the way a
// knife user answers the first time they run cinc, and fails the case if the
// migration does not succeed.
func migrateOnFirstRun(t *testing.T, b *cli) result {
	t.Helper()
	r := b.execTTY("y\ny\n", "node", "list")
	if r.exitCode != 0 || !strings.Contains(r.stderr, "migrate it") {
		t.Fatalf("first run with migration failed: %s", r)
	}
	return r
}

// chefProfile renders one knife credentials profile signing as the
// target's admin with the key behChefCredentials keeps in ~/.chef.
func chefProfile(b *cli, name, org, extra string) string {
	return fmt.Sprintf("\n[%s]\nchef_server_url = %q\nclient_name = %q\nclient_key = %q\n%s",
		name, b.orgURL(org), b.tgt.Admin, filepath.Join(b.home, ".chef", "admin.pem"), extra)
}

// testMigrationThenValidate migrates a two-profile knife file and runs
// config validate straight away. A migrated file has to pass every check
// with no hand edits: that is the promise of migrating rather than making
// the user start over.
func testMigrationThenValidate(t *testing.T, tgt Target, c *cli) {
	b := behBareCLI(c)
	behChefCredentials(t, b, chefProfile(b, "other", tgt.OtherOrg, ""))
	migrateOnFirstRun(t, b)

	rep, r := b.validate()
	if !rep.Valid {
		t.Fatalf("a freshly migrated file should validate: %s", r)
	}
	for _, name := range []string{"default", "other"} {
		rep.profile(t, name).wantCheck(t, checkReachable, true)
	}
}

// testMigrationLeavesChefFileAlone checks the migration only reads the
// knife file, which knife still uses, and writes the cinc file readable by
// its owner alone, since it names private keys.
func testMigrationLeavesChefFileAlone(t *testing.T, _ Target, c *cli) {
	b := behBareCLI(c)
	behChefCredentials(t, b, "node_name = \"knife-node\"\n")
	chefPath := filepath.Join(b.home, ".chef", "credentials")
	before, err := os.ReadFile(chefPath)
	if err != nil {
		t.Fatal(err)
	}
	beforeInfo, err := os.Stat(chefPath)
	if err != nil {
		t.Fatal(err)
	}

	migrateOnFirstRun(t, b)

	after, err := os.ReadFile(chefPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Errorf("migration changed %s:\nbefore:\n%s\nafter:\n%s", chefPath, before, after)
	}
	afterInfo, err := os.Stat(chefPath)
	if err != nil {
		t.Fatal(err)
	}
	wantEqual(t, "mode of the knife file after migration", afterInfo.Mode(), beforeInfo.Mode())

	if runtime.GOOS == "windows" {
		return
	}
	for path, want := range map[string]os.FileMode{
		filepath.Dir(b.credentialsPath()): 0o700,
		b.credentialsPath():               0o600,
	} {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		wantEqual(t, "permissions of "+path, info.Mode().Perm(), want)
	}
}

// testMigrationCarriedSettingsWork migrates a profile that names its own
// data bag secret and trusted_certs_dir, and uses both afterwards. Copying
// the keys across is not enough if the migrated profile cannot use them.
func testMigrationCarriedSettingsWork(t *testing.T, tgt Target, c *cli) {
	b := behBareCLI(c)
	const secret = "migrated-secret"
	writeFile(t, filepath.Join(b.home, ".chef", "encrypted_data_bag_secret"), secret)
	certs := filepath.Join(b.home, ".chef", "custom_certs")
	writeFile(t, filepath.Join(certs, "ca.pem"), behCACertPEM(t, tgt))
	behCopyFile(t, tgt.KeyPath, filepath.Join(b.home, ".chef", "admin.pem"))
	// Only the named directory trusts the target, so a TLS target proves
	// the profile really reads trusted_certs_dir rather than knife's default.
	writeFile(t, filepath.Join(b.home, ".chef", "credentials"), chefProfile(b, "default", tgt.Org,
		"secret_file = \"~/.chef/encrypted_data_bag_secret\"\ntrusted_certs_dir = \"~/.chef/custom_certs\"\n"))

	migrateOnFirstRun(t, b)

	rep, r := b.validate()
	if !rep.Valid {
		t.Fatalf("the migrated profile should validate: %s", r)
	}
	if detail := rep.profile(t, "default").wantCheck(t, checkTrustedCerts, true).Detail; !strings.Contains(detail, "custom_certs") {
		t.Errorf("trusted certificates should come from the migrated trusted_certs_dir, got %q", detail)
	}

	bag := databagNew(c)
	b.run("databag", "secret", "create", bag, "item", "--file", writeJSON(t, map[string]any{"id": "item", "v": "ok"}))
	wantEqual(t, "item encrypted with the migrated secret_file", databagSecretShow(c, nil, bag, "item", "--secret", secret)["v"], any("ok"))
}

// testMigrationPrefersCincServerURL migrates a profile carrying both
// server URL keys, as one shared by knife and an earlier cinc does. The
// cinc key wins, as it does everywhere else, and the chef URL is not
// carried across to confuse a later edit.
func testMigrationPrefersCincServerURL(t *testing.T, tgt Target, c *cli) {
	b := behBareCLI(c)
	behCopyFile(t, tgt.KeyPath, filepath.Join(b.home, ".chef", "admin.pem"))
	if tgt.CACertPath != "" {
		behCopyFile(t, tgt.CACertPath, filepath.Join(b.home, ".chef", "trusted_certs", "ca.pem"))
	}
	writeFile(t, filepath.Join(b.home, ".chef", "credentials"), fmt.Sprintf(
		"[default]\nchef_server_url = %q\ncinc_server_url = %q\nclient_name = %q\nclient_key = %q\n",
		deadURL, b.orgURL(tgt.Org), tgt.Admin, filepath.Join(b.home, ".chef", "admin.pem")))

	migrateOnFirstRun(t, b)

	written := behReadFile(t, b.credentialsPath())
	if !strings.Contains(written, fmt.Sprintf("cinc_server_url = %q", b.orgURL(tgt.Org))) || strings.Contains(written, deadURL) {
		t.Errorf("migration should keep cinc_server_url and drop chef_server_url:\n%s", written)
	}
	b.run("node", "list")
}

// testMigrationAllOrNothing migrates a knife file with one profile cinc
// cannot use. Nothing is written, since a partial file would stop first-run
// setup from ever offering to finish; the error names the profile and what
// it lacks; and the next run offers the migration again.
func testMigrationAllOrNothing(t *testing.T, tgt Target, c *cli) {
	b := behBareCLI(c)
	behChefCredentials(t, b, fmt.Sprintf("\n[broken]\nchef_server_url = %q\nclient_name = %q\n", b.orgURL(tgt.Org), tgt.Admin))

	r := b.execTTY("y\ny\n", "node", "list")
	if r.exitCode == 0 {
		t.Fatalf("migrating a profile with no client_key should fail: %s", r)
	}
	if !strings.Contains(r.stderr, `"broken"`) || !strings.Contains(r.stderr, "client_key") {
		t.Errorf("the error should name the profile and the missing client_key: %s", r)
	}
	if _, err := os.Stat(b.credentialsPath()); err == nil {
		t.Errorf("a failed migration wrote %s:\n%s", b.credentialsPath(), behReadFile(t, b.credentialsPath()))
	}
	if r := b.execTTY("n\n", "node", "list"); !strings.Contains(r.stderr, firstRunGate) {
		t.Errorf("after a failed migration the next run should offer setup again: %s", r)
	}
}

// testMigrationKeepsInvalidSSLMode migrates a profile whose ssl_verify_mode
// has a typo knife itself ignores. Migration carries it across unchanged
// rather than guessing, and config validate is where the user finds out.
func testMigrationKeepsInvalidSSLMode(t *testing.T, _ Target, c *cli) {
	b := behBareCLI(c)
	behChefCredentials(t, b, "ssl_verify_mode = \"verify_nnone\"\n")
	migrateOnFirstRun(t, b)

	if written := behReadFile(t, b.credentialsPath()); !strings.Contains(written, `ssl_verify_mode = "verify_nnone"`) {
		t.Errorf("migration should carry ssl_verify_mode across as written:\n%s", written)
	}
	rep, _ := b.validate()
	if rep.Valid {
		t.Errorf("config validate should reject ssl_verify_mode = \"verify_nnone\": %+v", rep)
	}
	rep.profile(t, "default").wantCheck(t, checkSSLMode, false)
}

// testMigrationCanonicalSSLMode migrates ssl_verify_mode = "verify_peer",
// the spelling without a colon that chef-config accepts. It is the same
// mode, so it is written in the canonical form and validates.
func testMigrationCanonicalSSLMode(t *testing.T, _ Target, c *cli) {
	b := behBareCLI(c)
	behChefCredentials(t, b, "ssl_verify_mode = \"verify_peer\"\n")
	migrateOnFirstRun(t, b)

	if written := behReadFile(t, b.credentialsPath()); !strings.Contains(written, `ssl_verify_mode = ":verify_peer"`) {
		t.Errorf("migration should write ssl_verify_mode as :verify_peer:\n%s", written)
	}
	rep, r := b.validate()
	if !rep.Valid {
		t.Errorf("a migrated verify_peer should validate: %s", r)
	}
	rep.profile(t, "default").wantCheck(t, checkSSLMode, true)
}

// testMigrationOrglessServerURL migrates the profile chef-zero's docs have
// knife users write: a server URL with no /organizations/<org>. It is a
// server, so it must stay the server URL, never be filed away as a
// Supermarket site, and the next command has to say what the URL lacks.
func testMigrationOrglessServerURL(t *testing.T, tgt Target, c *cli) {
	b := behBareCLI(c)
	const zeroURL = "http://127.0.0.1:8889"
	behCopyFile(t, tgt.KeyPath, filepath.Join(b.home, ".chef", "admin.pem"))
	writeFile(t, filepath.Join(b.home, ".chef", "credentials"), fmt.Sprintf(
		"[default]\nchef_server_url = %q\nclient_name = %q\nclient_key = %q\n",
		zeroURL, tgt.Admin, filepath.Join(b.home, ".chef", "admin.pem")))

	migrateOnFirstRun(t, b)

	written := behReadFile(t, b.credentialsPath())
	if strings.Contains(written, "supermarket_site") {
		t.Errorf("a server URL must not be migrated as a Supermarket site:\n%s", written)
	}
	if !strings.Contains(written, fmt.Sprintf("cinc_server_url = %q", zeroURL)) {
		t.Errorf("migration should keep the server URL as written:\n%s", written)
	}
	r := b.fail("node", "list")
	if line := behStderrLine(t, r); !strings.Contains(line, "/organizations/") {
		t.Errorf("a server URL with no organization should be explained: %s", r)
	}
}

// testMigrationUnusableChefFile starts from a ~/.chef/credentials that
// cannot be migrated: one with no profiles, one that is not TOML, and a
// directory where the file should be. First run says so and goes on to set
// up a new profile, instead of failing on every run or reporting that it
// migrated nothing.
func testMigrationUnusableChefFile(t *testing.T, tgt Target, c *cli) {
	for _, tc := range []struct {
		what  string
		setup func(path string)
	}{
		{"no profiles", func(path string) { writeFile(t, path, "# knife credentials\n") }},
		{"not TOML", func(path string) { writeFile(t, path, "[default\nchef_server_url = \n") }},
		{"a directory", func(path string) {
			if err := os.MkdirAll(path, 0o700); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		b := behBareCLI(c)
		trustTargetCA(t, b)
		chefPath := filepath.Join(b.home, ".chef", "credentials")
		tc.setup(chefPath)

		r := b.execTTY(lines(append([]string{"y"}, configureAnswers(tgt, "", tgt.KeyPath)...)...), "node", "list")
		if r.exitCode != 0 {
			t.Errorf("first run with a knife file that has %s should go on to set up a profile: %s", tc.what, r)
			continue
		}
		if strings.Contains(r.stderr, "Want us to migrate") || strings.Contains(r.stderr, "Wrote 0") {
			t.Errorf("a knife file with %s should not be offered for migration: %s", tc.what, r)
		}
		if !strings.Contains(r.stderr, chefPath) || !strings.Contains(r.stderr, "can't migrate it") {
			t.Errorf("first run should say why the knife file with %s was not migrated: %s", tc.what, r)
		}
		b.run("node", "list")
	}
}

// testMigrationChef19Extras migrates a knife file using what Chef 19 added
// to the credentials file: a setting outside any profile, the global
// default_secrets_provider table, and a profile whose key comes from a
// secrets provider. chef-config reads all of it, so the migration has to go
// through, the profiles cinc can read have to work, and the secrets profile
// has to explain why cinc can't use it instead of breaking the others.
func testMigrationChef19Extras(t *testing.T, tgt Target, c *cli) {
	b := behBareCLI(c)
	behChefCredentials(t, b, "")
	chefPath := filepath.Join(b.home, ".chef", "credentials")
	writeFile(t, chefPath, "editor = \"vim\"\n\n[default_secrets_provider]\nname = \"hashicorp-vault\"\n\n"+
		behReadFile(t, chefPath)+
		fmt.Sprintf("\n[prod]\nchef_server_url = %q\nclient_name = %q\nclient_key = { secret = \"kv/admin\", field = \"key\" }\n", b.orgURL(tgt.Org), tgt.Admin))

	migrateOnFirstRun(t, b)

	written := behReadFile(t, b.credentialsPath())
	for _, want := range []string{`editor = "vim"`, "[default_secrets_provider]", `secret = "kv/admin"`} {
		if !strings.Contains(written, want) {
			t.Errorf("migration should carry %s across:\n%s", want, written)
		}
	}
	b.run("node", "list")
	r := b.fail("node", "list", "--profile", "prod")
	if !strings.Contains(r.stderr, `"prod" profile`) || !strings.Contains(r.stderr, "secrets provider") {
		t.Errorf("the secrets-provider profile should say why it can't be used: %s", r)
	}
}

// testNodeNameProfile uses a profile that names its client with knife's
// node_name instead of client_name, which chef-config accepts. It works by
// hand in ~/.cinc/credentials, and a knife file written that way migrates
// to client_name and works too.
func testNodeNameProfile(t *testing.T, tgt Target, c *cli) {
	behAppendProfile(t, c.credentialsPath(), "knife", behWith(c.adminFields(tgt.Org), "client_name", "", "node_name", tgt.Admin))
	c.run("node", "list", "--profile", "knife")

	b := behBareCLI(c)
	behChefCredentials(t, b, "")
	chefPath := filepath.Join(b.home, ".chef", "credentials")
	writeFile(t, chefPath, strings.Replace(behReadFile(t, chefPath), "client_name =", "node_name =", 1))
	migrateOnFirstRun(t, b)
	if written := behReadFile(t, b.credentialsPath()); !strings.Contains(written, fmt.Sprintf("client_name = %q", tgt.Admin)) || strings.Contains(written, "node_name") {
		t.Errorf("migration should turn node_name into client_name:\n%s", written)
	}
	b.run("node", "list")
}

// testMigrationRelativeClientKey migrates a knife profile whose client_key
// is a bare file name, which knife reads from ~/.chef. Migration has to
// keep it pointing there, not at the same name next to the new
// ~/.cinc/credentials.
func testMigrationRelativeClientKey(t *testing.T, tgt Target, c *cli) {
	b := behBareCLI(c)
	behChefCredentials(t, b, "")
	chefPath := filepath.Join(b.home, ".chef", "credentials")
	writeFile(t, chefPath, strings.Replace(behReadFile(t, chefPath),
		fmt.Sprintf("client_key = %q", filepath.Join(b.home, ".chef", "admin.pem")), `client_key = "admin.pem"`, 1))

	migrateOnFirstRun(t, b)

	if written := behReadFile(t, b.credentialsPath()); !strings.Contains(written, `client_key = "~/.chef/admin.pem"`) {
		t.Errorf("migration should point the relative client_key into ~/.chef:\n%s", written)
	}
	b.run("node", "list")
}
