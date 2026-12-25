## cinc node bootstrap

Bootstrap a node with Cinc Client over SSH

### Synopsis

Install Cinc Client on a host over SSH, register the host with the Cinc Server
as a node, and run Cinc Client once.

To log in, we use the key in --ssh-identity-file if you name one, and otherwise
your SSH agent and the usual keys in ~/.ssh (id_ed25519, id_ecdsa, id_rsa), or
--ssh-password. If the host isn't in your known_hosts file, we show you its key
and ask whether to trust it; without a terminal to ask on, it has to be there
already. The host needs curl, and has to let the SSH user run sudo without a
password.

We check all of that before changing anything. If the install fails, or you
interrupt it with Ctrl-C, we remove the client we registered, so you can run the
same command again.

We say what each step is as it starts. Pass --verbose to follow everything the
host prints, including the first Cinc Client run.

With --interval, a systemd timer keeps running Cinc Client after that first
run. A cookbook that uses the chef_client_systemd_timer resource takes the timer
over. Without --interval, Cinc Client doesn't run again until something starts
it.

```
cinc node bootstrap [target] [flags]
```

### Examples

Bootstrap a host with a first-run run-list.

```bash
cinc node bootstrap web01.example.com --ssh-user ubuntu --run-list 'recipe[base]'
```

Bootstrap a host managed by a Policyfile policy group.

```bash
cinc node bootstrap web01.example.com --ssh-user ubuntu --policy-name base --policy-group prod
```

Bootstrap a host and keep running Cinc Client on it every half hour.

```bash
cinc node bootstrap web01.example.com --ssh-user ubuntu --run-list 'recipe[base]' --interval 30m
```

### Options

```
      --bootstrap-url string              Cinc install script URL (default "https://omnitruck.cinc.sh/install.sh")
      --bootstrap-version string          Cinc Client version to install
      --dry-run[=true|false]              print the bootstrap script without creating a client or connecting
      --environment string                first run environment (default "_default")
  -h, --help[=true|false]                 help for bootstrap
      --host-key-verify[=true|false]      verify SSH host keys using known_hosts (default true)
      --interval duration                 keep running Cinc Client this often, such as 30m, with a systemd timer (default: run it once)
      --no-host-key-verify[=true|false]   disable SSH host key verification
      --node-name string                  node name to configure on the Cinc Server (default target host)
      --policy-group string               policy group for first run
      --policy-name string                policyfile name for first run
      --run-list string                   comma-separated first run-list
      --ssh-agent[=true|false]            use SSH agent authentication (default true)
      --ssh-agent-socket string           SSH agent socket path
      --ssh-identity-file string          SSH private key to log in with (default: your SSH agent, then ~/.ssh/id_ed25519, id_ecdsa and id_rsa)
      --ssh-password string               SSH password
      --ssh-port int                      SSH port (default 22)
      --ssh-timeout duration              SSH connection timeout (default 30s)
      --ssh-user string                   SSH user
      --sudo[=true|false]                 run bootstrap commands through sudo (default true)
  -v, --verbose[=true|false]              show everything the host prints, not just each step
```

### Options inherited from parent commands

```
      --config string    path to the Cinc credentials file (default ~/.cinc/credentials)
      --format string    output format: human or json (default "human")
      --profile string   credentials profile to use (default: $CINC_PROFILE, then $CHEF_PROFILE, then "default")
```

### SEE ALSO

* [cinc node](cinc_node.md)	 - Manage nodes on the Cinc Server

