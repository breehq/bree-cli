package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/breehq/bree-cli/internal/api"
	"github.com/breehq/bree-cli/internal/clierr"
	"github.com/breehq/bree-cli/internal/source"
	"github.com/spf13/cobra"
)

type agentProfile struct {
	Name          string           `json:"name"`
	App           *string          `json:"app"`
	DisplayName   *string          `json:"display_name"`
	ActiveVersion *int             `json:"active_version"`
	LatestVersion int              `json:"latest_version"`
	Versions      []profileVersion `json:"versions,omitempty"`
	Addition      *string          `json:"addition,omitempty"`
}

type profileVersion struct {
	Version      int                `json:"version"`
	DisplayName  string             `json:"display_name"`
	Instructions string             `json:"instructions"`
	Procedures   []source.Procedure `json:"procedures"`
	Tools        []string           `json:"tools"`
	Model        *string            `json:"model"`
	Delegates    bool               `json:"delegates"`
	CreatedAt    string             `json:"created_at"`
	WithdrawnAt  *string            `json:"withdrawn_at,omitempty"`
}

type profileTrial struct {
	ID            string      `json:"id"`
	Version       int         `json:"version"`
	ActiveVersion *int        `json:"active_version"`
	Tools         []string    `json:"tools"`
	ExpiresAt     string      `json:"expires_at"`
	Cases         []trialCase `json:"cases"`
}

type trialCase struct {
	Name    string       `json:"name"`
	Context *string      `json:"context"`
	Message string       `json:"message"`
	Tried   *trialAnswer `json:"version"`
	Active  *trialAnswer `json:"active"`
}

type trialAnswer struct {
	ConversationID string  `json:"conversation_id"`
	Status         string  `json:"status"`
	Answer         *string `json:"answer"`
}

func (a *trialAnswer) pending() bool {
	return a != nil && (a.Status == "waiting" || a.Status == "running")
}

func (a *trialAnswer) failed() bool {
	return a != nil && !a.pending() && a.Status != "completed"
}

func (t profileTrial) count(is func(*trialAnswer) bool) int {
	n := 0
	for _, c := range t.Cases {
		if is(c.Tried) || is(c.Active) {
			n++
		}
	}
	return n
}

type caseInput struct {
	Name    string `json:"name"`
	Context string `json:"context,omitempty"`
	Message string `json:"message"`
}

func agentProfilesCmd(app *App) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "profiles",
		Short: "Agent profiles: what Bree is for in a conversation, and how it works",
		Long: `An agent profile says what the agent you talk with is for and how it should
work: the name people see, its instructions, its procedures, which tools it's
offered, its model, and whether it hands work to tasks. It guides the agent and
grants it nothing. The built-in profile is "bree". These are not the profiles
of this CLI (bree profile), which say which server to talk to.

Publishing makes a version that never changes; an owner activates one. A
conversation keeps its version until it's moved. Owners change profiles, which
needs the setup scope (bree auth login --setup); members read them. For a
connected app's profile (bree apps), name the app with --app.`,
	}
	cmd.AddCommand(profilesListCmd(app), profilesShowCmd(app), profilesPushCmd(app), profilesActivateCmd(app),
		profilesWithdrawCmd(app), profilesAdditionCmd(app), profilesDefaultCmd(app), profilesChannelCmd(app), profilesTryCmd(app))
	return cmd
}

func agentProfilePath(name string, rest ...string) string {
	return "/profiles/" + url.PathEscape(name) + strings.Join(rest, "")
}

func ofApp(path, appName string) string {
	if appName == "" {
		return path
	}
	return path + "?" + url.Values{"app": {appName}}.Encode()
}

func forApp(body map[string]any, appName string) map[string]any {
	if appName != "" {
		body["app"] = appName
	}
	return body
}

func appFlag(cmd *cobra.Command, appName *string) {
	cmd.Flags().StringVar(appName, "app", "", "the connected app whose profile this is")
}

func appArg(appName string) string {
	if appName == "" {
		return ""
	}
	return " --app " + appName
}

func versionNumber(s string) (int, error) {
	n, err := strconv.Atoi(s)
	if err != nil || n < 1 {
		return 0, clierr.Usage("%q isn't a version; versions are numbered from 1", s)
	}
	return n, nil
}

func numberOr(n *int, none string) string {
	if n == nil {
		return none
	}
	return strconv.Itoa(*n)
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func profilesListCmd(app *App) *cobra.Command {
	return &cobra.Command{
		Use:     "list",
		Short:   "List the organization's profiles and its apps', and the default",
		Example: "  bree profiles list",
		Args:    usageArgs(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := app.orgClient(cmd.Context())
			if err != nil {
				return err
			}
			var r struct {
				Profiles []agentProfile `json:"profiles"`
				Default  string         `json:"default"`
			}
			if err := c.Get(cmd.Context(), "/profiles", &r); err != nil {
				return api.CLIError(err)
			}
			if app.Out.JSON {
				app.Out.Object("profiles", r.Profiles, map[string]any{"org": c.Org, "default": r.Default, "next_cursor": nil})
				return nil
			}
			app.Out.Printf("Default: %s\n", r.Default)
			if len(r.Profiles) == 0 {
				app.Out.Printf("No profiles. Publish one with: bree profiles push <directory>\n")
				return nil
			}
			rows := make([][]string, len(r.Profiles))
			for i, p := range r.Profiles {
				rows[i] = []string{p.Name, orDash(deref(p.App)), orDash(deref(p.DisplayName)), numberOr(p.ActiveVersion, "—"), strconv.Itoa(p.LatestVersion)}
			}
			app.Out.Table([]string{"name", "app", "shown as", "active", "latest"}, rows)
			return nil
		},
	}
}

func profilesShowCmd(app *App) *cobra.Command {
	var appName string
	cmd := &cobra.Command{
		Use:   "show <name>",
		Short: "Show a profile: its versions, the active one, and your organization's addition",
		Long: `Shows a profile's versions, which one is active or withdrawn, the tools each
is offered, whether it delegates to tasks and its procedures, and what your
organization adds to an app's profile. --json has each version's instructions
and procedures in full.`,
		Example: "  bree profiles show support\n  bree profiles show helpdesk --app desk",
		Args:    usageArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := app.orgClient(cmd.Context())
			if err != nil {
				return err
			}
			var r struct {
				Profile agentProfile `json:"profile"`
			}
			if err := c.Get(cmd.Context(), ofApp(agentProfilePath(args[0]), appName), &r); err != nil {
				return api.CLIError(err)
			}
			if app.Out.JSON {
				app.Out.Object("profile", r.Profile, map[string]any{"org": c.Org})
				return nil
			}
			showAgentProfile(app, r.Profile)
			return nil
		},
	}
	appFlag(cmd, &appName)
	return cmd
}

func showAgentProfile(app *App, p agentProfile) {
	o := app.Out
	o.Printf("%s %s\n", o.Bold(p.Name), o.Dim(deref(p.DisplayName)))
	if p.App != nil {
		o.Printf("App:    %s\n", *p.App)
	}
	o.Printf("Active: %s\n\n", numberOr(p.ActiveVersion, "no version yet"))
	rows := make([][]string, len(p.Versions))
	for i, v := range p.Versions {
		state := ""
		switch {
		case v.WithdrawnAt != nil:
			state = "withdrawn " + day(*v.WithdrawnAt)
		case p.ActiveVersion != nil && v.Version == *p.ActiveVersion:
			state = "active"
		}
		tools := "all offered"
		if v.Tools != nil {
			tools = orAll(v.Tools, "none")
		}
		delegates := "no"
		if v.Delegates {
			delegates = "yes"
		}
		names := make([]string, len(v.Procedures))
		for j, procedure := range v.Procedures {
			names[j] = procedure.Name
		}
		rows[i] = []string{strconv.Itoa(v.Version), state, delegates, tools, orAll(names, "none"), orDash(deref(v.Model)), day(v.CreatedAt)}
	}
	o.Table([]string{"version", "state", "delegates", "tools", "procedures", "model", "published"}, rows)
	if p.Addition != nil {
		o.Printf("\nYour organization adds:\n%s\n", indent(*p.Addition, "  "))
	}
}

func profilesPushCmd(app *App) *cobra.Command {
	var appName string
	var activate bool
	cmd := &cobra.Command{
		Use:   "push <directory>",
		Short: "Publish a directory as a profile's next version (owners only)",
		Long: `Publishes the whole profile in a directory as its next version, creating the
profile the first time:

  profile.toml                 name, display_name, tools, model, delegates
  instructions.md              the agent's role, tone and when to stop and ask
  procedures/<name>/SKILL.md   a procedure, with name and description front matter

tools is a list of tool names or patterns that narrows what the agent is
offered; leave it out to narrow nothing. delegates is false unless it says
true. A procedure's description says when to use it. Unknown keys are refused,
and so are symlinks. The core checks the limits on length.

A version never changes once published, and isn't used until it's activated:
with --activate, or bree profiles activate. Needs the setup scope.`,
		Example: "  bree profiles push profiles/support\n  bree profiles push profiles/helpdesk --app desk --activate",
		Args:    usageArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			profile, err := source.Profile(args[0])
			if err != nil {
				return clierr.Usage("%v", err)
			}
			b, err := json.Marshal(profile)
			if err != nil {
				return err
			}
			body := map[string]any{}
			if err := json.Unmarshal(b, &body); err != nil {
				return err
			}
			c, err := app.orgClient(cmd.Context())
			if err != nil {
				return err
			}
			var r struct {
				Version profileVersion `json:"version"`
			}
			if err := c.Post(cmd.Context(), agentProfilePath(profile.Name, "/versions"), forApp(body, appName), &r); err != nil {
				return api.CLIError(err)
			}
			n := r.Version.Version
			if activate {
				if !app.Out.JSON {
					app.Out.Printf("Published %s version %d.\n", profile.Name, n)
				}
				return activateVersion(cmd.Context(), app, c, profile.Name, appName, n, false, true)
			}
			if app.Out.JSON {
				app.Out.Object("version", r.Version, map[string]any{"org": c.Org, "profile": profile.Name, "result": "published", "dry_run": false})
				return nil
			}
			app.Out.Printf("Published %s version %d. Make it the active one with: bree profiles activate %s %d%s\n",
				profile.Name, n, profile.Name, n, appArg(appName))
			return nil
		},
	}
	appFlag(cmd, &appName)
	cmd.Flags().BoolVar(&activate, "activate", false, "make it the active version")
	return cmd
}

func activateVersion(ctx context.Context, app *App, c *api.Client, name, appName string, n int, moveOpen, justPublished bool) error {
	var r struct {
		Version profileVersion `json:"version"`
	}
	body := forApp(map[string]any{"move_open": moveOpen}, appName)
	if err := c.Post(ctx, agentProfilePath(name, "/versions/", strconv.Itoa(n), "/activate"), body, &r); err != nil {
		if !justPublished {
			return api.CLIError(err)
		}
		failed := clierr.From(api.CLIError(err))
		return clierr.New(failed.Exit, failed.Code, "version %d is published but isn't active: %s", n, failed.Message)
	}
	if app.Out.JSON {
		app.Out.Object("version", r.Version, map[string]any{"org": c.Org, "profile": name, "result": "activated", "dry_run": false})
		return nil
	}
	moved := "Open conversations keep theirs."
	if moveOpen {
		moved = "Open conversations move at their next message."
	}
	app.Out.Printf("%s version %d is active. %s\n", name, n, moved)
	return nil
}

func profilesActivateCmd(app *App) *cobra.Command {
	var appName string
	var moveOpen bool
	cmd := &cobra.Command{
		Use:   "activate <name> <version>",
		Short: "Make a version the one new conversations get",
		Long: `Makes a version the active one, an earlier one included. Open conversations
keep their version unless --move-open, which moves each at its next message.

For owners; needs the setup scope. An agent can ask for it in a conversation,
and an owner then decides with bree approvals.`,
		Example: "  bree profiles activate support 3\n  bree profiles activate support 2 --move-open",
		Args:    usageArgs(cobra.ExactArgs(2)),
		RunE: func(cmd *cobra.Command, args []string) error {
			n, err := versionNumber(args[1])
			if err != nil {
				return err
			}
			c, err := app.orgClient(cmd.Context())
			if err != nil {
				return err
			}
			return activateVersion(cmd.Context(), app, c, args[0], appName, n, moveOpen, false)
		},
	}
	appFlag(cmd, &appName)
	cmd.Flags().BoolVar(&moveOpen, "move-open", false, "move open conversations to it, each at its next message")
	return cmd
}

func profilesWithdrawCmd(app *App) *cobra.Command {
	var appName string
	var next int
	cmd := &cobra.Command{
		Use:   "withdraw <name> <version>",
		Short: "Take back a version that does harm (owners only)",
		Long: `Withdraws a version: its open conversations move to the active version at
their next message, what it wrote is marked as from a withdrawn version, and
it can't be activated again. To withdraw the active version, name the one to
activate instead with --activate. Needs the setup scope.`,
		Example: "  bree profiles withdraw support 3\n  bree profiles withdraw support 4 --activate 2",
		Args:    usageArgs(cobra.ExactArgs(2)),
		RunE: func(cmd *cobra.Command, args []string) error {
			n, err := versionNumber(args[1])
			if err != nil {
				return err
			}
			body := forApp(map[string]any{}, appName)
			if cmd.Flags().Changed("activate") {
				if next < 1 {
					return clierr.Usage("--activate takes a version, numbered from 1")
				}
				body["activate"] = next
			}
			c, err := app.orgClient(cmd.Context())
			if err != nil {
				return err
			}
			var r struct {
				Version profileVersion `json:"version"`
			}
			if err := c.Post(cmd.Context(), agentProfilePath(args[0], "/versions/", strconv.Itoa(n), "/withdraw"), body, &r); err != nil {
				return api.CLIError(err)
			}
			if app.Out.JSON {
				app.Out.Object("version", r.Version, map[string]any{"org": c.Org, "profile": args[0], "result": "withdrawn", "dry_run": false})
				return nil
			}
			app.Out.Printf("Withdrew %s version %d; its conversations move at their next message.\n", args[0], n)
			if next > 0 {
				app.Out.Printf("Version %d is active.\n", next)
			}
			return nil
		},
	}
	appFlag(cmd, &appName)
	cmd.Flags().IntVar(&next, "activate", 0, "the version to activate, when withdrawing the active one")
	return cmd
}

func profilesAdditionCmd(app *App) *cobra.Command {
	var appName, file, addition string
	var clearIt bool
	cmd := &cobra.Command{
		Use:   "addition <name> --app <app>",
		Short: "Add how your organization works to an app's profile (owners only)",
		Long: `An app's profile is shared by every organization the app is on. Yours can add
to it, at most 200 tokens, and can't change the rest. The text replaces what
was there: give it with --text or --file ("-" reads stdin), or remove it with
--clear. Needs the setup scope.`,
		Example: "  bree profiles addition helpdesk --app desk --text \"Escalate refunds to #billing.\"\n  bree profiles addition helpdesk --app desk --clear",
		Args:    usageArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			if appName == "" {
				return clierr.Usage("an addition is to an app's profile: name the app with --app")
			}
			given := 0
			for _, flag := range []string{"file", "text", "clear"} {
				if cmd.Flags().Changed(flag) {
					given++
				}
			}
			if given != 1 {
				return clierr.Usage("give one of --file, --text or --clear")
			}
			switch {
			case cmd.Flags().Changed("file") && file == "-":
				read, err := app.readAll()
				if err != nil {
					return err
				}
				addition = read
			case cmd.Flags().Changed("file"):
				b, err := os.ReadFile(file)
				if err != nil {
					return clierr.Usage("%v", err)
				}
				addition = string(b)
			}
			if clearIt {
				addition = ""
			} else if strings.TrimSpace(addition) == "" {
				return clierr.Usage("the addition is empty; to remove it: --clear")
			}
			c, err := app.orgClient(cmd.Context())
			if err != nil {
				return err
			}
			var r struct {
				Addition *string `json:"addition"`
			}
			if err := c.Put(cmd.Context(), agentProfilePath(args[0], "/addition"), forApp(map[string]any{"text": addition}, appName), &r); err != nil {
				return api.CLIError(err)
			}
			result := "set"
			if clearIt {
				result = "cleared"
			}
			if app.Out.JSON {
				app.Out.Object("addition", r.Addition, map[string]any{"org": c.Org, "profile": args[0], "result": result, "dry_run": false})
				return nil
			}
			app.Out.Printf("Addition to %s %s. Conversations that start from now read it.\n", args[0], result)
			return nil
		},
	}
	appFlag(cmd, &appName)
	f := cmd.Flags()
	f.StringVar(&file, "file", "", `read the addition from this file ("-" for stdin)`)
	f.StringVar(&addition, "text", "", "the addition")
	f.BoolVar(&clearIt, "clear", false, "remove the addition")
	return cmd
}

func profilesDefaultCmd(app *App) *cobra.Command {
	return &cobra.Command{
		Use:   "default [<name>]",
		Short: "Show or set the profile a new conversation gets when nothing else names one",
		Long: `Without a name, shows the organization's default profile. With one, sets it,
which is for owners and needs the setup scope. "bree" is the built-in one.`,
		Example: "  bree profiles default\n  bree profiles default support",
		Args:    usageArgs(cobra.MaximumNArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := app.orgClient(cmd.Context())
			if err != nil {
				return err
			}
			var r struct {
				Default string `json:"default"`
			}
			extra := map[string]any{"org": c.Org}
			if len(args) == 0 {
				err = c.Get(cmd.Context(), "/profiles", &r)
			} else {
				err = c.Put(cmd.Context(), "/profiles/default", map[string]any{"name": args[0]}, &r)
				extra["result"], extra["dry_run"] = "updated", false
			}
			if err != nil {
				return api.CLIError(err)
			}
			if app.Out.JSON {
				app.Out.Object("default", r.Default, extra)
				return nil
			}
			app.Out.Printf("New conversations get %s.\n", r.Default)
			return nil
		},
	}
}

func profilesChannelCmd(app *App) *cobra.Command {
	var clearIt bool
	cmd := &cobra.Command{
		Use:   "channel <channel-id> (<name> | --clear)",
		Short: "Set the profile of conversations in a Slack channel (owners only)",
		Long: `Sets the profile of new conversations in a Slack channel, or with --clear
goes back to the organization's default. Find the channel's id with
bree slack channels. Needs the setup scope.`,
		Example: "  bree profiles channel C0123ABC support\n  bree profiles channel C0123ABC --clear",
		Args:    usageArgs(cobra.RangeArgs(1, 2)),
		RunE: func(cmd *cobra.Command, args []string) error {
			if clearIt == (len(args) == 2) {
				return clierr.Usage("give the profile's name, or --clear")
			}
			var name *string
			if !clearIt {
				name = &args[1]
			}
			c, err := app.orgClient(cmd.Context())
			if err != nil {
				return err
			}
			var r struct {
				Channel string  `json:"channel"`
				Profile *string `json:"profile"`
			}
			if err := c.Put(cmd.Context(), "/slack/channels/"+url.PathEscape(args[0])+"/profile", map[string]any{"name": name}, &r); err != nil {
				return api.CLIError(err)
			}
			if app.Out.JSON {
				app.Out.Object("channel", r, map[string]any{"org": c.Org, "result": "updated", "dry_run": false})
				return nil
			}
			if r.Profile == nil {
				app.Out.Printf("%s gets the organization's default.\n", r.Channel)
				return nil
			}
			app.Out.Printf("New conversations in %s get %s.\n", r.Channel, *r.Profile)
			return nil
		},
	}
	cmd.Flags().BoolVar(&clearIt, "clear", false, "go back to the organization's default")
	return cmd
}

func readCases(path string) ([]caseInput, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, clierr.Usage("%v", err)
	}
	defer f.Close()
	d := json.NewDecoder(f)
	d.DisallowUnknownFields()
	var cases []caseInput
	if err := d.Decode(&cases); err != nil {
		return nil, clierr.Usage("%s: %v; it holds a JSON list of {name, context, message}", path, err)
	}
	if _, err := d.Token(); err != io.EOF {
		return nil, clierr.Usage("%s holds more than one JSON list", path)
	}
	if len(cases) == 0 {
		return nil, clierr.Usage("%s holds no cases", path)
	}
	for i, c := range cases {
		if c.Name == "" || c.Message == "" {
			return nil, clierr.Usage("%s: case %d needs a name and a message", path, i+1)
		}
	}
	return cases, nil
}

func profilesTryCmd(app *App) *cobra.Command {
	var appName, casesFile string
	var version int
	var tools []string
	cmd := &cobra.Command{
		Use:   "try <name> --version <n> (--cases <file> | --app <app>)",
		Short: "Run a version over saved cases, next to the active one (owners only)",
		Long: `Runs a version that isn't active over saved cases, and prints each case's answer
beside the active version's for people to judge. The cases are a JSON list,
each with a name, an opening message and optionally context:

  [{"name": "refund", "context": "Order 12, paid", "message": "Can I get my money back?"}]

Only the tools named with --tool are offered, and they act for real, as you.

An app's profile is tried through the app, which has the people and their
access: with --app and no cases, the app may open conversations on this version
or the active one for an hour. Needs the setup scope.`,
		Example: "  bree profiles try support --version 4 --cases cases.json\n  bree profiles try support --version 4 --cases cases.json --tool linear__get_issue",
		Args:    usageArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			if version < 1 {
				return clierr.Usage("give the version with --version")
			}
			if (casesFile == "") == (appName == "") {
				return clierr.Usage("give the cases with --cases, or for an app's profile --app without cases")
			}
			if tools == nil {
				tools = []string{}
			}
			body := forApp(map[string]any{"version": version, "tools": tools}, appName)
			if casesFile != "" {
				cases, err := readCases(casesFile)
				if err != nil {
					return err
				}
				body["cases"] = cases
			}
			c, err := app.orgClient(cmd.Context())
			if err != nil {
				return err
			}
			var r struct {
				Trial profileTrial `json:"trial"`
			}
			if err := c.Post(cmd.Context(), agentProfilePath(args[0], "/trials"), body, &r); err != nil {
				return api.CLIError(err)
			}
			if len(tools) == 0 {
				app.Out.Note("No tools are offered; name them with --tool.")
			}
			path := ofApp(agentProfilePath(args[0], "/trials/", url.PathEscape(r.Trial.ID)), appName)
			for r.Trial.count((*trialAnswer).pending) > 0 {
				if app.Out.JSON {
					app.Out.Event("heartbeat", map[string]any{"waiting_for": "trial", "trial_id": r.Trial.ID})
				} else {
					app.Out.Note("%s", app.Out.Dim("Trial "+r.Trial.ID+" is running…"))
				}
				select {
				case <-cmd.Context().Done():
					return clierr.New(clierr.ExitInterrupted, "cancelled", "stopped waiting")
				case <-time.After(3 * time.Second):
				}
				if err := c.Get(cmd.Context(), path, &r); err != nil {
					return api.CLIError(err)
				}
			}
			if app.Out.JSON {
				app.Out.Object("trial", r.Trial, map[string]any{"org": c.Org})
			} else {
				showTrial(app, r.Trial)
			}
			if failed := r.Trial.count((*trialAnswer).failed); failed > 0 {
				return clierr.New(clierr.ExitFailed, "trial_failed", "%d of %d cases have an answer that failed", failed, len(r.Trial.Cases))
			}
			return nil
		},
	}
	appFlag(cmd, &appName)
	f := cmd.Flags()
	f.IntVar(&version, "version", 0, "the version to try")
	f.StringVar(&casesFile, "cases", "", "a JSON file of cases")
	f.StringSliceVar(&tools, "tool", nil, "a tool the trial may use (repeat or comma-separate); none by default")
	return cmd
}

func showTrial(app *App, t profileTrial) {
	o := app.Out
	if len(t.Cases) == 0 {
		versions := fmt.Sprintf("version %d", t.Version)
		if t.ActiveVersion != nil {
			versions += fmt.Sprintf(" or version %d (active)", *t.ActiveVersion)
		}
		o.Printf("Until %s, the app may open conversations on %s.\n", t.ExpiresAt, versions)
		return
	}
	answer := func(label string, a *trialAnswer) {
		said := "no answer"
		if a != nil && strings.TrimSpace(deref(a.Answer)) != "" {
			said = strings.TrimSpace(*a.Answer)
		}
		if a.failed() {
			said = a.Status + ": " + said
		}
		o.Printf("  %s\n%s\n", o.Dim(label), indent(said, "    "))
	}
	for i, tc := range t.Cases {
		if i > 0 {
			o.Println()
		}
		o.Println(o.Bold(tc.Name))
		answer(fmt.Sprintf("version %d", t.Version), tc.Tried)
		if tc.Active == nil {
			o.Printf("  %s\n", o.Dim("no version is active to compare with"))
			continue
		}
		answer(fmt.Sprintf("version %s (active)", numberOr(t.ActiveVersion, "?")), tc.Active)
	}
}
