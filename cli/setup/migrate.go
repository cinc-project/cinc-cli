// Package setup handles first-run credential migration for cinc. It
// detects an existing ~/.chef/credentials file and writes the
// equivalent ~/.cinc/credentials file by delegating to cli/config.
// Guided setup of a fresh profile is handled separately by the
// `cinc config create` command.
package setup

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/BurntSushi/toml"
	cinc "github.com/cinc-project/cinc-api"

	"github.com/cinc-project/cinc-cli/cli/config"
	"github.com/cinc-project/cinc-cli/cli/progname"
)

// CheckChef reports why the knife credentials file at chefPath cannot be
// migrated, or nil if MigrateChef can migrate it. First-run setup asks
// this before offering the migration, so it never offers one that can only
// fail or migrate nothing. The reason is phrased to follow "we can't
// migrate it: ".
func CheckChef(chefPath string) error {
	info, err := os.Stat(chefPath)
	if err != nil {
		return err
	}
	if info.IsDir() {
		return errors.New("it's a directory, not a file")
	}
	cfg, err := config.Load(chefPath)
	if err != nil {
		return fmt.Errorf("we couldn't read it: %s", config.TOMLProblem(err))
	}
	if len(cfg.Profiles) == 0 {
		return errNoProfiles
	}
	return nil
}

// errNoProfiles is CheckChef's reason for a knife file with no profiles in
// it.
var errNoProfiles = errors.New("it has no profiles")

// MigrateChef reads chefPath and writes the equivalent credentials
// file to cincPath. Each profile is built via config.NewProfile (which
// validates client name, key path, and either a Chef server URL or a
// Supermarket site) and then persisted via config.WriteProfileWithExtras,
// so the keys cinc manages come out exactly as `cinc config create` would
// write them, chef_server_url renamed to cinc_server_url. Every other key
// in the profile is copied verbatim, and so is everything outside the
// profiles cinc can read: top-level settings, global tables, and a profile
// using a Chef secrets provider. Returns the number of profiles migrated,
// counting those copied as is.
//
// Migration is all-or-nothing: every profile is resolved and validated
// before any of them is written. A half-migrated file would be worse than
// none at all, because the first-run flow only offers to migrate while
// ~/.cinc/credentials is still absent, so a partial write would strand the
// user with some profiles missing and no prompt to finish. For the same
// reason a file with no profiles is an error, not a migration of nothing.
func MigrateChef(chefPath, cincPath string) (int, error) {
	// fail explains a migration that stopped before writing anything, so
	// the user knows their cinc credentials weren't half-written.
	fail := func(reason error) error {
		return fmt.Errorf("we couldn't migrate your Chef credentials at %s, so nothing was written to %s.\n\n%w", chefPath, cincPath, reason)
	}
	// config.Load reads the file the way chef-config does: settings outside
	// any profile are skipped, and a profile cinc can't read (one using a
	// Chef secrets provider) carries its problem instead of failing the file.
	cfg, err := config.Load(chefPath)
	if err != nil {
		return 0, fail(fmt.Errorf("The file can't be read: %s. Fix that line and run this command again, or run `%s config create` to set up a new profile instead.", config.TOMLProblem(err), progname.Get()))
	}
	if len(cfg.Profiles) == 0 {
		return 0, fail(fmt.Errorf("The file doesn't define any profiles. Run `%s config create` to set one up instead.", progname.Get()))
	}
	// Decode again without a schema, so the keys cinc does not model
	// (knife's node_name, validation_key, a knife table, top-level settings
	// like editor, ...) are copied across verbatim instead of silently
	// dropped. The first decode succeeded, so this one cannot fail on syntax.
	var everything map[string]any
	if _, err := toml.DecodeFile(chefPath, &everything); err != nil {
		return 0, fail(err)
	}

	// Resolve every profile first. Sorted so a file with more than one
	// unmigratable profile always reports the same one.
	names := make([]string, 0, len(cfg.Profiles))
	for name := range cfg.Profiles {
		names = append(names, name)
	}
	sort.Strings(names)

	// verbatim holds what is copied as is: top-level settings, global
	// tables, and profiles cinc can't read, which still work for knife and
	// report their problem when cinc is asked to use them.
	verbatim := map[string]any{}
	for key, value := range everything {
		if p, isProfile := cfg.Profiles[key]; !isProfile || p.LoadError() != nil {
			verbatim[key] = value
		}
	}

	resolved := make(map[string]config.Profile, len(names))
	for _, name := range names {
		rp := cfg.Profiles[name]
		if rp.LoadError() != nil {
			continue
		}
		serverURL := rp.RawServerURL
		// A knife server URL names a server even when it has no
		// /organizations/<org> (chef-zero's docs use a bare host), so it
		// never goes through NewProfile's fallback that files such a URL
		// away as a Supermarket site. It is kept as written instead, and
		// config validate and the server commands say what it lacks.
		orgless := ""
		if _, _, err := cinc.ParseServerURL(serverURL); serverURL != "" && err != nil {
			orgless, serverURL = serverURL, ""
		}
		// Check the identity under the profile's own name first, so the
		// error says which profile to fix rather than "this profile".
		identity := config.Profile{ClientName: rp.ClientName, KeyPath: rp.KeyPath}.WithName(name)
		if err := identity.ValidateIdentity(); err != nil {
			return 0, fail(err)
		}
		profile, err := config.NewProfile(serverURL, rp.ClientName, chefKeyPath(rp.KeyPath), "", rp.SupermarketSite)
		if err != nil {
			return 0, fail(fmt.Errorf("The %q profile has a problem: %w", name, err))
		}
		profile.RawServerURL = orgless
		// A known mode is written in its canonical spelling. knife ignores
		// one it doesn't know, so that is carried across as written for
		// config validate to report rather than failing the migration.
		profile.SSLVerifyMode = rp.SSLVerifyMode
		if mode, err := config.ParseSSLVerifyMode(rp.SSLVerifyMode); err == nil {
			profile.SSLVerifyMode = mode
		}
		// NewProfile only takes the core connection fields, so carry the
		// remaining keys cinc models across by hand.
		profile.SecretFile = rp.SecretFile
		profile.SupermarketClientName = rp.SupermarketClientName
		profile.SupermarketKey = chefKeyPath(rp.SupermarketKey)
		// knife's own key settings are copied across verbatim, so point a
		// relative one at ~/.chef here too.
		if extra, ok := everything[name].(map[string]any); ok {
			for _, key := range []string{"validation_key", "validator_key"} {
				if v, ok := extra[key].(string); ok {
					extra[key] = chefKeyPath(v)
				}
			}
		}
		profile.TrustedCertsDir = rp.TrustedCertsDir
		resolved[name] = profile
	}

	// Everything validated, so the writes below can only fail on I/O.
	keys := make([]string, 0, len(verbatim))
	for key := range verbatim {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		if err := config.WriteEntry(cincPath, key, verbatim[key]); err != nil {
			return 0, err
		}
	}
	for _, name := range names {
		profile, ok := resolved[name]
		if !ok {
			continue
		}
		extra, _ := everything[name].(map[string]any)
		// A knife profile naming its client with node_name alone gets the
		// canonical client_name instead, the way chef_server_url becomes
		// cinc_server_url.
		if _, hasClientName := extra["client_name"]; !hasClientName {
			extra = maps.Clone(extra)
			delete(extra, "node_name")
		}
		if err := config.WriteProfileWithExtras(cincPath, name, profile, extra); err != nil {
			return 0, err
		}
	}
	return len(names), nil
}

// chefKeyPath rewrites a key setting from a knife credentials file so it
// still names the same file from ~/.cinc/credentials. chef-config resolves
// a relative client_key or validation_key against ~/.chef, whatever file
// the credentials came from, while cinc resolves one against the directory
// of the credentials file, so a relative path becomes ~/.chef/<path>. A
// path starting with ~ or /, and a value holding the key itself, are
// returned unchanged.
func chefKeyPath(value string) string {
	if value == "" || config.IsKeyContents(value) || value == "~" || strings.HasPrefix(value, "~/") || filepath.IsAbs(value) {
		return value
	}
	return "~/" + filepath.ToSlash(filepath.Join(".chef", value))
}
