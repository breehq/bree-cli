package cli

import (
	"encoding/json"
	"net/url"
	"os"
	"slices"
	"strings"

	"github.com/breehq/bree-cli/internal/api"
	"github.com/breehq/bree-cli/internal/clierr"
	"github.com/spf13/cobra"
)

type appAccess struct {
	Tools              []string `json:"tools"`
	ToolsWithoutAsking []string `json:"tools_without_asking"`
	UnattendedTools    []string `json:"unattended_tools"`
	EnabledBy          string   `json:"enabled_by"`
	EnabledAt          string   `json:"enabled_at"`
}

type connectedApp struct {
	ID               string     `json:"id"`
	Name             string     `json:"name"`
	Scope            string     `json:"scope"`
	JWKSURL          *string    `json:"jwks_url"`
	Keys             []string   `json:"keys"`
	MCPURL           string     `json:"mcp_url"`
	Profiles         []string   `json:"profiles"`
	LinkEmailDomains []string   `json:"link_email_domains"`
	DisabledAt       *string    `json:"disabled_at"`
	CreatedAt        string     `json:"created_at"`
	Access           *appAccess `json:"access"`
}

func appsCmd(app *App) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "apps",
		Short: "Connected apps: products that bring their own people to Bree",
		Long: `An app is a product of yours, with its own sign-in, that puts Bree in its
pages. It vouches for the person signed in to it, on one record at a time, and
Bree talks with them there, with the tools listed for the app and no others.
Its conversations are for the people it vouches for: other members can't read
them.

The app signs with its own key and Bree only verifies, so Bree holds no secret
of the app's. A name is never reused: an app can't be removed, only disabled,
and disabling it ends its access at once.

An owner connects the organization's own apps. An instance admin connects an
app that serves several organizations, and each organization's owner turns it
on with bree apps access set. Members read; changes need the setup scope:
bree auth login --setup`,
	}
	cmd.AddCommand(appsListCmd(app), appsShowCmd(app), appsAddCmd(app), appsUpdateCmd(app),
		appsToggleCmd(app, "enable"), appsToggleCmd(app, "disable"), appsAccessCmd(app))
	return cmd
}

func appPath(name string, rest ...string) string {
	return "/apps/" + url.PathEscape(name) + strings.Join(rest, "")
}

func appState(a connectedApp) string {
	switch {
	case a.DisabledAt != nil:
		return "disabled"
	case a.Access == nil:
		return "off"
	}
	return "on"
}

func appsListCmd(app *App) *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "List the organization's apps and the instance's",
		Args:  usageArgs(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := app.orgClient(cmd.Context())
			if err != nil {
				return err
			}
			var r struct {
				Apps []connectedApp `json:"apps"`
			}
			if err := c.Get(cmd.Context(), "/apps", &r); err != nil {
				return api.CLIError(err)
			}
			if app.Out.JSON {
				app.Out.Object("apps", r.Apps, map[string]any{"org": c.Org, "next_cursor": nil})
				return nil
			}
			if len(r.Apps) == 0 {
				app.Out.Printf("No apps. Connect one with: bree apps add <name> --jwks-url <url> --mcp-url <url> --tool <tool>\n")
				return nil
			}
			rows := make([][]string, len(r.Apps))
			for i, a := range r.Apps {
				tools := "—"
				if a.Access != nil {
					tools = plural(len(a.Access.Tools), "tool", "tools")
				}
				rows[i] = []string{a.Name, a.Scope, appState(a), tools, a.MCPURL}
			}
			app.Out.Table([]string{"name", "scope", "state", "tools", "mcp url"}, rows)
			return nil
		},
	}
}

func appsShowCmd(app *App) *cobra.Command {
	return &cobra.Command{
		Use:     "show <name>",
		Short:   "Show an app: its registration, and which tools ask, run without asking or run with nobody present",
		Example: "  bree apps show crm",
		Args:    usageArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := app.orgClient(cmd.Context())
			if err != nil {
				return err
			}
			var r struct {
				App connectedApp `json:"app"`
			}
			if err := c.Get(cmd.Context(), appPath(args[0]), &r); err != nil {
				return api.CLIError(err)
			}
			if app.Out.JSON {
				app.Out.Object("app", r.App, map[string]any{"org": c.Org})
				return nil
			}
			showApp(app, c.Org, r.App)
			return nil
		},
	}
}

func showApp(app *App, org string, a connectedApp) {
	app.Out.Printf("%s %s\n", app.Out.Bold(a.Name), app.Out.Dim(a.ID))
	if a.DisabledAt != nil {
		app.Out.Printf("Disabled %s: it has no access, whatever is listed below. To undo: bree apps enable %s\n", day(*a.DisabledAt), a.Name)
	}
	switch a.Scope {
	case "instance":
		app.Out.Printf("Scope:     the instance's, turned on by each organization\n")
	default:
		app.Out.Printf("Scope:     the organization's own\n")
	}
	app.Out.Printf("MCP:       %s\n", a.MCPURL)
	keys := "registered with the app"
	if a.JWKSURL != nil {
		keys = *a.JWKSURL
	}
	app.Out.Printf("Keys:      %s (%s)\n", keys, orAll(a.Keys, "none seen"))
	app.Out.Printf("Profiles:  %s\n", orAll(a.Profiles, "none"))
	app.Out.Printf("Email:     %s\n", orAll(a.LinkEmailDomains, "never links people by email"))
	if a.Access == nil {
		app.Out.Printf("\nOff in %s. An owner turns it on with: bree apps access set %s --tool <tool>\n", org, a.Name)
		return
	}
	var asks []string
	for _, t := range a.Access.Tools {
		if !slices.Contains(a.Access.ToolsWithoutAsking, t) {
			asks = append(asks, t)
		}
	}
	app.Out.Printf("\n%s, by %s on %s\n", app.Out.Bold("On in "+org), a.Access.EnabledBy, day(a.Access.EnabledAt))
	app.Out.Printf("Asks the person first:    %s\n", orAll(asks, "none"))
	app.Out.Printf("Runs without asking:      %s\n", orAll(a.Access.ToolsWithoutAsking, "none"))
	app.Out.Printf("Runs with nobody present: %s\n", orAll(a.Access.UnattendedTools, "none"))
	app.Out.Printf("%s\n", app.Out.Dim("The organization's tool policy can restrict these further: bree tools policy show"))
}

type appFlags struct {
	jwksURL, jwksFile, mcpURL                            string
	tools, noAsk, unattended, profiles, linkEmailDomains []string
}

func (a *appFlags) register(cmd *cobra.Command) {
	f := cmd.Flags()
	f.StringVar(&a.jwksURL, "jwks-url", "", "where the app publishes its public keys (a JWKS)")
	f.StringVar(&a.jwksFile, "jwks-file", "", "read the app's public keys (a JWKS) from this file instead")
	f.StringVar(&a.mcpURL, "mcp-url", "", "the MCP server the app's tools come from; its credentials go nowhere else")
	f.StringSliceVar(&a.profiles, "agent-profile", nil, "agent profiles the app may name (repeat or comma-separate)")
}

func (a *appFlags) registerTools(cmd *cobra.Command) {
	f := cmd.Flags()
	f.StringSliceVar(&a.tools, "tool", nil, "a tool its conversations may use (repeat or comma-separate)")
	f.StringSliceVar(&a.noAsk, "no-ask", nil, "a tool that runs without asking the person (repeat or comma-separate)")
	f.StringSliceVar(&a.unattended, "unattended", nil, "a tool it may use with nobody present (repeat or comma-separate)")
}

func (a *appFlags) body(cmd *cobra.Command) (map[string]any, error) {
	body := map[string]any{}
	f := cmd.Flags()
	for flag, key := range map[string]string{"jwks-url": "jwks_url", "mcp-url": "mcp_url"} {
		if f.Changed(flag) {
			v, _ := f.GetString(flag)
			body[key] = v
		}
	}
	for flag, list := range map[string]struct {
		key    string
		values []string
	}{
		"tool": {"tools", a.tools}, "no-ask": {"tools_without_asking", a.noAsk}, "unattended": {"unattended_tools", a.unattended},
		"agent-profile": {"profiles", a.profiles}, "link-email-domain": {"link_email_domains", a.linkEmailDomains},
	} {
		if f.Changed(flag) {
			body[list.key] = list.values
		}
	}
	if f.Changed("jwks-file") {
		if f.Changed("jwks-url") {
			return nil, clierr.Usage("give --jwks-url or --jwks-file, not both")
		}
		keys, err := os.ReadFile(a.jwksFile)
		if err != nil {
			return nil, clierr.Usage("%v", err)
		}
		if !json.Valid(keys) {
			return nil, clierr.Usage("%s isn't JSON; --jwks-file takes a JWKS", a.jwksFile)
		}
		body["jwks"] = json.RawMessage(keys)
	}
	return body, nil
}

func sendApp(cmd *cobra.Command, app *App, method, path string, body any, result string) (*connectedApp, error) {
	c, err := app.orgClient(cmd.Context())
	if err != nil {
		return nil, err
	}
	var r struct {
		App connectedApp `json:"app"`
	}
	if err := c.Do(cmd.Context(), method, path, body, &r); err != nil {
		return nil, api.CLIError(err)
	}
	if app.Out.JSON {
		app.Out.Object("app", r.App, map[string]any{"org": c.Org, "result": result, "dry_run": false})
		return nil, nil
	}
	return &r.App, nil
}

func appsAddCmd(app *App) *cobra.Command {
	var m appFlags
	var instance bool
	cmd := &cobra.Command{
		Use:   "add <name>",
		Short: "Connect an app (owners, or an instance admin with --instance)",
		Long: `Connects an app. The name is lowercase letters, digits and -, starting with a
letter, at most 32 characters. It's unique across the install and never reused,
since it names the app and its people in the audit trail.

Give the app's public keys with --jwks-url or --jwks-file; Bree holds no secret
of the app's. Its tools come from the MCP server at --mcp-url. They ask the
person before they run, except those in --no-ask. With nobody present, the app
may use only those in --unattended, none by default, and they don't ask.

The organization's own app is on at once. With --instance, the app is for
several organizations and on in none: each one's owner turns it on and lists
its tools with bree apps access set. Needs the setup scope.`,
		Example: `  bree apps add crm --jwks-url https://crm.example.com/jwks.json --mcp-url https://crm.example.com/mcp --tool get_record,add_note --no-ask get_record
  bree apps add crm --jwks-file keys.json --mcp-url https://crm.example.com/mcp --tool get_record --unattended get_record
  bree apps add helpdesk --instance --jwks-url https://helpdesk.example.com/jwks.json --mcp-url https://helpdesk.example.com/mcp`,
		Args: usageArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			if (m.jwksURL == "") == (m.jwksFile == "") {
				return clierr.Usage("give the app's public keys with --jwks-url or --jwks-file")
			}
			if m.mcpURL == "" {
				return clierr.Usage("give the app's MCP server with --mcp-url")
			}
			if instance && len(m.tools)+len(m.noAsk)+len(m.unattended) > 0 {
				return clierr.Usage("an instance app's tools are each organization's to list: bree apps access set %s", args[0])
			}
			body, err := m.body(cmd)
			if err != nil {
				return err
			}
			body["name"] = args[0]
			if instance {
				body["instance"] = true
			}
			a, err := sendApp(cmd, app, "POST", "/apps", body, "created")
			if a == nil {
				return err
			}
			if instance {
				app.Out.Printf("Connected %s for the install. Each organization turns it on with: bree apps access set %s --tool <tool>\n", a.Name, a.Name)
				return nil
			}
			app.Out.Printf("Connected %s. See what it may do with: bree apps show %s\n", a.Name, a.Name)
			return nil
		},
	}
	m.register(cmd)
	m.registerTools(cmd)
	cmd.Flags().BoolVar(&instance, "instance", false, "an app for several organizations (instance admins)")
	return cmd
}

func appsUpdateCmd(app *App) *cobra.Command {
	var m appFlags
	cmd := &cobra.Command{
		Use:   "update <name>",
		Short: "Change an app's keys, MCP server, profiles or email linking",
		Long: `Changes only the settings given. A list given replaces the whole list, and ""
clears it. An owner changes the organization's own app; an instance admin
changes an instance app. Its tools are changed with bree apps access set.

--link-email-domain is for instance admins: the app may then link the people it
vouches for to the Bree users with the same email, in those domains, when the
app has verified it. Name only domains your company owns. New keys from anyone
else clear them. Needs the setup scope.`,
		Example: `  bree apps update crm --jwks-url https://crm.example.com/keys.json
  bree apps update crm --link-email-domain example.com
  bree apps update crm --link-email-domain ""`,
		Args: usageArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			body, err := m.body(cmd)
			if err != nil {
				return err
			}
			if len(body) == 0 {
				return clierr.Usage("nothing to change; see: bree apps update --help")
			}
			a, err := sendApp(cmd, app, "PATCH", appPath(args[0]), body, "updated")
			if a == nil {
				return err
			}
			app.Out.Printf("Updated %s.\n", a.Name)
			return nil
		},
	}
	m.register(cmd)
	cmd.Flags().StringSliceVar(&m.linkEmailDomains, "link-email-domain", nil, `link people by verified email in this domain (instance admins; repeat); "" clears the list`)
	return cmd
}

func appsToggleCmd(app *App, verb string) *cobra.Command {
	short := "Disable an app: its access ends at once"
	long := `Disables an app. New sign-ins from it are refused, and its access tokens,
open streams, delegated credentials and pending approvals end at once. Its
conversations stay, and its name is never free again.`
	done := "disabled"
	if verb == "enable" {
		short = "Enable a disabled app"
		long = "Enables a disabled app. It vouches for people again; what disabling ended stays ended."
		done = "enabled"
	}
	return &cobra.Command{
		Use:   verb + " <name>",
		Short: short,
		Long: long + `

An owner does this for the organization's own app, an instance admin for an
instance app, everywhere it's on. Needs the setup scope.`,
		Args: usageArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := sendApp(cmd, app, "POST", appPath(args[0], "/", verb), map[string]any{}, done)
			if a == nil {
				return err
			}
			if verb == "disable" {
				app.Out.Printf("Disabled %s; its access ended.\n", a.Name)
				return nil
			}
			app.Out.Printf("Enabled %s.\n", a.Name)
			return nil
		},
	}
}

func appsAccessCmd(app *App) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "access",
		Short: "Turn an app on or off in the organization, and list its tools here (owners only)",
		Long: `An instance admin connects an app for several organizations; it does nothing
in one until an owner turns it on here and lists the tools it may use. Needs the
setup scope.`,
	}

	var m appFlags
	set := &cobra.Command{
		Use:   "set <name>",
		Short: "Turn an app on here, or change its tools (owners only)",
		Long: `Turns an app on in the organization with these tools, or replaces its lists: a
list not given is left empty. Its tools ask the person before they run, except
those in --no-ask. With nobody present, it may use only those in --unattended,
and they don't ask. Needs the setup scope.`,
		Example: `  bree apps access set helpdesk --tool get_ticket,reply --no-ask get_ticket
  bree apps access set helpdesk --tool get_ticket --unattended get_ticket`,
		Args: usageArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			body, err := m.body(cmd)
			if err != nil {
				return err
			}
			if len(body) == 0 {
				return clierr.Usage("give its tools with --tool, --no-ask or --unattended, or turn it off: bree apps access off %s", args[0])
			}
			for _, key := range []string{"tools", "tools_without_asking", "unattended_tools"} {
				if _, ok := body[key]; !ok {
					body[key] = []string{}
				}
			}
			a, err := sendApp(cmd, app, "PUT", appPath(args[0], "/access"), body, "updated")
			if a == nil {
				return err
			}
			app.Out.Printf("%s is on. See what it may do with: bree apps show %s\n", a.Name, a.Name)
			return nil
		},
	}
	m.registerTools(set)

	off := &cobra.Command{
		Use:   "off <name>",
		Short: "Turn an app off in the organization (owners only)",
		Long:  "Turns an app off in the organization: it can't vouch for anyone here or act here. Needs the setup scope.",
		Args:  usageArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := sendApp(cmd, app, "DELETE", appPath(args[0], "/access"), nil, "off")
			if a == nil {
				return err
			}
			app.Out.Printf("Turned %s off.\n", a.Name)
			return nil
		},
	}
	cmd.AddCommand(set, off)
	return cmd
}
