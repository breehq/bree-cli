package cli

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"os"
	"strings"

	"github.com/breehq/bree-cli/internal/api"
	"github.com/breehq/bree-cli/internal/clierr"
	"github.com/breehq/bree-cli/internal/redact"
	"github.com/spf13/cobra"
	"golang.org/x/term"
)

type permission struct {
	Area   string `json:"area"`
	Detail string `json:"detail"`
}

type subscription struct {
	WorkflowInstanceType string   `json:"workflow_instance_type"`
	ID                   string   `json:"id"`
	Source               string   `json:"source"`
	Type                 string   `json:"type"`
	Actions              []string `json:"actions"`
	Start                bool     `json:"start"`
}

type schedule struct {
	ID   string `json:"id"`
	Cron string `json:"cron"`
}

type extensionVersion struct {
	ID          string       `json:"id"`
	Digest      string       `json:"digest"`
	Status      string       `json:"status"`
	Origin      string       `json:"origin"`
	BuildID     string       `json:"build_id,omitempty"`
	MergedByID  string       `json:"merged_by_id,omitempty"`
	Permissions []permission `json:"permissions"`
	ApprovedAt  string       `json:"approved_at"`
	InsertedAt  string       `json:"inserted_at"`
	Approval    *approval    `json:"approval,omitempty"`
}

// approval is a pending version's request: what's new, who was asked, or why nobody was.
type approval struct {
	Asked []string     `json:"asked"`
	Error string       `json:"error"`
	New   []permission `json:"new"`
}

type workflowInstance struct {
	ID           string          `json:"id"`
	Type         string          `json:"type"`
	Key          string          `json:"key"`
	Status       string          `json:"status"`
	ParkedReason string          `json:"parked_reason"`
	UpdatedAt    string          `json:"updated_at"`
	State        json.RawMessage `json:"state,omitempty"`
}

type extension struct {
	Name          string             `json:"name"`
	Status        string             `json:"status"`
	PausedReason  string             `json:"paused_reason"`
	Version       string             `json:"version"`
	SDK           *sdkInfo           `json:"sdk"`
	Permissions   []permission       `json:"permissions"`
	Subscriptions []subscription     `json:"subscriptions"`
	Tools         []string           `json:"tools"`
	Schedules     []schedule         `json:"schedules"`
	Connectors    []string           `json:"connectors"`
	Versions      []extensionVersion `json:"versions,omitempty"`
	Manifest      json.RawMessage    `json:"manifest,omitempty"`
	Parked        []workflowInstance `json:"parked,omitempty"`
	Limits        *extensionLimits   `json:"limits,omitempty"`
	Usage         *extensionUsage    `json:"usage,omitempty"`
	IdleExpiry    []idleExpiry       `json:"idle_expiry,omitempty"`
}

type sdkInfo struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

type journalCall struct {
	Seq      int             `json:"seq"`
	Action   string          `json:"action"`
	Status   string          `json:"status"`
	Request  json.RawMessage `json:"request"`
	Response json.RawMessage `json:"response"`
}

type delivery struct {
	ID           string          `json:"id"`
	Kind         string          `json:"kind"`
	Subscription string          `json:"subscription"`
	Wait         string          `json:"wait"`
	Timer        string          `json:"timer"`
	Status       string          `json:"status"`
	Attempts     int             `json:"attempts"`
	LastError    string          `json:"last_error"`
	EventID      string          `json:"event_id"`
	Summary      json.RawMessage `json:"summary"`
	Calls        []journalCall   `json:"calls"`
	InsertedAt   string          `json:"inserted_at"`
	FinishedAt   string          `json:"finished_at"`
}

func extensionsCmd(app *App) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "extensions",
		Short: "The extensions your organization runs: their permissions, workflow instances and deliveries",
		Long: `An extension is code your organization installs to react to events from
GitHub, Slack and Linear, and on schedules. Its workflow instances are small
state machines, one per key (a pull request, say), that receive events one
at a time. Each version declares the permissions it needs, and an owner
approves them for that exact version before it runs.

Use list and show to see what's installed and what it may do;
workflow-instances and workflow-instance to debug what an extension did with
an event; unpark to let a stuck workflow instance go on; settings, limits
and prune to keep workflow instances from piling up. Changing settings and
limits, and pruning, are for owners. Registering, approving, pausing and
unparking are for owners and need the setup scope: bree auth login --setup`,
	}
	cmd.AddCommand(extensionsListCmd(app), extensionsShowCmd(app), extensionsRegisterCmd(app),
		extensionsDecideCmd(app, "approve"), extensionsDecideCmd(app, "decline"),
		extensionsToggleCmd(app, "pause"), extensionsToggleCmd(app, "resume"),
		extensionsWorkflowInstancesCmd(app), extensionsWorkflowInstanceCmd(app), extensionsUnparkCmd(app),
		extensionsHostingCmd(app), extensionSettingsCmd(app), extensionsLimitsCmd(app), extensionsPruneCmd(app))
	return cmd
}

func extensionsListCmd(app *App) *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "List the organization's extensions, their status and active version",
		Args:  usageArgs(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := app.orgClient(cmd.Context())
			if err != nil {
				return err
			}
			var r struct {
				Extensions []extension `json:"extensions"`
			}
			if err := c.Get(cmd.Context(), "/extensions", &r); err != nil {
				return api.CLIError(err)
			}
			if app.Out.JSON {
				app.Out.Object("extensions", r.Extensions, map[string]any{"org": c.Org, "next_cursor": nil})
				return nil
			}
			if len(r.Extensions) == 0 {
				app.Out.Printf("%s has no extensions.\n", c.Org)
				return nil
			}
			rows := make([][]string, len(r.Extensions))
			for i, e := range r.Extensions {
				rows[i] = []string{e.Name, extensionStatus(e), firstNonEmpty(shortDigest(e.Version), "none approved"),
					plural(len(e.Subscriptions), "subscription", "subscriptions"), plural(len(e.Tools), "tool", "tools")}
			}
			app.Out.Table([]string{"name", "status", "version", "subscriptions", "tools"}, rows)
			return nil
		},
	}
}

func extensionsShowCmd(app *App) *cobra.Command {
	return &cobra.Command{
		Use:   "show <name>",
		Short: "Show an extension: its permissions, subscriptions, tools, versions, workflow instances and limits",
		Long: `Show what an extension's active version may do, in the words the owner
approved, what it subscribes to, the tools, schedules and connectors it
provides, every version registered, and its parked workflow instances. A
pending version shows what it adds and which owners were asked in Slack to
approve it, or why nobody could be.

It also shows the extension's workflow instances by status, the size of their
state, the largest one and the one idle longest, how long each workflow
instance type may stay idle, and the extension's limits with how much of each
is used. With --json, the active version's full manifest too.`,
		Args: usageArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := app.orgClient(cmd.Context())
			if err != nil {
				return err
			}
			var r struct {
				Extension extension `json:"extension"`
			}
			if err := c.Get(cmd.Context(), "/extensions/"+url.PathEscape(args[0]), &r); err != nil {
				return api.CLIError(err)
			}
			if app.Out.JSON {
				app.Out.Object("extension", r.Extension, map[string]any{"org": c.Org})
				return nil
			}
			app.printExtension(r.Extension)
			return nil
		},
	}
}

func (a *App) printExtension(e extension) {
	o := a.Out
	head := fmt.Sprintf("%s, %s", o.Bold(e.Name), extensionStatus(e))
	if e.Version != "" {
		head += ", version " + shortDigest(e.Version)
	}
	if e.SDK != nil {
		head += fmt.Sprintf(" (%s %s)", e.SDK.Name, e.SDK.Version)
	}
	o.Println(head)
	if e.Version == "" {
		o.Println("No version is approved yet.")
	} else {
		o.Println("\nMay:")
		printPermissions(a, e.Permissions, nil)
		if len(e.Subscriptions) > 0 {
			o.Println("\nSubscribes to:")
			for _, s := range e.Subscriptions {
				what := s.Source + " " + s.Type
				if len(s.Actions) > 0 {
					what += " (" + strings.Join(s.Actions, ", ") + ")"
				}
				starts := ""
				if s.Start {
					starts = ", starting one"
				}
				o.Printf("  %s %s %s\n", what, o.Dim("→"), s.WorkflowInstanceType+" instances"+starts+o.Dim(" ["+s.ID+"]"))
			}
		}
		section(a, "Tools", e.Tools)
		var crons []string
		for _, s := range e.Schedules {
			crons = append(crons, s.ID+" "+o.Dim(s.Cron))
		}
		section(a, "Schedules", crons)
		section(a, "Connectors", e.Connectors)
	}
	if len(e.Versions) > 0 {
		o.Println("\nVersions:")
		rows := make([][]string, len(e.Versions))
		for i, v := range e.Versions {
			rows[i] = []string{v.ID, shortDigest(v.Digest), v.Status, v.Origin, day(v.InsertedAt), day(v.ApprovedAt)}
		}
		o.Table([]string{"id", "digest", "status", "origin", "registered", "approved"}, rows)
		for _, v := range e.Versions {
			if v.Approval != nil {
				a.printApproval(v)
			}
		}
	}
	if len(e.Parked) > 0 {
		o.Println("\nParked workflow instances (see: bree extensions workflow-instance <id>):")
		rows := make([][]string, len(e.Parked))
		for i, p := range e.Parked {
			rows[i] = []string{p.ID, p.Type, p.Key, p.ParkedReason}
		}
		o.Table([]string{"id", "type", "key", "reason"}, rows)
	}
	a.printRetention(e)
}

func (a *App) printApproval(v extensionVersion) {
	o := a.Out
	o.Printf("\nWaiting for approval: %s (%s)\n", v.ID, shortDigest(v.Digest))
	if len(v.Approval.New) > 0 {
		printPermissions(a, v.Approval.New, nil)
	}
	if v.Approval.Error != "" {
		o.Printf("  ! Nobody was asked: %s\n", v.Approval.Error)
	} else if len(v.Approval.Asked) > 0 {
		o.Printf("  Asked in Slack: %s\n", strings.Join(v.Approval.Asked, ", "))
	}
	o.Printf("  An owner decides with: bree extensions approve %s (or decline)\n", v.ID)
}

func section(a *App, title string, items []string) {
	if len(items) == 0 {
		return
	}
	a.Out.Printf("\n%s:\n", title)
	for _, i := range items {
		a.Out.Printf("  %s\n", i)
	}
}

// printPermissions lists permissions as the core words them, marking those in isNew.
func printPermissions(a *App, perms []permission, isNew map[permission]bool) {
	if len(perms) == 0 {
		a.Out.Println("  nothing beyond receiving its events")
		return
	}
	width := 0
	for _, p := range perms {
		width = max(width, len(p.Area))
	}
	for _, p := range perms {
		mark := ""
		if isNew[p] {
			mark = " " + a.Out.Bold("(new)")
		}
		a.Out.Printf("  %-*s  %s%s\n", width, p.Area, p.Detail, mark)
	}
}

func extensionStatus(e extension) string {
	if e.Status == "paused" && e.PausedReason != "" {
		return "paused: " + e.PausedReason
	}
	return e.Status
}

func shortDigest(d string) string {
	origin, hash, ok := strings.Cut(d, ":")
	if !ok {
		return short(d)
	}
	return origin + ":" + short(hash)
}

func extensionsRegisterCmd(app *App) *cobra.Command {
	var secret string
	var yes bool
	cmd := &cobra.Command{
		Use:   "register <url>",
		Short: "Register a worker running at a URL as a version of its extension (owners only)",
		Long: `Register an extension worker that you run yourself, at an http(s) URL, for
development and tests. Bree asks the worker to describe itself, and records
what it describes as a version of the extension it names. The install must
allow workers registered by URL.

The secret signs requests both ways; the worker must be configured with the
same one, at least 32 bytes. Give it with --secret, in $BREE_WORKER_SECRET,
or when prompted (input hidden, or piped on stdin). It's never printed.

The version's permissions are listed, new ones marked, and you're asked to
approve them. Approval covers exactly this version: its digest and the
permissions listed. A worker that describes anything different is a new
version, which needs approving on its own. --yes approves without asking.
Without a terminal to ask at, the version stays pending (exit 7) until an
owner runs: bree extensions approve <version-id>

Needs the setup scope: bree auth login --setup`,
		Example: `  BREE_WORKER_SECRET=$(cat .worker-secret) bree extensions register http://localhost:8787
  bree extensions register https://triage.dev.example.com --yes`,
		Args: usageArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := app.orgClient(cmd.Context())
			if err != nil {
				return err
			}
			if secret == "" {
				secret = os.Getenv("BREE_WORKER_SECRET")
			}
			if secret == "" {
				if secret, err = app.readSecret("Paste the worker's secret (input hidden), then Enter: "); err != nil {
					return err
				}
			}
			redact.Register(secret)
			var r struct {
				Version        extensionVersion `json:"version"`
				NewPermissions []permission     `json:"new_permissions"`
			}
			if err := c.Post(cmd.Context(), "/extensions", map[string]any{"url": args[0], "secret": secret}, &r); err != nil {
				return api.CLIError(err)
			}
			v := r.Version
			extra := map[string]any{"org": c.Org, "new_permissions": r.NewPermissions, "dry_run": false}
			if v.Status != "pending" {
				if app.Out.JSON {
					extra["result"] = "unchanged"
					app.Out.Object("version", v, extra)
					return nil
				}
				app.Out.Printf("Version %s (%s) is already %s; nothing to approve.\n", v.ID, shortDigest(v.Digest), v.Status)
				return nil
			}
			if !app.Out.JSON {
				isNew := map[permission]bool{}
				for _, p := range r.NewPermissions {
					isNew[p] = true
				}
				app.Out.Printf("Registered version %s (%s). It needs:\n", v.ID, shortDigest(v.Digest))
				printPermissions(app, v.Permissions, isNew)
				app.Out.Printf("Approval covers exactly this version (its digest) and these permissions; any other version is approved on its own.\n")
			}
			if !yes {
				ok, asked, err := app.confirm("Approve these permissions? [y/N] ")
				if err != nil {
					return err
				}
				if !asked {
					if app.Out.JSON {
						extra["result"] = "pending"
						app.Out.Object("version", v, extra)
					}
					return clierr.New(clierr.ExitPending, "pending",
						"version %s waits for an owner: bree extensions approve %s (or decline)", v.ID, v.ID)
				}
				if !ok {
					if app.Out.JSON {
						extra["result"] = "pending"
						app.Out.Object("version", v, extra)
						return nil
					}
					app.Out.Printf("Not approved; it stays pending. Later: bree extensions approve %s, or bree extensions decline %s\n", v.ID, v.ID)
					return nil
				}
			}
			var d struct {
				Version extensionVersion `json:"version"`
			}
			if err := c.Post(cmd.Context(), "/extension-versions/"+url.PathEscape(v.ID)+"/approve", map[string]any{}, &d); err != nil {
				return api.CLIError(err)
			}
			if app.Out.JSON {
				extra["result"] = "approved"
				app.Out.Object("version", d.Version, extra)
				return nil
			}
			app.Out.Printf("Approved version %s; it's %s.\n", d.Version.ID, d.Version.Status)
			return nil
		},
	}
	cmd.Flags().StringVar(&secret, "secret", "", "the worker's signing secret; lands in shell history, so prefer $BREE_WORKER_SECRET or the prompt")
	cmd.Flags().BoolVar(&yes, "yes", false, "approve the version's permissions without asking")
	return cmd
}

// confirm asks a yes/no question at a terminal. asked is false when there's no terminal to ask at.
func (a *App) confirm(question string) (yes, asked bool, err error) {
	in := a.Stdin
	if in == nil {
		in = os.Stdin
	}
	f, ok := in.(*os.File)
	if !ok || !term.IsTerminal(int(f.Fd())) {
		return false, false, nil
	}
	fmt.Fprint(a.Out.Err, question)
	line, err := bufio.NewReader(f).ReadString('\n')
	if err != nil && err != io.EOF {
		return false, true, err
	}
	switch strings.ToLower(strings.TrimSpace(line)) {
	case "y", "yes":
		return true, true, nil
	}
	return false, true, nil
}

func extensionsDecideCmd(app *App, verb string) *cobra.Command {
	short := "Approve a pending version's permissions and make it the active version (owners only)"
	long := `Approve a pending version of an extension: the permissions it lists, for
exactly that version (its digest). It becomes the extension's active version
once its worker is ready, at once if it already is. Approving a superseded
version rolls back to it; if its worker was retired, Bree starts a new one
first. A later version that needs more permissions waits for approval again.
Find versions with: bree extensions show <name>

Only an owner, in person, can approve: agents can't.

Needs the setup scope: bree auth login --setup`
	done := "Approved"
	if verb == "decline" {
		short = "Decline a pending version; the extension keeps its active version (owners only)"
		long = `Decline a pending version of an extension. It never runs, and the extension
keeps the version it has. Registering the same worker again makes it pending
again.

Needs the setup scope: bree auth login --setup`
		done = "Declined"
	}
	return &cobra.Command{
		Use:   verb + " <version-id>",
		Short: short,
		Long:  long,
		Args:  usageArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := app.orgClient(cmd.Context())
			if err != nil {
				return err
			}
			var r struct {
				Version extensionVersion `json:"version"`
			}
			if err := c.Post(cmd.Context(), "/extension-versions/"+url.PathEscape(args[0])+"/"+verb, map[string]any{}, &r); err != nil {
				return api.CLIError(err)
			}
			if app.Out.JSON {
				app.Out.Object("version", r.Version, map[string]any{"org": c.Org, "result": strings.ToLower(done), "dry_run": false})
				return nil
			}
			if verb == "approve" && r.Version.Status == "pending" {
				app.Out.Printf("%s version %s (%s); it goes live once its worker is ready.\n", done, r.Version.ID, shortDigest(r.Version.Digest))
				return nil
			}
			app.Out.Printf("%s version %s (%s); it's %s.\n", done, r.Version.ID, shortDigest(r.Version.Digest), r.Version.Status)
			return nil
		},
	}
}

func extensionsToggleCmd(app *App, verb string) *cobra.Command {
	short := "Pause an extension: it stops receiving events until resumed (owners only)"
	long := `Pause an extension. Its workflow instances receive nothing while it's paused;
events that arrive meanwhile wait for it. Use it when an extension misbehaves.

Needs the setup scope: bree auth login --setup`
	done := "Paused"
	if verb == "resume" {
		short = "Resume a paused extension; its workflow instances receive what waited (owners only)"
		long = `Resume a paused extension, including one Bree paused because its handlers
kept failing. Its workflow instances receive the events that waited.

Needs the setup scope: bree auth login --setup`
		done = "Resumed"
	}
	return &cobra.Command{
		Use:   verb + " <name>",
		Short: short,
		Long:  long,
		Args:  usageArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := app.orgClient(cmd.Context())
			if err != nil {
				return err
			}
			var r struct {
				Extension extension `json:"extension"`
			}
			if err := c.Post(cmd.Context(), "/extensions/"+url.PathEscape(args[0])+"/"+verb, map[string]any{}, &r); err != nil {
				return api.CLIError(err)
			}
			if app.Out.JSON {
				app.Out.Object("extension", r.Extension, map[string]any{"org": c.Org, "result": strings.ToLower(done), "dry_run": false})
				return nil
			}
			app.Out.Printf("%s %s; it's %s.\n", done, r.Extension.Name, extensionStatus(r.Extension))
			return nil
		},
	}
}

func extensionsWorkflowInstancesCmd(app *App) *cobra.Command {
	var status, typ string
	cmd := &cobra.Command{
		Use:     "workflow-instances <name>",
		Aliases: []string{"instances"},
		Short:   "List an extension's workflow instances, by status or type",
		Long: `List an extension's workflow instances: one per workflow instance type and
key, such as one per pull request. An active instance waits for its next
event, a done one has finished, and a parked one stopped after a delivery kept
failing: later events queue behind it until an owner unparks it. Inspect one
with: bree extensions workflow-instance <id>`,
		Example: `  bree extensions workflow-instances triage --status parked
  bree extensions instances triage --type pull_request`,
		Args: usageArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := app.orgClient(cmd.Context())
			if err != nil {
				return err
			}
			q := url.Values{}
			if status != "" {
				q.Set("status", status)
			}
			if typ != "" {
				q.Set("type", typ)
			}
			path := "/extensions/" + url.PathEscape(args[0]) + "/workflow-instances"
			if len(q) > 0 {
				path += "?" + q.Encode()
			}
			var r struct {
				WorkflowInstances []workflowInstance `json:"workflow_instances"`
			}
			if err := c.Get(cmd.Context(), path, &r); err != nil {
				return api.CLIError(err)
			}
			if app.Out.JSON {
				app.Out.Object("workflow_instances", r.WorkflowInstances, map[string]any{"org": c.Org, "next_cursor": nil})
				return nil
			}
			if len(r.WorkflowInstances) == 0 {
				app.Out.Printf("No workflow instances.\n")
				return nil
			}
			rows := make([][]string, len(r.WorkflowInstances))
			for i, a := range r.WorkflowInstances {
				st := a.Status
				if a.ParkedReason != "" {
					st += ": " + a.ParkedReason
				}
				rows[i] = []string{a.ID, a.Type, a.Key, st, a.UpdatedAt}
			}
			app.Out.Table([]string{"id", "type", "key", "status", "updated"}, rows)
			return nil
		},
	}
	cmd.Flags().StringVar(&status, "status", "", "only workflow instances with this status: active, parked or done")
	cmd.Flags().StringVar(&typ, "type", "", "only workflow instances of this type")
	return cmd
}

func extensionsWorkflowInstanceCmd(app *App) *cobra.Command {
	return &cobra.Command{
		Use:     "workflow-instance <id>",
		Aliases: []string{"instance"},
		Short:   "Show a workflow instance's state and its recent deliveries, with their calls and errors",
		Long: `Show a workflow instance's state, and its recent deliveries: each event,
timer or wait it handled, how many attempts it took, the last error, and the
calls the handler made (to GitHub, Slack, tasks and the rest) with their
requests and responses. Use it to find out why an instance is parked or did
something unexpected.`,
		Args: usageArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := app.orgClient(cmd.Context())
			if err != nil {
				return err
			}
			var r struct {
				WorkflowInstance workflowInstance `json:"workflow_instance"`
				Deliveries       []delivery       `json:"deliveries"`
			}
			if err := c.Get(cmd.Context(), "/workflow-instances/"+url.PathEscape(args[0]), &r); err != nil {
				return api.CLIError(err)
			}
			if app.Out.JSON {
				app.Out.Object("workflow_instance", r.WorkflowInstance, map[string]any{"org": c.Org, "deliveries": r.Deliveries})
				return nil
			}
			app.printWorkflowInstance(r.WorkflowInstance, r.Deliveries)
			return nil
		},
	}
}

func (a *App) printWorkflowInstance(wi workflowInstance, ds []delivery) {
	o := a.Out
	o.Printf("%s %s, %s, updated %s\n", o.Bold(wi.Type), wi.Key, wi.Status, wi.UpdatedAt)
	if wi.ParkedReason != "" {
		o.Printf("Parked: %s\nLet it go on: bree extensions unpark %s (retry), or --skip the event\n", wi.ParkedReason, wi.ID)
	}
	o.Printf("\nState:\n%s\n", indent(pretty(wi.State), "  "))
	if len(ds) == 0 {
		o.Printf("\nNo deliveries.\n")
		return
	}
	o.Printf("\nDeliveries:\n")
	for _, d := range ds {
		what := d.Kind
		if d.Subscription != "" {
			what += " " + d.Subscription
		}
		if d.Timer != "" {
			what += " timer " + d.Timer
		}
		if d.Wait != "" {
			what += " wait " + d.Wait
		}
		o.Printf("  %s %s %s, %s\n", o.Dim(d.InsertedAt), what, d.Status, plural(d.Attempts, "attempt", "attempts"))
		if s := strings.TrimSpace(string(d.Summary)); s != "" && s != "null" {
			o.Printf("    %s %s\n", o.Dim("event"), compact(d.Summary))
		}
		for _, call := range d.Calls {
			o.Printf("    %d. %s %s\n", call.Seq, call.Action, call.Status)
			o.Printf("       %s %s\n", o.Dim("request "), compact(call.Request))
			o.Printf("       %s %s\n", o.Dim("response"), compact(call.Response))
		}
		if d.LastError != "" {
			o.Printf("    %s %s\n", o.Bold("error"), strings.ReplaceAll(d.LastError, "\n", "\n      "))
		}
	}
}

func pretty(raw json.RawMessage) string {
	if len(raw) == 0 {
		return "null"
	}
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return string(raw)
	}
	b, _ := json.MarshalIndent(v, "", "  ")
	return string(b)
}

func compact(raw json.RawMessage) string {
	if len(raw) == 0 {
		return "null"
	}
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return string(raw)
	}
	b, _ := json.Marshal(v)
	return string(b)
}

func indent(s, prefix string) string {
	return prefix + strings.ReplaceAll(s, "\n", "\n"+prefix)
}

func extensionsUnparkCmd(app *App) *cobra.Command {
	var skip bool
	cmd := &cobra.Command{
		Use:   "unpark <workflow-instance-id>",
		Short: "Let a parked workflow instance go on: retry its failed delivery, or --skip it (owners only)",
		Long: `A parked workflow instance stopped because a delivery kept failing; later
events wait behind it. Unparking retries that delivery, so fix the cause first
(often a new version of the extension). --skip drops the failed delivery
instead and goes on with the next: the instance never sees that event, so use
it only when missing it is safe. See why it parked:
bree extensions workflow-instance <id>

Needs the setup scope: bree auth login --setup`,
		Args: usageArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := app.orgClient(cmd.Context())
			if err != nil {
				return err
			}
			var r struct {
				WorkflowInstance workflowInstance `json:"workflow_instance"`
			}
			if err := c.Post(cmd.Context(), "/workflow-instances/"+url.PathEscape(args[0])+"/unpark", map[string]any{"skip": skip}, &r); err != nil {
				return api.CLIError(err)
			}
			result := "retried"
			if skip {
				result = "skipped"
			}
			if app.Out.JSON {
				app.Out.Object("workflow_instance", r.WorkflowInstance, map[string]any{"org": c.Org, "result": result, "dry_run": false})
				return nil
			}
			if skip {
				app.Out.Printf("Unparked %s %s, skipping the failed delivery; it's %s.\n", r.WorkflowInstance.Type, r.WorkflowInstance.Key, r.WorkflowInstance.Status)
			} else {
				app.Out.Printf("Unparked %s %s; its failed delivery runs again. It's %s.\n", r.WorkflowInstance.Type, r.WorkflowInstance.Key, r.WorkflowInstance.Status)
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&skip, "skip", false, "drop the failed delivery instead of retrying it")
	return cmd
}
