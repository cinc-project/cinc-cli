## cinc org invite decline

Decline an invitation to join an org

### Synopsis

Decline an invitation you've been sent. If you change your mind, an admin of
the org has to invite you again.

Name the org if you have invitations to more than one.

```
cinc org invite decline [org] [flags]
```

### Examples

Decline the invitation to an org.

```bash
cinc org invite decline acme
```

### Options

```
  -h, --help[=true|false]   help for decline
```

### Options inherited from parent commands

```
      --config string    path to the Cinc credentials file (default ~/.cinc/credentials)
      --format string    output format: human or json (default "human")
      --profile string   credentials profile to use (default: $CINC_PROFILE, then $CHEF_PROFILE, then "default")
```

### SEE ALSO

* [cinc org invite](cinc_org_invite.md)	 - Invite users to an org, or answer an invitation to one

