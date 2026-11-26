package cli

import (
	"github.com/benjaminwood/bree-cli/internal/clierr"
	"github.com/spf13/cobra"
)

func profileCmd(app *App) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "profile",
		Short: "Switch between Bree servers",
		Long:  "A profile is a Bree server you've signed in to, and optionally a default organization there. Signing in never changes the current profile on its own.",
	}
	cmd.AddCommand(&cobra.Command{
		Use:   "list",
		Short: "List your profiles",
		Args:  usageArgs(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, _ []string) error {
			type row struct {
				Name    string `json:"name"`
				Server  string `json:"server"`
				Org     string `json:"org,omitempty"`
				User    string `json:"user,omitempty"`
				Current bool   `json:"current"`
			}
			var rows []row
			for _, n := range app.Cfg.Names() {
				p := app.Cfg.Profiles[n]
				rows = append(rows, row{n, p.Server, p.Org, p.User, n == app.Cfg.CurrentProfile})
			}
			if app.Out.JSON {
				app.Out.Object("profiles", rows, map[string]any{"next_cursor": nil})
				return nil
			}
			if len(rows) == 0 {
				app.Out.Println("No profiles yet. Sign in with: bree auth login --server <url>")
				return nil
			}
			table := make([][]string, len(rows))
			for i, r := range rows {
				name := r.Name
				if r.Current {
					name = "* " + name
				} else {
					name = "  " + name
				}
				table[i] = []string{name, r.Server, r.Org, r.User}
			}
			app.Out.Table([]string{"  name", "server", "org", "signed in as"}, table)
			return nil
		},
	}, &cobra.Command{
		Use:   "use <name>",
		Short: "Make a profile the current one",
		Args:  usageArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			p, ok := app.Cfg.Profiles[args[0]]
			if !ok {
				return clierr.Usage("no profile %q; see: bree profile list", args[0])
			}
			app.Cfg.CurrentProfile = args[0]
			if err := app.Cfg.Save(); err != nil {
				return err
			}
			if app.Out.JSON {
				app.Out.Object("profile", args[0], map[string]any{"server": p.Server, "result": "current"})
				return nil
			}
			app.Out.Printf("Now using %s (%s).\n", args[0], p.Server)
			return nil
		},
	})
	return cmd
}
