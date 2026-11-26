package cli

import (
	"context"

	"github.com/benjaminwood/bree-cli/internal/api"
	"github.com/benjaminwood/bree-cli/internal/clierr"
	"github.com/spf13/cobra"
)

type invitation struct {
	ID           string `json:"id"`
	Email        string `json:"email"`
	Role         string `json:"role"`
	Status       string `json:"status"`
	ExpiresAt    string `json:"expires_at"`
	Organization *struct {
		Slug string `json:"slug"`
		Name string `json:"name"`
	} `json:"organization,omitempty"`
}

func invitesCmd(app *App) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "invites",
		Short: "Invite people, and accept invitations",
		Long: `Invitations name an email address. The person signs up (bree auth signup)
with an account that has verified that email, then accepts. No email is sent:
tell them yourself.`,
	}
	cmd.AddCommand(invitesCreateCmd(app), invitesListCmd(app), invitesRevokeCmd(app), invitesReceivedCmd(app), invitesAcceptCmd(app))
	return cmd
}

func invitesCreateCmd(app *App) *cobra.Command {
	var email, role string
	cmd := &cobra.Command{
		Use:   "create",
		Short: "Invite someone to the organization (owners only)",
		Long: `Invite someone by email. Inviting the same email again changes nothing.

Needs the setup scope: bree auth login --setup`,
		Example: `  bree invites create --email ana@example.com
  bree invites create --email lee@example.com --role owner --org acme`,
		Args: usageArgs(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, _ []string) error {
			if email == "" {
				return clierr.Usage("--email is required")
			}
			c, err := app.orgClient(cmd.Context())
			if err != nil {
				return err
			}
			var r struct {
				Invitation invitation `json:"invitation"`
				Result     string     `json:"result"`
			}
			if err := c.Post(cmd.Context(), "/invitations", map[string]string{"email": email, "role": role}, &r); err != nil {
				return api.CLIError(err)
			}
			if app.Out.JSON {
				app.Out.Object("invitation", r.Invitation, map[string]any{"org": c.Org, "result": r.Result, "dry_run": false})
				return nil
			}
			if r.Result == "created" {
				app.Out.Printf("Invited %s to %s as %s.\n", r.Invitation.Email, c.Org, r.Invitation.Role)
			} else {
				app.Out.Printf("%s already has a pending invitation to %s. Nothing changed.\n", r.Invitation.Email, c.Org)
			}
			app.Out.Println("\nNo email is sent. Tell them to run:")
			app.Out.Printf("  bree auth signup --server %s\n  bree invites accept\n", c.Server)
			return nil
		},
	}
	cmd.Flags().StringVar(&email, "email", "", "their email address")
	cmd.Flags().StringVar(&role, "role", "member", "member or owner")
	return cmd
}

func invitesListCmd(app *App) *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "List the organization's pending invitations",
		Args:  usageArgs(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := app.orgClient(cmd.Context())
			if err != nil {
				return err
			}
			var r struct {
				Invitations []invitation `json:"invitations"`
			}
			if err := c.Get(cmd.Context(), "/invitations", &r); err != nil {
				return api.CLIError(err)
			}
			if app.Out.JSON {
				app.Out.Object("invitations", r.Invitations, map[string]any{"org": c.Org, "next_cursor": nil})
				return nil
			}
			if len(r.Invitations) == 0 {
				app.Out.Printf("No pending invitations in %s.\n", c.Org)
				return nil
			}
			rows := make([][]string, len(r.Invitations))
			for i, inv := range r.Invitations {
				rows[i] = []string{inv.ID, inv.Email, inv.Role, day(inv.ExpiresAt)}
			}
			app.Out.Table([]string{"id", "email", "role", "expires"}, rows)
			return nil
		},
	}
}

func invitesRevokeCmd(app *App) *cobra.Command {
	return &cobra.Command{
		Use:   "revoke <id>",
		Short: "Withdraw a pending invitation (owners only)",
		Args:  usageArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := app.orgClient(cmd.Context())
			if err != nil {
				return err
			}
			var r struct {
				Invitation invitation `json:"invitation"`
			}
			if err := c.Delete(cmd.Context(), "/invitations/"+args[0], &r); err != nil {
				return api.CLIError(err)
			}
			if app.Out.JSON {
				app.Out.Object("invitation", r.Invitation, map[string]any{"result": "revoked", "dry_run": false})
				return nil
			}
			app.Out.Printf("Withdrew the invitation for %s.\n", r.Invitation.Email)
			return nil
		},
	}
}

func fetchReceived(ctx context.Context, c *api.Client) ([]invitation, error) {
	var r struct {
		Invitations []invitation `json:"invitations"`
	}
	return r.Invitations, c.Get(ctx, "/me/invitations", &r)
}

func invitesReceivedCmd(app *App) *cobra.Command {
	return &cobra.Command{
		Use:   "received",
		Short: "List invitations for your verified emails",
		Args:  usageArgs(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, _, err := app.client(cmd.Context())
			if err != nil {
				return err
			}
			invs, err := fetchReceived(cmd.Context(), c)
			if err != nil {
				return api.CLIError(err)
			}
			if app.Out.JSON {
				app.Out.Object("invitations", invs, map[string]any{"next_cursor": nil})
				return nil
			}
			if len(invs) == 0 {
				app.Out.Println("No invitations for your emails.")
				return nil
			}
			rows := make([][]string, len(invs))
			for i, inv := range invs {
				rows[i] = []string{inv.ID, inv.Organization.Slug, inv.Organization.Name, inv.Role, inv.Email}
			}
			app.Out.Table([]string{"id", "org", "name", "role", "for"}, rows)
			app.Out.Println("\nAccept with: bree invites accept <id>")
			return nil
		},
	}
}

func invitesAcceptCmd(app *App) *cobra.Command {
	return &cobra.Command{
		Use:   "accept [id]",
		Short: "Accept an invitation and join the organization",
		Long:  "Accept an invitation. Without an id, accepts your only pending invitation.\n\nNeeds the write scope: bree auth login --write",
		Args:  usageArgs(cobra.MaximumNArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, _, err := app.client(cmd.Context())
			if err != nil {
				return err
			}
			id := ""
			if len(args) == 1 {
				id = args[0]
			} else {
				invs, err := fetchReceived(cmd.Context(), c)
				if err != nil {
					return api.CLIError(err)
				}
				switch len(invs) {
				case 0:
					return clierr.New(clierr.ExitNotFound, "not_found", "no invitations for your emails; ask an owner to invite you")
				case 1:
					id = invs[0].ID
				default:
					return clierr.Usage("you have %d invitations; choose one: bree invites received", len(invs))
				}
			}
			var r struct {
				Membership membership `json:"membership"`
			}
			if err := c.Post(cmd.Context(), "/me/invitations/"+id+"/accept", nil, &r); err != nil {
				return api.CLIError(err)
			}
			if app.Out.JSON {
				app.Out.Object("membership", r.Membership, map[string]any{"result": "accepted", "dry_run": false})
				return nil
			}
			app.Out.Printf("You've joined %s (%s) as @%s, a %s.\n", r.Membership.Name, r.Membership.Slug, r.Membership.Handle, r.Membership.Role)
			return nil
		},
	}
}
