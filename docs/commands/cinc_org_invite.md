## cinc org invite

Invite users to an org, or answer an invitation to one

### Synopsis

Invite users to an organization, or answer an invitation you were sent.

An admin of an organization uses list, create, and rescind. Like the member
subgroup, these act on whichever org the current profile's server URL targets.
To manage a different org, switch profiles with --profile.

The invited user uses accept and decline, and "list --mine" to see every
invitation they have. These work for any org on the server, whichever one the
profile points at, since you can't use an org's profile before you're in it.

### Options

```
  -h, --help[=true|false]   help for invite
```

### Options inherited from parent commands

```
      --config string    path to the Cinc credentials file (default ~/.cinc/credentials)
      --format string    output format: human or json (default "human")
      --profile string   credentials profile to use (default: $CINC_PROFILE, then $CHEF_PROFILE, then "default")
```

### SEE ALSO

* [cinc org](cinc_org.md)	 - Manage organizations on the Cinc Server
* [cinc org invite accept](cinc_org_invite_accept.md)	 - Accept an invitation to join an org
* [cinc org invite create](cinc_org_invite_create.md)	 - Invite a user to the current org
* [cinc org invite decline](cinc_org_invite_decline.md)	 - Decline an invitation to join an org
* [cinc org invite list](cinc_org_invite_list.md)	 - List pending invitations for the current org, or your own
* [cinc org invite rescind](cinc_org_invite_rescind.md)	 - Cancel a pending invitation for the current org

