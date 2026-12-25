## cinc org invite accept

Accept an invitation to join an org

### Synopsis

Accept an invitation you've been sent, and become a member of the org.

Name the org if you have invitations to more than one. You don't need to be in
an org to use this, so your profile can already point at the org you're joining.

```
cinc org invite accept [org] [flags]
```

### Examples

Accept the only invitation you have.

```bash
cinc org invite accept
```

Accept the invitation to one org of several.

```bash
cinc org invite accept acme
```

### Options

```
  -h, --help[=true|false]   help for accept
```

### Options inherited from parent commands

```
      --config string    path to the Cinc credentials file (default ~/.cinc/credentials)
      --format string    output format: human or json (default "human")
      --profile string   credentials profile to use (default: $CINC_PROFILE, then $CHEF_PROFILE, then "default")
```

### SEE ALSO

* [cinc org invite](cinc_org_invite.md)	 - Invite users to an org, or answer an invitation to one

