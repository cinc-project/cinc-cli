package cmd

import (
	cinc "github.com/cinc-project/cinc-api"
	"github.com/spf13/cobra"

	"github.com/cinc-project/cinc-cli/cli/printer"
)

// newEnvironmentCmd builds the `cinc environment` command group.
func newEnvironmentCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "environment",
		Short: "Manage environments on the Cinc Server",
	}
	cmd.AddCommand(newEnvironmentListCmd())
	cmd.AddCommand(newEnvironmentShowCmd())
	cmd.AddCommand(newEnvironmentCreateCmd())
	cmd.AddCommand(newEnvironmentEditCmd())
	cmd.AddCommand(newEnvironmentDeleteCmd())
	cmd.AddCommand(newACLCmd("environment", cinc.ACLEnvironments))
	return cmd
}

// newEnvironmentEditCmd builds the `cinc environment edit <name>` command. It
// fetches the environment, opens its JSON in the shared editor, and PUTs the
// result back. The path arg pins the name. `--file` reads the updated JSON
// from disk for scripted use, and is refused if it names a different
// environment.
func newEnvironmentEditCmd() *cobra.Command {
	var inputFile string
	cmd := &cobra.Command{
		Use:   "edit <name>",
		Short: "Edit an environment on the server",
		Example: `Edit an environment's cookbook version constraints and attributes.
cinc environment edit prod`,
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
			name := args[0]

			var updated cinc.Environment
			if inputFile != "" {
				if updated, err = readJSONFile[cinc.Environment](inputFile); err != nil {
					return err
				}
				if err := checkFileName(inputFile, "environment", "name", updated.Name, name); err != nil {
					return err
				}
			} else {
				current, _, err := c.Environments.Get(cmd.Context(), name)
				if err != nil {
					return err
				}
				edited, err := editEnvironment(current)
				if err != nil {
					return err
				}
				if unchanged(*current, *edited) {
					return reportResult(cmd, format, current, "Environment %q unchanged\n", name)
				}
				updated = *edited
			}
			updated.Name = name

			saved, _, err := c.Environments.Update(cmd.Context(), &updated)
			if err != nil {
				return err
			}
			return reportResult(cmd, format, saved, "Updated environment %q\n", name)
		},
	}
	cmd.Flags().StringVar(&inputFile, "file", "", "read the updated environment JSON from this file instead of launching the editor")
	return cmd
}

// newEnvironmentShowCmd builds the `cinc environment show <name>` command.
func newEnvironmentShowCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "show <name>",
		Short: "Show an environment",
		Example: `Show an environment.
cinc environment show prod`,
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
			env, _, err := c.Environments.Get(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			return printer.New(cmd.OutOrStdout(), format).Value(env)
		},
	}
}

// newEnvironmentCreateCmd builds the `cinc environment create <name>`
// command. By default it POSTs a minimal environment carrying just the
// name and an optional --description. With --file the full environment
// JSON is read from disk. A file naming a different environment is refused
// (see checkFileName), so `cinc environment create staging --file prod.json`
// can never land in the wrong slot; one with no name gets the positional
// name.
func newEnvironmentCreateCmd() *cobra.Command {
	var (
		description string
		inputFile   string
	)
	cmd := &cobra.Command{
		Use:   "create <name>",
		Short: "Create an environment on the server",
		Example: `Create an empty environment with a description.
cinc environment create prod --description "Production"

Create an environment with its cookbook constraints and attributes from a JSON file.
cinc environment create prod --file prod.json`,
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
			env := cinc.Environment{Name: args[0]}
			if inputFile != "" {
				if env, err = readJSONFile[cinc.Environment](inputFile); err != nil {
					return err
				}
				if err := checkFileName(inputFile, "environment", "name", env.Name, args[0]); err != nil {
					return err
				}
				env.Name = args[0]
			}
			if description != "" {
				env.Description = description
			}
			if _, err := c.Environments.Create(cmd.Context(), &env); err != nil {
				return err
			}
			return reportResult(cmd, format, env, "Created environment %q\n", env.Name)
		},
	}
	cmd.Flags().StringVarP(&description, "description", "d", "", "human-readable description for the new environment")
	cmd.Flags().StringVar(&inputFile, "file", "", "read the full environment JSON from this file instead of using flags")
	return cmd
}

// newEnvironmentDeleteCmd builds the `cinc environment delete <name>` command.
func newEnvironmentDeleteCmd() *cobra.Command {
	return addYesFlag(&cobra.Command{
		Use:   "delete <name>",
		Short: "Delete an environment from the server",
		Example: `Delete an environment from the server.
cinc environment delete prod`,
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
			name := args[0]
			if _, err := c.Environments.Delete(cmd.Context(), name); err != nil {
				return err
			}
			return reportResult(cmd, format, deletedJSON(name), "Deleted environment %q\n", name)
		},
	}, nil, "")
}

// newEnvironmentListCmd builds the `cinc environment list` command.
func newEnvironmentListCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "List environments on the server",
		Example: `List every environment on the server.
cinc environment list`,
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
			names, err := listNames(cmd.Context(), c.Environments.List)
			if err != nil {
				return err
			}
			return printer.New(cmd.OutOrStdout(), format).List(names)
		},
	}
}
