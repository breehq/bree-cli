package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/breehq/bree-cli/internal/api"
	"github.com/breehq/bree-cli/internal/clierr"
	"github.com/spf13/cobra"
)

type task struct {
	ID             string `json:"id"`
	Title          string `json:"title"`
	Status         string `json:"status"`
	ConversationID string `json:"conversation_id"`
	Sandbox        string `json:"sandbox"`
	Repository     string `json:"repository"`
	Environment    string `json:"environment"`
	Branch         string `json:"branch"`
	PullRequest    *struct {
		Number int    `json:"number"`
		URL    string `json:"url"`
	} `json:"pull_request"`
	Runs         int    `json:"runs"`
	LatestOutput string `json:"latest_output"`
	CurrentRun   *struct {
		Status string `json:"status"`
	} `json:"current_run"`
	PendingMessages int           `json:"pending_messages"`
	LastSeq         int64         `json:"last_seq"`
	RecentRuns      []taskRun     `json:"recent_runs"`
	Messages        []taskMessage `json:"messages"`
	Build           *taskBuild    `json:"build"`
	Moving          string        `json:"moving"`
	Expired         *taskExpired  `json:"expired"`
	// MessageID is a new task's first message: its instructions.
	MessageID string `json:"message_id,omitempty"`
}

// taskExpired says when and why a task ended by itself; its sandbox is gone.
type taskExpired struct {
	At     string `json:"at"`
	Reason string `json:"reason"`
}

func (e taskExpired) describe() string {
	why := "after a time without activity"
	if e.Reason == "pull_request_closed" {
		why = "after its pull request was merged or closed"
	}
	return fmt.Sprintf("%s %s; start a new task on its branch to carry on", clock(e.At), why)
}

type taskRun struct {
	ID         string `json:"id"`
	Status     string `json:"status"`
	StopReason string `json:"stop_reason"`
	Error      string `json:"error"`
	StartedAt  string `json:"started_at"`
	EndedAt    string `json:"ended_at"`
}

type taskMessage struct {
	ID     string `json:"id"`
	From   string `json:"from"`
	Source string `json:"source"`
	Via    string `json:"via"`
	Status string `json:"status"`
	RunID  string `json:"run_id"`
	Error  string `json:"error"`
	Body   string `json:"body"`
	SentAt string `json:"sent_at"`
}

// taskBuild is the environment build a task's workspace runs, or one it asked for.
type taskBuild struct {
	ID          string `json:"id"`
	Environment string `json:"environment"`
	Status      string `json:"status"`
	Source      string `json:"source"`
	Ref         string `json:"ref"`
	Commit      string `json:"commit"`
	Error       string `json:"error"`
	CreatedAt   string `json:"created_at"`
}

func (b taskBuild) describe() string {
	from := "branch"
	if b.Source == "workspace" {
		from = "the task's workspace"
	}
	if b.Commit != "" {
		from += " at " + shortCommit(b.Commit)
	}
	return fmt.Sprintf("build %s of %s, from %s (%s)", shortID(b.ID), b.Environment, from, b.Status)
}

func shortCommit(c string) string {
	if len(c) > 12 {
		return c[:12]
	}
	return c
}

// taskEnvironment is what a task's workspace was built from and what its branch defines now (ADR 0022).
type taskEnvironment struct {
	Environment string     `json:"environment"`
	Build       *taskBuild `json:"build"`
	Branch      *struct {
		Name            string   `json:"name"`
		Commit          string   `json:"commit"`
		Environments    []string `json:"environments"`
		SameAsWorkspace *bool    `json:"same_as_workspace"`
		Error           string   `json:"error"`
	} `json:"branch"`
	RequestedBuilds []taskBuild `json:"requested_builds"`
}

// taskSummary is a task as listed: enough to decide whether to continue it.
type taskSummary struct {
	TaskID      string `json:"task_id"`
	Title       string `json:"title"`
	Status      string `json:"status"`
	Repository  string `json:"repository"`
	Environment string `json:"environment"`
	Branch      string `json:"branch"`
	PullRequest *struct {
		Number int    `json:"number"`
		URL    string `json:"url"`
	} `json:"pull_request"`
	RequestedBy    string `json:"requested_by"`
	LastActivityAt string `json:"last_activity_at"`
	LatestResult   string `json:"latest_result"`
}

func tasksCmd(app *App) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "tasks",
		Short: "Start, watch and steer work in a repository",
		Long: `A task is a task agent working in its own workspace: a clone of one of the
organization's repositories. Bree starts tasks from conversations, and you, or
your own agent, can start them directly. Anyone who can read the repository
can watch a task and steer it while it works. A task expires a while after its
pull request is merged or closed, or after a time without activity (see
bree tasks settings); its sandbox is deleted and its history kept.`,
	}
	cmd.AddCommand(tasksStartCmd(app), tasksListCmd(app), tasksShowCmd(app), tasksEnvironmentCmd(app), tasksSayCmd(app),
		tasksWatchCmd(app), tasksStopCmd(app), tasksCancelCmd(app), taskSettingsCmd(app))
	return cmd
}

func tasksEnvironmentCmd(app *App) *cobra.Command {
	return &cobra.Command{
		Use:   "environment <id>",
		Short: "Show what a task's workspace was built from, and what its branch defines now",
		Long: `Shows the build the task's workspace runs, whether the task's branch now
defines the same environment or a newer one, and the builds the task's agent
asked for. A task keeps its environment until its agent moves; to ask it to,
tell it: bree tasks say <id> "move to the latest build of demo".`,
		Args: usageArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := app.orgClient(cmd.Context())
			if err != nil {
				return err
			}
			var e taskEnvironment
			if err := c.Get(cmd.Context(), "/tasks/"+args[0]+"/environment", &e); err != nil {
				return api.CLIError(err)
			}
			if app.Out.JSON {
				app.Out.Object("environment", e, nil)
				return nil
			}
			switch {
			case e.Build != nil:
				app.Out.Printf("Workspace  %s\n", e.Build.describe())
			case e.Environment == "":
				app.Out.Printf("Workspace  the generic environment\n")
			}
			if b := e.Branch; b != nil {
				switch {
				case b.Error != "":
					app.Out.Printf("Branch     %s: %s\n", b.Name, b.Error)
				case b.SameAsWorkspace == nil:
					app.Out.Printf("Branch     %s at %s defines: %s\n", b.Name, shortCommit(b.Commit), strings.Join(b.Environments, ", "))
				case *b.SameAsWorkspace:
					app.Out.Printf("Branch     %s at %s: the same environment\n", b.Name, shortCommit(b.Commit))
				default:
					app.Out.Printf("Branch     %s at %s: a different %s than the workspace's\n", b.Name, shortCommit(b.Commit), e.Environment)
				}
			}
			if len(e.RequestedBuilds) > 0 {
				app.Out.Printf("\n%s\n", app.Out.Bold("Builds the agent asked for"))
				for _, b := range e.RequestedBuilds {
					app.Out.Printf("  %s  %s\n", app.Out.Dim(clock(b.CreatedAt)), b.describe())
					if b.Error != "" {
						app.Out.Printf("    %s\n", app.Out.Dim(summary(b.Error)))
					}
				}
			}
			return nil
		},
	}
}

func tasksShowCmd(app *App) *cobra.Command {
	return &cobra.Command{
		Use:   "show <id>",
		Short: "Show where a task stands and its latest output",
		Args:  usageArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := app.orgClient(cmd.Context())
			if err != nil {
				return err
			}
			var t task
			if err := c.Get(cmd.Context(), "/tasks/"+args[0], &t); err != nil {
				return api.CLIError(err)
			}
			if app.Out.JSON {
				app.Out.Object("task", t, nil)
				return nil
			}
			app.Out.Printf("%s %s\n", app.Out.Bold(t.Title), app.Out.Dim(t.ID))
			app.Out.Printf("Status     %s (%s)\n", t.Status, plural(t.Runs, "run", "runs"))
			if t.Expired != nil {
				app.Out.Printf("Expired    %s\n", t.Expired.describe())
			}
			app.Out.Printf("Repository %s\n", t.Repository)
			if t.Branch != "" {
				app.Out.Printf("Branch     %s\n", t.Branch)
			}
			if t.PullRequest != nil {
				app.Out.Printf("PR         #%d %s\n", t.PullRequest.Number, t.PullRequest.URL)
			}
			env := t.Environment
			if env == "" {
				env = "generic"
			}
			app.Out.Printf("Env        %s\n", env)
			if t.Build != nil {
				app.Out.Printf("Build      %s\n", t.Build.describe())
			}
			if t.Moving != "" {
				app.Out.Printf("Moving     to build %s when its run ends\n", shortID(t.Moving))
			}
			if len(t.RecentRuns) > 0 {
				app.Out.Printf("\n%s\n", app.Out.Bold("Runs"))
				for _, r := range t.RecentRuns {
					why := r.StopReason
					if r.Error != "" {
						why = r.Error
					}
					app.Out.Printf("  %s  %s  %-9s %s\n", app.Out.Dim(shortID(r.ID)), app.Out.Dim(clock(r.StartedAt)), r.Status, why)
				}
			}
			if len(t.Messages) > 0 {
				app.Out.Printf("\n%s\n", app.Out.Bold("Messages"))
				for _, m := range t.Messages {
					run := "no run"
					if m.RunID != "" {
						run = "run " + shortID(m.RunID)
					}
					line := fmt.Sprintf("%s, %s (%s): %s, %s", m.From, m.Via, sourceName(m.Source), messageStatus(m.Status), run)
					app.Out.Printf("  %s  %s\n", app.Out.Dim(clock(m.SentAt)), line)
					app.Out.Printf("    %s\n", summary(m.Body))
					if m.Error != "" {
						app.Out.Printf("    %s\n", app.Out.Dim("error: "+m.Error))
					}
				}
			}
			if t.LatestOutput != "" {
				app.Out.Printf("\n%s\n%s\n", app.Out.Bold("Latest output"), strings.TrimSpace(t.LatestOutput))
			}
			return nil
		},
	}
}

func tasksSayCmd(app *App) *cobra.Command {
	var noWait bool
	cmd := &cobra.Command{
		Use:   "say <id> <message...>",
		Short: "Steer a task: message its agent directly",
		Long:  "Message a task's agent directly. It reaches the agent at once, steering the work in progress if there is any; then follow the agent until that work ends. Bree hears that you steered it. A message of \"-\" is read from stdin.",
		Args:  usageArgs(cobra.MinimumNArgs(2)),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := app.orgClient(cmd.Context())
			if err != nil {
				return err
			}
			text, err := app.messageText(args[1:])
			if err != nil {
				return err
			}
			after, _, err := c.Stream(cmd.Context(), "/tasks/"+args[0]+"/events", 0, 0, func(api.Event) bool { return false })
			if err != nil {
				return api.CLIError(err)
			}
			return app.say(cmd.Context(), c, "/tasks/"+args[0], after, text, noWait)
		},
	}
	cmd.Flags().BoolVar(&noWait, "no-wait", false, "don't wait for the task agent's work to end")
	return cmd
}

func tasksWatchCmd(app *App) *cobra.Command {
	var after int64
	var untilIdle bool
	cmd := &cobra.Command{
		Use:   "watch <id>",
		Short: "Follow a task's agent as it works",
		Long: `Follow a task's agent as it works, until you stop it. With --until-idle, follow
its work in progress from now and return when it ends, failing if it failed;
return at once if the agent has nothing to do.`,
		Args: usageArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := app.orgClient(cmd.Context())
			if err != nil {
				return err
			}
			path := "/tasks/" + args[0] + "/events"
			var t task
			if err := c.Get(cmd.Context(), "/tasks/"+args[0], &t); err != nil {
				return api.CLIError(err)
			}
			app.awaitWorkspace(cmd.Context(), c, t)
			if !untilIdle {
				return app.follow(cmd.Context(), c, path, after, "")
			}
			if (t.CurrentRun == nil || t.CurrentRun.Status != "running") && t.PendingMessages == 0 {
				if app.Out.JSON {
					app.Out.Event("idle", map[string]any{"task_id": t.ID})
				} else {
					app.Out.Printf("%s is idle.\n", t.Title)
				}
				return nil
			}
			if !cmd.Flags().Changed("after") {
				after = t.LastSeq
			}
			return app.followUntilIdle(cmd.Context(), c, path, after)
		},
	}
	cmd.Flags().Int64Var(&after, "after", 0, "start after this event (0 replays everything)")
	cmd.Flags().BoolVar(&untilIdle, "until-idle", false, "return when the work in progress ends")
	return cmd
}

// awaitWorkspace shows what a working task waits for before its agent
// works: its build, then its workspace being set up.
func (a *App) awaitWorkspace(ctx context.Context, c *api.Client, t task) {
	if t.Status != "working" {
		return
	}
	building := t.Build != nil && (t.Build.Status == "building" || t.Build.Status == "warming")
	if building {
		a.followTaskBuild(ctx, c, *t.Build)
	}
	if building || t.Sandbox == "pending" {
		a.status("setting up the workspace…")
	}
}

func sourceName(source string) string {
	switch source {
	case "front_agent":
		return "by the front agent"
	case "core":
		return "from the core"
	}
	return "in person"
}

func tasksCancelCmd(app *App) *cobra.Command {
	return &cobra.Command{
		Use:   "cancel <id>",
		Short: "Cancel a task: stop its work and close it",
		Args:  usageArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := app.orgClient(cmd.Context())
			if err != nil {
				return err
			}
			var t task
			if err := c.Post(cmd.Context(), "/tasks/"+args[0]+"/cancel", nil, &t); err != nil {
				return api.CLIError(err)
			}
			if app.Out.JSON {
				app.Out.Object("task", t, map[string]any{"result": "cancelled", "dry_run": false})
				return nil
			}
			app.Out.Printf("Cancelled %s.\n", t.Title)
			return nil
		},
	}
}

func tasksStartCmd(app *App) *cobra.Command {
	var title, base, environment string
	var pr int
	var fresh, noWait bool
	cmd := &cobra.Command{
		Use:   "start <repository> <instructions...>",
		Short: "Start a task in a repository and follow it until its work ends",
		Long: `Start a task in one of the organization's repositories (owner/name), from its
default branch, --base <branch>, or --pr <number>'s branch. The task agent sees
only the instructions, so make them complete. Instructions of "-" are read from
stdin.

When tasks you can see already work on that branch, nothing starts: they're
listed so you can continue one with "bree tasks say", or start anyway with --new.`,
		Args: usageArgs(cobra.MinimumNArgs(2)),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := app.orgClient(cmd.Context())
			if err != nil {
				return err
			}
			text, err := app.messageText(args[1:])
			if err != nil {
				return err
			}
			if title == "" {
				title = defaultTitle(text)
			}
			body := map[string]any{"repository": args[0], "title": title, "instructions": text, "new": fresh}
			if base != "" {
				body["base"] = base
			}
			if pr > 0 {
				body["pull_request"] = pr
			}
			if environment != "" {
				body["environment"] = environment
			}
			var t task
			if err := c.Post(cmd.Context(), "/tasks", body, &t); err != nil {
				return app.existing(err)
			}
			if app.Out.JSON {
				app.Out.Event("started", map[string]any{"task": t})
			} else {
				app.Out.Printf("Started %s %s\n", app.Out.Bold(t.Title), app.Out.Dim(t.ID))
			}
			if noWait {
				return nil
			}
			var status task
			if err := c.Get(cmd.Context(), "/tasks/"+t.ID, &status); err != nil {
				return api.CLIError(err)
			}
			app.awaitWorkspace(cmd.Context(), c, status)
			return app.follow(cmd.Context(), c, "/tasks/"+t.ID+"/events", 0, t.MessageID)
		},
	}
	cmd.Flags().StringVar(&title, "title", "", "a short title (default: the start of the instructions)")
	cmd.Flags().StringVar(&base, "base", "", "the branch to start from (default: the default branch)")
	cmd.Flags().IntVar(&pr, "pr", 0, "a pull request whose branch to work on")
	cmd.Flags().StringVar(&environment, "environment", "", "the environment, when the repository defines several")
	cmd.Flags().BoolVar(&fresh, "new", false, "start a new task even though tasks already work on the branch")
	cmd.Flags().BoolVar(&noWait, "no-wait", false, "don't wait for the task agent's work to end")
	return cmd
}

// existing reports the tasks already on a branch, when that's why nothing started.
func (a *App) existing(err error) error {
	var e *api.Error
	if !errors.As(err, &e) || e.Code != "existing" {
		return api.CLIError(err)
	}
	var r struct {
		Existing []taskSummary `json:"existing"`
	}
	json.Unmarshal(e.Body, &r)
	if a.Out.JSON {
		a.Out.Object("existing", r.Existing, map[string]any{"result": "not_started"})
	} else {
		a.printTasks(r.Existing)
	}
	return clierr.New(clierr.ExitPending, "existing", "%s", e.Message)
}

func tasksListCmd(app *App) *cobra.Command {
	var repo, branch, status string
	var pr int
	var open bool
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List the tasks you can see, newest activity first",
		Args:  usageArgs(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := app.orgClient(cmd.Context())
			if err != nil {
				return err
			}
			q := url.Values{}
			for k, v := range map[string]string{"repository": repo, "branch": branch, "status": status} {
				if v != "" {
					q.Set(k, v)
				}
			}
			if pr > 0 {
				q.Set("pull_request", strconv.Itoa(pr))
			}
			if open {
				q.Set("open", "true")
			}
			path := "/tasks"
			if len(q) > 0 {
				path += "?" + q.Encode()
			}
			var r struct {
				Tasks []taskSummary `json:"tasks"`
			}
			if err := c.Get(cmd.Context(), path, &r); err != nil {
				return api.CLIError(err)
			}
			if app.Out.JSON {
				app.Out.Object("tasks", r.Tasks, nil)
				return nil
			}
			if len(r.Tasks) == 0 {
				app.Out.Printf("No tasks.\n")
				return nil
			}
			app.printTasks(r.Tasks)
			return nil
		},
	}
	cmd.Flags().StringVar(&repo, "repo", "", "only tasks in this repository (owner/name)")
	cmd.Flags().StringVar(&branch, "branch", "", "only tasks working on this branch")
	cmd.Flags().IntVar(&pr, "pr", 0, "only tasks on this pull request")
	cmd.Flags().StringVar(&status, "status", "", "only tasks with this status")
	cmd.Flags().BoolVar(&open, "open", false, "leave out cancelled and expired tasks")
	return cmd
}

func (a *App) printTasks(tasks []taskSummary) {
	for _, t := range tasks {
		where := t.Repository
		if t.PullRequest != nil {
			where += " #" + strconv.Itoa(t.PullRequest.Number)
		} else if t.Branch != "" {
			where += " " + t.Branch
		}
		a.Out.Printf("%s  %s  %s  %s\n", a.Out.Dim(t.TaskID), t.Status, a.Out.Bold(t.Title), where)
		if t.RequestedBy != "" {
			a.Out.Printf("    %s\n", a.Out.Dim("by "+t.RequestedBy+", last active "+t.LastActivityAt))
		}
	}
}

func tasksStopCmd(app *App) *cobra.Command {
	return &cobra.Command{
		Use:   "stop <id>",
		Short: "Stop a task's work in progress; the task stays open for more messages",
		Args:  usageArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := app.orgClient(cmd.Context())
			if err != nil {
				return err
			}
			var t task
			if err := c.Post(cmd.Context(), "/tasks/"+args[0]+"/stop", nil, &t); err != nil {
				return api.CLIError(err)
			}
			if app.Out.JSON {
				app.Out.Object("task", t, map[string]any{"result": "stopped", "dry_run": false})
				return nil
			}
			app.Out.Printf("Stopped %s.\n", t.Title)
			return nil
		},
	}
}

// defaultTitle is the start of the instructions' first line.
func defaultTitle(text string) string {
	first, _, _ := strings.Cut(strings.TrimSpace(text), "\n")
	if r := []rune(first); len(r) > 60 {
		return string(r[:60]) + "…"
	}
	return first
}

func (a *App) readAll() (string, error) {
	in := a.Stdin
	if in == nil {
		in = os.Stdin
	}
	b, err := io.ReadAll(io.LimitReader(in, 1<<20))
	if err != nil {
		return "", err
	}
	text := strings.TrimSpace(string(b))
	if text == "" {
		return "", clierr.Usage("nothing was given on stdin")
	}
	return text, nil
}

// shortID is enough of a UUIDv7 to tell ids apart: their first digits are a timestamp.
func shortID(id string) string {
	if len(id) > 8 {
		return id[len(id)-8:]
	}
	return id
}

// messageStatus says where a message stands, in words.
func messageStatus(status string) string {
	switch status {
	case "inserted":
		return "taken in"
	case "sent":
		return "sent, not taken in yet"
	}
	return status
}

// clock is a timestamp to the second, in local time.
func clock(ts string) string {
	t, err := time.Parse(time.RFC3339Nano, ts)
	if err != nil {
		return ts
	}
	return t.Local().Format("2006-01-02 15:04:05")
}
