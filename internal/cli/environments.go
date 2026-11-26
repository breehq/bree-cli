package cli

import (
	"github.com/benjaminwood/bree-cli/internal/api"
	"github.com/spf13/cobra"
)

type environment struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Status    string `json:"status"`
	Error     string `json:"error"`
	UpdatedAt string `json:"updated_at"`
}

func environmentsCmd(app *App) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "environments",
		Aliases: []string{"env", "envs"},
		Short:   "The kinds of workspace Bree's tasks run in",
		Long: `An environment defines a workspace: what a task agent works in. An
organization can have several (a repository often has one, but needn't); each
task runs in one. A new organization starts with "default".`,
	}
	cmd.AddCommand(envListCmd(app), envShowCmd(app), envCreateCmd(app), envRetryCmd(app),
		envValidateCmd(app), envBuildCmd(app), envBuildsCmd(app))
	return cmd
}

func envListCmd(app *App) *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "List the organization's environments and whether each is ready",
		Args:  usageArgs(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := app.orgClient(cmd.Context())
			if err != nil {
				return err
			}
			var r struct {
				Environments []environment `json:"environments"`
			}
			if err := c.Get(cmd.Context(), "/environments", &r); err != nil {
				return api.CLIError(err)
			}
			if app.Out.JSON {
				app.Out.Object("environments", r.Environments, map[string]any{"org": c.Org, "next_cursor": nil})
				return nil
			}
			if len(r.Environments) == 0 {
				app.Out.Println("No environments. An owner can add one: bree environments create <name>")
				return nil
			}
			rows := make([][]string, len(r.Environments))
			for i, e := range r.Environments {
				rows[i] = []string{e.Name, envStatus(e)}
			}
			app.Out.Table([]string{"name", "status"}, rows)
			return nil
		},
	}
}

func envStatus(e environment) string {
	if e.Error != "" {
		return e.Status + ": " + e.Error
	}
	return e.Status
}

func envShowCmd(app *App) *cobra.Command {
	return &cobra.Command{
		Use:   "show <name>",
		Short: "Show an environment",
		Args:  usageArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := app.orgClient(cmd.Context())
			if err != nil {
				return err
			}
			var r struct {
				Environment environment `json:"environment"`
			}
			if err := c.Get(cmd.Context(), "/environments/"+args[0], &r); err != nil {
				return api.CLIError(err)
			}
			if app.Out.JSON {
				app.Out.Object("environment", r.Environment, nil)
				return nil
			}
			app.Out.Printf("%s · %s\n", app.Out.Bold(r.Environment.Name), envStatus(r.Environment))
			return nil
		},
	}
}

func envCreateCmd(app *App) *cobra.Command {
	return &cobra.Command{
		Use:   "create <name>",
		Short: "Add an environment (owners only)",
		Long: `Add an environment. Its template builds in the background; follow it with
bree environments show <name>. Creating one that exists changes nothing.

Needs the setup scope: bree auth login --setup`,
		Example: `  bree environments create api`,
		Args:    usageArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := app.orgClient(cmd.Context())
			if err != nil {
				return err
			}
			var r struct {
				Environment environment `json:"environment"`
				Result      string      `json:"result"`
			}
			if err := c.Post(cmd.Context(), "/environments", map[string]string{"name": args[0]}, &r); err != nil {
				return api.CLIError(err)
			}
			if app.Out.JSON {
				app.Out.Object("environment", r.Environment, map[string]any{"org": c.Org, "result": r.Result, "dry_run": false})
				return nil
			}
			if r.Result == "created" {
				app.Out.Printf("Created %s; it's being set up. Check on it: bree environments show %s\n", r.Environment.Name, r.Environment.Name)
			} else {
				app.Out.Printf("%s already exists. Nothing changed.\n", r.Environment.Name)
			}
			return nil
		},
	}
}

func envRetryCmd(app *App) *cobra.Command {
	return &cobra.Command{
		Use:   "retry <name>",
		Short: "Retry setting up an environment that failed (owners only)",
		Args:  usageArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := app.orgClient(cmd.Context())
			if err != nil {
				return err
			}
			var r struct {
				Environment environment `json:"environment"`
			}
			if err := c.Post(cmd.Context(), "/environments/"+args[0]+"/retry", nil, &r); err != nil {
				return api.CLIError(err)
			}
			if app.Out.JSON {
				app.Out.Object("environment", r.Environment, map[string]any{"result": "retrying", "dry_run": false})
				return nil
			}
			app.Out.Printf("Retrying %s. Check on it: bree environments show %s\n", args[0], args[0])
			return nil
		},
	}
}
