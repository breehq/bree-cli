package cli

import (
	"context"
	"fmt"
	"net/url"
	"sort"
	"strings"

	"github.com/breehq/bree-cli/internal/api"
	"github.com/breehq/bree-cli/internal/clierr"
	"github.com/spf13/cobra"
)

type networkRule struct {
	ID           string   `json:"id"`
	Preset       *string  `json:"preset"`
	Hosts        []string `json:"hosts"`
	Ports        []int    `json:"ports"`
	Mode         string   `json:"mode"`
	Kinds        []string `json:"kinds"`
	Repositories []string `json:"repositories"`
	Open         bool     `json:"open"`
}

type networkSettings struct {
	Ceiling       []string `json:"ceiling"`
	MemberCeiling []string `json:"member_ceiling"`
	Requests      struct {
		Enabled      bool     `json:"enabled"`
		Kinds        []string `json:"kinds"`
		Repositories []string `json:"repositories"`
	} `json:"requests"`
}

type networkPreset struct {
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Hosts       []string `json:"hosts"`
	Ports       []int    `json:"ports"`
	Mode        string   `json:"mode"`
}

type networkPolicy struct {
	Settings networkSettings `json:"settings"`
	Rules    []networkRule   `json:"rules"`
	Presets  []networkPreset `json:"presets"`
}

type networkRequest struct {
	ID               string         `json:"id"`
	Status           string         `json:"status"`
	Hosts            []string       `json:"hosts"`
	Ports            []int          `json:"ports"`
	Mode             string         `json:"mode"`
	Reason           string         `json:"reason"`
	TaskID           *string        `json:"task_id"`
	Repository       *string        `json:"repository"`
	For              string         `json:"for"`
	Context          map[string]any `json:"context"`
	MemberMayApprove bool           `json:"member_may_approve"`
	Scope            *string        `json:"scope"`
	DecidedBy        *string        `json:"decided_by"`
	ExpiresAt        string         `json:"expires_at"`
	CreatedAt        string         `json:"created_at"`
}

const openWarning = "Warning: * opens every host the egress gateway can resolve, the cluster's internal names included."

func networkCmd(app *App) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "network",
		Short: "Which hosts agents' sandboxes may reach",
		Long: `An agent's sandbox reaches only what its egress policy allows. The policy is,
in this order of precedence:

  1. Bree's own destinations: the model API, the tool gateway, the git gateway
  2. secrets granted to agents, at their hosts (bree secrets)
  3. the organization's baseline rules for the agent's kind and repository
  4. its environment's network requests, within the organization's ceiling
  5. access a person approved for its task

A host and port allowed by an earlier source isn't written again by a later
one. Owners manage the baseline, the ceiling and requests; a repository's
.bree/environments/*.yml asks for hosts within the ceiling, reviewed in its
pull requests.

Every organization starts with the package-registries preset for task and run
agents. Front agents install nothing, so they don't get it.`,
	}
	cmd.AddCommand(networkShowCmd(app), networkPresetsCmd(app), networkRulesCmd(app),
		networkCeilingCmd(app, "ceiling", "ceiling", "What environment definitions may request"),
		networkCeilingCmd(app, "member-ceiling", "member_ceiling", "What the person an agent acts for may approve for their task"),
		networkRequestsCmd(app), networkEffectiveCmd(app))
	return cmd
}

func getNetwork(ctx context.Context, c *api.Client) (networkPolicy, error) {
	var r struct {
		Network networkPolicy `json:"network"`
	}
	err := c.Get(ctx, "/network", &r)
	return r.Network, err
}

func portList(ps []int) string {
	s := make([]string, len(ps))
	for i, p := range ps {
		s[i] = fmt.Sprint(p)
	}
	return strings.Join(s, ",")
}

func orAll(list []string, all string) string {
	if len(list) == 0 {
		return all
	}
	return strings.Join(list, ", ")
}

func ruleHosts(r networkRule) string {
	if r.Preset != nil {
		return "preset " + *r.Preset
	}
	return strings.Join(r.Hosts, ", ")
}

func networkShowCmd(app *App) *cobra.Command {
	return &cobra.Command{
		Use:   "show",
		Short: "Show the organization's baseline rules, ceilings and request settings",
		Args:  usageArgs(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := app.orgClient(cmd.Context())
			if err != nil {
				return err
			}
			n, err := getNetwork(cmd.Context(), c)
			if err != nil {
				return api.CLIError(err)
			}
			if app.Out.JSON {
				app.Out.Object("network", n, map[string]any{"org": c.Org})
				return nil
			}
			app.Out.Printf("%s\n", app.Out.Bold("Baseline rules"))
			if len(n.Rules) == 0 {
				app.Out.Printf("None: agents reach only Bree's own destinations, granted secrets' hosts and their environments' requests.\n")
			} else {
				rows := make([][]string, len(n.Rules))
				open := false
				for i, r := range n.Rules {
					rows[i] = []string{r.ID, ruleHosts(r), r.Mode, portList(r.Ports), strings.Join(r.Kinds, ", "), orAll(r.Repositories, "all")}
					open = open || r.Open
				}
				app.Out.Table([]string{"id", "hosts", "mode", "ports", "agents", "repositories"}, rows)
				if open {
					app.Out.Note(openWarning)
				}
			}
			s := n.Settings
			app.Out.Printf("\n%s %s\n", app.Out.Bold("Ceiling:"), orAll(s.Ceiling, "nothing; environments can't widen access"))
			app.Out.Printf("%s %s\n", app.Out.Bold("Member ceiling:"), orAll(s.MemberCeiling, "nothing; only owners approve requests"))
			if s.Requests.Enabled {
				app.Out.Printf("%s on, for %s agents in %s\n", app.Out.Bold("Agents' requests:"), strings.Join(s.Requests.Kinds, ", "), orAll(s.Requests.Repositories, "every repository"))
			} else {
				app.Out.Printf("%s off\n", app.Out.Bold("Agents' requests:"))
			}
			return nil
		},
	}
}

func networkPresetsCmd(app *App) *cobra.Command {
	return &cobra.Command{
		Use:   "presets",
		Short: "List the sets of hosts Bree maintains, which baseline rules can name",
		Args:  usageArgs(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := app.orgClient(cmd.Context())
			if err != nil {
				return err
			}
			n, err := getNetwork(cmd.Context(), c)
			if err != nil {
				return api.CLIError(err)
			}
			if app.Out.JSON {
				app.Out.Object("presets", n.Presets, nil)
				return nil
			}
			for _, p := range n.Presets {
				app.Out.Printf("%s (%s, ports %s)\n  %s\n  %s\n", app.Out.Bold(p.Name), p.Mode, portList(p.Ports), p.Description, strings.Join(p.Hosts, " "))
			}
			return nil
		},
	}
}

func networkRulesCmd(app *App) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "rules",
		Short: "Add or remove the organization's baseline rules (owners only)",
		Long: `A baseline rule gives every agent of the kinds it names, in every repository or
the ones it names, a preset Bree maintains or its own hosts. Hosts are names
(api.example.com), wildcards over one label (*.example.com matches
api.example.com, not example.com or a.b.example.com), or * for every host,
which needs --open.

Modes:
  inspect      HTTPS checked per request by the egress gateway (default)
  passthrough  TLS passed through without decryption, for clients that pin
               certificates or carry other protocols inside TLS
  http         cleartext HTTP

Running sandboxes get a change within a few seconds. Needs the setup scope.`,
	}
	var preset, mode string
	var hosts, kinds, repos []string
	var portNums []int
	var open bool
	add := &cobra.Command{
		Use:   "add",
		Short: "Add a baseline rule (owners only)",
		Example: `  bree network rules add --preset package-registries --kind front
  bree network rules add --host api.stripe.com --kind task --repository acme/billing
  bree network rules add --host git.example.com --port 443 --mode passthrough
  bree network rules add --host '*' --mode passthrough --kind task --open`,
		Args: usageArgs(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, _ []string) error {
			if (preset == "") == (len(hosts) == 0) {
				return clierr.Usage("give --preset or --host, not both")
			}
			c, err := app.orgClient(cmd.Context())
			if err != nil {
				return err
			}
			body := map[string]any{}
			if preset != "" {
				body["preset"] = preset
			} else {
				body["hosts"] = hosts
				if len(portNums) > 0 {
					body["ports"] = portNums
				}
				if mode != "" {
					body["mode"] = mode
				}
				if open {
					body["open"] = true
				}
			}
			if len(kinds) > 0 {
				body["kinds"] = kinds
			}
			if len(repos) > 0 {
				body["repositories"] = repos
			}
			var r struct {
				Rule networkRule `json:"rule"`
			}
			if err := c.Post(cmd.Context(), "/network/rules", body, &r); err != nil {
				return api.CLIError(err)
			}
			if r.Rule.Open {
				app.Out.Note(openWarning)
			}
			if app.Out.JSON {
				app.Out.Object("rule", r.Rule, nil)
				return nil
			}
			app.Out.Printf("Added rule %s: %s (%s, ports %s) for %s agents in %s.\n", r.Rule.ID, ruleHosts(r.Rule), r.Rule.Mode, portList(r.Rule.Ports),
				strings.Join(r.Rule.Kinds, ", "), orAll(r.Rule.Repositories, "every repository"))
			return nil
		},
	}
	f := add.Flags()
	f.StringVar(&preset, "preset", "", "a preset Bree maintains (bree network presets)")
	f.StringSliceVar(&hosts, "host", nil, "a host the rule allows (repeat)")
	f.IntSliceVar(&portNums, "port", nil, "a port (repeat; default 443, or 80 with --mode http)")
	f.StringVar(&mode, "mode", "", "inspect (default), passthrough or http")
	f.StringSliceVar(&kinds, "kind", nil, "the agents it applies to: front, task, run (repeat; default task and run)")
	f.StringSliceVar(&repos, "repository", nil, "only agents working in this repository (repeat; default all)")
	f.BoolVar(&open, "open", false, "allow --host *, every host")

	remove := &cobra.Command{
		Use:   "remove <id>",
		Short: "Remove a baseline rule (owners only)",
		Args:  usageArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := app.orgClient(cmd.Context())
			if err != nil {
				return err
			}
			var r struct {
				Rule networkRule `json:"rule"`
			}
			if err := c.Delete(cmd.Context(), "/network/rules/"+url.PathEscape(args[0]), &r); err != nil {
				return api.CLIError(err)
			}
			if app.Out.JSON {
				app.Out.Object("rule", r.Rule, map[string]any{"removed": true})
				return nil
			}
			app.Out.Printf("Removed rule %s (%s). Running sandboxes lose it within a few seconds.\n", r.Rule.ID, ruleHosts(r.Rule))
			return nil
		},
	}
	cmd.AddCommand(add, remove)
	return cmd
}

// networkCeilingCmd manages one of the settings that are lists of host
// patterns: the ceiling or the member ceiling.
func networkCeilingCmd(app *App, use, key, short string) *cobra.Command {
	long := map[string]string{
		"ceiling": `The ceiling bounds what environment definitions may request in their network
section. Empty by default, so a repository can't widen access until an owner
allows it. A request outside it fails validation and the build, and stops a
task's sandbox from starting; narrowing it takes the hosts out of running
sandboxes. A request must fit the ceiling even if the baseline allows the host.`,
		"member_ceiling": `When agents may ask for access, owners decide every request. Requests whose
hosts all fit the member ceiling may also be approved, for their task, by the
person the agent acts for. * and wildcards over one label (*.com) always need
an owner.`,
	}[key]
	cmd := &cobra.Command{Use: use, Short: short + " (owners only)", Long: long + "\n\nNeeds the setup scope."}
	change := func(adding bool) *cobra.Command {
		var open bool
		verb := map[bool]string{true: "add", false: "remove"}[adding]
		c := &cobra.Command{
			Use:   verb + " <pattern>...",
			Short: map[bool]string{true: "Allow host patterns", false: "Take host patterns out"}[adding],
			Args:  usageArgs(cobra.MinimumNArgs(1)),
			RunE: func(cmd *cobra.Command, args []string) error {
				c, err := app.orgClient(cmd.Context())
				if err != nil {
					return err
				}
				n, err := getNetwork(cmd.Context(), c)
				if err != nil {
					return api.CLIError(err)
				}
				current := n.Settings.Ceiling
				if key == "member_ceiling" {
					current = n.Settings.MemberCeiling
				}
				set := map[string]bool{}
				for _, p := range current {
					set[p] = true
				}
				for _, a := range args {
					a = strings.ToLower(a)
					if adding {
						set[a] = true
					} else if !set[a] {
						return clierr.Usage("%s isn't in the %s", a, strings.ReplaceAll(key, "_", " "))
					} else {
						delete(set, a)
					}
				}
				list := make([]string, 0, len(set))
				for p := range set {
					list = append(list, p)
				}
				sort.Strings(list)
				body := map[string]any{key: list}
				if open {
					body["open"] = true
				}
				var r struct {
					Network networkPolicy `json:"network"`
				}
				if err := c.Patch(cmd.Context(), "/network", body, &r); err != nil {
					return api.CLIError(err)
				}
				saved := r.Network.Settings.Ceiling
				if key == "member_ceiling" {
					saved = r.Network.Settings.MemberCeiling
				}
				if set["*"] {
					app.Out.Note(openWarning)
				}
				if app.Out.JSON {
					app.Out.Object(key, saved, nil)
					return nil
				}
				app.Out.Printf("The %s is now: %s\n", strings.ReplaceAll(key, "_", " "), orAll(saved, "nothing"))
				return nil
			},
		}
		if adding {
			c.Flags().BoolVar(&open, "open", false, "allow *, every host")
		}
		return c
	}
	cmd.AddCommand(change(true), change(false))
	return cmd
}

func networkRequestsCmd(app *App) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "requests",
		Short: "Agents' requests for network access, and whether they may ask",
		Long: `Off unless an owner enables it. When on, agents of the kinds chosen (task
agents by default) get a request_network_access tool. Each request goes to the
owners, in Slack where they've linked it, and to the person the agent acts for
when it fits the member ceiling. It shows the hosts, the agent's reason and
what it was doing.

Approving for the task lasts while the task is open, across freezes and
resumes. An owner may add it to the baseline instead, for that kind of agent
in that repository. A request nobody decides expires after 30 minutes. Either
way the agent is told.

Owners see every request; members see those made for them.`,
	}
	var status string
	list := &cobra.Command{
		Use:   "list",
		Short: "List requests, newest first",
		Args:  usageArgs(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := app.orgClient(cmd.Context())
			if err != nil {
				return err
			}
			path := "/network/requests"
			if status != "" {
				path += "?status=" + url.QueryEscape(status)
			}
			var r struct {
				Requests []networkRequest `json:"requests"`
			}
			if err := c.Get(cmd.Context(), path, &r); err != nil {
				return api.CLIError(err)
			}
			if app.Out.JSON {
				app.Out.Object("requests", r.Requests, map[string]any{"next_cursor": nil})
				return nil
			}
			if len(r.Requests) == 0 {
				app.Out.Printf("No requests.\n")
				return nil
			}
			rows := make([][]string, len(r.Requests))
			for i, q := range r.Requests {
				rows[i] = []string{q.ID, q.Status, strings.Join(q.Hosts, ", "), q.Mode, portList(q.Ports), q.For, day(q.CreatedAt)}
			}
			app.Out.Table([]string{"id", "status", "hosts", "mode", "ports", "for", "asked"}, rows)
			return nil
		},
	}
	list.Flags().StringVar(&status, "status", "", "only requests in this state: pending, approved, declined, expired, ended")

	show := &cobra.Command{
		Use:   "show <id>",
		Short: "Show a request: its hosts, the agent's reason and what it was doing",
		Args:  usageArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := app.orgClient(cmd.Context())
			if err != nil {
				return err
			}
			var r struct {
				Request networkRequest `json:"request"`
			}
			if err := c.Get(cmd.Context(), "/network/requests/"+url.PathEscape(args[0]), &r); err != nil {
				return api.CLIError(err)
			}
			showRequest(app, r.Request)
			return nil
		},
	}

	var baseline bool
	approve := &cobra.Command{
		Use:   "approve <id>",
		Short: "Approve a request for its task, or with --baseline add it to the baseline (owners only)",
		Long: `Approves a pending request. For its task by default: the agent gets the hosts
while its task is open. With --baseline, an owner adds a baseline rule for
that kind of agent in that repository instead.

Owners may approve any request. The person the agent acts for may approve, for
the task, a request within the member ceiling. Needs the setup scope.`,
		Args: usageArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			scope := "task"
			if baseline {
				scope = "baseline"
			}
			return decideRequest(cmd, app, args[0], "approve", map[string]any{"scope": scope})
		},
	}
	approve.Flags().BoolVar(&baseline, "baseline", false, "add it to the organization's baseline instead (owners only)")

	decline := &cobra.Command{
		Use:   "decline <id>",
		Short: "Decline a request; the agent is told",
		Args:  usageArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			return decideRequest(cmd, app, args[0], "decline", map[string]any{})
		},
	}

	var kinds, repos []string
	enable := &cobra.Command{
		Use:     "enable",
		Short:   "Let agents ask for network access (owners only)",
		Example: "  bree network requests enable --kind task --repository acme/api",
		Args:    usageArgs(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, _ []string) error {
			r := map[string]any{"enabled": true}
			if len(kinds) > 0 {
				r["kinds"] = kinds
			}
			if cmd.Flags().Changed("repository") {
				r["repositories"] = repos
			}
			return putRequestSettings(cmd, app, r)
		},
	}
	enable.Flags().StringSliceVar(&kinds, "kind", nil, "which agents may ask: front, task, run (repeat; default task)")
	enable.Flags().StringSliceVar(&repos, "repository", nil, "only agents working in this repository (repeat; default all)")
	disable := &cobra.Command{
		Use:   "disable",
		Short: "Stop agents asking for network access (owners only); approved access stays",
		Args:  usageArgs(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, _ []string) error {
			return putRequestSettings(cmd, app, map[string]any{"enabled": false})
		},
	}
	cmd.AddCommand(list, show, approve, decline, enable, disable)
	return cmd
}

func showRequest(app *App, q networkRequest) {
	if app.Out.JSON {
		app.Out.Object("request", q, nil)
		return
	}
	app.Out.Printf("%s %s\n", app.Out.Bold("Request"), q.ID)
	app.Out.Printf("Status:  %s\n", q.Status)
	app.Out.Printf("Hosts:   %s (%s, ports %s)\n", strings.Join(q.Hosts, ", "), q.Mode, portList(q.Ports))
	where := "no repository"
	if q.Repository != nil {
		where = *q.Repository
	}
	app.Out.Printf("For:     %s, in %s\n", q.For, where)
	if t, ok := q.Context["task"].(map[string]any); ok {
		app.Out.Printf("Task:    %v (%v)\n", t["title"], t["id"])
	}
	app.Out.Printf("Reason:  %s\n", q.Reason)
	if recent, ok := q.Context["recent"].([]any); ok && len(recent) > 0 {
		app.Out.Printf("What the agent was doing:\n")
		for _, l := range recent {
			app.Out.Printf("  %v\n", l)
		}
	}
	switch {
	case q.Status == "pending" && q.MemberMayApprove:
		app.Out.Printf("Open until %s; the person it's for, or an owner, may decide.\n", q.ExpiresAt)
	case q.Status == "pending":
		app.Out.Printf("Open until %s; an owner decides.\n", q.ExpiresAt)
	case q.DecidedBy != nil:
		app.Out.Printf("Decided by %s.\n", *q.DecidedBy)
	}
}

func decideRequest(cmd *cobra.Command, app *App, id, verb string, body map[string]any) error {
	c, err := app.orgClient(cmd.Context())
	if err != nil {
		return err
	}
	var r struct {
		Request networkRequest `json:"request"`
	}
	if err := c.Post(cmd.Context(), "/network/requests/"+url.PathEscape(id)+"/"+verb, body, &r); err != nil {
		return api.CLIError(err)
	}
	if app.Out.JSON {
		app.Out.Object("request", r.Request, nil)
		return nil
	}
	q := r.Request
	switch {
	case q.Status == "approved" && q.Scope != nil && *q.Scope == "baseline":
		app.Out.Printf("Approved %s and added it to the baseline. The agent is told.\n", strings.Join(q.Hosts, ", "))
	case q.Status == "approved":
		app.Out.Printf("Approved %s for the task. The agent is told, and gets it within a few seconds.\n", strings.Join(q.Hosts, ", "))
	default:
		app.Out.Printf("Declined %s. The agent is told.\n", strings.Join(q.Hosts, ", "))
	}
	return nil
}

func putRequestSettings(cmd *cobra.Command, app *App, requests map[string]any) error {
	c, err := app.orgClient(cmd.Context())
	if err != nil {
		return err
	}
	var r struct {
		Network networkPolicy `json:"network"`
	}
	if err := c.Patch(cmd.Context(), "/network", map[string]any{"requests": requests}, &r); err != nil {
		return api.CLIError(err)
	}
	s := r.Network.Settings.Requests
	if app.Out.JSON {
		app.Out.Object("requests", s, nil)
		return nil
	}
	if s.Enabled {
		app.Out.Printf("Agents may ask for network access: %s agents in %s.\n", strings.Join(s.Kinds, ", "), orAll(s.Repositories, "every repository"))
	} else {
		app.Out.Printf("Agents may not ask for network access. Access already approved stays.\n")
	}
	return nil
}

type effectiveRule struct {
	Source struct {
		Type string `json:"type"`
		Why  string `json:"why"`
	} `json:"source"`
	Hosts      []string `json:"hosts"`
	Ports      []int    `json:"ports"`
	Mode       string   `json:"mode"`
	Credential bool     `json:"credential"`
}

func networkEffectiveCmd(app *App) *cobra.Command {
	return &cobra.Command{
		Use:   "effective <task>",
		Short: "Show what a task's sandbox may reach, and why",
		Long: `Lists each rule in the task's sandbox's egress policy and where it comes from:
Bree itself, a secret, the baseline, the environment's request, or a person's
approval. A host that isn't listed doesn't resolve in the sandbox: the agent
sees "could not resolve host", and nothing logs the refusal. Requests the
ceiling refused, and hosts a source with precedence already allowed, are
listed too.`,
		Args: usageArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := app.orgClient(cmd.Context())
			if err != nil {
				return err
			}
			var r struct {
				Network struct {
					Rules    []effectiveRule `json:"rules"`
					Shadowed []struct {
						Host   string `json:"host"`
						Port   int    `json:"port"`
						Source struct {
							Why string `json:"why"`
						} `json:"source"`
						By struct {
							Why string `json:"why"`
						} `json:"by"`
					} `json:"shadowed"`
					Refused []struct {
						Path string `json:"path"`
						Why  string `json:"why"`
					} `json:"refused"`
					RequestsEnabled bool `json:"requests_enabled"`
				} `json:"network"`
			}
			if err := c.Get(cmd.Context(), "/tasks/"+url.PathEscape(args[0])+"/network", &r); err != nil {
				return api.CLIError(err)
			}
			if app.Out.JSON {
				app.Out.Object("network", r.Network, map[string]any{"task_id": args[0]})
				return nil
			}
			rows := make([][]string, len(r.Network.Rules))
			for i, e := range r.Network.Rules {
				mode := e.Mode
				if e.Credential {
					mode += " + credential"
				}
				rows[i] = []string{strings.Join(e.Hosts, ", "), mode, portList(e.Ports), e.Source.Why}
			}
			app.Out.Table([]string{"hosts", "mode", "ports", "why"}, rows)
			for _, s := range r.Network.Shadowed {
				app.Out.Printf("%s:%d from %s is already allowed by %s.\n", s.Host, s.Port, s.Source.Why, s.By.Why)
			}
			for _, f := range r.Network.Refused {
				app.Out.Printf("Left out, %s: %s\n", f.Path, f.Why)
			}
			if r.Network.RequestsEnabled {
				app.Out.Printf("The agent may ask for more with request_network_access.\n")
			}
			return nil
		},
	}
}
