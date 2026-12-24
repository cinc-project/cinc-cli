package remote

import (
	"strings"
	"testing"
	"time"
)

func scheduleOptions(interval time.Duration) BootstrapOptions {
	return BootstrapOptions{
		NodeName: "web01", ServerURL: "https://cinc.example.test/organizations/acme",
		ClientKeyPEM: "KEY", Sudo: true, Interval: interval,
	}
}

// TestBootstrapCommandSchedulesCincClient pins the unit names and settings to
// those Cinc Client's own chef_client_systemd_timer resource writes, so a
// cookbook that uses it takes over this schedule instead of adding a second.
func TestBootstrapCommandSchedulesCincClient(t *testing.T) {
	script, err := BootstrapCommand(scheduleOptions(30 * time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	wantAll(t, "script", script,
		"sudo tee '/etc/systemd/system/cinc-client.service'",
		"Type=oneshot",
		"ExecStart=/usr/bin/cinc-client -c /etc/cinc/client.rb",
		"SuccessExitStatus=3 213 35 37 41",
		"sudo tee '/etc/systemd/system/cinc-client.timer'",
		"OnBootSec=1min", "OnUnitActiveSec=1800s", "RandomizedDelaySec=300s",
		"WantedBy=timers.target",
		"sudo systemctl daemon-reload",
		"sudo systemctl enable --now cinc-client.timer",
	)
	run := strings.Index(script, "cinc-client -j")
	if strings.Index(script, "/run/systemd/system") > strings.Index(script, "curl") {
		t.Error("a host without systemd should be turned away before anything is installed")
	}
	if strings.Index(script, "enable --now") < run {
		t.Error("the schedule should start only after the first run has worked")
	}
}

func TestBootstrapCommandSchedulesNothingByDefault(t *testing.T) {
	script, err := BootstrapCommand(scheduleOptions(0))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(script, "systemd") || strings.Contains(script, "systemctl") {
		t.Errorf("no interval was given, but the script sets up a schedule:\n%s", script)
	}
}

// TestShortIntervalsGetAShorterSplay keeps the random delay, which spreads a
// fleet's runs out, from dwarfing the interval itself.
func TestShortIntervalsGetAShorterSplay(t *testing.T) {
	script, err := BootstrapCommand(scheduleOptions(4 * time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	wantAll(t, "script", script, "OnUnitActiveSec=240s", "RandomizedDelaySec=120s")
}

func TestValidateBootstrapOptionsRejectsOddIntervals(t *testing.T) {
	for _, d := range []time.Duration{-time.Minute, time.Second, 59 * time.Second} {
		if err := ValidateBootstrapOptions(scheduleOptions(d)); err == nil || !strings.Contains(err.Error(), "--interval") {
			t.Errorf("interval %s: err = %v, want one naming --interval", d, err)
		}
	}
}
