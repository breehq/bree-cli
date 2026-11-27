package cli

import (
	"io"
	"os"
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
	Turns        int    `json:"turns"`
	LatestOutput string `json:"latest_output"`
}

func tasksCmd(app *App) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "tasks",
		Short: "Watch and steer the work Bree hands off",
		Long: `When work is bigger than a reply, Bree starts a task: a task agent working in
its own workspace. Anyone in the organization can watch it and steer it
directly; Bree hears about it either way.`,
	}
	cmd.AddCommand(tasksShowCmd(app), tasksSayCmd(app), tasksWatchCmd(app), tasksCancelCmd(app))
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
			app.Out.Printf("Status     %s (%s)\n", t.Status, plural(t.Turns, "turn", "turns"))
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
		Long:  "Message a task's agent directly, then follow its turn. Bree hears that you steered it. A message of \"-\" is read from stdin.",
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
	cmd.Flags().BoolVar(&noWait, "no-wait", false, "don't wait for the task agent's turn")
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
		Short: "Cancel a task: stop its running turn and drop anything queued",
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
