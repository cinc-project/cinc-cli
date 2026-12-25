## cinc org invite list

List pending invitations for the current org, or your own

```
cinc org invite list [flags]
```

### Examples

List the pending invitations for the org your profile points at.

```bash
cinc org invite list
```

List the invitations you've been sent, to any org.

```bash
cinc org invite list --mine
```

### Options

```
  -h, --help[=true|false]   help for list
      --mine[=true|false]   list the invitations you've been sent, to any org, instead of the current org's
```

### Options inherited from parent commands

```
      --config string    path to the Cinc credentials file (default ~/.cinc/credentials)
      --format string    output format: human or json (default "human")
      --profile string   credentials profile to use (default: $CINC_PROFILE, then $CHEF_PROFILE, then "default")
```

### SEE ALSO

* [cinc org invite](cinc_org_invite.md)	 - Invite users to an org, or answer an invitation to one

