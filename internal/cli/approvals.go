package cli

import (
	"net/url"
	"strings"

	"github.com/breehq/bree-cli/internal/api"
	"github.com/spf13/cobra"
)

type approvalView struct {
	ID       string         `json:"id"`
	Kind     string         `json:"kind"`
	Status   string         `json:"status"`
	Title    string         `json:"title"`
	Summary  string         `json:"summary"`
	Details  map[string]any `json:"details"`
	Withheld bool           `json:"withheld,omitempty"`
	Context  struct {
		AgentKind  string `json:"agent_kind,omitempty"`
		Repository string `json:"repository,omitempty"`
		Task       *struct {
			ID    string `json:"id"`
			Title string `json:"title"`
		} `json:"task,omitempty"`
		Recent  []string `json:"recent,omitempty"`
		Surface string   `json:"surface,omitempty"`
	} `json:"context"`
	AgentID        *string  `json:"agent_id"`
	TaskID         *string  `json:"task_id"`
	ConversationID *string  `json:"conversation_id"`
	SubjectID      *string  `json:"subject_id"`
	For            *string  `json:"for"`
	Deciders       string   `json:"deciders"`
	MayDecide      bool     `json:"may_decide"`
	Options        []string `json:"options"`
	Decision       *string  `json:"decision"`
	DecidedBy      *string  `json:"decided_by"`
	DecidedAt      *string  `json:"decided_at"`
	ExpiresAt      *string  `json:"expires_at"`
	CreatedAt      string   `json:"created_at"`
}

func deciders(d string) string {
	switch d {
	case "person":
		return "the person the agent acts for"
	case "owners":
		return "an owner"
	case "person_or_owners":
		return "the person the agent acts for, or an owner"
	}
	return d
}

var approvalOptions = map[string]string{
	"approve":  "what's described above",
	"once":     "this call only",
	"session":  "calls like it for the rest of the agent's session",
	"task":     "for the task, while it's open",
	"baseline": "for every agent of its kind in its repository",
}

func approvalsCmd(app *App) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "approvals",
		Short: "What agents and extensions are waiting on someone to approve",
		Long: `One list for everything that waits on a person's decision:

  tool_call           a tool call a tool policy rule says to ask about
                      (bree tools policy)
  network_access      an agent's request for network access (bree network)
  extension_version   an extension version with permissions to approve
                      (bree extensions)
  profile_activation  a version of an agent profile an agent asked to activate
                      (bree profiles)

A tool call waits up to its rule's timeout, 10 minutes by default, and is
declined when nobody answers. Each approval names who may decide it: the
person the agent acts for, an owner, or either. Owners see every approval;
members see those for them or that they may decide. For a call in an app's
conversation (bree apps), an owner sees that it was asked and decided, with its
text withheld. Approving and declining need the write scope.`,
	}
	cmd.AddCommand(approvalsListCmd(app), approvalsShowCmd(app), approvalsApproveCmd(app), approvalsDeclineCmd(app))
	return cmd
}

func approvalsListCmd(app *App) *cobra.Command {
	var status, kind, task, conversation string
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List approvals, pending ones by default",
		Example: `  bree approvals list
  bree approvals list --status all --kind tool_call --task 0193...`,
		Args: usageArgs(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := app.orgClient(cmd.Context())
			if err != nil {
				return err
			}
			q := url.Values{"status": {status}}
			for key, v := range map[string]string{"kind": kind, "task": task, "conversation": conversation} {
				if v != "" {
					q.Set(key, v)
				}
			}
			var r struct {
				Approvals []approvalView `json:"approvals"`
			}
			if err := c.Get(cmd.Context(), "/approvals?"+q.Encode(), &r); err != nil {
				return api.CLIError(err)
			}
			if app.Out.JSON {
				app.Out.Object("approvals", r.Approvals, map[string]any{"org": c.Org, "next_cursor": nil})
				return nil
			}
			if len(r.Approvals) == 0 {
				app.Out.Printf("No approvals.\n")
				return nil
			}
			rows := make([][]string, len(r.Approvals))
			for i, a := range r.Approvals {
				who := ""
				if a.For != nil {
					who = *a.For
				}
				what := a.Title
				if a.Withheld {
					what = strings.TrimSpace(what + " (text withheld)")
				}
				rows[i] = []string{a.ID, a.Kind, a.Status, what, who, day(a.CreatedAt)}
			}
			app.Out.Table([]string{"id", "kind", "status", "what", "for", "asked"}, rows)
			return nil
		},
	}
	f := cmd.Flags()
	f.StringVar(&status, "status", "pending", "pending, approved, declined, expired, ended, superseded, merged_live, or all")
	f.StringVar(&kind, "kind", "", "only this kind: tool_call, network_access, extension_version or profile_activation")
	f.StringVar(&task, "task", "", "only approvals for this task")
	f.StringVar(&conversation, "conversation", "", "only approvals for this conversation")
	return cmd
}

func approvalsShowCmd(app *App) *cobra.Command {
	return &cobra.Command{
		Use:   "show <id>",
		Short: "Show an approval: what's asked, what the agent was doing, and who may decide",
		Args:  usageArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := app.orgClient(cmd.Context())
			if err != nil {
				return err
			}
			var r struct {
				Approval approvalView `json:"approval"`
			}
			if err := c.Get(cmd.Context(), "/approvals/"+url.PathEscape(args[0]), &r); err != nil {
				return api.CLIError(err)
			}
			if app.Out.JSON {
				app.Out.Object("approval", r.Approval, map[string]any{"org": c.Org})
				return nil
			}
			showApproval(app, r.Approval)
			return nil
		},
	}
}

func showApproval(app *App, a approvalView) {
	app.Out.Printf("%s\n", app.Out.Bold(a.Title))
	app.Out.Printf("Approval %s (%s), %s\n", a.ID, a.Kind, a.Status)
	if a.Summary != "" {
		app.Out.Printf("\n%s\n\n", strings.TrimRight(a.Summary, "\n"))
	}
	if a.Withheld {
		app.Out.Printf("Text withheld: this is from an app's conversation, so what was asked and what the agent was doing are shown only there.\n")
	}
	ctx := a.Context
	if a.For != nil {
		app.Out.Printf("For:      %s\n", *a.For)
	}
	if ctx.AgentKind != "" {
		app.Out.Printf("Agent:    %s\n", ctx.AgentKind)
	}
	if ctx.Repository != "" {
		app.Out.Printf("In:       %s\n", ctx.Repository)
	}
	if ctx.Task != nil {
		app.Out.Printf("Task:     %s (%s)\n", ctx.Task.Title, ctx.Task.ID)
	}
	if ctx.Surface != "" {
		app.Out.Printf("From:     %s\n", ctx.Surface)
	}
	if len(ctx.Recent) > 0 {
		app.Out.Printf("What the agent was doing:\n")
		for _, l := range ctx.Recent {
			app.Out.Printf("  %s\n", l)
		}
	}
	if a.Status != "pending" {
		if a.DecidedBy != nil {
			how := ""
			if a.Decision != nil {
				how = ", " + *a.Decision
			}
			app.Out.Printf("Decided by %s%s.\n", *a.DecidedBy, how)
		}
		return
	}
	app.Out.Printf("Decided by %s.\n", deciders(a.Deciders))
	if a.ExpiresAt != nil {
		app.Out.Printf("Open until %s.\n", *a.ExpiresAt)
	}
	if !a.MayDecide || len(a.Options) == 0 {
		app.Out.Printf("You can't decide this one.\n")
		return
	}
	app.Out.Printf("You may approve it:\n")
	for _, o := range a.Options {
		app.Out.Printf("  --option %-9s %s\n", o, approvalOptions[o])
	}
	app.Out.Printf("bree approvals approve %s takes the first; bree approvals decline %s declines.\n", a.ID, a.ID)
}

func decideApproval(cmd *cobra.Command, app *App, id, verb string, body map[string]any) error {
	c, err := app.orgClient(cmd.Context())
	if err != nil {
		return err
	}
	var r struct {
		Approval approvalView `json:"approval"`
	}
	if err := c.Post(cmd.Context(), "/approvals/"+url.PathEscape(id)+"/"+verb, body, &r); err != nil {
		return api.CLIError(err)
	}
	a := r.Approval
	if app.Out.JSON {
		app.Out.Object("approval", a, map[string]any{"org": c.Org, "result": a.Status, "dry_run": false})
		return nil
	}
	if a.Status == "approved" {
		how := ""
		if a.Decision != nil {
			how = " (" + approvalOptions[*a.Decision] + ")"
		}
		app.Out.Printf("Approved%s: %s\n", how, a.Title)
	} else {
		app.Out.Printf("Declined: %s\n", a.Title)
	}
	return nil
}

func approvalsApproveCmd(app *App) *cobra.Command {
	var option string
	cmd := &cobra.Command{
		Use:   "approve <id>",
		Short: "Approve a pending approval",
		Long: `Approves a pending approval. The options depend on its kind and on who you are;
bree approvals show lists yours. Without --option, the first one is used.

  once      this call only
  session   calls like it for the rest of the agent's session
  task      for the task, while it's open
  baseline  for every agent of its kind in its repository (owners only)

Needs the write scope.`,
		Example: `  bree approvals approve 0193...
  bree approvals approve 0193... --option session`,
		Args: usageArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			body := map[string]any{}
			if option != "" {
				body["option"] = option
			}
			return decideApproval(cmd, app, args[0], "approve", body)
		},
	}
	cmd.Flags().StringVar(&option, "option", "", "once, session, task or baseline")
	return cmd
}

func approvalsDeclineCmd(app *App) *cobra.Command {
	return &cobra.Command{
		Use:   "decline <id>",
		Short: "Decline a pending approval",
		Long:  "Declines a pending approval. The agent or extension that asked is told. Needs the write scope.",
		Args:  usageArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			return decideApproval(cmd, app, args[0], "decline", map[string]any{})
		},
	}
}
