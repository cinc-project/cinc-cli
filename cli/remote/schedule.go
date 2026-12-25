package remote

import (
	"fmt"
	"time"
)

// maxSplay is the longest random delay added to each scheduled run, so that a
// fleet doesn't reach the server all at once. It is the default of
// chef_client_systemd_timer.
const maxSplay = 5 * time.Minute

// needsSystemd stops the bootstrap script on a host where scheduleCommands
// can't work.
const needsSystemd = `[ -d /run/systemd/system ] || { echo "--interval needs systemd, which this host isn't running. Bootstrap without --interval and schedule cinc-client another way, such as cron." >&2; exit 1; }`

// scheduleCommands sets up a systemd timer that runs Cinc Client every
// interval. The units have the names and settings that Cinc Client's
// chef_client_systemd_timer resource gives them, so a cookbook that uses it
// takes this schedule over rather than adding a second one.
func scheduleCommands(prefix string, interval time.Duration) ([]string, error) {
	splay := min(maxSplay, interval/2)
	service, err := writeFileCommand(prefix, "/etc/systemd/system/cinc-client.service", `[Unit]
Description=Cinc Client periodic execution
After=network.target auditd.service

[Service]
Type=oneshot
ExecStart=/usr/bin/cinc-client -c /etc/cinc/client.rb
SuccessExitStatus=3 213 35 37 41

[Install]
WantedBy=multi-user.target`)
	if err != nil {
		return nil, err
	}
	timer, err := writeFileCommand(prefix, "/etc/systemd/system/cinc-client.timer", fmt.Sprintf(`[Unit]
Description=Cinc Client periodic execution

[Timer]
OnBootSec=1min
OnUnitActiveSec=%.0fs
RandomizedDelaySec=%.0fs

[Install]
WantedBy=timers.target`, interval.Seconds(), splay.Seconds()))
	if err != nil {
		return nil, err
	}
	return []string{
		service,
		timer,
		prefix + "systemctl daemon-reload",
		prefix + "systemctl enable --now cinc-client.timer",
	}, nil
}
