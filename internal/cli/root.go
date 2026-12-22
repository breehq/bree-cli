// Package cli is Bree's command tree.
package cli

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"runtime/debug"
	"strings"

	"github.com/breehq/bree-cli/internal/clierr"
	"github.com/breehq/bree-cli/internal/config"
	"github.com/breehq/bree-cli/internal/credentials"
	"github.com/breehq/bree-cli/internal/output"
	"github.com/spf13/cobra"
)

// Options lets tests swap the process's surroundings.
type Options struct {
	Stdin          io.Reader
	Stdout, Stderr io.Writer
	HTTP           *http.Client
}

// Execute runs the CLI and returns its exit code.
func Execute(args []string, opts Options) (code int) {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	app := &App{HTTP: opts.HTTP, Stdin: opts.Stdin}
	app.Out = output.New(opts.Stdout, opts.Stderr, false)

	defer func() {
		if r := recover(); r != nil {
			app.Out.Error(clierr.New(clierr.ExitInternal, "internal_error",
				"this is a bug in bree; please report it with the output of bree version: %v\n%s", r, debug.Stack()))
			code = clierr.ExitInternal
		}
	}()

	root := newRoot(app)
	root.SetArgs(args)
	root.SetOut(app.Out.Out)
	root.SetErr(app.Out.Err)

	err := root.ExecuteContext(ctx)
	if err == nil {
		return clierr.ExitOK
	}
	ce := clierr.From(err)
	if ce.Code == "failed" && strings.HasPrefix(err.Error(), "unknown command") {
		ce = clierr.Usage("%v", err)
	}
	if ctx.Err() != nil {
		ce = clierr.New(clierr.ExitInterrupted, "cancelled", "cancelled")
	}
	app.Out.Error(ce)
	return ce.Exit
}

func newRoot(app *App) *cobra.Command {
	root := &cobra.Command{
		Use:           "bree",
		Short:         "Bree, from your terminal",
		Long:          "Bree is your team's AI agent. This is its command-line interface: set up Bree, manage who's in your organization, and work with it.",
		SilenceUsage:  true,
		SilenceErrors: true,
		PersistentPreRunE: func(cmd *cobra.Command, _ []string) error {
			if app.JSON {
				app.Out.JSON = true
			}
			cfg, err := config.Load()
			if err != nil {
				return err
			}
			app.Cfg = cfg
			app.Creds = &credentials.Store{
				FileOnly: cfg.CredentialStore == "file",
				Warn:     func(m string) { app.Out.Note("Warning: %s", m) },
			}
			return nil
		},
	}
	root.SetFlagErrorFunc(func(_ *cobra.Command, err error) error { return clierr.Usage("%v", err) })
	root.PersistentFlags().StringVar(&app.ProfileFlag, "profile", "", "profile to use (see: bree profile list)")
	root.PersistentFlags().StringVar(&app.OrgFlag, "org", "", "organization to act in, by slug")
	root.PersistentFlags().BoolVar(&app.JSON, "json", false, "print JSON (the default when stdout isn't a terminal)")

	root.AddCommand(activityCmd(app), buildsCmd(app), authCmd(app), profileCmd(app), orgsCmd(app), membersCmd(app), invitesCmd(app),
		secretsCmd(app), networkCmd(app), mcpCmd(app), appsCmd(app), agentProfilesCmd(app), toolsCmd(app), approvalsCmd(app), extensionsCmd(app), eventsCmd(app), environmentsCmd(app), gitCmd(app), slackCmd(app), conversationsCmd(app), tasksCmd(app), versionCmd(app))
	root.SetHelpCommand(helpCmd(app, root))
	return root
}

// usageArgs makes cobra's argument errors usage errors.
func usageArgs(check cobra.PositionalArgs) cobra.PositionalArgs {
	return func(cmd *cobra.Command, args []string) error {
		if err := check(cmd, args); err != nil {
			return clierr.Usage("%v; see: %s --help", err, cmd.CommandPath())
		}
		return nil
	}
}

func plural(n int, one, many string) string {
	if n == 1 {
		return fmt.Sprintf("%d %s", n, one)
	}
	return fmt.Sprintf("%d %s", n, many)
}
