package cli

import "github.com/spf13/cobra"

func environmentsCmd(app *App) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "environments",
		Aliases: []string{"env", "envs"},
		Short:   "Check the environments a repository defines",
		Long: `A repository defines the workspaces its tasks run in, in
.bree/environments/<name>.yml. A task builds the environment from the commit
it starts at; a repository without definitions gets a generic one. Check
definitions here before you push them; an owner can build one ahead of time
with bree git repos build.`,
	}
	cmd.AddCommand(envValidateCmd(app))
	return cmd
}
