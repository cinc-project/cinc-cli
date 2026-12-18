package cmd

import (
	"fmt"
	"strings"

	cinc "github.com/cinc-project/cinc-api"
	"github.com/spf13/cobra"

	"github.com/cinc-project/cinc-cli/cli/components"
	"github.com/cinc-project/cinc-cli/cli/printer"
	"github.com/cinc-project/cinc-cli/cli/progname"
)

// newUserCmd builds the `cinc user` command group. Users are global
// Cinc/Chef Server accounts, not scoped to any one organization.
func newUserCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "user",
		Short: "Manage users on the Cinc Server",
	}
	cmd.AddCommand(newUserListCmd())
	cmd.AddCommand(newUserShowCmd())
	cmd.AddCommand(newUserCreateCmd())
	cmd.AddCommand(newUserEditCmd())
	cmd.AddCommand(newUserDeleteCmd())
	cmd.AddCommand(newUserPasswordCmd())
	cmd.AddCommand(newKeyCmd(userKeyOwner))
	cmd.AddCommand(newUserACLCmd())
	return cmd
}

// newUserEditCmd builds the `cinc user edit <name>` command. It fetches the
// user, opens its JSON in the shared editor, and PUTs the result back. The
// path arg pins the username. `--file` reads the updated JSON from disk for
// scripted use, and is refused if its "username" names a different user.
func newUserEditCmd() *cobra.Command {
	var inputFile string
	cmd := &cobra.Command{
		Use:   "edit <name>",
		Short: "Edit a user on the server",
		Example: `Open a user's JSON in your editor and save it back.
cinc user edit alice`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := resolveClient(cmd)
			if err != nil {
				return err
			}
			name := args[0]

			var updated cinc.User
			if inputFile != "" {
				if updated, err = readJSONFile[cinc.User](inputFile); err != nil {
					return err
				}
				if err := checkFileName(inputFile, "user", "username", updated.Username, name); err != nil {
					return err
				}
			} else {
				current, _, err := c.Users.Get(cmd.Context(), name)
				if err != nil {
					return err
				}
				edited, err := editUser(current)
				if err != nil {
					return err
				}
				if unchanged(*current, *edited) {
					fmt.Fprintf(cmd.OutOrStdout(), "User %q unchanged\n", name)
					return nil
				}
				updated = *edited
			}
			updated.Username = name

			if _, err := c.Users.Update(cmd.Context(), name, &updated); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Updated user %q\n", name)
			return nil
		},
	}
	cmd.Flags().StringVar(&inputFile, "file", "", "read the updated user JSON from this file instead of launching the editor")
	return cmd
}

// userCreateFlags collects the editable fields and key options for
// `user create`.
type userCreateFlags struct {
	email         string
	displayName   string
	firstName     string
	middleName    string
	lastName      string
	password      string
	keyFile       string
	publicKeyFile string
}

// newUserCreateCmd builds the `cinc user create <name>` command.
//
// Like `client create`, the server generates an RSA key pair and
// returns the private key, which is streamed to stdout by default or
// written to `--key-file`. Supplying `--public-key` makes the server
// use that key instead and return no private key.
func newUserCreateCmd() *cobra.Command {
	var flags userCreateFlags
	cmd := &cobra.Command{
		Use:   "create <name>",
		Short: "Create a user on the server",
		Long: `Create a user on the server. The server needs an email address and a
password for every user: pass them with --email and --password, or leave
out --password to be prompted for it. The display name defaults to the
username.`,
		Example: `Create a user; the server generates the key, written to a file.
cinc user create alice --email alice@example.com --password 'pick-a-good-one' --first-name Alice --last-name Smith --key-file alice.pem

Register a public key you already have; the server generates no key. You're prompted for the password.
cinc user create alice --email alice@example.com --display-name "Alice Smith" --public-key alice.pub`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if flags.displayName == "" {
				// The server requires one; knife uses the username too.
				flags.displayName = args[0]
			}
			req := &cinc.User{
				Username:    args[0],
				DisplayName: flags.displayName,
				Email:       flags.email,
				FirstName:   flags.firstName,
				MiddleName:  flags.middleName,
				LastName:    flags.lastName,
				Password:    flags.password,
			}
			if flags.publicKeyFile != "" {
				pub, err := readPublicKey(flags.publicKeyFile, req.Username)
				if err != nil {
					return err
				}
				req.PublicKey = pub
			}
			if err := checkKeyFileDest("--key-file", flags.keyFile); err != nil {
				return err
			}
			const unchanged = "We checked before asking the server for anything, so nothing has changed yet."
			if req.Email == "" {
				return fmt.Errorf("the server needs an email address for every user, so we didn't create %q. Pass one with --email. %s", req.Username, unchanged)
			}
			c, err := resolveClient(cmd)
			if err != nil {
				return err
			}
			if req.Password == "" {
				// Prompt on stderr: stdout may carry the private key.
				if req.Password, err = components.PromptPassword(cmd.InOrStdin(), cmd.ErrOrStderr(), fmt.Sprintf("Password for %s", req.Username)); err != nil {
					return err
				}
			}
			if req.Password == "" {
				return fmt.Errorf("the server needs a password for every user, so we didn't create %q. Type one at the prompt, or pass it with --password. %s", req.Username, unchanged)
			}
			created, _, err := c.Users.Create(cmd.Context(), req)
			if err != nil {
				return err
			}
			return emitPrivateKey(cmd, fmt.Sprintf("Created user %q", req.Username), "key", created.ChefKey.PrivateKey, flags.keyFile,
				fmt.Sprintf("replace it: run `%[1]s user key delete %[2]s default`, then `%[1]s user key create %[2]s default --key-file <path>`", progname.Get(), req.Username))
		},
	}
	cmd.Flags().StringVar(&flags.email, "email", "", "user's email address")
	cmd.Flags().StringVar(&flags.displayName, "display-name", "", "user's display name (default: the username)")
	cmd.Flags().StringVar(&flags.firstName, "first-name", "", "user's first name")
	cmd.Flags().StringVar(&flags.middleName, "middle-name", "", "user's middle name")
	cmd.Flags().StringVar(&flags.lastName, "last-name", "", "user's last name")
	cmd.Flags().StringVar(&flags.password, "password", "", "user's initial password (prompted for if omitted)")
	cmd.Flags().StringVarP(&flags.keyFile, "key-file", "f", "", "write the generated private key to this file instead of stdout")
	cmd.Flags().StringVar(&flags.publicKeyFile, "public-key", "", "path to a PEM public key; the server will not generate a key pair")
	return cmd
}

// newUserDeleteCmd builds the `cinc user delete <name>` command.
func newUserDeleteCmd() *cobra.Command {
	var assumeYes bool
	cmd := &cobra.Command{
		Use:   "delete <name>",
		Short: "Delete a user from the server",
		Example: `Delete a user from the server.
cinc user delete alice`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := resolveClient(cmd)
			if err != nil {
				return err
			}
			name := args[0]
			// The superuser signs the server's own administrative requests, so
			// deleting it can lock everyone out.
			if name == cinc.SuperuserName && !assumeYes {
				if !confirmDeletePivotal(cmd) {
					// Exit non-zero, as knife does, so a script can tell
					// nothing was deleted. The decline is already printed.
					return errAlreadyReported
				}
			}
			if _, err := c.Users.Delete(cmd.Context(), name); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Deleted user %q\n", name)
			return nil
		},
	}
	return addYesFlag(cmd, &assumeYes, "skip the confirmation prompt when deleting the pivotal superuser")
}

// confirmDeletePivotal warns that "pivotal" is the server's bootstrap
// superuser and asks for an explicit y/N confirmation. It returns true
// only when the user clearly opts in; anything else (including the
// empty default and non-interactive input) declines, and the caller
// exits non-zero.
func confirmDeletePivotal(cmd *cobra.Command) bool {
	out := cmd.ErrOrStderr()
	fmt.Fprintf(out, "Warning: %q is the Cinc Server's bootstrap superuser.\n", cinc.SuperuserName)
	fmt.Fprintln(out, "Deleting it can lock every user out of the server and is rarely what you want.")
	fmt.Fprint(out, "Are you sure you want to delete it? [y/N] ")
	answer, ok := readPromptAnswer(cmd.InOrStdin())
	switch strings.ToLower(answer) {
	case "y", "yes":
		return true
	}
	if !ok {
		// No input at all echoes no newline, so end the prompt's line.
		fmt.Fprintln(out)
	}
	fmt.Fprintf(out, "Aborted. %q was not deleted. If you really mean to delete it, answer y, or pass --yes when there's no one to answer.\n", cinc.SuperuserName)
	return false
}

// newUserPasswordCmd builds the `cinc user password <name>` command. The
// password comes from `--password` or, if omitted, an interactive prompt;
// Users.SetPassword keeps the rest of the user's metadata intact.
func newUserPasswordCmd() *cobra.Command {
	var password string
	cmd := &cobra.Command{
		Use:   "password <name>",
		Short: "Set a user's password",
		Example: `Set or reset a user's password (you are prompted if --password is omitted).
cinc user password alice`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := resolveClient(cmd)
			if err != nil {
				return err
			}
			name := args[0]
			if password == "" {
				password, err = components.PromptPassword(cmd.InOrStdin(), cmd.OutOrStdout(), "New password")
				if err != nil {
					return err
				}
			}
			if password == "" {
				return fmt.Errorf("the new password can't be empty, so we didn't change the password for user %q. Type one at the prompt, or pass it with --password.", name)
			}
			if _, err := c.Users.SetPassword(cmd.Context(), name, password); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Updated password for user %q\n", name)
			return nil
		},
	}
	cmd.Flags().StringVar(&password, "password", "", "the new password (prompted for if omitted)")
	return cmd
}

// newUserShowCmd builds the `cinc user show <name>` command.
func newUserShowCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "show <name>",
		Short: "Show a user",
		Example: `Show a user's profile.
cinc user show alice`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			format, err := resolveFormat(cmd)
			if err != nil {
				return err
			}
			c, err := resolveClient(cmd)
			if err != nil {
				return err
			}
			user, _, err := c.Users.Get(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			return printer.New(cmd.OutOrStdout(), format).Value(user)
		},
	}
}

// newUserListCmd builds the `cinc user list` command.
func newUserListCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "List users on the server",
		Example: `List every user on the server.
cinc user list`,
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
			names, err := listNames(cmd.Context(), c.Users.List)
			if err != nil {
				return err
			}
			return printer.New(cmd.OutOrStdout(), format).List(names)
		},
	}
}
