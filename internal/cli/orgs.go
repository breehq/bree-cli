package cli

import (
	"github.com/benjaminwood/bree-cli/internal/api"
	"github.com/benjaminwood/bree-cli/internal/clierr"
	"github.com/spf13/cobra"
)

func orgsCmd(app *App) *cobra.Command {
	cmd := &cobra.Command{Use: "orgs", Short: "Your organizations"}
	cmd.AddCommand(orgsListCmd(app), orgsCreateCmd(app), orgsShowCmd(app), orgsRetryCmd(app), orgsUseCmd(app))
	return cmd
}

func listOrgs(cmd *cobra.Command, app *App) ([]membership, error) {
	c, _, err := app.client(cmd.Context())
	if err != nil {
		return nil, err
	}
	var r struct {
		Organizations []membership `json:"organizations"`
	}
	if err := c.Get(cmd.Context(), "/orgs", &r); err != nil {
		return nil, api.CLIError(err)
	}
	return r.Organizations, nil
}

func orgsListCmd(app *App) *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "List the organizations you're a member of",
		Args:  usageArgs(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, _ []string) error {
			orgs, err := listOrgs(cmd, app)
			if err != nil {
				return err
			}
			if app.Out.JSON {
				app.Out.Object("organizations", orgs, map[string]any{"next_cursor": nil})
				return nil
			}
			if len(orgs) == 0 {
				app.Out.Println("You aren't in any organization yet.")
				return nil
			}
			_, p, _ := app.profile()
			rows := make([][]string, len(orgs))
			for i, o := range orgs {
				slug := o.Slug
				if p != nil && p.Org == o.Slug {
					slug += " (default)"
				}
				rows[i] = []string{slug, o.Name, o.Role, "@" + o.Handle}
			}
			app.Out.Table([]string{"slug", "name", "role", "you"}, rows)
			return nil
		},
	}
}

func orgsCreateCmd(app *App) *cobra.Command {
	var name, slug string
	cmd := &cobra.Command{
		Use:   "create",
		Short: "Create an organization, with you as its owner",
		Long: `Create an organization, with you as its owner. Only an admin of this Bree
install can. Running it again with the same slug changes nothing.

Needs the setup scope: bree auth login --setup`,
		Example: `  bree orgs create --name "Acme" --slug acme`,
		Args:    usageArgs(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, _ []string) error {
			if name == "" || slug == "" {
				return clierr.Usage("--name and --slug are required")
			}
			c, _, err := app.client(cmd.Context())
			if err != nil {
				return err
			}
			var r struct {
				Organization membership `json:"organization"`
				Result       string     `json:"result"`
			}
			if err := c.Post(cmd.Context(), "/orgs", map[string]string{"name": name, "slug": slug}, &r); err != nil {
				return api.CLIError(err)
			}
			if app.Out.JSON {
				app.Out.Object("organization", r.Organization, map[string]any{"result": r.Result, "dry_run": false})
				return nil
			}
			if r.Result == "created" {
				app.Out.Printf("Created %s (%s). You're its owner, @%s.\n", r.Organization.Name, r.Organization.Slug, r.Organization.Handle)
				app.Out.Println("\nNext:")
				app.Out.Println("  bree models set anthropic          give it model access")
				app.Out.Println("  bree orgs show --wait              wait for its runtime")
				app.Out.Println("  bree invites create --email <x>    invite your team")
			} else {
				app.Out.Printf("%s (%s) already exists, and you're a member. Nothing changed.\n", r.Organization.Name, r.Organization.Slug)
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&name, "name", "", "the organization's name")
	cmd.Flags().StringVar(&slug, "slug", "", "a short id: lowercase letters, digits and dashes")
	return cmd
}

func orgsUseCmd(app *App) *cobra.Command {
	return &cobra.Command{
		Use:   "use <slug>",
		Short: "Make an organization this profile's default",
		Args:  usageArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			orgs, err := listOrgs(cmd, app)
			if err != nil {
				return err
			}
			for _, o := range orgs {
				if o.Slug == args[0] {
					name, p, _ := app.profile()
					p.Org = o.Slug
					if err := app.Cfg.Save(); err != nil {
						return err
					}
					if app.Out.JSON {
						app.Out.Object("organization", o, map[string]any{"profile": name, "result": "default"})
						return nil
					}
					app.Out.Printf("%s is now the default organization for profile %s.\n", o.Slug, name)
					return nil
				}
			}
			return clierr.New(clierr.ExitNotFound, "not_found", "you aren't a member of %q; see: bree orgs list", args[0])
		},
	}
}
