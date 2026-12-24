package cmd

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"

	cinc "github.com/cinc-project/cinc-api"
	"github.com/spf13/cobra"

	"github.com/cinc-project/cinc-cli/cli/printer"
	"github.com/cinc-project/cinc-cli/cli/progname"
	"github.com/cinc-project/cinc-cli/cli/remote"
)

// serverAdminsPath is cinc-server-ng's own route for server admins. Chef
// Infra Server has no API for them: chef-server-ctl writes them straight to
// its authorization database on the server.
const serverAdminsPath = "/_cinc/server_admins"

// newServerAdminCmd builds the `cinc server-admin` command group, the
// counterpart of chef-server-ctl's *-server-admin* commands.
func newServerAdminCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "server-admin",
		Short: "Manage who can administer the whole Cinc Server",
		Long: `Manage server admins: users who look after the accounts on a whole Cinc
Server, whichever organizations they belong to.

A server admin can list and create users, and view, edit and delete any user
except a superuser. On cinc-server-ng they can also list all organizations and
create new ones. They get no access to what's inside an organization they
aren't a member of.

Only the server's superuser (pivotal) can use these commands, so run them with a
profile that signs as pivotal. They need cinc-server-ng 0.20.0 or newer. Chef
Infra Server and Cinc Server have no API for this: there, run
"chef-server-ctl grant-server-admin-permissions <user>" on the server itself.`,
	}
	cmd.AddCommand(newServerAdminListCmd())
	cmd.AddCommand(newServerAdminAddCmd())
	cmd.AddCommand(newServerAdminRemoveCmd())
	return cmd
}

func newServerAdminListCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "List the server admins",
		Long:  "List the server admins. Superusers, such as pivotal, are included.",
		Example: `List who can administer the server, signing as the superuser.
cinc server-admin list --profile pivotal`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			format, err := resolveFormat(cmd)
			if err != nil {
				return err
			}
			c, err := resolveClient(cmd)
			if err != nil {
				return err
			}
			body, _, err := c.Do(cmd.Context(), http.MethodGet, serverAdminsPath, nil)
			if err != nil {
				return serverAdminError(err, "chef-server-ctl list-server-admins")
			}
			var admins struct {
				Users []string `json:"users"`
			}
			if err := json.Unmarshal(body, &admins); err != nil {
				return fmt.Errorf("we couldn't read the server's list of server admins: %w", err)
			}
			slices.Sort(admins.Users)
			return printer.New(cmd.OutOrStdout(), format).List(admins.Users)
		},
	}
}

func newServerAdminAddCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "add <user>",
		Short: "Make a user a server admin",
		Example: `Let alice create users and organizations.
cinc server-admin add alice --profile pivotal`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			user := args[0]
			resp, err := changeServerAdmin(cmd, http.MethodPut, user, "grant-server-admin-permissions",
				fmt.Sprintf("there's no user %q on the server. Run `%s user list` to see who there is", user, progname.Get()))
			if err != nil {
				return err
			}
			if resp.StatusCode == http.StatusOK {
				fmt.Fprintf(cmd.OutOrStdout(), "%q is already a server admin\n", user)
				return nil
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Made %q a server admin\n", user)
			return nil
		},
	}
}

func newServerAdminRemoveCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "remove <user>",
		Short: "Stop a user being a server admin",
		Long: `Stop a user being a server admin. The user stays on the server and in their
organizations. A superuser can't be removed.`,
		Example: `Take server admin rights away from alice.
cinc server-admin remove alice --profile pivotal`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			user := args[0]
			if _, err := changeServerAdmin(cmd, http.MethodDelete, user, "remove-server-admin-permissions",
				fmt.Sprintf("%q isn't a server admin, so there's nothing to remove. Run `%s server-admin list` to see who is", user, progname.Get())); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "%q is no longer a server admin\n", user)
			return nil
		},
	}
}

// changeServerAdmin sends method for one user. ctl is the chef-server-ctl
// command that does the same, and missing explains a 404 about the user.
func changeServerAdmin(cmd *cobra.Command, method, user, ctl, missing string) (*cinc.Response, error) {
	// PathEscape leaves these as they are, so they would address some other
	// path than a user's.
	if user == "" || user == "." || user == ".." {
		return nil, fmt.Errorf("%q isn't a user name. Pass the name of a user on the server", user)
	}
	c, err := resolveClient(cmd)
	if err != nil {
		return nil, err
	}
	_, resp, err := c.Do(cmd.Context(), method, serverAdminsPath+"/"+url.PathEscape(user), nil)
	if errors.Is(err, cinc.ErrNotFound) {
		// A 404 means either that the server has no such route or that it
		// doesn't know the user. The list, which always exists where the
		// route does, tells the two apart.
		if _, _, listErr := c.Do(cmd.Context(), http.MethodGet, serverAdminsPath, nil); listErr == nil {
			return nil, fmt.Errorf("%s.\n\n%s", missing, serverSaid(err))
		}
	}
	if err != nil {
		return nil, serverAdminError(err, "chef-server-ctl "+ctl+" "+remote.QuoteArg(user))
	}
	return resp, nil
}

// serverAdminError explains a server without the route, with ctl as what to
// run there instead, and a caller who isn't the superuser.
func serverAdminError(err error, ctl string) error {
	switch {
	case errors.Is(err, cinc.ErrNotFound):
		return fmt.Errorf(`this server can't manage server admins through its API. Only cinc-server-ng 0.20.0 and newer can.

%s

On Chef Infra Server or Cinc Server, run this on the server itself:
  sudo %s`, serverSaid(err), ctl)
	case errors.Is(err, cinc.ErrForbidden):
		return fmt.Errorf(`only the server's superuser can manage server admins, and your profile signs as someone else.

%s

Use a profile whose client_name is pivotal, with pivotal's key: add --profile <name>, or create one with `+"`%s config create --profile pivotal`"+`. Being an admin of an organization, or a server admin, isn't enough`, serverSaid(err), progname.Get())
	}
	return err
}

// serverSaid keeps the server's own words and the request in a message.
func serverSaid(err error) string {
	er, ok := errors.AsType[*cinc.ErrorResponse](err)
	if !ok {
		return "The server said: " + remote.SanitizeLine(err.Error())
	}
	return fmt.Sprintf("The server said: %s (%d from %s %s)", remote.SanitizeLine(er.ServerMessage()), er.StatusCode, er.Method, er.Path)
}
