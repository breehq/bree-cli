package cli

import (
	"fmt"
	"net/url"
	"strings"

	"github.com/breehq/bree-cli/internal/api"
	"github.com/breehq/bree-cli/internal/browser"
	"github.com/breehq/bree-cli/internal/clierr"
	"github.com/spf13/cobra"
)

type mcpTool struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"input_schema"`
}

type mcpServer struct {
	ID              string    `json:"id"`
	Name            string    `json:"name"`
	Description     *string   `json:"description"`
	URL             string    `json:"url"`
	Auth            string    `json:"auth"`
	Secret          *string   `json:"secret"`
	Header          string    `json:"header"`
	Prefix          string    `json:"prefix"`
	Kinds           []string  `json:"kinds"`
	ToolsMode       string    `json:"tools_mode"`
	ToolsAllowed    []string  `json:"tools_allowed"`
	ProtocolVersion *string   `json:"protocol_version"`
	Tools           []mcpTool `json:"tools"`
	ToolsFetchedAt  *string   `json:"tools_fetched_at"`
	ToolsExpireAt   *string   `json:"tools_expire_at"`
	LastError       *string   `json:"last_error"`
	OAuth           *struct {
		Issuer     string `json:"issuer"`
		ClientID   string `json:"client_id"`
		Registered bool   `json:"registered"`
	} `json:"oauth"`
	Linked    *bool   `json:"linked"`
	LinkURL   *string `json:"link_url"`
	CreatedBy string  `json:"created_by"`
	CreatedAt string  `json:"created_at"`
}

type mcpAuthorization struct {
	Linked    bool    `json:"linked"`
	ExpiresAt *string `json:"expires_at"`
	LinkURL   string  `json:"link_url"`
}

func mcpCmd(app *App) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "mcp",
		Short: "MCP servers whose tools the organization's agents get",
		Long: `Agents reach every tool through one MCP server, Bree's tool gateway. An owner
registers other hosted MCP servers here, and the gateway passes their tools
on, named <server>__<tool> so they never collide. Only servers over streamable
HTTP are supported.

Agents are told which servers they get tools from, with each one's
description, so they know to look for them; set it with --description.

The gateway adds the server's credential to each call, so it never reaches an
agent's sandbox. A server authenticates with one of:

  none    no credential
  secret  an organization secret (bree secrets), sent in a header
  person  each person's own account at the server, linked in a browser with
          bree mcp link; calls act as the person the agent works for

Which tools agents may call, and which need someone's approval, is the tool
policy: bree tools policy. Members read; adding, changing and removing servers
needs the setup scope.`,
	}
	cmd.AddCommand(mcpListCmd(app), mcpShowCmd(app), mcpAddCmd(app), mcpUpdateCmd(app), mcpRemoveCmd(app),
		mcpRefreshCmd(app), mcpLinkCmd(app), mcpUnlinkCmd(app))
	return cmd
}

func mcpPath(name string, rest ...string) string {
	return "/mcp-servers/" + url.PathEscape(name) + strings.Join(rest, "")
}

func mcpAuthLabel(s mcpServer) string {
	switch s.Auth {
	case "secret":
		secret := "?"
		if s.Secret != nil {
			secret = *s.Secret
		}
		return "secret " + secret
	case "person":
		return "each person's account"
	}
	return s.Auth
}

func mcpDescription(s mcpServer) string {
	if s.Description == nil {
		return ""
	}
	return *s.Description
}

func shorten(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-3]) + "..."
}

func mcpListCmd(app *App) *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "List the organization's MCP servers",
		Args:  usageArgs(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := app.orgClient(cmd.Context())
			if err != nil {
				return err
			}
			var r struct {
				Servers []mcpServer `json:"servers"`
			}
			if err := c.Get(cmd.Context(), "/mcp-servers", &r); err != nil {
				return api.CLIError(err)
			}
			if app.Out.JSON {
				app.Out.Object("servers", r.Servers, map[string]any{"org": c.Org, "next_cursor": nil})
				return nil
			}
			if len(r.Servers) == 0 {
				app.Out.Printf("No MCP servers. Add one with: bree mcp add <name> --url <url>\n")
				return nil
			}
			rows := make([][]string, len(r.Servers))
			for i, s := range r.Servers {
				state := "ok"
				if s.LastError != nil && *s.LastError != "" {
					state = "error"
				}
				if s.Auth == "person" && s.Linked != nil && !*s.Linked {
					state += ", not linked"
				}
				rows[i] = []string{s.Name, shorten(mcpDescription(s), 60), s.URL, mcpAuthLabel(s), strings.Join(s.Kinds, ", "), fmt.Sprint(len(s.Tools)), state}
			}
			app.Out.Table([]string{"name", "description", "url", "auth", "agents", "tools", "state"}, rows)
			return nil
		},
	}
}

func mcpShowCmd(app *App) *cobra.Command {
	return &cobra.Command{
		Use:     "show <name>",
		Short:   "Show an MCP server: its tools, protocol, authentication and last error",
		Example: "  bree mcp show linear",
		Args:    usageArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := app.orgClient(cmd.Context())
			if err != nil {
				return err
			}
			var r struct {
				Server mcpServer `json:"server"`
			}
			if err := c.Get(cmd.Context(), mcpPath(args[0]), &r); err != nil {
				return api.CLIError(err)
			}
			if app.Out.JSON {
				app.Out.Object("server", r.Server, map[string]any{"org": c.Org})
				return nil
			}
			showMCPServer(app, r.Server)
			return nil
		},
	}
}

func showMCPServer(app *App, s mcpServer) {
	app.Out.Printf("%s %s\n", app.Out.Bold(s.Name), s.URL)
	if d := mcpDescription(s); d != "" {
		app.Out.Printf("%s\n", d)
	} else {
		app.Out.Printf("%s\n", app.Out.Dim(fmt.Sprintf("No description; agents see only its name. Add one with: bree mcp update %s --description <text>", s.Name)))
	}
	switch s.Auth {
	case "secret":
		secret := "?"
		if s.Secret != nil {
			secret = *s.Secret
		}
		line := fmt.Sprintf("the organization secret %s, in the %s header", secret, s.Header)
		if s.Prefix != "" {
			line += fmt.Sprintf(" after %q", s.Prefix)
		}
		app.Out.Printf("Auth:      %s\n", line)
	case "person":
		app.Out.Printf("Auth:      each person's own account\n")
		if s.OAuth != nil {
			how := "client " + s.OAuth.ClientID
			if s.OAuth.Registered {
				how = "registered itself as client " + s.OAuth.ClientID
			}
			app.Out.Printf("           at %s; Bree %s\n", s.OAuth.Issuer, how)
		}
		switch {
		case s.Linked != nil && *s.Linked:
			app.Out.Printf("You:       linked\n")
		default:
			app.Out.Printf("You:       not linked; calls made for you fail until you run: bree mcp link %s\n", s.Name)
		}
	default:
		app.Out.Printf("Auth:      none\n")
	}
	app.Out.Printf("Agents:    %s\n", orAll(s.Kinds, "none"))
	protocol := "unknown until its tools are fetched"
	if s.ProtocolVersion != nil {
		protocol = *s.ProtocolVersion
	}
	app.Out.Printf("Protocol:  %s\n", protocol)
	switch s.ToolsMode {
	case "", "inherit":
		app.Out.Printf("Policy:    the organization's (bree tools policy show)\n")
	case "listed":
		app.Out.Printf("Policy:    only %s\n", orAll(s.ToolsAllowed, "none"))
	default:
		app.Out.Printf("Policy:    %s of its tools\n", s.ToolsMode)
	}
	if s.LastError != nil && *s.LastError != "" {
		app.Out.Printf("Last error: %s\n", *s.LastError)
	}
	fetched := ""
	if s.ToolsFetchedAt != nil {
		fetched = ", fetched " + *s.ToolsFetchedAt
	}
	app.Out.Printf("\n%s%s\n", app.Out.Bold(fmt.Sprintf("Tools (%d)", len(s.Tools))), fetched)
	if len(s.Tools) == 0 {
		app.Out.Printf("None yet. Fetch them now with: bree mcp refresh %s\n", s.Name)
		return
	}
	rows := make([][]string, len(s.Tools))
	for i, t := range s.Tools {
		desc, _, _ := strings.Cut(strings.TrimSpace(t.Description), "\n")
		rows[i] = []string{t.Name, desc}
	}
	app.Out.Table([]string{"tool", "description"}, rows)
}

// mcpFlags are the settings add and update share.
type mcpFlags struct {
	url, description, auth, secret, header, prefix, clientID string
	kinds, scopes                                            []string
	clientSecretStdin                                        bool
}

func (m *mcpFlags) register(cmd *cobra.Command, adding bool) {
	f := cmd.Flags()
	f.StringVar(&m.url, "url", "", "the server's streamable HTTP endpoint")
	f.StringVar(&m.description, "description", "", "what it's for, in one line (at most 200 characters); agents read it. \"\" clears it")
	if adding {
		f.StringVar(&m.auth, "auth", "none", "how it authenticates: none, secret or person")
	}
	f.StringVar(&m.secret, "secret", "", "auth secret: the organization secret to send (bree secrets list)")
	f.StringVar(&m.header, "header", "", "auth secret: the header it goes in (default authorization)")
	f.StringVar(&m.prefix, "prefix", "", `auth secret: text before the secret's value, such as "Bearer "`)
	f.StringSliceVar(&m.kinds, "kinds", nil, "the agents that get its tools: front, task (default both)")
	f.StringVar(&m.clientID, "client-id", "", "auth person: Bree's OAuth client id, when the server can't register Bree itself")
	f.BoolVar(&m.clientSecretStdin, "client-secret-stdin", false, "auth person: read the OAuth client secret from stdin")
	f.StringSliceVar(&m.scopes, "scopes", nil, "auth person: OAuth scopes to ask for")
}

func (m *mcpFlags) body(cmd *cobra.Command, app *App) (map[string]any, error) {
	body := map[string]any{}
	f := cmd.Flags()
	for flag, key := range map[string]string{"url": "url", "description": "description", "secret": "secret", "header": "header", "prefix": "prefix", "client-id": "client_id"} {
		if f.Changed(flag) {
			v, _ := f.GetString(flag)
			body[key] = v
		}
	}
	if f.Changed("kinds") {
		body["kinds"] = m.kinds
	}
	if f.Changed("scopes") {
		body["scopes"] = m.scopes
	}
	if m.clientSecretStdin {
		v, err := app.readSecret("Paste the OAuth client secret (input hidden), then Enter: ")
		if err != nil {
			return nil, err
		}
		body["client_secret"] = v
	}
	return body, nil
}

func mcpAddCmd(app *App) *cobra.Command {
	var m mcpFlags
	cmd := &cobra.Command{
		Use:   "add <name>",
		Short: "Register an MCP server (owners only)",
		Long: `Registers a hosted MCP server and fetches its tools. The name is lowercase
letters, digits, - and _, starting with a letter, and prefixes its tools:
create_issue on a server named linear reaches agents as linear__create_issue.

Describe what the server is for with --description, in one line. Agents are
told the names and descriptions of the servers they get tools from, and
bree_help finds a server by its name, its description and its tools.

With --auth secret, Bree sends an organization secret in a header on each call.
With --auth person, each person links their own account (bree mcp link). Bree
registers itself with the server's authorization server when it allows that;
otherwise give the client you registered there with --client-id, and its
secret on stdin with --client-secret-stdin.

Every tool the server offers is enabled, including ones it adds later, until
the tool policy says otherwise. Needs the setup scope.`,
		Example: `  bree mcp add docs --url https://docs.example.com/mcp --description "The product's public documentation"
  bree mcp add sentry --url https://mcp.sentry.example/mcp --auth secret --secret SENTRY_TOKEN --prefix "Bearer "
  bree mcp add linear --url https://mcp.linear.example/mcp --auth person --kinds task
  bree mcp add internal --url https://mcp.acme.example/mcp --auth person --client-id bree --client-secret-stdin < secret.txt`,
		Args: usageArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			if m.url == "" {
				return clierr.Usage("give the server's URL with --url")
			}
			switch m.auth {
			case "none", "person":
				if m.secret != "" || m.header != "" || m.prefix != "" {
					return clierr.Usage("--secret, --header and --prefix need --auth secret")
				}
			case "secret":
				if m.secret == "" {
					return clierr.Usage("--auth secret needs --secret <name>")
				}
			default:
				return clierr.Usage("--auth is none, secret or person")
			}
			if m.auth != "person" && (m.clientID != "" || m.clientSecretStdin || len(m.scopes) > 0) {
				return clierr.Usage("--client-id, --client-secret-stdin and --scopes need --auth person")
			}
			body, err := m.body(cmd, app)
			if err != nil {
				return err
			}
			body["name"] = args[0]
			body["url"] = m.url
			body["auth"] = m.auth
			c, err := app.orgClient(cmd.Context())
			if err != nil {
				return err
			}
			var r struct {
				Server mcpServer `json:"server"`
			}
			if err := c.Post(cmd.Context(), "/mcp-servers", body, &r); err != nil {
				return api.CLIError(err)
			}
			if app.Out.JSON {
				app.Out.Object("server", r.Server, map[string]any{"org": c.Org, "result": "created", "dry_run": false})
				return nil
			}
			s := r.Server
			app.Out.Printf("Added %s with %s; %s agents get its tools.\n", s.Name, plural(len(s.Tools), "tool", "tools"), orAll(s.Kinds, "no"))
			if s.LastError != nil && *s.LastError != "" {
				app.Out.Printf("Fetching its tools failed: %s\n", *s.LastError)
			}
			if s.Auth == "person" {
				app.Out.Printf("Each person links their account with: bree mcp link %s\n", s.Name)
			}
			return nil
		},
	}
	m.register(cmd, true)
	return cmd
}

func mcpUpdateCmd(app *App) *cobra.Command {
	var m mcpFlags
	cmd := &cobra.Command{
		Use:   "update <name>",
		Short: "Change an MCP server's description, URL, credential or agents (owners only)",
		Long: `Changes only the settings given. To change how a server authenticates, remove
it and add it again. Needs the setup scope.`,
		Example: `  bree mcp update linear --kinds front,task
  bree mcp update linear --description "Issues and projects in the team's Linear workspace"
  bree mcp update sentry --secret SENTRY_TOKEN_2`,
		Args: usageArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			body, err := m.body(cmd, app)
			if err != nil {
				return err
			}
			if len(body) == 0 {
				return clierr.Usage("nothing to change; see: bree mcp update --help")
			}
			c, err := app.orgClient(cmd.Context())
			if err != nil {
				return err
			}
			var r struct {
				Server mcpServer `json:"server"`
			}
			if err := c.Patch(cmd.Context(), mcpPath(args[0]), body, &r); err != nil {
				return api.CLIError(err)
			}
			if app.Out.JSON {
				app.Out.Object("server", r.Server, map[string]any{"org": c.Org, "result": "updated", "dry_run": false})
				return nil
			}
			app.Out.Printf("Updated %s.\n", r.Server.Name)
			return nil
		},
	}
	m.register(cmd, false)
	return cmd
}

func mcpRemoveCmd(app *App) *cobra.Command {
	return &cobra.Command{
		Use:   "remove <name>",
		Short: "Remove an MCP server; agents lose its tools (owners only)",
		Long:  `Removes the server. Agents stop getting its tools. Needs the setup scope.`,
		Args:  usageArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := app.orgClient(cmd.Context())
			if err != nil {
				return err
			}
			var r struct {
				Server mcpServer `json:"server"`
			}
			if err := c.Delete(cmd.Context(), mcpPath(args[0]), &r); err != nil {
				return api.CLIError(err)
			}
			if app.Out.JSON {
				app.Out.Object("server", r.Server, map[string]any{"org": c.Org, "result": "deleted", "dry_run": false})
				return nil
			}
			app.Out.Printf("Removed %s. Agents no longer get its tools.\n", r.Server.Name)
			return nil
		},
	}
}

func mcpRefreshCmd(app *App) *cobra.Command {
	return &cobra.Command{
		Use:   "refresh <name>",
		Short: "Fetch an MCP server's tool list now",
		Long: `Bree fetches a server's tools when it's added and again when the list expires.
This fetches them now, for a server that just added or changed tools.`,
		Args: usageArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := app.orgClient(cmd.Context())
			if err != nil {
				return err
			}
			var r struct {
				Server mcpServer `json:"server"`
			}
			if err := c.Post(cmd.Context(), mcpPath(args[0], "/refresh"), map[string]any{}, &r); err != nil {
				return api.CLIError(err)
			}
			if app.Out.JSON {
				app.Out.Object("server", r.Server, map[string]any{"org": c.Org})
				return nil
			}
			app.Out.Printf("Fetched %s from %s.\n", plural(len(r.Server.Tools), "tool", "tools"), r.Server.Name)
			return nil
		},
	}
}

func mcpLinkCmd(app *App) *cobra.Command {
	var noBrowser bool
	cmd := &cobra.Command{
		Use:   "link <name>",
		Short: "Link your account at an MCP server, so agents' calls there act as you",
		Long: `For a server whose auth is person: opens the server's sign-in in your browser.
Calls agents make there for you then act as you. Without a link, those calls
fail. Linking again replaces your link.`,
		Example: `  bree mcp link linear`,
		Args:    usageArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := app.orgClient(cmd.Context())
			if err != nil {
				return err
			}
			var r struct {
				Authorization mcpAuthorization `json:"authorization"`
			}
			if err := c.Get(cmd.Context(), mcpPath(args[0], "/authorization"), &r); err != nil {
				return api.CLIError(err)
			}
			link := r.Authorization.LinkURL
			if link == "" {
				return clierr.New(clierr.ExitFailed, "no_link_url", "%s didn't give a link; it may not use each person's account (bree mcp show %s)", args[0], args[0])
			}
			opened := false
			if !noBrowser && browser.Disabled() == "" {
				opened = browser.Open(link)
			}
			if app.Out.JSON {
				app.Out.Event("link", map[string]any{"url": link, "browser_opened": opened, "linked": r.Authorization.Linked})
				return nil
			}
			if r.Authorization.Linked {
				app.Out.Printf("You're linked already; linking again replaces it.\n")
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

func mcpUnlinkCmd(app *App) *cobra.Command {
	return &cobra.Command{
		Use:   "unlink <name>",
		Short: "Unlink your account at an MCP server",
		Long:  `Bree forgets your authorization at the server. Calls agents make there for you fail until you link again.`,
		Args:  usageArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := app.orgClient(cmd.Context())
			if err != nil {
				return err
			}
			var r struct {
				Authorization mcpAuthorization `json:"authorization"`
			}
			if err := c.Delete(cmd.Context(), mcpPath(args[0], "/authorization"), &r); err != nil {
				return api.CLIError(err)
			}
			if app.Out.JSON {
				app.Out.Object("authorization", r.Authorization, map[string]any{"org": c.Org, "server": args[0], "result": "deleted", "dry_run": false})
				return nil
			}
			app.Out.Printf("Unlinked your %s account.\n", args[0])
			return nil
		},
	}
}
