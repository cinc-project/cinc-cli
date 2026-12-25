package remote

import (
	"errors"
	"net"
	"strings"
)

// ServerExec is the command that runs a script from its stdin as root, for
// ServerCheck, ServerScript and ConsoleScript. Like BootstrapExec it keeps the
// script, which holds a password and a private key, off the command line, and
// is single-quoted for whatever login shell sshd starts.
const ServerExec = `sh -c 'umask 077; if [ "$(id -u)" = 0 ]; then as=; ` +
	`elif command -v sudo >/dev/null 2>&1 && sudo -n sh -c : >/dev/null 2>&1; then as="sudo -n"; ` +
	`else echo "` + checkMarker + NeedPasswordlessSudo + `"; exit 1; fi; ` +
	runStdin + `'`

const serverFactMarker = "cinc-server-fact "

// ServerCheck is a script that reports what ServerScript has to know about the
// host. It changes nothing. ParseServerFacts reads its output.
const ServerCheck = `fact() { echo "` + serverFactMarker + `$1 $2"; }
listening() { cat /proc/net/tcp /proc/net/tcp6 2>/dev/null | grep -qiE "^ *[0-9]+: [0-9A-F]+:$1 [0-9A-F]+:[0-9A-F]+ 0A "; }
if command -v apt-get >/dev/null 2>&1; then fact package deb
elif command -v dnf >/dev/null 2>&1; then fact package rpm; fi
fact machine "$(uname -m)"
if [ -d /run/systemd/system ]; then fact systemd yes; fi
if [ -x /usr/bin/cinc-server-ng ]; then fact server installed; fi
if [ -d /usr/lib/cinc-console ]; then fact console installed; fi
if listening 01BB && ! systemctl is-active --quiet cinc-server-ng; then fact busy 443; fi
if listening 20FB && [ ! -e ` + consoleNginxConf + ` ]; then fact busy 8443; fi
`

const consoleNginxConf = "/etc/nginx/conf.d/cinc-console.conf"

// ServerFacts is what ServerCheck found out about a host.
type ServerFacts struct {
	// Package is the kind of package the host installs, deb or rpm, or empty.
	Package string
	// Arch is the processor as package file names have it, amd64 or arm64, or
	// what the host calls it if there are no packages for it.
	Arch    string
	Systemd bool
	// ServerInstalled and ConsoleInstalled say what an earlier run, or
	// somebody else, already installed.
	ServerInstalled, ConsoleInstalled bool
	// Busy has those of the ports 443 and 8443 that another program uses.
	Busy []string
}

// ParseServerFacts reads the output of ServerCheck.
func ParseServerFacts(output string) ServerFacts {
	var f ServerFacts
	for line := range strings.Lines(output) {
		fact, ok := strings.CutPrefix(strings.TrimSpace(line), strings.TrimSpace(serverFactMarker)+" ")
		if !ok {
			continue
		}
		switch key, value, _ := strings.Cut(fact, " "); key {
		case "package":
			f.Package = value
		case "machine":
			f.Arch = map[string]string{"x86_64": "amd64", "aarch64": "arm64"}[value]
			if f.Arch == "" {
				f.Arch = value
			}
		case "systemd":
			f.Systemd = true
		case "server":
			f.ServerInstalled = true
		case "console":
			f.ConsoleInstalled = true
		case "busy":
			f.Busy = append(f.Busy, value)
		}
	}
	return f
}

// ServerOptions describes the server that ServerScript sets up.
type ServerOptions struct {
	// Package is what to install, or nil to use what is installed.
	Package *Package
	// Name is the host name or IP address that clients reach the server at.
	Name       string
	Org        string
	User       string
	Email      string
	Password   string
	UserKeyPEM string
}

// scriptHead starts both scripts. The packages are downloaded by the host, and
// checked against the checksum that this machine got from the release.
const scriptHead = `set -eu
umask 022
export DEBIAN_FRONTEND=noninteractive
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
trap 'exit 143' HUP INT TERM
# A new machine is often still installing updates, which holds the lock.
apt() { LC_ALL=C apt-get -q -o DPkg::Lock::Timeout=300 "$@"; }
# That setting doesn't cover the lock on the package lists.
apt_update() {
  for _ in $(seq 60); do
    out=$(apt update 2>&1) && { echo "$out"; return 0; }
    case $out in *"not get lock"*) sleep 5 ;; *) break ;; esac
  done
  echo "$out" >&2
  return 1
}
add() {
  if command -v apt-get >/dev/null 2>&1; then apt_update && apt install -y "$@"; else dnf install -y "$@"; fi
}
add_release() {
  command -v curl >/dev/null 2>&1 || add curl
  curl -fsSL --retry 3 -o "$work/$2" "$1"
  echo "$3  $work/$2" | sha256sum -c - >/dev/null || { echo "The checksum of $1 is wrong, so we didn't install it." >&2; exit 1; }
  add "$work/$2"
}
open_port() {
  if command -v ufw >/dev/null 2>&1 && ufw status | grep -q '^Status: active'; then ufw allow "$1/tcp"; fi
  if command -v firewall-cmd >/dev/null 2>&1 && firewall-cmd --state >/dev/null 2>&1; then
    firewall-cmd --permanent --add-port="$1/tcp"
    firewall-cmd --reload
  fi
}
`

func (p *Package) installCommand() string {
	return "add_release " + shellQuote(p.URL) + " " + shellQuote(p.File) + " " + shellQuote(p.SHA256)
}

const (
	certificateBegin = "cinc-server-certificate-begin"
	certificateEnd   = "cinc-server-certificate-end"
)

// ServerScript installs cinc-server-ng, starts it and creates an organization
// and its admin. What an earlier run did is left alone, so it can be run again
// after a failure. ServerCertificate finds the certificate in its output.
func ServerScript(o ServerOptions) (string, error) {
	var b strings.Builder
	line := func(s ...string) { b.WriteString(strings.Join(s, "") + "\n") }
	b.WriteString(scriptHead)
	if o.Package != nil {
		line(announce("Installing cinc-server-ng " + o.Package.Version))
		line(o.Package.installCommand())
	}

	altName := "DNS:" + o.Name
	if net.ParseIP(o.Name) != nil {
		altName = "IP:" + o.Name
	}
	line(announce("Starting the server"))
	// The package makes a certificate at the first start, but only for the
	// name the host has for itself, which on a cloud machine is rarely the one
	// others know it by.
	line("name=", shellQuote(o.Name), " altname=", shellQuote(altName))
	line(`tls=/etc/cinc-server-ng/tls
if [ ! -e $tls/server.crt ] && [ ! -e $tls/server.key ]; then
  short=$(uname -n)
  fqdn=$(hostname -f 2>/dev/null || echo "$short")
  cat >"$work/cnf" <<CNF
[req]
prompt = no
distinguished_name = dn
x509_extensions = ext
[dn]
O = cinc-server-ng
CN = $(printf %.64s "$name")
[ext]
basicConstraints = critical, CA:FALSE
keyUsage = critical, digitalSignature, keyEncipherment
extendedKeyUsage = serverAuth
subjectKeyIdentifier = hash
subjectAltName = $altname, DNS:$fqdn, DNS:$short, DNS:localhost, IP:127.0.0.1
CNF
  (umask 077; openssl req -x509 -newkey rsa:2048 -nodes -sha256 -days 3650 -config "$work/cnf" -keyout "$work/key" -out "$work/crt" 2>"$work/log") || { cat "$work/log" >&2; exit 1; }
  install -m 0640 -g cinc-server-ng "$work/key" $tls/server.key
  install -m 0644 "$work/crt" $tls/server.crt
fi
systemctl enable --now cinc-server-ng
open_port 443`)

	line(announce("Creating the organization " + o.Org + " and the user " + o.User))
	line(`mkdir -m 0700 "$work/keys"
umask 077`)
	for _, f := range []struct{ path, content string }{
		{`"$work"/keys/` + shellQuote(o.User+".pem"), strings.TrimRight(o.UserKeyPEM, "\n")},
		{`"$work"/password`, o.Password},
	} {
		if strings.Contains("\n"+f.content+"\n", "\n"+heredocDelimiter+"\n") {
			return "", errors.New("the password can't be " + heredocDelimiter + ", which marks the end of it in the script we send. Pick another.")
		}
		line("cat >", f.path, " <<'", heredocDelimiter, "'\n", f.content, "\n", heredocDelimiter)
	}
	setup := `cinc-server-ng setup --key-dir "$work/keys" --password-file "$work/password" --org ` + shellQuote(o.Org) +
		" --user " + shellQuote(o.User) + " --url " + shellQuote(ServerURL(o.Name))
	if o.Email != "" {
		setup += " --email " + shellQuote(o.Email)
	}
	// After the first empty line, it says what to do next by hand.
	line(setup, ` >"$work/setup"`, "\n", `sed '/^$/,$d' "$work/setup"`)
	line("if [ -e $tls/server.crt ]; then echo ", certificateBegin, "; cat $tls/server.crt; echo ", certificateEnd, "; fi")
	return b.String(), nil
}

// ServerURL is the address of a server that clients know by name, which may be
// an IP address.
func ServerURL(name string) string {
	if strings.Contains(name, ":") {
		name = "[" + name + "]"
	}
	return "https://" + name
}

// ServerCertificate returns the PEM certificate in the output of ServerScript,
// or "" if there is none.
func ServerCertificate(output string) string {
	_, rest, ok := strings.Cut(output, certificateBegin+"\n")
	if !ok {
		return ""
	}
	pem, _, _ := strings.Cut(rest, certificateEnd)
	return pem
}

// ConsoleScript adds cinc-console to a host that ServerScript set up, with
// nginx in front of it for HTTPS on port 8443. pkg is nil if the console is
// installed already.
func ConsoleScript(pkg *Package) string {
	var b strings.Builder
	line := func(s string) { b.WriteString(s + "\n") }
	b.WriteString(scriptHead)
	if pkg != nil {
		line(announce("Installing the web console " + pkg.Version))
		line(pkg.installCommand())
	}
	line(announce("Starting the web console"))
	line(`systemctl enable cinc-console
systemctl restart cinc-console
command -v nginx >/dev/null 2>&1 || add nginx
[ -e ` + consoleNginxConf + ` ] || install -m 0644 /usr/share/cinc-console/nginx.conf ` + consoleNginxConf + `
if command -v getenforce >/dev/null 2>&1 && [ "$(getenforce)" = Enforcing ]; then setsebool -P httpd_can_network_connect on; fi
systemctl enable nginx
systemctl restart nginx
open_port 8443
tries=0
until curl -fsk -o /dev/null https://127.0.0.1:8443/; do
  tries=$((tries + 1))
  if [ $tries -ge 30 ]; then
    echo "The web console didn't start. Its log ends with:" >&2
    journalctl -u cinc-console -n 20 --no-pager >&2
    exit 1
  fi
  sleep 1
done`)
	return b.String()
}
