package config

import (
	"os"
	"strings"
	"testing"
)

// chef-config takes node_name as the client name when client_name isn't
// set, so a knife profile written that way has to work in cinc too.
func TestLoadReadsNodeNameWhenClientNameIsUnset(t *testing.T) {
	cfg, err := Load(writeConfig(t, `
[default]
node_name       = "tim"
client_key      = "/keys/tim.pem"
cinc_server_url = "https://cinc.example.com/organizations/acme"
`))
	if err != nil {
		t.Fatal(err)
	}
	p, err := cfg.Profile("default")
	if err != nil {
		t.Fatal(err)
	}
	if p.ClientName != "tim" {
		t.Errorf("ClientName = %q, want node_name's tim", p.ClientName)
	}
	if err := p.Validate(); err != nil {
		t.Errorf("Validate: %v", err)
	}
	if issues := cfg.Validate(); len(issues) != 0 {
		t.Errorf("Config.Validate() = %#v, want none", issues)
	}
}

// client_name is the canonical key, so it wins when both are set. (knife
// refuses such a profile; config validate warns about it.)
func TestLoadPrefersClientNameOverNodeName(t *testing.T) {
	cfg, err := Load(writeConfig(t, "[default]\nclient_name = \"tim\"\nnode_name = \"workstation\"\nclient_key = \"/k.pem\"\n"))
	if err != nil {
		t.Fatal(err)
	}
	p := cfg.Profiles["default"]
	if p.ClientName != "tim" {
		t.Errorf("ClientName = %q, want client_name's tim", p.ClientName)
	}
	if !p.HasClientNameAndNodeName() {
		t.Error("HasClientNameAndNodeName() = false, want true")
	}
}

// Rewriting a profile that names its client with node_name keeps it that
// way. Adding client_name beside it would leave a profile knife refuses.
func TestWriteProfileKeepsNodeNameForm(t *testing.T) {
	path := writeConfig(t, `
[default]
node_name       = "tim"
client_key      = "/keys/tim.pem"
cinc_server_url = "https://cinc.example.com/organizations/acme"
`)
	if err := UpdateProfile(path, "default", func(p *Profile) error {
		p.ClientName = "anna"
		return nil
	}); err != nil {
		t.Fatalf("UpdateProfile: %v", err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if body := string(raw); strings.Contains(body, "client_name") || !strings.Contains(body, `node_name = "anna"`) {
		t.Errorf("want node_name updated and no client_name added:\n%s", body)
	}
}
