package remote

import (
	"slices"
	"strings"
	"testing"
)

func TestBootstrapCommandAnnouncesItsSteps(t *testing.T) {
	script, err := BootstrapCommand(BootstrapOptions{
		NodeName: "web01", ServerURL: "https://cinc.example.test/organizations/acme", ClientKeyPEM: "KEY",
	})
	if err != nil {
		t.Fatal(err)
	}
	var steps []string
	for line := range strings.Lines(script) {
		if text, ok := strings.CutPrefix(strings.TrimSpace(line), "echo '"); ok {
			if step, ok := BootstrapStep(strings.TrimSuffix(text, "'")); ok {
				steps = append(steps, step)
			}
		}
	}
	want := []string{"Downloading the Cinc Client installer", "Installing Cinc Client", "Configuring Cinc Client", "Running Cinc Client for the first time"}
	if !slices.Equal(steps, want) {
		t.Errorf("steps = %q, want %q\n%s", steps, want, script)
	}
}

func TestBootstrapStepIgnoresOtherOutput(t *testing.T) {
	for _, line := range []string{"", "Converging 2 resources", "==> Installing"} {
		if step, ok := BootstrapStep(line); ok {
			t.Errorf("BootstrapStep(%q) = %q, want none", line, step)
		}
	}
}
