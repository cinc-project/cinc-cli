package config

import (
	"os"
	"strings"
	"testing"
)

// knifeSharedConfig is a credentials file chef-config 19 reads without
// complaint: a top-level setting, the global default_secrets_provider table,
// and a profile whose client_key comes from a secrets provider.
const knifeSharedConfig = `
editor = "vim"

[default_secrets_provider]
name     = "hashicorp-vault"
endpoint = "https://vault.example.com:8200"

[default]
client_name     = "tim"
client_key      = "/keys/tim.pem"
chef_server_url = "https://chef.example.com/organizations/acme"

[prod]
client_name     = "tim"
client_key      = { secret = "kv/tim", field = "key" }
chef_server_url = "https://prod.example.com/organizations/acme"
`

func TestLoadIgnoresSettingsOutsideProfiles(t *testing.T) {
	cfg, err := Load(writeConfig(t, knifeSharedConfig))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if _, ok := cfg.Profiles["default_secrets_provider"]; ok {
		t.Error("default_secrets_provider was loaded as a profile")
	}
	if _, ok := cfg.Profiles["editor"]; ok {
		t.Error("the top-level editor setting was loaded as a profile")
	}
	p, err := cfg.Profile("default")
	if err != nil {
		t.Fatalf("Profile(default): %v", err)
	}
	if p.ClientName != "tim" || p.KeyPath != "/keys/tim.pem" || p.Org != "acme" {
		t.Errorf("default = %+v", p)
	}
	if err := p.Validate(); err != nil {
		t.Errorf("default.Validate: %v", err)
	}
}

func TestLoadFailsOnlyTheProfileThatUsesASecretsProvider(t *testing.T) {
	path := writeConfig(t, knifeSharedConfig)
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	_, err = cfg.Profile("prod")
	if err == nil {
		t.Fatal("Profile(prod) succeeded, want an error for the secrets-provider client_key")
	}
	for _, want := range []string{`"prod" profile`, path, "client_key", "secrets provider"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error should mention %q, got:\n%s", want, err)
		}
	}
	if err := cfg.Profiles["prod"].Validate(); err == nil {
		t.Error("prod.Validate() = nil, want the load error")
	}
	if !hasValidationIssue(cfg.Validate(), "prod", "client_key") {
		t.Errorf("Validate() = %#v, want a client_key issue for prod", cfg.Validate())
	}
	if hasValidationIssue(cfg.Validate(), "default", "client_key") {
		t.Errorf("Validate() = %#v, want default clean", cfg.Validate())
	}
}

func TestLoadFailsOnlyTheProfileWithAWrongKindOfValue(t *testing.T) {
	cfg, err := Load(writeConfig(t, `
[default]
client_name     = "tim"
client_key      = "/keys/tim.pem"
cinc_server_url = "https://cinc.example.com/organizations/acme"

[broken]
client_name = 42
`))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if _, err := cfg.Profile("default"); err != nil {
		t.Errorf("Profile(default): %v", err)
	}
	_, err = cfg.Profile("broken")
	if err == nil || !strings.Contains(err.Error(), "client_name") || !strings.Contains(err.Error(), "line 8") {
		t.Errorf("Profile(broken) = %v, want an error naming client_name on line 8", err)
	}
}

// A profile setting above the first [profile] header usually means a
// missing header. chef would silently ignore it; we say so instead.
func TestLoadRejectsAProfileSettingOutsideAnyProfile(t *testing.T) {
	_, err := Load(writeConfig(t, "\n\nclient_name = \"tim\"\n\n[default]\nclient_key = \"/k.pem\"\n"))
	if err == nil || !strings.Contains(err.Error(), "line 3 sets client_name outside any profile") {
		t.Fatalf("Load = %v, want the stray client_name on line 3 reported", err)
	}
}

func TestWriteProfileKeepsSettingsOutsideProfiles(t *testing.T) {
	path := writeConfig(t, knifeSharedConfig)
	if err := WriteProfile(path, "staging", Profile{
		ServerURL: "https://staging.example.com", Org: "acme", ClientName: "tim", KeyPath: "/keys/tim.pem",
	}); err != nil {
		t.Fatalf("WriteProfile: %v", err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	body := string(raw)
	for _, want := range []string{`editor = "vim"`, "[default_secrets_provider]", `name = "hashicorp-vault"`, `secret = "kv/tim"`} {
		if !strings.Contains(body, want) {
			t.Errorf("WriteProfile dropped %s\nfile:\n%s", want, body)
		}
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load rewritten file: %v\n%s", err, body)
	}
	if _, err := cfg.Profile("staging"); err != nil {
		t.Errorf("Profile(staging): %v", err)
	}
	if _, err := cfg.Profile("prod"); err == nil {
		t.Error("prod should still report its secrets-provider client_key")
	}
}

// Rewriting a profile we couldn't read would replace the values we
// couldn't model, so UpdateProfile refuses and says why.
func TestUpdateProfileRefusesAProfileItCannotRead(t *testing.T) {
	path := writeConfig(t, knifeSharedConfig)
	err := UpdateProfile(path, "prod", func(p *Profile) error {
		p.SupermarketSite = "https://supermarket.example.com"
		return nil
	})
	if err == nil || !strings.Contains(err.Error(), "secrets provider") {
		t.Fatalf("UpdateProfile = %v, want the secrets-provider error", err)
	}
	raw, _ := os.ReadFile(path)
	if !strings.Contains(string(raw), `secret = "kv/tim"`) {
		t.Errorf("the prod profile was rewritten:\n%s", raw)
	}
}

func TestValidateNamesTheKeyWithTheWrongKindOfValue(t *testing.T) {
	cfg, err := Load(writeConfig(t, "[broken]\nclient_name = 42\n"))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if !hasValidationIssue(cfg.Validate(), "broken", "client_name") {
		t.Errorf("Validate() = %#v, want a client_name issue", cfg.Validate())
	}
}
