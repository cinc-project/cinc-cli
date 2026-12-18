// Package config loads and resolves the cinc CLI credentials file: a
// TOML document holding a set of named connection profiles, in the same
// shape as Chef's `~/.chef/credentials` file.
package config

import (
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"slices"

	"github.com/BurntSushi/toml"
	cinc "github.com/cinc-project/cinc-api"
)

// Profile describes how to connect to a single Cinc Server. It is the
// resolved form of an on-disk credentials entry: the configured server URL
// has already been split into a bare server URL and an organization name.
type Profile struct {
	ServerURL       string
	Org             string
	SupermarketSite string
	ClientName      string
	KeyPath         string
	SSLVerifyMode   string

	// SupermarketClientName and SupermarketKey optionally override the
	// identity used to sign Chef Supermarket uploads, so a user can
	// publish to the public Supermarket under a different username or key
	// than the one they use against their Cinc Server. Each field falls
	// back independently: the effective Supermarket username is
	// SupermarketClientName or, when empty, ClientName; the effective key
	// is SupermarketKey or, when empty, KeyPath. These are cinc-only keys
	// (knife has no equivalent). See SupermarketIdentity.
	SupermarketClientName string
	SupermarketKey        string

	// SecretFile is the path to the encrypted data bag secret used to
	// encrypt and decrypt `cinc databag secret` items. The on-disk key
	// is `secret_file`, matching knife's `knife[:secret_file]`, so the
	// same key serves cinc and chef users.
	SecretFile string

	// TrustedCertsDir is the trusted_certs_dir key exactly as written in
	// the credentials file: a directory of extra CA certificates to trust
	// on top of the system pool. The key name matches knife's, so the same
	// file serves cinc and chef users. It is kept unexpanded here so a
	// rewrite of the profile never bakes an absolute home path into the
	// file; ResolveTrustedCertsDir expands it and applies the defaults.
	TrustedCertsDir string

	// RawServerURL is the server URL exactly as written in the config, before
	// it is split into ServerURL + Org. It is preserved even when the URL is
	// malformed (ServerURL/Org are then empty) so validation can report the
	// precise problem instead of the whole load failing.
	RawServerURL string

	// name, source and serverURLKey record where a loaded profile came
	// from (its section name, the file, and which server URL key it used)
	// so error messages can point at the exact line to fix. They are empty
	// for a profile built in memory, and never written back to disk.
	name         string
	source       string
	serverURLKey string

	// bothNames records that the profile sets client_name and knife's
	// node_name, which knife refuses. ClientName holds client_name.
	bothNames bool

	// loadErr is set when Load found a value in this profile that cinc
	// can't use. The profile's other fields hold whatever could be read,
	// but it isn't fit for a connection, and Profile, Validate and
	// UpdateProfile return this error.
	loadErr error
}

// HasClientNameAndNodeName reports whether the profile sets both
// client_name and knife's node_name. cinc signs as client_name, the
// canonical key, but knife refuses such a profile ("Do not specify both
// node_name and client_name"), so config validate warns about it.
func (p Profile) HasClientNameAndNodeName() bool {
	return p.bothNames
}

// LoadError reports a value in the profile that cinc couldn't read, such as
// a Chef secrets-provider reference, or nil when the whole profile loaded.
func (p Profile) LoadError() error { return p.loadErr }

// rawProfile is the on-disk shape of one credentials section. Both the
// chef-prefixed key names knife writes and their cinc-prefixed equivalents
// are accepted; when both appear in the same profile the cinc_-prefixed
// value wins.
type rawProfile struct {
	CincServerURL         string `toml:"cinc_server_url,omitempty"`
	ChefServerURL         string `toml:"chef_server_url,omitempty"`
	SupermarketSite       string `toml:"supermarket_site,omitempty"`
	ClientName            string `toml:"client_name,omitempty"`
	NodeName              string `toml:"node_name,omitempty"`
	ClientKey             string `toml:"client_key,omitempty"`
	SupermarketClientName string `toml:"supermarket_client_name,omitempty"`
	SupermarketKey        string `toml:"supermarket_key,omitempty"`
	SSLVerifyMode         string `toml:"ssl_verify_mode,omitempty"`
	SecretFile            string `toml:"secret_file,omitempty"`
	TrustedCertsDir       string `toml:"trusted_certs_dir,omitempty"`
}

// serverURL returns the configured server URL and the key it came from,
// preferring the cinc-prefixed key over the chef-prefixed key when both
// are set.
func (rp rawProfile) serverURL() (value, key string) {
	if rp.CincServerURL != "" {
		return rp.CincServerURL, "cinc_server_url"
	}
	if rp.ChefServerURL != "" {
		return rp.ChefServerURL, "chef_server_url"
	}
	return "", ""
}

// ErrMissingServerURL is Validate's error for a profile that names no
// server, such as a Supermarket-only profile or the one first-run setup
// writes when every prompt is left at its default.
var ErrMissingServerURL = errors.New("config: profile is missing cinc_server_url (or chef_server_url)")

// Validate reports whether the profile has every field required to open a
// server connection.
func (p Profile) Validate() error {
	if err := p.ValidateIdentity(); err != nil {
		return err
	}
	switch {
	case p.ServerURL == "" && p.RawServerURL != "":
		// A server URL was written but didn't parse; report exactly why.
		if _, _, err := cinc.ParseServerURL(p.RawServerURL); err != nil {
			return p.badServerURLError(err)
		}
		return p.missingServerURLError()
	case p.ServerURL == "":
		return p.missingServerURLError()
	case p.Org == "":
		raw := p.RawServerURL
		if raw == "" {
			raw = p.ServerURL
		}
		p.RawServerURL = raw
		return p.badServerURLError(nil)
	}
	return nil
}

// ValidateIdentity reports whether the profile has the fields needed to sign
// requests that target a Cinc Server organization.
func (p Profile) ValidateIdentity() error {
	if p.loadErr != nil {
		return p.loadErr
	}
	switch {
	case p.ClientName == "":
		return p.missingClientNameError()
	case p.KeyPath == "":
		return p.missingClientKeyError()
	}
	return nil
}

// SupermarketIdentity returns the username and key path used to sign Chef
// Supermarket uploads. Each field falls back independently: the username is
// supermarket_client_name or, when unset, client_name; the key is
// supermarket_key or, when unset, client_key. This lets a user publish to
// the public Supermarket under a different identity than their Cinc Server
// client while overriding only the field that differs.
func (p Profile) SupermarketIdentity() (name, keyPath string) {
	name = p.SupermarketClientName
	if name == "" {
		name = p.ClientName
	}
	keyPath = p.SupermarketKey
	if keyPath == "" {
		keyPath = p.KeyPath
	}
	return name, keyPath
}

// ValidateSupermarketIdentity reports whether the profile resolves to an
// identity that can sign Supermarket uploads, accounting for the
// supermarket_client_name/supermarket_key overrides and their fallback to
// client_name/client_key.
func (p Profile) ValidateSupermarketIdentity() error {
	if p.loadErr != nil {
		return p.loadErr
	}
	name, keyPath := p.SupermarketIdentity()
	if name == "" || keyPath == "" {
		return p.missingSupermarketIdentityError()
	}
	return nil
}

// Config is the parsed contents of a cinc credentials file.
type Config struct {
	Profiles map[string]Profile

	// path is the file the config was loaded from, for error messages.
	path string
}

// ValidationIssue describes one profile-level configuration problem.
type ValidationIssue struct {
	Profile string `json:"profile"`
	Field   string `json:"field"`
	Message string `json:"message"`
}

// Validate reports configuration problems across every loaded profile. It is
// intentionally local-only: it validates TOML shape and URL/profile fields but
// does not perform network calls or authenticate.
func (c *Config) Validate() []ValidationIssue {
	if len(c.Profiles) == 0 {
		return []ValidationIssue{{
			Field:   "profiles",
			Message: "config has no profiles",
		}}
	}
	var issues []ValidationIssue
	for name, profile := range c.Profiles {
		issues = append(issues, validateProfile(name, profile)...)
	}
	return issues
}

// DefaultPath returns the default credentials file location,
// ~/.cinc/credentials.
func DefaultPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("we couldn't work out your home directory, so we don't know where your credentials file is (%w). Set $HOME, or pass --config with the path to your credentials file.", err)
	}
	return filepath.Join(home, ".cinc", "credentials"), nil
}

// Load reads and parses the credentials file at path. Each top-level TOML
// table becomes a named profile.
//
// Load reads a file the way chef-config does, so a file shared with knife
// works in both. A setting outside any profile (knife's `editor = "vim"`)
// and the global tables chef-config reserves (default_secrets_provider) are
// not profiles and are skipped. A profile holding a value cinc can't use,
// such as a Chef secrets-provider reference, is still loaded but carries
// that problem, which Profile, Validate and UpdateProfile report; the other
// profiles in the file keep working. The one thing that fails the whole
// file, besides bad TOML, is a setting cinc reads for a profile (client_name,
// client_key, ...) written above the first profile header: that is almost
// always a missing [default] line.
func Load(path string) (*Config, error) {
	var top map[string]toml.Primitive
	md, err := toml.DecodeFile(path, &top)
	if err != nil {
		return nil, loadError(path, err)
	}
	cfg := &Config{Profiles: make(map[string]Profile, len(top)), path: path}
	for name, prim := range top {
		if md.Type(name) != "Hash" {
			if slices.Contains(managedKeys, name) {
				return nil, loadError(path, strayKeyError(path, name))
			}
			continue
		}
		if slices.Contains(globalTables, name) {
			continue
		}
		var rp rawProfile
		decodeErr := unsupportedValue(md, name)
		if decodeErr == nil {
			decodeErr = md.PrimitiveDecode(prim, &rp)
		}
		p := resolveProfile(rp)
		p.name, p.source = name, path
		if decodeErr != nil {
			p.loadErr = p.unreadableError(decodeErr)
		}
		cfg.Profiles[name] = p
	}
	return cfg, nil
}

// globalTables are the top-level tables chef-config reads as global
// settings rather than as profiles (GLOBAL_CONFIG_HASHES in
// chef-config/mixin/credentials.rb).
var globalTables = []string{"default_secrets_provider"}

// unsupportedValue reports a key cinc reads in profile name that holds a
// Chef secrets-provider reference (`client_key = { secret = "..." }`)
// instead of a value. cinc can't fetch secrets, so the profile can't be
// used; see secretsProviderError.
func unsupportedValue(md toml.MetaData, name string) error {
	for _, key := range managedKeys {
		if md.Type(name, key) == "Hash" {
			return &secretsProviderError{key: key}
		}
	}
	return nil
}

// secretsProviderError marks a profile key that holds a secrets-provider
// reference.
type secretsProviderError struct{ key string }

func (e *secretsProviderError) Error() string {
	return e.key + " is a secrets-provider reference"
}

// managedKeys are the credentials keys cinc itself owns. WriteProfile sets or
// clears exactly these on the profile it writes and leaves every other key in
// the file alone, so a file shared with knife keeps the settings knife needs
// (validation_client_name, validation_key, node_name, ...) that cinc has no
// model for.
var managedKeys = []string{
	"cinc_server_url",
	"chef_server_url",
	"supermarket_site",
	"client_name",
	"client_key",
	"supermarket_client_name",
	"supermarket_key",
	"ssl_verify_mode",
	"secret_file",
	"trusted_certs_dir",
}

// UpdateProfile applies mutate to the profile named name in the credentials
// file at path and writes the result back.
//
// This is the entry point callers should reach for when they are changing an
// existing profile. WriteProfile replaces every key cinc manages, so a caller
// that assembles a Profile from only the values it collected clears the ones
// it did not: `config create` never prompts for secret_file,
// supermarket_client_name or supermarket_key, so writing a Profile built from
// its answers alone silently deletes them. UpdateProfile starts from what is
// already on disk, so an unmentioned key keeps its value by construction
// rather than by every caller remembering to carry it.
//
// A profile that does not exist yet starts empty, so this also serves
// create-or-update callers. Keys cinc does not model are preserved by
// WriteProfile regardless.
func UpdateProfile(path, name string, mutate func(*Profile) error) error {
	if name == "" {
		return missingProfileNameError(path)
	}
	existing := Profile{}
	if cfg, err := Load(path); err == nil {
		if p, ok := cfg.Profiles[name]; ok {
			// Rewriting would replace the values we couldn't read.
			if p.loadErr != nil {
				return p.loadErr
			}
			existing = p
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		// A malformed file is reported rather than silently overwritten.
		return err
	}
	if err := mutate(&existing); err != nil {
		return err
	}
	return WriteProfile(path, name, existing)
}

// WriteProfile creates or updates one profile in the credentials file at path.
// Other profiles are left untouched, and within the profile being written only
// the keys cinc manages are rewritten; anything else the file holds is carried
// across verbatim. Comments and original key ordering are not retained, because
// the file is re-encoded as TOML.
func WriteProfile(path, name string, p Profile) error {
	return WriteProfileWithExtras(path, name, p, nil)
}

// WriteProfileWithExtras is WriteProfile for a profile that also carries keys
// cinc does not model, copied from somewhere other than the file being
// written: first-run migration moves a knife profile's node_name,
// validation_key and the like across this way. Each extra key is written
// verbatim, replacing any value the file already has for it. A key cinc
// manages is ignored in extra, because p is the source of truth for those.
func WriteProfileWithExtras(path, name string, p Profile, extra map[string]any) error {
	if name == "" {
		return missingProfileNameError(path)
	}
	if err := p.ValidateIdentity(); err != nil {
		return err
	}
	// Decode into an untyped map so keys cinc does not model survive the
	// round trip rather than being silently dropped on re-encode.
	// Settings outside any profile (knife's editor, chef's
	// default_secrets_provider table) are carried across as they are.
	raw := map[string]any{}
	if _, err := os.Stat(path); err == nil {
		if _, err := Load(path); err != nil {
			return err
		}
		if _, err := toml.DecodeFile(path, &raw); err != nil {
			return loadError(path, err)
		}
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("we couldn't check the credentials file at %s (%w). Make sure you can read the folder it's in, or pass --config to use a different file.", path, err)
	}

	profile, _ := raw[name].(map[string]any)
	if _, taken := raw[name]; slices.Contains(globalTables, name) || (taken && profile == nil) {
		return fmt.Errorf("%q is already used in %s for a setting that isn't a profile, so we can't save a profile under that name. Pick another name with --profile.", name, path)
	}
	if profile == nil {
		profile = map[string]any{}
	}
	// A profile on disk that names its client with knife's node_name, and
	// has no client_name, keeps that form: adding client_name beside
	// node_name would leave a profile knife refuses.
	_, hasNodeName := profile["node_name"]
	_, hasClientName := profile["client_name"]
	nodeNameForm := hasNodeName && !hasClientName
	for key, value := range extra {
		if !slices.Contains(managedKeys, key) {
			profile[key] = value
		}
	}
	// Write the cinc-canonical server URL key. Reads still accept
	// chef_server_url (cinc wins when both appear), so knife-shared files
	// keep loading unchanged.
	managed := map[string]string{
		"cinc_server_url":         profileServerURL(p),
		"chef_server_url":         "",
		"supermarket_site":        p.SupermarketSite,
		"client_name":             p.ClientName,
		"client_key":              p.KeyPath,
		"supermarket_client_name": p.SupermarketClientName,
		"supermarket_key":         p.SupermarketKey,
		"ssl_verify_mode":         p.SSLVerifyMode,
		"secret_file":             p.SecretFile,
		"trusted_certs_dir":       p.TrustedCertsDir,
	}
	// A profile that already carries chef_server_url is shared with chef
	// tools that read only that key, and chef-config knows nothing of
	// cinc_server_url. Retiring it would leave knife on its built-in
	// default server URL, so keep it pointing wherever cinc_server_url
	// points. Mirror on presence, not on value: when the rewrite has no
	// server URL to offer (a Supermarket-only profile, or a URL that did
	// not parse) the key is left exactly as it was rather than emptied,
	// which would delete it below. A profile without it stays
	// cinc-canonical only.
	_, shared := profile["chef_server_url"]
	if nodeNameForm && p.ClientName != "" {
		profile["node_name"] = p.ClientName
		managed["client_name"] = ""
	}

	for _, key := range managedKeys {
		if key == "chef_server_url" && shared {
			if url := managed["cinc_server_url"]; url != "" {
				profile[key] = url
			}
			continue
		}
		if value := managed[key]; value != "" {
			profile[key] = value
		} else {
			delete(profile, key)
		}
	}
	raw[name] = profile
	return writeFile(path, raw)
}

// WriteEntry sets the top-level key in the credentials file at path to
// value, verbatim, creating the file if needed. It is for carrying across
// what cinc doesn't model as a profile: first-run migration copies knife's
// top-level settings (editor, default_secrets_provider) and any profile
// cinc can't read this way, so the migrated file still holds them.
func WriteEntry(path, key string, value any) error {
	raw := map[string]any{}
	if _, err := os.Stat(path); err == nil {
		if _, err := toml.DecodeFile(path, &raw); err != nil {
			return loadError(path, err)
		}
	}
	raw[key] = value
	return writeFile(path, raw)
}

// writeFile encodes raw as the credentials file at path, private to the
// user.
func writeFile(path string, raw map[string]any) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("we couldn't create the folder for your credentials file, %s (%w). Make sure you can write there, or pass --config to save the file somewhere else.", filepath.Dir(path), err)
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("we couldn't write the credentials file at %s (%w). Make sure you can write to it, or pass --config to save it somewhere else.", path, err)
	}
	// The mode above applies only to a new file. The file names private
	// keys and data bag secrets, so tighten an existing one too, before
	// anything is written into it; knife setups often leave it 0644.
	if err := f.Chmod(0o600); err != nil {
		_ = f.Close()
		return fmt.Errorf("we couldn't make the credentials file at %s private to you (%w), so we stopped. It names your private keys, so only your account should be able to read it. You need to own the file to change that; check its owner with `ls -l %s`.", path, err, path)
	}
	if err := toml.NewEncoder(f).Encode(raw); err != nil {
		_ = f.Close()
		return fmt.Errorf("we couldn't save the credentials file at %s (%w).", path, err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("we couldn't finish saving the credentials file at %s (%w). Check that the disk isn't full, then try again.", path, err)
	}
	return nil
}

// NewProfile builds a Profile from user-supplied configure values.
func NewProfile(serverURL, clientName, clientKey, sslVerifyMode, supermarketSite string) (Profile, error) {
	var server, org string
	if serverURL != "" {
		parsedServer, parsedOrg, err := cinc.ParseServerURL(serverURL)
		if err == nil {
			server = parsedServer
			org = parsedOrg
		} else {
			if supermarketSite != "" {
				return Profile{}, err
			}
			if err := ValidateSiteURL(serverURL); err != nil {
				return Profile{}, err
			}
			supermarketSite = serverURL
		}
	}
	sslVerifyMode, err := ParseSSLVerifyMode(sslVerifyMode)
	if err != nil {
		return Profile{}, err
	}
	p := Profile{
		ServerURL:       server,
		Org:             org,
		SupermarketSite: supermarketSite,
		ClientName:      clientName,
		KeyPath:         clientKey,
		SSLVerifyMode:   sslVerifyMode,
	}
	if err := p.ValidateIdentity(); err != nil {
		return Profile{}, err
	}
	return p, nil
}

// profileServerURL is the server URL to write for p. A URL that did not
// parse into server and organization is written back as it was, so
// rewriting a profile never quietly deletes a URL the user typed; config
// validate reports what is wrong with it instead.
func profileServerURL(p Profile) string {
	if p.ServerURL == "" || p.Org == "" {
		return p.RawServerURL
	}
	return cinc.FormatServerURL(p.ServerURL, p.Org)
}

// resolveProfile turns a raw on-disk entry into a usable Profile, splitting
// the configured server URL into a server URL and an organization name.
func resolveProfile(rp rawProfile) Profile {
	// chef-config takes node_name as the client name when client_name
	// isn't set (apply_credentials). client_name is the canonical key and
	// wins when both are set.
	clientName := rp.ClientName
	if clientName == "" {
		clientName = rp.NodeName
	}
	p := Profile{
		bothNames:             rp.ClientName != "" && rp.NodeName != "",
		SupermarketSite:       rp.SupermarketSite,
		ClientName:            clientName,
		KeyPath:               rp.ClientKey,
		SupermarketClientName: rp.SupermarketClientName,
		SupermarketKey:        rp.SupermarketKey,
		SSLVerifyMode:         rp.SSLVerifyMode,
		SecretFile:            rp.SecretFile,
		TrustedCertsDir:       rp.TrustedCertsDir,
	}
	if raw, key := rp.serverURL(); raw != "" {
		// Preserve the raw URL even when it doesn't parse, so validation can
		// report the precise problem instead of the whole load failing. A
		// malformed URL leaves ServerURL/Org empty; Profile.Validate surfaces
		// the parse error for callers that need a usable connection.
		p.RawServerURL, p.serverURLKey = raw, key
		if server, org, err := cinc.ParseServerURL(raw); err == nil {
			p.ServerURL = server
			p.Org = org
		}
	}
	return p
}

// ValidateSiteURL reports whether raw is a usable Supermarket site URL:
// one with a scheme and a host.
func ValidateSiteURL(raw string) error {
	u, parseErr := url.Parse(raw)
	if parseErr != nil || u.Scheme == "" || u.Host == "" {
		return fmt.Errorf("%q isn't a full URL. A Supermarket site needs its whole address, starting with https://, like https://supermarket.example.com", raw)
	}
	return nil
}

// Profile resolves a connection profile by name. An empty name selects
// the profile named by $CINC_PROFILE, then $CHEF_PROFILE, falling back to
// "default". When both env vars are set CINC_PROFILE wins.
func (c *Config) Profile(name string) (Profile, error) {
	envVar := ""
	if name == "" {
		name, envVar = envProfile()
	}
	if name == "" {
		name = "default"
	}
	p, ok := c.Profiles[name]
	if !ok {
		return Profile{}, c.unknownProfileError(name, envVar)
	}
	if p.loadErr != nil {
		return Profile{}, p.loadErr
	}
	return p, nil
}

// EnvProfile returns the profile name selected by environment variables,
// preferring CINC_PROFILE over CHEF_PROFILE, or "" when neither is set.
func EnvProfile() string {
	name, _ := envProfile()
	return name
}

// envProfile is EnvProfile that also names the variable the profile came
// from, so an error can say which one to change.
func envProfile() (name, envVar string) {
	if v := os.Getenv("CINC_PROFILE"); v != "" {
		return v, "CINC_PROFILE"
	}
	if v := os.Getenv("CHEF_PROFILE"); v != "" {
		return v, "CHEF_PROFILE"
	}
	return "", ""
}

// missingProfileNameError is UpdateProfile's and WriteProfile's error for
// an empty profile name.
func missingProfileNameError(path string) error {
	return fmt.Errorf("we need a profile name to save these settings to %s. Pass --profile with a name, or leave it out to use \"default\".", path)
}

func validateProfile(name string, p Profile) []ValidationIssue {
	var issues []ValidationIssue
	add := func(field, message string) {
		issues = append(issues, ValidationIssue{Profile: name, Field: field, Message: message})
	}
	if p.loadErr != nil {
		field := profileErrorKey(p.loadErr)
		if sp, ok := errors.AsType[*secretsProviderError](p.loadErr); ok {
			field = sp.key
		}
		add(field, p.loadErr.Error())
		return issues
	}
	if p.ClientName == "" {
		add("client_name", "client_name is required")
	}
	if p.KeyPath == "" {
		add("client_key", "client_key is required")
	}
	switch {
	case p.ServerURL == "" && p.Org == "" && p.RawServerURL == "" && p.SupermarketSite == "":
		add("endpoint", "configure cinc_server_url, chef_server_url, or supermarket_site")
	case p.RawServerURL != "" && p.ServerURL == "":
		// A server URL was set but couldn't be parsed into server + org.
		add("cinc_server_url", "server URL must include /organizations/<org>")
	case (p.ServerURL == "") != (p.Org == ""):
		add("cinc_server_url", "server URL must include /organizations/<org>")
	}
	if p.SupermarketSite != "" {
		if err := ValidateSiteURL(p.SupermarketSite); err != nil {
			add("supermarket_site", err.Error())
		}
	}
	if _, err := ParseSSLVerifyMode(p.SSLVerifyMode); err != nil {
		add("ssl_verify_mode", err.Error())
	}
	return issues
}

// The ssl_verify_mode values, in the Ruby-symbol spelling knife writes.
const (
	SSLVerifyPeer = ":verify_peer"
	SSLVerifyNone = ":verify_none"
)

// ParseSSLVerifyMode returns the canonical form of an ssl_verify_mode
// value, or an error for one that isn't a mode. chef-config strips an
// optional leading colon before turning the value into a symbol, so
// "verify_none" and ":verify_none" are the same setting; the canonical form
// keeps the colon. An empty value means "not set" and is returned as is.
func ParseSSLVerifyMode(mode string) (string, error) {
	switch mode {
	case "":
		return "", nil
	case SSLVerifyPeer, "verify_peer":
		return SSLVerifyPeer, nil
	case SSLVerifyNone, "verify_none":
		return SSLVerifyNone, nil
	}
	return "", fmt.Errorf("ssl_verify_mode %q isn't a mode we know. Use :verify_peer to check the server's certificate (the default), or :verify_none to skip the check, which is insecure", mode)
}

// SkipsTLSVerify reports whether the profile turns off TLS certificate
// verification, in either spelling of :verify_none.
func (p Profile) SkipsTLSVerify() bool {
	mode, err := ParseSSLVerifyMode(p.SSLVerifyMode)
	return err == nil && mode == SSLVerifyNone
}
