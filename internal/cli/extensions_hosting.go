package cli

import (
	"strings"

	"github.com/breehq/bree-cli/internal/api"
	"github.com/spf13/cobra"
)

type hostedWorker struct {
	Extension     string `json:"extension"`
	Version       string `json:"version"`
	VersionStatus string `json:"version_status"`
	Sandbox       string `json:"sandbox"`
	Status        string `json:"status"`
	Error         string `json:"error"`
	Suspended     bool   `json:"suspended"`
	LastActiveAt  string `json:"last_active_at"`
}

type waitingVersion struct {
	Extension string   `json:"extension"`
	VersionID string   `json:"version_id"`
	Version   string   `json:"version"`
	Asked     []string `json:"asked"`
	Error     string   `json:"error"`
}

type hosting struct {
	Repository      string           `json:"repository"`
	Environment     string           `json:"environment"`
	Status          string           `json:"status"`
	Error           string           `json:"error"`
	HeadCommit      string           `json:"head_commit"`
	DeployedBuildID string           `json:"deployed_build_id"`
	Workers         []hostedWorker   `json:"workers"`
	Waiting         []waitingVersion `json:"waiting"`
}

func extensionsHostingCmd(app *App) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "hosting",
		Short: "The extensions repository Bree builds and runs your extensions from",
		Long: `Your organization keeps its extensions in one repository. Bree builds it with
its environment (extensions by default, .bree/environments/extensions.yml),
and a merge to its default branch deploys: each extension that changed gets
a new version, running in a sandbox of its own.

A new extension, or a version asking for more than the live one was approved
for, waits for an owner (bree extensions approve). An upgrade asking for
nothing new goes live once its sandbox is ready, if a member pushed or merged
it.

With no subcommand, shows the repository, its last deploy and each version's
worker.`,
		Args: usageArgs(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := app.orgClient(cmd.Context())
			if err != nil {
				return err
			}
			var r struct {
				Hosting *hosting `json:"hosting"`
			}
			if err := c.Get(cmd.Context(), "/extension-hosting", &r); err != nil {
				return api.CLIError(err)
			}
			return printHosting(app, c.Org, r.Hosting)
		},
	}
	cmd.AddCommand(extensionsHostingSetCmd(app), extensionsHostingOffCmd(app))
	return cmd
}

func printHosting(app *App, org string, h *hosting) error {
	if app.Out.JSON {
		app.Out.Object("hosting", h, map[string]any{"org": org})
		return nil
	}
	if h == nil {
		app.Out.Printf("%s has no extensions repository. An owner sets one: bree extensions hosting set <repository>\n", org)
		return nil
	}
	app.Out.Printf("Repository:  %s (environment %s)\n", h.Repository, h.Environment)
	app.Out.Printf("Deploy:      %s\n", h.Status)
	if h.HeadCommit != "" {
		app.Out.Printf("Head:        %s\n", h.HeadCommit)
	}
	if h.Error != "" {
		app.Out.Printf("Error:       %s\n", h.Error)
	}
	if len(h.Workers) > 0 {
		app.Out.Printf("\n")
		printWorkers(app, h.Workers)
	}
	if len(h.Waiting) > 0 {
		app.Out.Printf("\nWaiting for an owner's approval:\n")
		for _, w := range h.Waiting {
			app.Out.Printf("  %s %s (%s)\n", w.Extension, shortDigest(w.Version), w.VersionID)
			if w.Error != "" {
				app.Out.Printf("    ! Nobody was asked: %s\n", w.Error)
			} else if len(w.Asked) > 0 {
				app.Out.Printf("    Asked in Slack: %s\n", strings.Join(w.Asked, ", "))
			}
		}
		app.Out.Printf("An owner decides with: bree extensions approve <version-id> (or decline)\n")
	}
	return nil
}

func printWorkers(app *App, workers []hostedWorker) {
	rows := make([][]string, 0, len(workers))
	for _, w := range workers {
		status := w.Status
		if w.Suspended {
			status += " (suspended)"
		}
		if w.Error != "" {
			status += ": " + w.Error
		}
		rows = append(rows, []string{w.Extension, w.VersionStatus, shortDigest(w.Version), status})
	}
	app.Out.Table([]string{"extension", "version", "digest", "worker"}, rows)
}

func extensionsHostingSetCmd(app *App) *cobra.Command {
	var environment string
	cmd := &cobra.Command{
		Use:   "set <repository>",
		Short: "Name the repository Bree deploys extensions from (owners only)",
		Long: `Name the organization's extensions repository, a connected repository such as
acme/bree-extensions, and the environment that builds it. Its default
branch's head deploys now; with nobody recorded as having merged it, every
version waits for an owner's approval.

Needs the setup scope: bree auth login --setup`,
		Args: usageArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := app.orgClient(cmd.Context())
			if err != nil {
				return err
			}
			var r struct {
				Hosting *hosting `json:"hosting"`
			}
			body := map[string]any{"repository": args[0], "environment": environment}
			if err := c.Put(cmd.Context(), "/extension-hosting", body, &r); err != nil {
				return api.CLIError(err)
			}
			return printHosting(app, c.Org, r.Hosting)
		},
	}
	cmd.Flags().StringVar(&environment, "environment", "extensions", "the environment that builds the repository")
	return cmd
}

func extensionsHostingOffCmd(app *App) *cobra.Command {
	return &cobra.Command{
		Use:   "off",
		Short: "Stop deploying from the extensions repository (owners only)",
		Long: `Stop deploying from the extensions repository. Versions already live keep
running; pause or replace them separately.

Needs the setup scope: bree auth login --setup`,
		Args: usageArgs(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := app.orgClient(cmd.Context())
			if err != nil {
				return err
			}
			if err := c.Delete(cmd.Context(), "/extension-hosting", nil); err != nil {
				return api.CLIError(err)
			}
			if app.Out.JSON {
				app.Out.Object("hosting", nil, map[string]any{"org": c.Org, "result": "off", "dry_run": false})
				return nil
			}
			app.Out.Printf("%s no longer deploys extensions from a repository.\n", c.Org)
			return nil
		},
	}
}
