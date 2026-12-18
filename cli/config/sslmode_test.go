package config

import (
	"strings"
	"testing"
)

// chef-config strips an optional leading colon from ssl_verify_mode, so
// "verify_none" and ":verify_none" mean the same thing to knife.
func TestParseSSLVerifyModeAcceptsBothSpellings(t *testing.T) {
	for in, want := range map[string]string{
		"":             "",
		":verify_peer": ":verify_peer",
		"verify_peer":  ":verify_peer",
		":verify_none": ":verify_none",
		"verify_none":  ":verify_none",
	} {
		got, err := ParseSSLVerifyMode(in)
		if err != nil || got != want {
			t.Errorf("ParseSSLVerifyMode(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, bad := range []string{"bogus", "none", "::verify_none", "VERIFY_NONE"} {
		if _, err := ParseSSLVerifyMode(bad); err == nil || !strings.Contains(err.Error(), ":verify_peer") {
			t.Errorf("ParseSSLVerifyMode(%q) = %v, want an error naming the accepted values", bad, err)
		}
	}
}

func TestSkipsTLSVerifyAcceptsBothSpellings(t *testing.T) {
	for mode, want := range map[string]bool{"": false, ":verify_peer": false, "verify_peer": false, ":verify_none": true, "verify_none": true, "bogus": false} {
		if got := (Profile{SSLVerifyMode: mode}).SkipsTLSVerify(); got != want {
			t.Errorf("SkipsTLSVerify(%q) = %v, want %v", mode, got, want)
		}
	}
}

func TestConfigValidateAcceptsSSLVerifyModeWithoutColon(t *testing.T) {
	cfg := &Config{Profiles: map[string]Profile{"default": {
		ClientName: "tim", KeyPath: "/k.pem", ServerURL: "https://x", Org: "acme", SSLVerifyMode: "verify_none",
	}}}
	if issues := cfg.Validate(); len(issues) != 0 {
		t.Errorf("Validate() = %#v, want none", issues)
	}
}

func TestNewProfileRejectsUnknownSSLVerifyMode(t *testing.T) {
	if _, err := NewProfile("https://x.example/organizations/acme", "tim", "/k.pem", "bogus", ""); err == nil {
		t.Error("NewProfile accepted ssl_verify_mode bogus")
	}
	p, err := NewProfile("https://x.example/organizations/acme", "tim", "/k.pem", "verify_none", "")
	if err != nil || p.SSLVerifyMode != ":verify_none" {
		t.Errorf("NewProfile(verify_none) = %q, %v; want the canonical :verify_none", p.SSLVerifyMode, err)
	}
}
