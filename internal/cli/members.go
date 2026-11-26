package cli

import (
	"github.com/benjaminwood/bree-cli/internal/api"
	"github.com/spf13/cobra"
)

type member struct {
	ID     string `json:"id"`
	Handle string `json:"handle"`
	Name   string `json:"name"`
	Role   string `json:"role"`
}

func membersCmd(app *App) *cobra.Command {
	cmd := &cobra.Command{Use: "members", Short: "Who's in your organization"}
	cmd.AddCommand(&cobra.Command{
		Use:   "list",
		Short: "List the organization's members",
		Args:  usageArgs(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := app.orgClient(cmd.Context())
			if err != nil {
				return err
			}
			var r struct {
				Members []member `json:"members"`
			}
			if err := c.Get(cmd.Context(), "/members", &r); err != nil {
				return api.CLIError(err)
			}
			if app.Out.JSON {
				app.Out.Object("members", r.Members, map[string]any{"org": c.Org, "next_cursor": nil})
				return nil
			}
			rows := make([][]string, len(r.Members))
			for i, m := range r.Members {
				rows[i] = []string{"@" + m.Handle, m.Name, m.Role}
			}
			app.Out.Table([]string{"handle", "name", "role"}, rows)
			return nil
		},
	})
	return cmd
}
