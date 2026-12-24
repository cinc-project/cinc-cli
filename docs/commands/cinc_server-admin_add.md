## cinc server-admin add

Make a user a server admin

```
cinc server-admin add <user> [flags]
```

### Examples

Let alice create users and organizations.

```bash
cinc server-admin add alice --profile pivotal
```

### Options

```
  -h, --help[=true|false]   help for add
```

### Options inherited from parent commands

```
      --config string    path to the Cinc credentials file (default ~/.cinc/credentials)
      --format string    output format: human or json (default "human")
      --profile string   credentials profile to use (default: $CINC_PROFILE, then $CHEF_PROFILE, then "default")
```

### SEE ALSO

* [cinc server-admin](cinc_server-admin.md)	 - Manage who can administer the whole Cinc Server

