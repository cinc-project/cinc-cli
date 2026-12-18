package config

import (
	"os"
	"path/filepath"
	"testing"
)

const inlineKey = "-----BEGIN RSA PRIVATE KEY-----\nMIIB\n-----END RSA PRIVATE KEY-----\n"

// chef-config resolves a relative client_key in ~/.chef/credentials against
// ~/.chef. cinc does the same against the directory of the file it loaded.
func TestLoadedProfileResolvesRelativeKeyPathsAgainstTheCredentialsFile(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	path := writeConfig(t, `
[default]
client_name     = "tim"
client_key      = "tim.pem"
supermarket_key = "keys/supermarket.pem"
cinc_server_url = "https://cinc.example.com/organizations/acme"

[tilde]
client_name = "tim"
client_key  = "~/elsewhere/tim.pem"

[absolute]
client_name = "tim"
client_key  = "/keys/tim.pem"
`)
	t.Chdir(t.TempDir())
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Dir(path)
	for _, tc := range []struct {
		profile, value, want string
	}{
		{"default", cfg.Profiles["default"].KeyPath, filepath.Join(dir, "tim.pem")},
		{"default", cfg.Profiles["default"].SupermarketKey, filepath.Join(dir, "keys", "supermarket.pem")},
		{"tilde", cfg.Profiles["tilde"].KeyPath, filepath.Join(home, "elsewhere", "tim.pem")},
		{"absolute", cfg.Profiles["absolute"].KeyPath, "/keys/tim.pem"},
	} {
		got, err := cfg.Profiles[tc.profile].ResolveKeyPath(tc.value)
		if err != nil || got != tc.want {
			t.Errorf("[%s] ResolveKeyPath(%q) = %q, %v; want %q", tc.profile, tc.value, got, err, tc.want)
		}
	}
	// The file keeps the value as written.
	if got := cfg.Profiles["default"].KeyPath; got != "tim.pem" {
		t.Errorf("KeyPath = %q, want it as written", got)
	}
}

func TestReadKeyReadsTheResolvedFile(t *testing.T) {
	path := writeConfig(t, "[default]\nclient_name = \"tim\"\nclient_key = \"tim.pem\"\n")
	if err := os.WriteFile(filepath.Join(filepath.Dir(path), "tim.pem"), []byte(inlineKey), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Chdir(t.TempDir())
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	p := cfg.Profiles["default"]
	data, file, err := p.ReadKey(p.KeyPath)
	if err != nil || string(data) != inlineKey || file != filepath.Join(filepath.Dir(path), "tim.pem") {
		t.Errorf("ReadKey = %q, %q, %v", data, file, err)
	}
}

// chef-config's extract_key takes a value starting with -----BEGIN as the
// key itself.
func TestReadKeyTakesInlineKeyContents(t *testing.T) {
	p := Profile{KeyPath: inlineKey}
	data, file, err := p.ReadKey(p.KeyPath)
	if err != nil || string(data) != inlineKey || file != "" {
		t.Errorf("ReadKey = %q, %q, %v; want the inline key and no file", data, file, err)
	}
	if got, err := p.ResolveKeyPath(p.KeyPath); got != "" || err != nil {
		t.Errorf("ResolveKeyPath(inline) = %q, %v; want no path", got, err)
	}
}
