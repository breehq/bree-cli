package cli

import (
	"net/http"
	"net/url"
	"strings"

	"github.com/breehq/bree-cli/internal/api"
	"github.com/breehq/bree-cli/internal/browser"
	"github.com/breehq/bree-cli/internal/clierr"
	"github.com/spf13/cobra"
)

type slackApp struct {
	AppID    string `json:"app_id"`
	ClientID string `json:"client_id"`
	Name     string `json:"name"`
}

type slackConnection struct {
	TeamID      string `json:"team_id"`
	Team        string `json:"team"`
	BotUserID   string `json:"bot_user_id"`
	Status      string `json:"status"`
	ConnectedAt string `json:"connected_at"`
}

type slackChannel struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Private    bool   `json:"private"`
	BreeMember bool   `json:"bree_member"`
}

type slackStatus struct {
	App         *slackApp         `json:"app"`
	Connections []slackConnection `json:"connections"`
	InstallURL  any               `json:"install_url"`
}

func slackCmd(app *App) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "slack",
		Short: "Bree in Slack: the install's app and your organization's workspaces",
		Long: `Bree lives in Slack through one app per install. An instance admin creates it
(bree slack app create), an owner connects the organization's workspace
(bree slack connect), and each person links their Slack account the first
time they talk to Bree there.`,
	}
	appCmd := &cobra.Command{Use: "app", Short: "The install's Slack app"}
	appCmd.AddCommand(slackAppCreateCmd(app), slackAppUpdateCmd(app))
	cmd.AddCommand(appCmd, slackStatusCmd(app), slackChannelsCmd(app), slackConnectCmd(app), slackDisconnectCmd(app), slackLinkCmd(app))
	return cmd
}

func slackAppCreateCmd(app *App) *cobra.Command {
	var name string
	cmd := &cobra.Command{
		Use:   "create",
		Short: "Create the install's Slack app (instance admins only)",
		Long: `Create the install's Slack app from Bree's manifest. Slack needs an app
configuration token for this: generate one at https://api.slack.com/apps
("Your App Configuration Tokens"), in the workspace the app should belong to.
The token is read from stdin, used once and not kept.

Bree must know its public URLs first: BREE_PUBLIC_URL for browsers, and
BREE_WEBHOOK_URL for Slack's events.

Needs the setup scope: bree auth login --setup`,
		Example: `  bree slack app create
  pbpaste | bree slack app create --name "Bree (staging)"`,
		Args: usageArgs(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, _, err := app.client(cmd.Context())
			if err != nil {
				return err
			}
			token, err := readConfigToken(app)
			if err != nil {
				return err
			}
			var r struct {
				App    slackApp `json:"app"`
				Events struct {
					Verified bool   `json:"verified"`
					Error    string `json:"error,omitempty"`
				} `json:"events_url"`
			}
			body := map[string]string{"configuration_token": token, "name": name}
			if err := c.Post(cmd.Context(), "/slack/app", body, &r); err != nil {
				return api.CLIError(err)
			}
			if app.Out.JSON {
				app.Out.Object("app", r.App, map[string]any{"events_url": r.Events})
				return nil
			}
			app.Out.Printf("✓ created the Slack app %s (%s)\n", app.Out.Bold(r.App.Name), r.App.AppID)
			if r.Events.Verified {
				app.Out.Printf("✓ Slack verified its events URL\n")
			} else {
				app.Out.Printf("! Slack couldn't verify its events URL (%s). Check that the webhook URL is public, then click Retry at https://api.slack.com/apps/%s/event-subscriptions\n", r.Events.Error, r.App.AppID)
			}
			app.Out.Note("%s", "Next, an owner runs: bree slack connect")
			return nil
		},
	}
	cmd.Flags().StringVar(&name, "name", "Bree", "the app's name in Slack")
	return cmd
}

func readConfigToken(app *App) (string, error) {
	token, err := app.readSecret("Paste the app configuration token (input hidden), then Enter: ")
	if err != nil {
		return "", err
	}
	if !strings.HasPrefix(token, "xoxe.xoxp-") {
		return "", clierr.Usage("that isn't an app configuration token (they start with xoxe.xoxp-)")
	}
	return token, nil
}

func slackAppUpdateCmd(app *App) *cobra.Command {
	return &cobra.Command{
		Use:   "update",
		Short: "Bring the install's Slack app up to date with Bree's manifest (instance admins only)",
		Long: `Update the install's Slack app from Bree's manifest: its scopes, events and
URLs. Run it when Bree needs a scope the app doesn't have yet. Like create, it
needs an app configuration token from https://api.slack.com/apps ("Your App
Configuration Tokens"), read from stdin, used once and not kept.

Each connected workspace approves new scopes once: an owner runs
bree slack connect again.

Needs the setup scope: bree auth login --setup`,
		Example: `  bree slack app update`,
		Args:    usageArgs(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, _, err := app.client(cmd.Context())
			if err != nil {
				return err
			}
			token, err := readConfigToken(app)
			if err != nil {
				return err
			}
			var r struct {
				App    slackApp `json:"app"`
				Scopes []string `json:"scopes"`
			}
			body := map[string]string{"configuration_token": token}
			if err := c.Do(cmd.Context(), http.MethodPatch, "/slack/app", body, &r); err != nil {
				return api.CLIError(err)
			}
			if app.Out.JSON {
				app.Out.Object("app", r.App, map[string]any{"scopes": r.Scopes})
				return nil
			}
			app.Out.Printf("✓ updated the Slack app %s (%s)\n", app.Out.Bold(r.App.Name), r.App.AppID)
			app.Out.Printf("Scopes: %s\n", strings.Join(r.Scopes, ", "))
			app.Out.Note("%s", "Each workspace approves new scopes once: an owner runs bree slack connect")
			return nil
		},
	}
}

func slackChannelsCmd(app *App) *cobra.Command {
	var name string
	cmd := &cobra.Command{
		Use:   "channels",
		Short: "List the workspace's Slack channels, to find a channel's id by its name",
		Long: `List the channels of the organization's Slack workspace: each one's name, id,
whether it's private, and whether Bree is in it. Extensions name channels by
id (permissions.slack, ctx.slack.post); this is how to find one. Archived
channels are left out. A private channel is listed only if Bree is in it and
so are you, through the Slack account you linked (bree slack link).

Bree must be in a channel to post or listen there: invite it with /invite.`,
		Example: `  bree slack channels
  bree slack channels --name pr-reviews`,
		Args: usageArgs(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := app.orgClient(cmd.Context())
			if err != nil {
				return err
			}
			path := "/slack/channels"
			if name != "" {
				path += "?" + url.Values{"name": {name}}.Encode()
			}
			var r struct {
				Channels []slackChannel `json:"channels"`
			}
			if err := c.Get(cmd.Context(), path, &r); err != nil {
				return api.CLIError(err)
			}
			if app.Out.JSON {
				app.Out.Object("channels", r.Channels, map[string]any{"org": c.Org})
				return nil
			}
			if len(r.Channels) == 0 {
				if name != "" {
					app.Out.Printf("No channel's name contains %q.\n", strings.TrimPrefix(name, "#"))
				} else {
					app.Out.Printf("No channels.\n")
				}
				return nil
			}
			app.printSlackChannels(r.Channels)
			return nil
		},
	}
	cmd.Flags().StringVar(&name, "name", "", "only channels whose name contains this (case-insensitive)")
	return cmd
}

func (a *App) printSlackChannels(channels []slackChannel) {
	rows := make([][]string, len(channels))
	for i, ch := range channels {
		kind, member := "public", "no"
		if ch.Private {
			kind = "private"
		}
		if ch.BreeMember {
			member = "yes"
		}
		rows[i] = []string{"#" + ch.Name, ch.ID, kind, member}
	}
	a.Out.Table([]string{"channel", "id", "kind", "bree in it"}, rows)
}

func slackStatusCmd(app *App) *cobra.Command {
	return &cobra.Command{
		Use:   "status",
		Short: "Show the install's Slack app and the organization's workspaces",
		Args:  usageArgs(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := app.orgClient(cmd.Context())
			if err != nil {
				return err
			}
			var r slackStatus
			if err := c.Get(cmd.Context(), "/slack", &r); err != nil {
				return api.CLIError(err)
			}
			if app.Out.JSON {
				app.Out.Object("slack", r, map[string]any{"org": c.Org})
				return nil
			}
			if r.App == nil {
				app.Out.Printf("This install has no Slack app yet: an instance admin runs bree slack app create.\n")
				return nil
			}
			app.Out.Printf("App: %s (%s)\n", app.Out.Bold(r.App.Name), r.App.AppID)
			if len(r.Connections) == 0 {
				app.Out.Printf("No workspace is connected to %s. An owner runs: bree slack connect\n", c.Org)
				return nil
			}
			rows := make([][]string, len(r.Connections))
			for i, x := range r.Connections {
				rows[i] = []string{x.Team, x.TeamID, x.Status, x.ConnectedAt}
			}
			app.Out.Table([]string{"workspace", "id", "status", "connected"}, rows)
			return nil
		},
	}
}

func slackConnectCmd(app *App) *cobra.Command {
	var noBrowser bool
	cmd := &cobra.Command{
		Use:   "connect",
		Short: "Install Bree in your Slack workspace (owners only)",
		Long: `Install the app in a Slack workspace and connect it to the organization. You
finish in the browser, signed in to Bree and to Slack. A workspace belongs to
one organization.`,
		Args: usageArgs(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := app.orgClient(cmd.Context())
			if err != nil {
				return err
			}
			var r slackStatus
			if err := c.Get(cmd.Context(), "/slack", &r); err != nil {
				return api.CLIError(err)
			}
			link, ok := r.InstallURL.(string)
			switch {
			case r.App == nil:
				return clierr.Usage("this install has no Slack app yet: an instance admin runs bree slack app create")
			case !ok:
				return clierr.Usage("only an owner of %s can connect Slack", c.Org)
			}
			return openLink(app, link, "Install Bree in your Slack workspace", noBrowser)
		},
	}
	cmd.Flags().BoolVar(&noBrowser, "no-browser", false, "don't open a browser; print the link")
	return cmd
}

func slackDisconnectCmd(app *App) *cobra.Command {
	return &cobra.Command{
		Use:   "disconnect <workspace-id>",
		Short: "Disconnect a Slack workspace and revoke Bree's token there (owners only)",
		Args:  usageArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := app.orgClient(cmd.Context())
			if err != nil {
				return err
			}
			var r struct {
				Connection slackConnection `json:"connection"`
			}
			if err := c.Delete(cmd.Context(), "/slack/connections/"+url.PathEscape(args[0]), &r); err != nil {
				return api.CLIError(err)
			}
			if app.Out.JSON {
				app.Out.Object("connection", r.Connection, nil)
				return nil
			}
			app.Out.Printf("✓ disconnected %s\n", app.Out.Bold(r.Connection.Team))
			return nil
		},
	}
}

func slackLinkCmd(app *App) *cobra.Command {
	var noBrowser bool
	cmd := &cobra.Command{
		Use:   "link [workspace-id]",
		Short: "Link your Slack account, so Bree knows you there",
		Long: `Link your account in a connected Slack workspace by signing in with Slack.
Bree acts on what you say in Slack only once it's linked. Without a workspace
id, the organization's only workspace is used.`,
		Args: usageArgs(cobra.MaximumNArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := app.orgClient(cmd.Context())
			if err != nil {
				return err
			}
			team := ""
			if len(args) == 1 {
				team = args[0]
			} else {
				var r slackStatus
				if err := c.Get(cmd.Context(), "/slack", &r); err != nil {
					return api.CLIError(err)
				}
				if len(r.Connections) != 1 {
					return clierr.Usage("%s has %d Slack workspaces; name one: bree slack link <workspace-id>", c.Org, len(r.Connections))
				}
				team = r.Connections[0].TeamID
			}
			link := webURL(cmd.Context(), c, c.Server) + "/slack/link?team=" + url.QueryEscape(team)
			return openLink(app, link, "Link your Slack account", noBrowser)
		},
	}
	cmd.Flags().BoolVar(&noBrowser, "no-browser", false, "don't open a browser; print the link")
	return cmd
}

func openLink(app *App, link, what string, noBrowser bool) error {
	opened := false
	if !noBrowser && browser.Disabled() == "" {
		opened = browser.Open(link)
	}
	if app.Out.JSON {
		app.Out.Event("link", map[string]any{"url": link, "browser_opened": opened})
		return nil
	}
	app.Out.Printf("%s: %s\n", what, link)
	if opened {
		app.Out.Note("%s", app.Out.Dim("Opened it in your browser."))
	}
	return nil
}
