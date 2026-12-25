## cinc server-admin remove

Stop a user being a server admin

### Synopsis

Stop a user being a server admin. The user stays on the server and in their
organizations. A superuser can't be removed.

```
cinc server-admin remove <user> [flags]
```

### Examples

Take server admin rights away from alice.

```bash
cinc server-admin remove alice --profile pivotal
```

### Options

```
  -h, --help[=true|false]   help for remove
```

### Options inherited from parent commands

```
      --config string    path to the Cinc credentials file (default ~/.cinc/credentials)
      --format string    output format: human or json (default "human")
      --profile string   credentials profile to use (default: $CINC_PROFILE, then $CHEF_PROFILE, then "default")
```

### SEE ALSO

* [cinc server-admin](cinc_server-admin.md)	 - Manage who can administer the whole Cinc Server

