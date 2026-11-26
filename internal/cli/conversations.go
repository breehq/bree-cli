package cli

import (
	"context"
	"strings"

	"github.com/benjaminwood/bree-cli/internal/api"
	"github.com/benjaminwood/bree-cli/internal/clierr"
	"github.com/spf13/cobra"
)

type conversation struct {
	ID         string `json:"id"`
	Title      string `json:"title"`
	CreatedAt  string `json:"created_at"`
	FrontAgent *struct {
		Status  string `json:"status"`
		Error   string `json:"error"`
		LastSeq int64  `json:"last_seq"`
	} `json:"front_agent"`
	Tasks []task `json:"tasks"`
}

type sent struct {
	Message struct {
		ID string `json:"id"`
	} `json:"message"`
	Turn struct {
		ID string `json:"id"`
	} `json:"turn"`
}

func conversationsCmd(app *App) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "conversations",
		Aliases: []string{"convo", "c"},
		Short:   "Talk with Bree",
		Long: `A conversation is you (and anyone else in your organization) talking with Bree.
She answers, and hands bigger work to tasks that run in their own workspaces;
she tells you when they're done.`,
	}
	cmd.AddCommand(convNewCmd(app), convListCmd(app), convShowCmd(app), convSayCmd(app), convWatchCmd(app))
	return cmd
}

func convNewCmd(app *App) *cobra.Command {
	var title, message string
	var noWait bool
	cmd := &cobra.Command{
		Use:   "new",
		Short: "Start a conversation, optionally with a first message",
		Example: `  bree conversations new --message "what can you do?"
  bree conversations new --title "Release prep"`,
		Args: usageArgs(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := app.orgClient(cmd.Context())
			if err != nil {
				return err
			}
			var conv conversation
			body := map[string]any{}
			if title != "" {
				body["title"] = title
			}
			if err := c.Post(cmd.Context(), "/conversations", body, &conv); err != nil {
				return api.CLIError(err)
			}
			if message == "" {
				if app.Out.JSON {
					app.Out.Object("conversation", conv, map[string]any{"result": "created", "dry_run": false})
				} else {
					app.Out.Printf("Started conversation %s.\nSay something: bree conversations say %s \"hello\"\n", conv.ID, conv.ID)
				}
				return nil
			}
			if app.Out.JSON {
				app.Out.Event("conversation", map[string]any{"conversation": conv})
			} else {
				app.Out.Note("%s", app.Out.Dim("Conversation "+conv.ID))
			}
			return app.say(cmd.Context(), c, "/conversations/"+conv.ID, 0, message, noWait)
		},
	}
	cmd.Flags().StringVar(&title, "title", "", "a title")
	cmd.Flags().StringVarP(&message, "message", "m", "", "a first message for Bree")
	cmd.Flags().BoolVar(&noWait, "no-wait", false, "don't wait for Bree's reply")
	return cmd
}

func convListCmd(app *App) *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "List the organization's conversations",
		Args:  usageArgs(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := app.orgClient(cmd.Context())
			if err != nil {
				return err
			}
			var r struct {
				Conversations []conversation `json:"conversations"`
			}
			if err := c.Get(cmd.Context(), "/conversations", &r); err != nil {
				return api.CLIError(err)
			}
			if app.Out.JSON {
				app.Out.Object("conversations", r.Conversations, map[string]any{"org": c.Org, "next_cursor": nil})
				return nil
			}
			if len(r.Conversations) == 0 {
				app.Out.Println("No conversations yet. Start one: bree conversations new --message \"hello\"")
				return nil
			}
			rows := make([][]string, len(r.Conversations))
			for i, cv := range r.Conversations {
				rows[i] = []string{cv.ID, orDash(cv.Title), day(cv.CreatedAt)}
			}
			app.Out.Table([]string{"id", "title", "started"}, rows)
			return nil
		},
	}
}

func convShowCmd(app *App) *cobra.Command {
	return &cobra.Command{
		Use:   "show <id>",
		Short: "Show a conversation and its tasks",
		Args:  usageArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := app.orgClient(cmd.Context())
			if err != nil {
				return err
			}
			var conv conversation
			if err := c.Get(cmd.Context(), "/conversations/"+args[0], &conv); err != nil {
				return api.CLIError(err)
			}
			if app.Out.JSON {
				app.Out.Object("conversation", conv, nil)
				return nil
			}
			app.Out.Printf("%s %s\n", app.Out.Bold(orDash(conv.Title)), app.Out.Dim(conv.ID))
			if conv.FrontAgent != nil {
				status := conv.FrontAgent.Status
				if conv.FrontAgent.Error != "" {
					status += ": " + conv.FrontAgent.Error
				}
				app.Out.Printf("Bree       %s\n", status)
			}
			if len(conv.Tasks) == 0 {
				app.Out.Println("Tasks      none")
				return nil
			}
			app.Out.Println()
			rows := make([][]string, len(conv.Tasks))
			for i, t := range conv.Tasks {
				rows[i] = []string{t.ID, t.Title, t.Status}
			}
			app.Out.Table([]string{"task", "title", "status"}, rows)
			return nil
		},
	}
}

func convSayCmd(app *App) *cobra.Command {
	var noWait bool
	cmd := &cobra.Command{
		Use:   "say <id> <message...>",
		Short: "Send Bree a message and wait for her reply",
		Long:  "Send Bree a message in a conversation, then print her reply as it arrives. A message of \"-\" is read from stdin.",
		Example: `  bree conversations say 01a2… "can you bump our dependencies?"
  git diff | bree conversations say 01a2… -`,
		Args: usageArgs(cobra.MinimumNArgs(2)),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := app.orgClient(cmd.Context())
			if err != nil {
				return err
			}
			var conv conversation
			if err := c.Get(cmd.Context(), "/conversations/"+args[0], &conv); err != nil {
				return api.CLIError(err)
			}
			text, err := app.messageText(args[1:])
			if err != nil {
				return err
			}
			var after int64
			if conv.FrontAgent != nil {
				after = conv.FrontAgent.LastSeq
			}
			return app.say(cmd.Context(), c, "/conversations/"+args[0], after, text, noWait)
		},
	}
	cmd.Flags().BoolVar(&noWait, "no-wait", false, "don't wait for Bree's reply")
	return cmd
}

func convWatchCmd(app *App) *cobra.Command {
	var after int64
	cmd := &cobra.Command{
		Use:   "watch <id>",
		Short: "Follow a conversation as it happens, until you stop it",
		Args:  usageArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := app.orgClient(cmd.Context())
			if err != nil {
				return err
			}
			return app.follow(cmd.Context(), c, "/conversations/"+args[0]+"/events", after, "")
		},
	}
	cmd.Flags().Int64Var(&after, "after", 0, "start after this event (0 replays everything)")
	return cmd
}

// say posts a message to base (a conversation or a task) and, unless told not
// to, follows the agent's events from after until the message's turn ends.
func (a *App) say(ctx context.Context, c *api.Client, base string, after int64, text string, noWait bool) error {
	var r sent
	if err := c.Post(ctx, base+"/messages", map[string]string{"body": text}, &r); err != nil {
		return api.CLIError(err)
	}
	if noWait {
		if a.Out.JSON {
			a.Out.Object("turn", map[string]string{"id": r.Turn.ID, "message_id": r.Message.ID}, map[string]any{"result": "queued"})
		} else {
			a.Out.Printf("Sent. Follow it with: bree %s watch %s\n", strings.Split(strings.TrimPrefix(base, "/"), "/")[0], strings.Split(base, "/")[2])
		}
		return nil
	}
	if a.Out.JSON {
		a.Out.Event("sent", map[string]any{"turn_id": r.Turn.ID, "message_id": r.Message.ID})
	}
	return a.follow(ctx, c, base+"/events", after, r.Turn.ID)
}

func (a *App) messageText(args []string) (string, error) {
	if len(args) == 1 && args[0] == "-" {
		return a.readAll()
	}
	text := strings.TrimSpace(strings.Join(args, " "))
	if text == "" {
		return "", clierr.Usage("the message is empty")
	}
	return text, nil
}

func orDash(s string) string {
	if s == "" {
		return "—"
	}
	return s
}
