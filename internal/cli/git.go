package cli

import (
	"net/url"
	"strings"

	"github.com/breehq/bree-cli/internal/api"
	"github.com/breehq/bree-cli/internal/browser"
	"github.com/breehq/bree-cli/internal/clierr"
	"github.com/spf13/cobra"
)

type connection struct {
	ID         string `json:"id"`
	Provider   string `json:"provider"`
	Host       string `json:"host"`
	ExternalID string `json:"external_id"`
	Account    string `json:"account"`
	Status     string `json:"status"`
}

type repository struct {
	ID            string   `json:"id"`
	Provider      string   `json:"provider"`
	Host          string   `json:"host"`
	Path          string   `json:"path"`
	DefaultBranch string   `json:"default_branch"`
	PushBranches  []string `json:"push_branches"`
	Status        string   `json:"status"`
}

func connectionRows(cs []connection) [][]string {
	rows := make([][]string, len(cs))
	for i, x := range cs {
		rows[i] = []string{x.Account, x.Provider, x.Host, x.ExternalID, x.Status}
	}
	return rows
}

func repositoryRows(rs []repository) [][]string {
	rows := make([][]string, len(rs))
	for i, x := range rs {
		rows[i] = []string{x.Path, x.Host, x.DefaultBranch, strings.Join(x.PushBranches, " "), x.Status}
	}
	return rows
}

func authLinkCmd(app *App) *cobra.Command {
	var noBrowser bool
	cmd := &cobra.Command{
		Use:   "link <provider>",
		Short: "Link your account at a git provider, so Bree can act as you there",
		Long: `Link your account at a git provider, such as GitHub, in your browser. Work
you ask Bree to do there is done as you: your commits, your pushes, your pull
requests. Without a link, that work fails rather than being done as Bree.`,
		Example: `  bree auth link github`,
		Args:    usageArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, s, err := app.client(cmd.Context())
			if err != nil {
				return err
			}
			link := webURL(cmd.Context(), c, s.server) + "/link/" + url.PathEscape(args[0])
			opened := false
			if !noBrowser && browser.Disabled() == "" {
				opened = browser.Open(link)
			}
			if app.Out.JSON {
				app.Out.Event("link", map[string]any{"url": link, "browser_opened": opened})
				return nil
			}
			app.Out.Printf("Link your %s account: %s\n", args[0], link)
			if opened {
				app.Out.Note("%s", app.Out.Dim("Opened it in your browser."))
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&noBrowser, "no-browser", false, "don't open a browser; print the link")
	return cmd
}

func gitCmd(app *App) *cobra.Command {
	cmd := &cobra.Command{Use: "git", Short: "Your organization's git providers and repositories"}
	cmd.AddCommand(gitConnectCmd(app), gitConnectionsCmd(app), gitReposCmd(app), gitAppCmd(app))
	return cmd
}

func gitAppCmd(app *App) *cobra.Command {
	cmd := &cobra.Command{Use: "app", Short: "The install's GitHub App (instance admins)"}
	cmd.AddCommand(gitAppWebhookCmd(app))
	return cmd
}

func gitAppWebhookCmd(app *App) *cobra.Command {
	var url string
	cmd := &cobra.Command{
		Use:   "webhook",
		Short: "Point the GitHub App's webhook at this server, with a new secret",
		Long: `Point the install's GitHub App's webhook at this server's public webhook URL
(BREE_WEBHOOK_URL, or --url), with a new secret that Bree keeps. Use it when the
app was created without a webhook because the server's address was private, or
to move or rotate the webhook.

GitHub's API can't turn a webhook on or choose its events, so if the app was
created without one, finish on the app's settings page: the command says what
to change. Needs the setup scope: bree auth login --setup`,
		Example: `  bree git app webhook
  bree git app webhook --url https://hooks.bree.example.com/webhooks/github`,
		Args: usageArgs(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, _, err := app.client(cmd.Context())
			if err != nil {
				return err
			}
			body := map[string]string{}
			if url != "" {
				body["url"] = url
			}
			var r struct {
				Webhook struct {
					URL           string   `json:"url"`
					MissingEvents []string `json:"missing_events"`
					SettingsURL   string   `json:"settings_url"`
				} `json:"webhook"`
			}
			if err := c.Post(cmd.Context(), "/git/app/webhook", body, &r); err != nil {
				return api.CLIError(err)
			}
			if app.Out.JSON {
				app.Out.Object("webhook", r.Webhook, nil)
				return nil
			}
			app.Out.Printf("✓ the GitHub App's webhook now goes to %s, with a new secret\n", r.Webhook.URL)
			if len(r.Webhook.MissingEvents) > 0 {
				app.Out.Printf("! Finish at %s:\n", r.Webhook.SettingsURL)
				app.Out.Printf("  1. Under Webhook, tick Active, and Save changes.\n")
				app.Out.Printf("  2. Under Permissions & events → Subscribe to events, tick: %s; Save changes.\n", strings.Join(r.Webhook.MissingEvents, ", "))
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&url, "url", "", "the webhook URL (default: the server's BREE_WEBHOOK_URL)")
	return cmd
}

func gitConnectCmd(app *App) *cobra.Command {
	var id string
	cmd := &cobra.Command{
		Use:   "connect <provider>",
		Short: "Connect an account where Bree's app is installed (owners only)",
		Long: `Connect an account or group at a git provider to the organization: on
GitHub, an installation of the install's app. You can connect only what the
provider says you have access to, so link your account first: bree auth link.`,
		Example: `  bree git connect github
  bree git connect github --id 12345678`,
		Args: usageArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := app.orgClient(cmd.Context())
			if err != nil {
				return err
			}
			body := map[string]any{}
			if id != "" {
				body["external_id"] = id
			}
			var r struct {
				Connection connection `json:"connection"`
			}
			if err := c.Post(cmd.Context(), "/git/connections/"+url.PathEscape(args[0]), body, &r); err != nil {
				return api.CLIError(err)
			}
			if app.Out.JSON {
				app.Out.Object("connection", r.Connection, nil)
				return nil
			}
			app.Out.Printf("✓ connected %s at %s\n", app.Out.Bold(r.Connection.Account), r.Connection.Host)
			return nil
		},
	}
	cmd.Flags().StringVar(&id, "id", "", "the provider's id for the account (on GitHub, the installation id)")
	return cmd
}

func gitConnectionsCmd(app *App) *cobra.Command {
	return &cobra.Command{
		Use:   "connections",
		Short: "List the organization's connections",
		Long: `List the organization's connections. A connection's status is active,
suspended (its installation was suspended at the provider) or removed (the app
was uninstalled); nothing starts on a repository of a connection that isn't
active.`,
		Args: usageArgs(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := app.orgClient(cmd.Context())
			if err != nil {
				return err
			}
			var r struct {
				Connections []connection `json:"connections"`
			}
			if err := c.Get(cmd.Context(), "/git/connections", &r); err != nil {
				return api.CLIError(err)
			}
			if app.Out.JSON {
				app.Out.Object("connections", r.Connections, nil)
				return nil
			}
			app.Out.Table([]string{"account", "provider", "host", "id", "status"}, connectionRows(r.Connections))
			return nil
		},
	}
}

func gitReposCmd(app *App) *cobra.Command {
	cmd := &cobra.Command{Use: "repos", Short: "The repositories Bree works in"}
	cmd.AddCommand(&cobra.Command{
		Use:   "list",
		Short: "List the organization's repositories",
		Long: `List the organization's repositories. A repository's status is active or
removed: taken out of the app's installation, or its connection removed. An
owner adds a removed repository again with bree git repos add once the app can
reach it.`,
		Args: usageArgs(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := app.orgClient(cmd.Context())
			if err != nil {
				return err
			}
			var r struct {
				Repositories []repository `json:"repositories"`
			}
			if err := c.Get(cmd.Context(), "/git/repositories", &r); err != nil {
				return api.CLIError(err)
			}
			if app.Out.JSON {
				app.Out.Object("repositories", r.Repositories, nil)
				return nil
			}
			app.Out.Table([]string{"repository", "host", "default branch", "bree may push", "status"}, repositoryRows(r.Repositories))
			return nil
		},
	}, &cobra.Command{
		Use:     "add <owner/name>",
		Short:   "Add a repository a connection can reach (owners only)",
		Example: "  bree git repos add acme/api\n  bree git repos add github.com/acme/api",
		Args:    usageArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := app.orgClient(cmd.Context())
			if err != nil {
				return err
			}
			var r struct {
				Repository repository `json:"repository"`
			}
			if err := c.Post(cmd.Context(), "/git/repositories", map[string]any{"path": args[0]}, &r); err != nil {
				return api.CLIError(err)
			}
			if app.Out.JSON {
				app.Out.Object("repository", r.Repository, nil)
				return nil
			}
			app.Out.Printf("✓ added %s (default branch %s)\n", app.Out.Bold(r.Repository.Path), r.Repository.DefaultBranch)
			return nil
		},
	}, gitReposSetCmd(app), gitReposBuildCmd(app), gitReposBuildsCmd(app))
	return cmd
}

func gitReposSetCmd(app *App) *cobra.Command {
	var push []string
	cmd := &cobra.Command{
		Use:   "set <owner/name> --push-branches <pattern>...",
		Short: "Set which branches Bree may push to in a repository (owners only)",
		Long: `Set which branches Bree may push to. Patterns use * for anything, so * allows
every branch and bree/* only branches Bree names. New repositories allow bree/*.
Bree never deletes branches, whatever the patterns.`,
		Example: `  bree git repos set acme/api --push-branches '*'
  bree git repos set acme/api --push-branches 'bree/*' --push-branches 'feature/*'`,
		Args: usageArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(push) == 0 {
				return clierr.Usage("--push-branches is required")
			}
			c, err := app.orgClient(cmd.Context())
			if err != nil {
				return err
			}
			var r struct {
				Repository repository `json:"repository"`
			}
			if err := c.Patch(cmd.Context(), "/git/repositories", map[string]any{"path": args[0], "push_branches": push}, &r); err != nil {
				return api.CLIError(err)
			}
			if app.Out.JSON {
				app.Out.Object("repository", r.Repository, nil)
				return nil
			}
			app.Out.Printf("✓ Bree may push to %s in %s\n", strings.Join(r.Repository.PushBranches, ", "), app.Out.Bold(r.Repository.Path))
			return nil
		},
	}
	cmd.Flags().StringSliceVar(&push, "push-branches", nil, "branch patterns Bree may push to (repeat or comma-separate)")
	return cmd
}
