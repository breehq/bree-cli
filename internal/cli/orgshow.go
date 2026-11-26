package cli

import (
	"context"
	"time"

	"github.com/benjaminwood/bree-cli/internal/api"
	"github.com/benjaminwood/bree-cli/internal/clierr"
	"github.com/spf13/cobra"
)

type orgStatus struct {
	Organization membership `json:"organization"`
	Runtime      struct {
		Status   string `json:"status"`
		Template string `json:"template"`
		Error    string `json:"error"`
	} `json:"runtime"`
	Models       []model       `json:"models"`
	Environments []environment `json:"environments"`
	Ready        bool          `json:"ready"`
}

func orgsShowCmd(app *App) *cobra.Command {
	var wait bool
	cmd := &cobra.Command{
		Use:   "show",
		Short: "Show whether the organization is ready for Bree to work",
		Long: `Show the organization: your role, its runtime (where its agents run) and its
model access. With --wait, waits until it's ready or its runtime fails.`,
		Args: usageArgs(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := app.orgClient(cmd.Context())
			if err != nil {
				return err
			}
			s, err := fetchOrg(cmd.Context(), c)
			for err == nil && wait && !s.Ready && s.Runtime.Status != "failed" && (len(s.Models) > 0 || s.Runtime.Template == "") {
				if app.Out.JSON {
					app.Out.Event("heartbeat", map[string]any{"waiting_for": "runtime", "status": s.Runtime.Status})
				} else {
					app.Out.Note("%s", app.Out.Dim("Runtime "+s.Runtime.Status+"…"))
				}
				select {
				case <-cmd.Context().Done():
					return clierr.New(clierr.ExitInterrupted, "cancelled", "stopped waiting")
				case <-time.After(3 * time.Second):
				}
				s, err = fetchOrg(cmd.Context(), c)
			}
			if err != nil {
				return api.CLIError(err)
			}
			if app.Out.JSON {
				app.Out.Object("organization", s, nil)
			} else {
				printOrg(app, s)
			}
			if wait && s.Runtime.Status == "failed" {
				return clierr.New(clierr.ExitFailed, "runtime_failed", "the runtime failed: %s", s.Runtime.Error)
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&wait, "wait", false, "wait until the organization is ready")
	return cmd
}

func fetchOrg(ctx context.Context, c *api.Client) (*orgStatus, error) {
	var s orgStatus
	return &s, c.Get(ctx, "/org", &s)
}

func printOrg(app *App, s *orgStatus) {
	o := s.Organization
	app.Out.Printf("%s (%s) · you're @%s, %s\n", app.Out.Bold(o.Name), o.Slug, o.Handle, o.Role)
	switch s.Runtime.Status {
	case "ready":
		app.Out.Println("Runtime    ready")
	case "failed":
		app.Out.Printf("Runtime    failed: %s\n", s.Runtime.Error)
	default:
		app.Out.Printf("Runtime    %s\n", s.Runtime.Status)
	}
	if len(s.Models) == 0 {
		app.Out.Println("Models     none")
	}
	for i, m := range s.Models {
		label := "Models"
		if i > 0 {
			label = ""
		}
		app.Out.Printf("%-10s %s (%s)\n", label, m.Provider, kindLabel(m.Kind))
	}
	if len(s.Environments) == 0 {
		app.Out.Println("Envs       none")
	}
	for i, e := range s.Environments {
		label := "Envs"
		if i > 0 {
			label = ""
		}
		app.Out.Printf("%-10s %s (%s)\n", label, e.Name, envStatus(e))
	}
	switch {
	case s.Ready:
		app.Out.Println("\nReady. Talk to Bree: bree conversations new --message \"hello\"")
	case len(s.Models) == 0 && o.Role == "owner":
		app.Out.Println("\nNext, give it model access: bree models set anthropic")
	case len(s.Models) == 0:
		app.Out.Println("\nIt has no model access yet; an owner can add it: bree models set anthropic")
	case s.Runtime.Status == "failed" && o.Role == "owner":
		app.Out.Println("\nRetry with: bree orgs retry")
	case s.Runtime.Status != "ready":
		app.Out.Println("\nIts runtime is being set up; wait for it with: bree orgs show --wait")
	}
}

func orgsRetryCmd(app *App) *cobra.Command {
	return &cobra.Command{
		Use:   "retry",
		Short: "Retry setting up the organization's runtime after it failed (owners only)",
		Args:  usageArgs(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := app.orgClient(cmd.Context())
			if err != nil {
				return err
			}
			var r map[string]any
			if err := c.Post(cmd.Context(), "/org/runtime/retry", nil, &r); err != nil {
				return api.CLIError(err)
			}
			if app.Out.JSON {
				app.Out.Object("runtime", r["runtime"], map[string]any{"result": "retrying", "dry_run": false})
				return nil
			}
			app.Out.Println("Retrying. Follow it with: bree orgs show --wait")
			return nil
		},
	}
}
