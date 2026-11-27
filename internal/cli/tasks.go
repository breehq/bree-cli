package cli

import (
	"encoding/json"
	"errors"
	"io"
	"net/url"
	"os"
	"strconv"
	"strings"

	"github.com/benjaminwood/bree-cli/internal/api"
	"github.com/benjaminwood/bree-cli/internal/clierr"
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
	// MessageID is a new task's first message: its instructions.
	MessageID string `json:"message_id"`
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
can watch a task and steer it while it works.`,
	}
	cmd.AddCommand(tasksStartCmd(app), tasksListCmd(app), tasksShowCmd(app), tasksSayCmd(app),
		tasksWatchCmd(app), tasksStopCmd(app), tasksCancelCmd(app))
	return cmd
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
			if t.LatestOutput != "" {
				app.Out.Printf("\n%s\n", strings.TrimSpace(t.LatestOutput))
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
	cmd := &cobra.Command{
		Use:   "watch <id>",
		Short: "Follow a task's agent as it works, until you stop it",
		Args:  usageArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := app.orgClient(cmd.Context())
			if err != nil {
				return err
			}
			return app.follow(cmd.Context(), c, "/tasks/"+args[0]+"/events", after, "")
		},
	}
	cmd.Flags().Int64Var(&after, "after", 0, "start after this event (0 replays everything)")
	return cmd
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
	cmd.Flags().BoolVar(&open, "open", false, "leave out cancelled tasks")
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
