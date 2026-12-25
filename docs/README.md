# Using cinc

This directory holds the user-facing documentation for the `cinc`
command-line tool. The top-level project [`README`](../README.md)
covers install and a short overview; this page goes into how to
actually use `cinc` day-to-day.

## Getting started

Three steps to your first successful command:

**1. Install the binary.** Follow [Install](../README.md#install) in the
project README, which has commands for Linux and macOS.

**2. Point cinc at your server.** Don't have one yet?
[Set one up](#setting-up-a-server) with `cinc server create`, which also does
this step. Already have a Chef
`~/.chef/credentials`? See [Migrating from Chef](migrating-from-chef.md).
`cinc` can migrate it for you on first run, or read it in place with
`--config ~/.chef/credentials`. Otherwise, run the interactive
configurator:

```sh
cinc config create
```

It prompts for the server URL (including the `/organizations/<org>`
segment), the client name, and the path to the client's PEM private
key, then writes `~/.cinc/credentials`. If your server has a self-signed
certificate, it shows you the certificate and asks whether to trust it. Pass `--profile staging`
(or any name) to set up additional profiles next to the default. For
the full credentials reference, see
[Configuring cinc](configuration.md).

**3. Verify and use it.** Sanity-check the profile, then run your
first command:

```sh
cinc config validate     # parse the file and ping the server
cinc node list           # list nodes on the configured server
```

If `validate` reports a problem, `cinc config create` will let
you fix it. (`Cannot find org` means you're connected, but the
organization in your server URL doesn't exist yet: create it with
`cinc org create`.) From here, every other command follows the same
noun-verb grammar described below.

## Where to find what

- **[`configuration.md`](configuration.md)**: the definitive
  configuration reference covering every credentials key, multiple
  profiles, profile selection, encrypted data bag secrets, Supermarket
  upload identities, and the `cinc config` commands.
- **[`migrating-from-chef.md`](migrating-from-chef.md)**: for knife and
  Chef Workstation users, covering how to reuse your existing
  `~/.chef/credentials`, the chef/cinc key duality, and how knife
  commands map onto cinc.
- **[`commands/`](commands/)**: auto-generated reference for every
  command and flag, regenerated from the live cobra command tree on
  every push to `main`. Start at [`commands/cinc.md`](commands/cinc.md)
  for the root command, or jump straight to a resource:
  - [`cinc client`](commands/cinc_client.md): API clients
    (`create`, `delete`, `edit`, `list`, `show`)
  - [`cinc config`](commands/cinc_config.md): local configuration
    (`create`, `validate`)
  - [`cinc cookbook`](commands/cinc_cookbook.md): cookbooks
    (`delete`, `list`, `show`, `upload`)
  - [`cinc databag`](commands/cinc_databag.md): data bags
    (`create`, `delete`, `list`, `show`, `item delete`, `item edit`,
    `item list`, `item show`)
  - [`cinc environment`](commands/cinc_environment.md): environments
    (`create`, `delete`, `edit`, `list`, `show`)
  - [`cinc explore`](commands/cinc_explore.md): a k9s-style terminal UI
    for the whole server (browse, view, edit, create, delete, download)
  - [`cinc group`](commands/cinc_group.md): ACL groups
    (`create`, `delete`, `edit`, `list`, `member add`, `member remove`, `show`)
  - [`cinc node`](commands/cinc_node.md): nodes
    (`bootstrap`, `create`, `delete`, `edit`, `list`, `policy-set`,
    `run`, `run-list`, `show`, `ssh`, `status`, `tag`)
  - [`cinc org`](commands/cinc_org.md): organizations, their members and
    invitations (`create`, `delete`, `edit`, `list`, `show`, `member`, `invite`)
  - [`cinc policy`](commands/cinc_policy.md): Policyfile policies
    (`clean`, `create`, `delete`, `diff`, `export`, `install`, `list`,
    `push`, `show`)
  - [`cinc policy-group`](commands/cinc_policy-group.md): policy groups
    (`delete`, `list`, `show`)
  - [`cinc role`](commands/cinc_role.md): roles
    (`create`, `delete`, `edit`, `list`, `show`)
  - [`cinc search`](commands/cinc_search.md): search the server for
    nodes, roles, environments, clients, or data bag items
  - [`cinc server`](commands/cinc_server.md): install a Cinc Server
    (`create`)
  - [`cinc server-admin`](commands/cinc_server-admin.md): who can manage
    every user on the server (`add`, `list`, `remove`); cinc-server-ng only
  - [`cinc supermarket`](commands/cinc_supermarket.md): cookbooks on
    Chef Supermarket (`download`, `explore`, `list`, `search`, `share`,
    `show`)
  - [`cinc user`](commands/cinc_user.md): global users
    (`create`, `delete`, `edit`, `list`, `password`, `show`)
  - [`cinc version`](commands/cinc_version.md): version info
- **[`dev/`](dev/)**: design background covering the command taxonomy and
  internal architecture. Read these when changing the shape of the
  CLI, not when learning to use it.

## The noun-verb grammar

Every server interaction in `cinc` has the same shape:

```
cinc <noun> <verb> [args] [flags]
```

The **noun** is the resource type (`node`, `role`, `cookbook`, …) and
the **verb** is the action you want to take on it. The core verbs
(`list`, `create`, `delete`, and eventually `show`, `edit`) mean the
same thing on every noun, so learning one resource teaches you the
others:

```sh
cinc node list
cinc role list
cinc cookbook list
```

all return the names of that resource type on the server, sorted.

A handful of commands take additional arguments or flags that don't
generalize: `cinc client create` returns a freshly generated private
key, `cinc cookbook delete` requires both a name and a version because
the server identifies a cookbook by both. Those quirks are documented
on each command's reference page under [`commands/`](commands/).

## Talking to multiple servers with profiles

`cinc` reads credentials from a TOML file (default
`~/.cinc/credentials`; override with `--config`). Each top-level
section in that file is a **profile**, a named bundle of server URL,
client identity, and signing key:

```toml
[default]
cinc_server_url = "https://cinc.example.com/organizations/acme"
client_name     = "tim"
client_key      = "/keys/tim.pem"

[staging]
cinc_server_url = "https://staging.example.com/organizations/acme-staging"
client_name     = "tim"
client_key      = "/keys/staging.pem"
ssl_verify_mode = ":verify_none"
```

Pick a profile per command with `--profile`, or set `CINC_PROFILE`
(falling back to `CHEF_PROFILE`) to make a choice sticky for the
shell:

```sh
cinc node list                     # uses [default]
cinc node list --profile staging   # uses [staging]
CINC_PROFILE=staging cinc role list
```

`cinc` accepts the Chef-prefixed forms (`chef_server_url`,
`CHEF_PROFILE`) as well, so an existing `~/.chef/credentials` works
unchanged. When both prefixes are set on the same key, the
cinc-prefixed value wins.

## Output formats

Every command honors `--format`. `human` (the default) is meant for
terminals and pipelines into common UNIX tools; `json` is the
machine-readable form.

```sh
$ cinc node list
db01
web01
web02

$ cinc node list --format json
[
  "db01",
  "web01",
  "web02"
]
```

Use `json` to drive further processing (`jq` and friends); leave
the flag off when you're driving the CLI interactively.

## Common workflows

### Setting up a server

If you don't have a Cinc Server yet, give `cinc` a Linux host that it can log in
to as root, or as a user who can run `sudo` without a password:

```sh
cinc server create root@chef.example.com
```

It asks for the name of your organization, your user name, and whether you want
the web console too. Then it installs
[cinc-server-ng](https://github.com/cinc-project/cinc-server-ng), starts it,
creates both and writes a profile that uses it. `cinc node list` works right
away, and you can bootstrap your first node.

- **The host** needs Debian 12, Ubuntu 22.04, or Red Hat Enterprise Linux, Rocky or
  Alma 8, or a later release of one of them.
- **Its name** has to lead to the host from this machine and from your nodes. If
  that's another name than the one you log in with, pass it with `--server-name`.
- **Ports** 443 and, for the console, 8443 are opened in a firewall on the host.
  Open them yourself in one that your cloud provider runs.
- **If something fails**, fix it and run the same command again. That's also how
  to add the console later.

### Inspecting what's on the server

```sh
cinc node list
cinc role list
cinc environment list
cinc client list
cinc cookbook list
cinc databag list
```

### Bootstrapping a node

`cinc node bootstrap` installs Cinc Client on a machine over SSH or WinRM,
registers it with your server and does a first run:

```sh
cinc node bootstrap web01.example.com --ssh-user ubuntu --node-name web01 \
  --run-list 'recipe[base]' --interval 30m
cinc node status
```

For a node managed by a Policyfile, pass `--policy-name` and
`--policy-group` in place of `--run-list`.

Before you run it, check that:

- **`cinc` can log in.** It tries your SSH agent, then `id_ed25519`,
  `id_ecdsa` and `id_rsa` in `~/.ssh`. Name another key with
  `--ssh-identity-file`, or use `--ssh-password`. A key with a passphrase
  has to be in the agent.
- **You can recognize the host.** The first time you connect to it, `cinc`
  shows its host key and asks whether to trust it. In a script there's
  nobody to ask, so add the key to `~/.ssh/known_hosts` beforehand.
- **The node is ready.** It needs `curl`, and the SSH user must be able to
  run `sudo` without a password. (Logging in as root? Pass `--sudo=false`.)

For a Windows host, pass `--winrm-user` in place of the SSH options:

```sh
cinc node bootstrap win01.example.com --winrm-user Administrator --node-name win01 \
  --run-list 'recipe[base]' --interval 30m
```

It connects over WinRM, which has to be on: run `Enable-PSRemoting -Force` in an
administrator's PowerShell on the host if it isn't. The user has to be an
administrator. `cinc` asks for the password, or takes it from
`CINC_WINRM_PASSWORD`. Pass `--winrm-ssl` on a network you don't trust;
[Running Cinc Client now](#running-cinc-client-now) says why.

`cinc` checks all of this before it changes anything, and says what each
step is as it starts. `--verbose` shows everything the host prints. If the
install fails, or you interrupt it with Ctrl-C, it removes the client it
registered, so you can fix the problem and run the same command again.

Quitting without that, with a second Ctrl-C or because the connection to the
server is gone, can leave the client behind. The next try then says it already
exists: delete it with `cinc client delete <node name>` and run the command
again.

`--interval` sets up a systemd timer, or a scheduled task on Windows, that keeps
running Cinc Client. Leave
it out and Cinc Client runs once, until something else starts it. To manage
the schedule from a cookbook instead, use the
[`chef_client_systemd_timer`](https://docs.chef.io/resources/chef_client_systemd_timer/)
resource, which takes over the timer `--interval` made. On Windows that's
[`chef_client_scheduled_task`](https://docs.chef.io/resources/chef_client_scheduled_task/). The
[cinc-server-ng guide](https://github.com/cinc-project/cinc-server-ng/blob/main/docs/INSTALL.md#6-manage-the-node)
has a complete example.

### Running Cinc Client now

Nodes pick up changes at their next scheduled run. To apply them right away:

```sh
cinc node run web01 --ssh-user ubuntu
cinc node run role:web --ssh-user ubuntu --why-run
```

Name the nodes, or give a search query. `--why-run` shows what would change
without changing it.

Windows nodes are reached over WinRM instead of SSH, and one command can do
both. `cinc` goes by the platform each node reports, and only logs in to Windows
nodes if you give it a user for them. Set the password in `CINC_WINRM_PASSWORD`,
or `cinc` asks for it:

```sh
cinc node run win01 --winrm-user Administrator
```

WinRM works over port 5985 as Windows sets it up. Its messages are encrypted,
but `cinc` can't check who the host is before it logs in, and an impostor can use
the login to try to guess the password. On a network you don't trust, give the
host an HTTPS listener and pass `--winrm-ssl`. Logins use NTLM; Kerberos isn't supported.

### Provisioning a new client identity

```sh
cinc client create worker-01 --key-file ./worker-01.pem
```

The server generates the RSA key pair; `cinc` writes the private key
to the file you name (mode `0600`) and prints a confirmation. With no
`--key-file`, the key streams to stdout instead, handy for piping:

```sh
cinc client create worker-02 > worker-02.pem
```

If you already have a public key and want the server to use that
instead of generating one, point at it with `--public-key`.

### Tearing things down

```sh
cinc node delete web02
cinc role delete web
cinc cookbook delete nginx 1.0.0
```

`cookbook delete` requires both a name and a version because the
server identifies a cookbook by both.

## Need more detail?

Each command's exhaustive reference (every flag, every default, every
inherited option) is in [`commands/`](commands/). The pages there are
the source of truth; this overview is intentionally selective.
