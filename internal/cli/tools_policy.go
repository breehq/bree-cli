package cli

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/breehq/bree-cli/internal/api"
	"github.com/breehq/bree-cli/internal/clierr"
	"github.com/spf13/cobra"
)

type toolRule struct {
	ID             string   `json:"id"`
	Tool           string   `json:"tool"`
	Outcome        string   `json:"outcome"`
	Kinds          []string `json:"kinds"`
	Repositories   []string `json:"repositories"`
	Environments   []string `json:"environments"`
	Roles          []string `json:"roles"`
	Surfaces       []string `json:"surfaces"`
	Extension      *bool    `json:"extension"`
	Approvers      *string  `json:"approvers"`
	TimeoutSeconds *int     `json:"timeout_seconds"`
	Specificity    []int    `json:"specificity"`
	CreatedBy      string   `json:"created_by"`
	CreatedAt      string   `json:"created_at"`
}

type toolSwitch struct {
	Name    string   `json:"name,omitempty"`
	Mode    string   `json:"mode"`
	Allowed []string `json:"allowed"`
}

type toolPolicy struct {
	Settings toolSwitch   `json:"settings"`
	Servers  []toolSwitch `json:"servers"`
	Rules    []toolRule   `json:"rules"`
	Tools    []struct {
		Name   string `json:"name"`
		Source string `json:"source"`
	} `json:"tools"`
}

const toolPolicyLong = `Decides each tool call an agent makes, for Bree's own tools and MCP servers'
alike (bree mcp). A call is allowed, denied, or held until someone approves it
(bree approvals).

Rules come first. Of the rules that match a call, the most specific wins:
  1. by tool pattern: an exact name, then <server>__*, then *
  2. then by how many context conditions it has (agent kinds, repositories,
     environments, roles, surfaces, started by an extension)
Between rules equally specific, deny beats ask, and ask beats allow.

A tool no rule matches follows its server's switch, unless that is inherit;
then the organization's: all (every tool), none, or listed (the tools in its
allowed list, where <server>__* names a server's every tool).

A rule or setting Bree can't evaluate denies the call. Members read; changes
need the setup scope.`

func toolsCmd(app *App) *cobra.Command {
	cmd := &cobra.Command{Use: "tools", Short: "The tools agents may call"}
	cmd.AddCommand(toolsPolicyCmd(app))
	return cmd
}

func toolsPolicyCmd(app *App) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "policy",
		Short: "Which tools agents may call, and which need approval",
		Long:  toolPolicyLong,
	}
	cmd.AddCommand(toolsPolicyShowCmd(app), toolsPolicySetCmd(app), toolsPolicyServerCmd(app),
		toolsPolicyAddCmd(app), toolsPolicyRemoveCmd(app), toolsPolicyCheckCmd(app))
	return cmd
}

func fmtSeconds(s int) string {
	switch {
	case s > 0 && s%3600 == 0:
		return fmt.Sprintf("%dh", s/3600)
	case s > 0 && s%60 == 0:
		return fmt.Sprintf("%dm", s/60)
	}
	return fmt.Sprintf("%ds", s)
}

func switchLabel(s toolSwitch) string {
	if s.Mode == "listed" {
		return "listed: " + orAll(s.Allowed, "none")
	}
	return s.Mode
}

func ruleConditions(r toolRule) string {
	var c []string
	add := func(label string, v []string) {
		if len(v) > 0 {
			c = append(c, label+" "+strings.Join(v, ","))
		}
	}
	add("kinds", r.Kinds)
	add("repos", r.Repositories)
	add("environments", r.Environments)
	add("roles", r.Roles)
	add("surfaces", r.Surfaces)
	if r.Extension != nil {
		if *r.Extension {
			c = append(c, "started by an extension")
		} else {
			c = append(c, "not started by an extension")
		}
	}
	if len(c) == 0 {
		return "any"
	}
	return strings.Join(c, "; ")
}

func ruleAsk(r toolRule) string {
	if r.Outcome != "ask" {
		return ""
	}
	approvers, timeout := "person", 600
	if r.Approvers != nil {
		approvers = *r.Approvers
	}
	if r.TimeoutSeconds != nil {
		timeout = *r.TimeoutSeconds
	}
	return approvers + ", " + fmtSeconds(timeout)
}

func specificity(s []int) string {
	parts := make([]string, len(s))
	for i, n := range s {
		parts[i] = strconv.Itoa(n)
	}
	return strings.Join(parts, ".")
}

func printToolPolicy(app *App, p toolPolicy) {
	app.Out.Printf("%s %s\n", app.Out.Bold("Organization:"), switchLabel(p.Settings))
	if len(p.Servers) > 0 {
		app.Out.Printf("\n%s\n", app.Out.Bold("Servers"))
		rows := make([][]string, len(p.Servers))
		for i, s := range p.Servers {
			rows[i] = []string{s.Name, switchLabel(s)}
		}
		app.Out.Table([]string{"server", "tools"}, rows)
	}
	app.Out.Printf("\n%s\n", app.Out.Bold("Rules"))
	if len(p.Rules) == 0 {
		app.Out.Printf("None: every tool follows its server's switch, or the organization's.\n")
	} else {
		rows := make([][]string, len(p.Rules))
		for i, r := range p.Rules {
			rows[i] = []string{r.ID, r.Tool, r.Outcome, ruleConditions(r), ruleAsk(r), specificity(r.Specificity)}
		}
		app.Out.Table([]string{"id", "tool", "outcome", "when", "approvers, timeout", "specificity"}, rows)
	}
	if len(p.Tools) > 0 {
		app.Out.Printf("\n%s\n", app.Out.Bold("Tools"))
		rows := make([][]string, len(p.Tools))
		for i, t := range p.Tools {
			rows[i] = []string{t.Name, t.Source}
		}
		app.Out.Table([]string{"tool", "from"}, rows)
	}
}

func patchToolPolicy(cmd *cobra.Command, app *App, path string, body map[string]any) error {
	c, err := app.orgClient(cmd.Context())
	if err != nil {
		return err
	}
	var r struct {
		Policy toolPolicy `json:"policy"`
	}
	if err := c.Patch(cmd.Context(), path, body, &r); err != nil {
		return api.CLIError(err)
	}
	if app.Out.JSON {
		app.Out.Object("policy", r.Policy, map[string]any{"org": c.Org, "result": "updated", "dry_run": false})
		return nil
	}
	printToolPolicy(app, r.Policy)
	return nil
}

func toolsPolicyShowCmd(app *App) *cobra.Command {
	return &cobra.Command{
		Use:   "show",
		Short: "Show the organization's tool policy: its switch, servers' switches and rules",
		Long:  toolPolicyLong,
		Args:  usageArgs(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := app.orgClient(cmd.Context())
			if err != nil {
				return err
			}
			var r struct {
				Policy toolPolicy `json:"policy"`
			}
			if err := c.Get(cmd.Context(), "/tool-policy", &r); err != nil {
				return api.CLIError(err)
			}
			if app.Out.JSON {
				app.Out.Object("policy", r.Policy, map[string]any{"org": c.Org})
				return nil
			}
			printToolPolicy(app, r.Policy)
			return nil
		},
	}
}

func switchBody(cmd *cobra.Command, mode string, allow []string, modes ...string) (map[string]any, error) {
	ok := false
	for _, m := range modes {
		ok = ok || m == mode
	}
	if !ok {
		return nil, clierr.Usage("--mode is %s", strings.Join(modes, ", "))
	}
	body := map[string]any{"mode": mode}
	if cmd.Flags().Changed("allow") {
		if mode != "listed" {
			return nil, clierr.Usage("--allow goes with --mode listed")
		}
		body["allowed"] = allow
	}
	return body, nil
}

func toolsPolicySetCmd(app *App) *cobra.Command {
	var mode string
	var allow []string
	cmd := &cobra.Command{
		Use:   "set",
		Short: "Set the organization's switch, for tools no rule or server switch decides (owners only)",
		Long: `Sets what happens to a tool call no rule matches, when its server's switch is
inherit: all allows every tool, none denies them, listed allows only the
tools in --allow. In --allow, <server>__* names every tool of a server.
Without --allow, listed keeps the list it has. Needs the setup scope.`,
		Example: `  bree tools policy set --mode all
  bree tools policy set --mode listed --allow whoami,start_task,linear__*`,
		Args: usageArgs(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, _ []string) error {
			body, err := switchBody(cmd, mode, allow, "all", "none", "listed")
			if err != nil {
				return err
			}
			return patchToolPolicy(cmd, app, "/tool-policy", body)
		},
	}
	cmd.Flags().StringVar(&mode, "mode", "", "all, none or listed")
	cmd.Flags().StringSliceVar(&allow, "allow", nil, "with --mode listed: the tools allowed")
	return cmd
}

func toolsPolicyServerCmd(app *App) *cobra.Command {
	var mode string
	var allow []string
	cmd := &cobra.Command{
		Use:   "server <name>",
		Short: "Set an MCP server's switch, for its tools no rule decides (owners only)",
		Long: `Sets what happens to a call to the server's tools that no rule matches. inherit
follows the organization's switch; all, none and listed decide for this
server. In --allow, name tools as the server does, without its prefix.
Without --allow, listed keeps the list it has. Needs the setup scope.`,
		Example: `  bree tools policy server linear --mode listed --allow create_issue,search_issues
  bree tools policy server linear --mode inherit`,
		Args: usageArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			body, err := switchBody(cmd, mode, allow, "inherit", "all", "none", "listed")
			if err != nil {
				return err
			}
			return patchToolPolicy(cmd, app, "/tool-policy/servers/"+url.PathEscape(args[0]), body)
		},
	}
	cmd.Flags().StringVar(&mode, "mode", "", "inherit, all, none or listed")
	cmd.Flags().StringSliceVar(&allow, "allow", nil, "with --mode listed: the server's tools allowed, unprefixed")
	return cmd
}

func parseBoolFlag(name, v string) (bool, error) {
	b, err := strconv.ParseBool(v)
	if err != nil {
		return false, clierr.Usage("--%s is true or false", name)
	}
	return b, nil
}

func toolsPolicyAddCmd(app *App) *cobra.Command {
	var tool, outcome, extension, approvers string
	var kinds, repos, envs, roles, surfaces []string
	var timeout time.Duration
	cmd := &cobra.Command{
		Use:   "add",
		Short: "Add a rule: allow, deny or ask for a tool, in some contexts (owners only)",
		Long: `Adds a rule for a tool: an exact name (linear__create_issue), every tool of a
server (linear__*) or every tool (*). Conditions narrow where it applies;
each one left out matches anything. See bree tools policy --help for which
rule wins.

With --outcome ask, the call waits for an approval (bree approvals): from the
person the agent acts for (--approvers person, the default) or an owner
(--approvers owners). It's declined when nobody answers within --timeout, 10
minutes by default.

Conditions:
  --kinds          front, task, run
  --repos          repositories, as owner/name
  --environments   environment names
  --roles          the role of the person the agent acts for: owner, member
  --surfaces       where the work came from: slack, api (the CLI and API),
                   github, linear, app:<name>
  --extension      true: only work an extension started; false: only work it
                   didn't

Needs the setup scope.`,
		Example: `  bree tools policy add --tool 'linear__*' --outcome ask --kinds task
  bree tools policy add --tool linear__delete_issue --outcome deny
  bree tools policy add --tool open_pull_request --outcome ask --extension true --approvers owners --timeout 30m`,
		Args: usageArgs(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, _ []string) error {
			if tool == "" {
				return clierr.Usage("give the tool with --tool (a name, <server>__* or *)")
			}
			switch outcome {
			case "allow", "deny", "ask":
			default:
				return clierr.Usage("--outcome is allow, deny or ask")
			}
			body := map[string]any{"tool": tool, "outcome": outcome}
			for key, v := range map[string][]string{"kinds": kinds, "repositories": repos, "environments": envs, "roles": roles, "surfaces": surfaces} {
				if len(v) > 0 {
					body[key] = v
				}
			}
			if cmd.Flags().Changed("extension") {
				b, err := parseBoolFlag("extension", extension)
				if err != nil {
					return err
				}
				body["extension"] = b
			}
			if outcome != "ask" && (approvers != "" || cmd.Flags().Changed("timeout")) {
				return clierr.Usage("--approvers and --timeout go with --outcome ask")
			}
			if approvers != "" {
				if approvers != "person" && approvers != "owners" {
					return clierr.Usage("--approvers is person or owners")
				}
				body["approvers"] = approvers
			}
			if cmd.Flags().Changed("timeout") {
				if timeout < time.Second || timeout%time.Second != 0 {
					return clierr.Usage("--timeout is a whole number of seconds or more, such as 90s, 10m or 1h")
				}
				body["timeout_seconds"] = int(timeout / time.Second)
			}
			c, err := app.orgClient(cmd.Context())
			if err != nil {
				return err
			}
			var r struct {
				Rule toolRule `json:"rule"`
			}
			if err := c.Post(cmd.Context(), "/tool-policy/rules", body, &r); err != nil {
				return api.CLIError(err)
			}
			if app.Out.JSON {
				app.Out.Object("rule", r.Rule, map[string]any{"org": c.Org, "result": "created", "dry_run": false})
				return nil
			}
			app.Out.Printf("Added rule %s: %s %s, when %s.\n", r.Rule.ID, r.Rule.Outcome, r.Rule.Tool, ruleConditions(r.Rule))
			if ask := ruleAsk(r.Rule); ask != "" {
				app.Out.Printf("Approvers and timeout: %s.\n", ask)
			}
			return nil
		},
	}
	f := cmd.Flags()
	f.StringVar(&tool, "tool", "", "the tool: a name, <server>__* or *")
	f.StringVar(&outcome, "outcome", "", "allow, deny or ask")
	f.StringSliceVar(&kinds, "kinds", nil, "only these agent kinds: front, task, run")
	f.StringSliceVar(&repos, "repos", nil, "only work in these repositories")
	f.StringSliceVar(&envs, "environments", nil, "only work in these environments")
	f.StringSliceVar(&roles, "roles", nil, "only for people with these roles: owner, member")
	f.StringSliceVar(&surfaces, "surfaces", nil, "only work from these surfaces: slack, api, github, linear, app:<name>")
	f.StringVar(&extension, "extension", "", "true: only work an extension started; false: only work it didn't")
	f.StringVar(&approvers, "approvers", "", "with ask: person (default) or owners")
	f.DurationVar(&timeout, "timeout", 0, "with ask: how long to wait for an answer (default 10m)")
	return cmd
}

func toolsPolicyRemoveCmd(app *App) *cobra.Command {
	return &cobra.Command{
		Use:   "remove <id>",
		Short: "Remove a rule (owners only)",
		Args:  usageArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := app.orgClient(cmd.Context())
			if err != nil {
				return err
			}
			var r struct {
				Rule toolRule `json:"rule"`
			}
			if err := c.Delete(cmd.Context(), "/tool-policy/rules/"+url.PathEscape(args[0]), &r); err != nil {
				return api.CLIError(err)
			}
			if app.Out.JSON {
				app.Out.Object("rule", r.Rule, map[string]any{"org": c.Org, "result": "deleted", "dry_run": false})
				return nil
			}
			app.Out.Printf("Removed rule %s (%s %s).\n", r.Rule.ID, r.Rule.Outcome, r.Rule.Tool)
			return nil
		},
	}
}

func toolsPolicyCheckCmd(app *App) *cobra.Command {
	var tool, kind, repo, env, role, extension, surface string
	cmd := &cobra.Command{
		Use:   "check",
		Short: "Show what the policy decides for a call, and why",
		Long: `Evaluates the policy for a call in the context given, without making it, and
names the rule or switch that decided.`,
		Example: `  bree tools policy check --tool linear__create_issue --kind task --repo acme/api
  bree tools policy check --tool whoami --kind front --surface slack --role member`,
		Args: usageArgs(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, _ []string) error {
			if tool == "" || kind == "" {
				return clierr.Usage("give --tool and --kind")
			}
			body := map[string]any{"tool": tool, "kind": kind}
			for key, v := range map[string]string{"repository": repo, "environment": env, "role": role, "surface": surface} {
				if v != "" {
					body[key] = v
				}
			}
			if cmd.Flags().Changed("extension") {
				b, err := parseBoolFlag("extension", extension)
				if err != nil {
					return err
				}
				body["extension"] = b
			}
			c, err := app.orgClient(cmd.Context())
			if err != nil {
				return err
			}
			var r struct {
				Decision struct {
					Outcome        string    `json:"outcome"`
					Rule           *toolRule `json:"rule"`
					Why            string    `json:"why"`
					Approvers      *string   `json:"approvers"`
					TimeoutSeconds *int      `json:"timeout_seconds"`
				} `json:"decision"`
			}
			if err := c.Post(cmd.Context(), "/tool-policy/check", body, &r); err != nil {
				return api.CLIError(err)
			}
			d := r.Decision
			if app.Out.JSON {
				app.Out.Object("decision", d, map[string]any{"org": c.Org})
				return nil
			}
			app.Out.Printf("%s %s\n", app.Out.Bold(d.Outcome+":"), d.Why)
			if d.Rule != nil {
				app.Out.Printf("Rule %s: %s %s, when %s.\n", d.Rule.ID, d.Rule.Outcome, d.Rule.Tool, ruleConditions(*d.Rule))
			}
			if d.Outcome == "ask" && d.Approvers != nil && d.TimeoutSeconds != nil {
				app.Out.Printf("Waits for %s for up to %s, then it's declined.\n", deciders(*d.Approvers), fmtSeconds(*d.TimeoutSeconds))
			}
			return nil
		},
	}
	f := cmd.Flags()
	f.StringVar(&tool, "tool", "", "the tool's name, as agents see it")
	f.StringVar(&kind, "kind", "", "the agent's kind: front, task or run")
	f.StringVar(&repo, "repo", "", "the repository it works in")
	f.StringVar(&env, "environment", "", "the environment it works in")
	f.StringVar(&role, "role", "", "the role of the person it acts for: owner or member")
	f.StringVar(&extension, "extension", "", "true if an extension started the work")
	f.StringVar(&surface, "surface", "", "where the work came from: slack, api, github or linear")
	return cmd
}
