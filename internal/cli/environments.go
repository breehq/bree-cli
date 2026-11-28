package cli

import (
	"fmt"
	"net/url"
	"time"

	"github.com/benjaminwood/bree-cli/internal/api"
	"github.com/spf13/cobra"
)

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
	cmd.AddCommand(envValidateCmd(app), toolCachesCmd(app), buildSettingsCmd(app))
	return cmd
}

func buildSettingsCmd(app *App) *cobra.Command {
	show := func(cmd *cobra.Command, r map[string]any) {
		if app.Out.JSON {
			app.Out.Object("build_settings", r, nil)
			return
		}
		idle := "the install's default"
		if m, ok := r["executor_idle_minutes"].(float64); ok {
			idle = (time.Duration(m) * time.Minute).String()
		}
		app.Out.Printf("Executors stay warm after a build for %s.\n", idle)
	}
	cmd := &cobra.Command{
		Use:   "settings",
		Short: "How the organization's builds run",
		Args:  usageArgs(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := app.orgClient(cmd.Context())
			if err != nil {
				return err
			}
			var r struct {
				Settings map[string]any `json:"build_settings"`
			}
			if err := c.Get(cmd.Context(), "/build-settings", &r); err != nil {
				return api.CLIError(err)
			}
			show(cmd, r.Settings)
			return nil
		},
	}
	var idle time.Duration
	var defaultIdle bool
	set := &cobra.Command{
		Use:   "set",
		Short: "Change how the organization's builds run (owners only)",
		Long: `--executor-idle keeps the organization's executors warm that long after a
build's last step, so the next build starts sooner; --default-executor-idle
goes back to the install's default, which scales to zero soon after.`,
		Example: "  bree environments settings set --executor-idle 2h",
		Args:    usageArgs(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := app.orgClient(cmd.Context())
			if err != nil {
				return err
			}
			body := map[string]any{}
			switch {
			case defaultIdle:
				body["executor_idle_minutes"] = nil
			case cmd.Flags().Changed("executor-idle"):
				body["executor_idle_minutes"] = int(idle.Minutes())
			default:
				return fmt.Errorf("give --executor-idle or --default-executor-idle")
			}
			var r struct {
				Settings map[string]any `json:"build_settings"`
			}
			if err := c.Patch(cmd.Context(), "/build-settings", body, &r); err != nil {
				return api.CLIError(err)
			}
			show(cmd, r.Settings)
			return nil
		},
	}
	set.Flags().DurationVar(&idle, "executor-idle", 0, "how long executors stay warm after a build, such as 30m or 2h")
	set.Flags().BoolVar(&defaultIdle, "default-executor-idle", false, "use the install's default")
	cmd.AddCommand(set)
	return cmd
}

type toolCache struct {
	Name    string    `json:"name"`
	Layers  int       `json:"layers"`
	Bytes   int64     `json:"bytes"`
	Created time.Time `json:"created"`
}

func toolCachesCmd(app *App) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "tool-caches",
		Short: "List the organization's tool caches",
		Long: `A step with tool-cache: <name> starts from what it left the last time a
build of the default branch ran it, so a package install only does what
changed. A cache is rebuilt from scratch every 48 hours; evict one to start it
afresh now.`,
		Args: usageArgs(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := app.orgClient(cmd.Context())
			if err != nil {
				return err
			}
			var r struct {
				ToolCaches []toolCache `json:"tool_caches"`
			}
			if err := c.Get(cmd.Context(), "/tool-caches", &r); err != nil {
				return api.CLIError(err)
			}
			if app.Out.JSON {
				app.Out.Object("tool_caches", r.ToolCaches, map[string]any{"next_cursor": nil})
				return nil
			}
			if len(r.ToolCaches) == 0 {
				app.Out.Printf("No tool caches yet.\n")
				return nil
			}
			rows := make([][]string, len(r.ToolCaches))
			for i, t := range r.ToolCaches {
				rows[i] = []string{t.Name, fmt.Sprint(t.Layers), fmt.Sprintf("%.1f MB", float64(t.Bytes)/1e6), t.Created.Local().Format("2006-01-02 15:04")}
			}
			app.Out.Table([]string{"name", "layers", "size", "since"}, rows)
			return nil
		},
	}
	cmd.AddCommand(&cobra.Command{
		Use:   "evict <name>",
		Short: "Empty a tool cache, so builds start it afresh (owners only)",
		Args:  usageArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := app.orgClient(cmd.Context())
			if err != nil {
				return err
			}
			if err := c.Delete(cmd.Context(), "/tool-caches/"+url.PathEscape(args[0]), nil); err != nil {
				return api.CLIError(err)
			}
			if app.Out.JSON {
				app.Out.Object("tool_cache", map[string]any{"name": args[0], "evicted": true}, nil)
				return nil
			}
			app.Out.Printf("Evicted tool cache %s: the next build of the default branch that runs it starts afresh.\n", args[0])
			return nil
		},
	})
	return cmd
}
