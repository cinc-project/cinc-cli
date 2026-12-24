## cinc config create

Create or update a local credentials profile

### Synopsis

Create or update a local credentials profile, then check that we can reach
the server it names.

If the server uses a self-signed certificate, as a new Cinc Server does, we
show you the certificate and ask whether to trust it. Say yes and it's saved in
your trusted_certs directory, and every command verifies the server against it
from then on. Without a terminal to ask on, nothing is trusted.

```
cinc config create [flags]
```

### Examples

Create or update the default credentials profile interactively.

```bash
cinc config create
```

### Options

```
      --chef-server-url string    Cinc Server URL including /organizations/<org>
      --cinc-server-url string    Cinc Server URL including /organizations/<org>
      --client-key string         path to the PEM private key for the client
      --client-name string        client name used to sign API requests
  -h, --help[=true|false]         help for create
      --server-url string         Cinc Server URL including /organizations/<org>
      --ssl-verify-mode string    optional SSL verify mode, :verify_peer or :verify_none (the leading colon is optional)
      --supermarket-site string   Chef Supermarket URL for cookbook uploads
```

### Options inherited from parent commands

```
      --config string    path to the Cinc credentials file (default ~/.cinc/credentials)
      --format string    output format: human or json (default "human")
      --profile string   credentials profile to use (default: $CINC_PROFILE, then $CHEF_PROFILE, then "default")
```

### SEE ALSO

* [cinc config](cinc_config.md)	 - Manage local Cinc configuration

