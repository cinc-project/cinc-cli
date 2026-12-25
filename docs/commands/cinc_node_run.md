## cinc node run

Run Cinc Client on nodes now

### Synopsis

Run Cinc Client on nodes now, instead of waiting for their next scheduled run.

Name the nodes, or give one search query, such as role:web. Each line a node
prints is shown as it arrives, with the host name in front.

We connect to Windows nodes over WinRM and to all others over SSH, going by the
platform each node last reported. To use one of them for every node, pass
--protocol. With --skip-search we don't know the platform, so we use SSH unless
you pass --protocol winrm.

Over SSH, the user has to be root or able to run sudo without a password. Over
WinRM, it has to be an administrator. We ask for the WinRM password, or take it
from the CINC_WINRM_PASSWORD environment variable.

WinRM messages are always encrypted, but only --winrm-ssl checks who the host is
before logging in. Without it, an impostor can use the login to try to guess the
password, so on a network you don't trust, use --winrm-ssl.

```
cinc node run <node|search-query>... [flags]
```

### Examples

Run Cinc Client on one node.

```bash
cinc node run web01 --ssh-user ubuntu
```

Run it on every node in a policy group, 20 at a time.

```bash
cinc node run policy_group:prod --ssh-user ubuntu --concurrency 20
```

See what a run would change on a Windows node, without changing anything.

```bash
cinc node run win01 --winrm-user Administrator --why-run
```

### Options

```
      --attribute string                    node attribute used as the host to connect to (default "fqdn")
      --concurrency int                     how many nodes to run on at the same time (default 10)
      --exit-on-error[=true|false]          stop starting runs on more nodes after the first failure
  -h, --help[=true|false]                   help for run
      --host-key-verify[=true|false]        verify SSH host keys using known_hosts (default true)
      --no-host-key-verify[=true|false]     disable SSH host key verification
      --no-winrm-cert-verify[=true|false]   accept any certificate with --winrm-ssl
      --protocol string                     how to connect: ssh, winrm, or auto to go by each node's platform (default "auto")
      --skip-search[=true|false]            treat the arguments as host names to connect to, not as nodes on the Cinc Server
      --ssh-agent[=true|false]              use SSH agent authentication (default true)
      --ssh-agent-socket string             SSH agent socket path
      --ssh-identity-file string            SSH private key to log in with (default: your SSH agent, then ~/.ssh/id_ed25519, id_ecdsa and id_rsa)
      --ssh-password string                 SSH password
      --ssh-port int                        SSH port (default 22)
      --ssh-timeout duration                SSH connection timeout (default 30s)
      --ssh-user string                     SSH user
      --why-run[=true|false]                show what Cinc Client would change, without changing anything
      --winrm-ca-file string                PEM file of the CA to trust with --winrm-ssl (default: the CAs this system trusts)
      --winrm-password string               WinRM password (default: $CINC_WINRM_PASSWORD, or we ask)
      --winrm-port int                      WinRM port (default 5985, or 5986 with --winrm-ssl)
      --winrm-ssl[=true|false]              connect to WinRM over HTTPS, and check the host's certificate
      --winrm-user string                   WinRM user, such as Administrator or DOMAIN\user
```

### Options inherited from parent commands

```
      --config string    path to the Cinc credentials file (default ~/.cinc/credentials)
      --format string    output format: human or json (default "human")
      --profile string   credentials profile to use (default: $CINC_PROFILE, then $CHEF_PROFILE, then "default")
```

### SEE ALSO

* [cinc node](cinc_node.md)	 - Manage nodes on the Cinc Server

