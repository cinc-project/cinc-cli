package suite

import "testing"

func TestTargetSerial(t *testing.T) {
	tgt := Target{Serial: []string{"orgs/", "acls/node"}}
	for name, want := range map[string]bool{
		"orgs/lifecycle": true,
		"acls/node":      true,
		"acls/node-read": false,
		"orgsx/a":        false,
		"users/create":   false,
	} {
		if got := tgt.serial(name); got != want {
			t.Errorf("serial(%q) = %v, want %v", name, got, want)
		}
	}
}

func TestCheckSerialRejectsUnknownEntries(t *testing.T) {
	names := []string{"orgs/lifecycle", "acls/node"}
	if err := (Target{Serial: []string{"orgs/", "acls/node"}}).checkSerial(names); err != nil {
		t.Errorf("valid entries rejected: %v", err)
	}
	if err := (Target{Serial: []string{"org/"}}).checkSerial(names); err == nil {
		t.Error("an entry matching no case was accepted")
	}
}
