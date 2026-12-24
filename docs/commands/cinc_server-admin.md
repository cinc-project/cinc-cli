## cinc server-admin

Manage who can administer the whole Cinc Server

### Synopsis

Manage server admins: users who look after the accounts on a whole Cinc
Server, whichever organizations they belong to.

A server admin can list and create users, and view, edit and delete any user
except a superuser. On cinc-server-ng they can also list all organizations and
create new ones. They get no access to what's inside an organization they
aren't a member of.

Only the server's superuser (pivotal) can use these commands, so run them with a
profile that signs as pivotal. They need cinc-server-ng 0.20.0 or newer. Chef
Infra Server and Cinc Server have no API for this: there, run
"chef-server-ctl grant-server-admin-permissions <user>" on the server itself.

### Options

```
  -h, --help[=true|false]   help for server-admin
```

### Options inherited from parent commands

```
      --config string    path to the Cinc credentials file (default ~/.cinc/credentials)
      --format string    output format: human or json (default "human")
      --profile string   credentials profile to use (default: $CINC_PROFILE, then $CHEF_PROFILE, then "default")
```

### SEE ALSO

* [cinc](cinc.md)	 - Cinc is a unified command-line tool for Cinc/Chef Infra
* [cinc server-admin add](cinc_server-admin_add.md)	 - Make a user a server admin
* [cinc server-admin list](cinc_server-admin_list.md)	 - List the server admins
* [cinc server-admin remove](cinc_server-admin_remove.md)	 - Stop a user being a server admin

