## cinc server-admin list

List the server admins

### Synopsis

List the server admins. Superusers, such as pivotal, are included.

```
cinc server-admin list [flags]
```

### Examples

List who can administer the server, signing as the superuser.

```bash
cinc server-admin list --profile pivotal
```

### Options

```
  -h, --help[=true|false]   help for list
```

### Options inherited from parent commands

```
      --config string    path to the Cinc credentials file (default ~/.cinc/credentials)
      --format string    output format: human or json (default "human")
      --profile string   credentials profile to use (default: $CINC_PROFILE, then $CHEF_PROFILE, then "default")
```

### SEE ALSO

* [cinc server-admin](cinc_server-admin.md)	 - Manage who can administer the whole Cinc Server

