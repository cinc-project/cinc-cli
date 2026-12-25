## cinc server create

Install a Cinc Server on a host, ready to use from here

### Synopsis

Install cinc-server-ng on a Linux host over SSH, create an organization and a
user who manages it, and set up a profile here that uses it. Then every cinc
command works, and "cinc node bootstrap" adds your first node.

We ask whether you want the web console on the same host too. It's served on port
8443, and you log in to it with the user's name and password. In a script, pass
--console with --user-password, or --no-console.

The host needs Debian 12 or later, Ubuntu 22.04 or later, or release 8 or later
of Red Hat Enterprise Linux, Rocky or Alma, and access to the internet. We log in
as root, or as a user that can run sudo without a password. If a firewall is
running on the host, we open port 443, and 8443 for the console. A firewall your
cloud provider runs is up to you.

This machine and your nodes reach the server by the name you give here. If they
know it by another one, pass that with --server-name.

The user's private key is made on this machine, and saved as ~/.cinc/<user>.pem.
The server gets a self-signed certificate. We fetch it over SSH and trust it here,
so there's nothing to compare. With --no-host-key-verify, SSH doesn't prove
that, so we ask you first.

If something fails, fix it and run the same command again. It carries on from
where it stopped.

```
cinc server create [user@]<host> [flags]
```

### Examples

Set up a server, and answer what else we need to know.

```bash
cinc server create root@chef.example.com
```

Set up a server with the web console without being asked anything.

```bash
cinc server create root@chef.example.com --org myorg --user alice --console --user-password 'pick-a-good-one'
```

### Options

```
      --console[=true|false]              install the web console too
      --console-version string            version of the web console to install (default: the latest, or the one that's installed)
      --email string                      the user's email address
  -h, --help[=true|false]                 help for create
      --host-key-verify[=true|false]      verify SSH host keys using known_hosts (default true)
      --key-file string                   where to save the user's private key (default ~/.cinc/<user>.pem)
      --no-console[=true|false]           don't install the web console, and don't ask
      --no-host-key-verify[=true|false]   disable SSH host key verification
      --org string                        short name of the organization to create, used in its URL
      --server-name string                host name or IP address that you and your nodes reach the server at (default: the host)
      --server-version string             version of cinc-server-ng to install (default: the latest, or the one that's installed)
      --ssh-agent[=true|false]            use SSH agent authentication (default true)
      --ssh-agent-socket string           SSH agent socket path
      --ssh-identity-file string          SSH private key to log in with (default: your SSH agent, then ~/.ssh/id_ed25519, id_ecdsa and id_rsa)
      --ssh-password string               SSH password
      --ssh-port int                      SSH port (default 22)
      --ssh-timeout duration              SSH connection timeout (default 30s)
      --ssh-user string                   SSH user
      --user string                       name of the user to create, who manages the organization
      --user-password string              the user's password, for the web console (we ask for it if omitted)
  -v, --verbose[=true|false]              show everything the host prints, not just each step
```

### Options inherited from parent commands

```
      --config string    path to the Cinc credentials file (default ~/.cinc/credentials)
      --format string    output format: human or json (default "human")
      --profile string   credentials profile to use (default: $CINC_PROFILE, then $CHEF_PROFILE, then "default")
```

### SEE ALSO

* [cinc server](cinc_server.md)	 - Set up a Cinc Server

