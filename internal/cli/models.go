package cli

import (
	"io"
	"os"
	"strings"

	"github.com/benjaminwood/bree-cli/internal/api"
	"github.com/benjaminwood/bree-cli/internal/clierr"
	"github.com/benjaminwood/bree-cli/internal/redact"
	"github.com/spf13/cobra"
	"golang.org/x/term"
)

type model struct {
	Provider  string `json:"provider"`
	Kind      string `json:"kind"`
	UpdatedAt string `json:"updated_at"`
}

func modelsCmd(app *App) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "models",
		Short: "How your organization pays for models",
		Long: `Bree's agents use your organization's own model credentials. They're stored
encrypted in Bree and injected into model requests on the way out; agents never
see them, and no command shows them again.`,
	}
	cmd.AddCommand(&cobra.Command{
		Use:   "set <provider>",
		Short: "Set the organization's credential for a model provider (owners only)",
		Long: `Set the organization's credential for anthropic (an API key, or a Claude
token from "claude setup-token") or openai (an API key).

The credential is read from stdin, never from an argument: at a terminal you're
prompted with input hidden; otherwise pipe it in.

Needs the setup scope: bree auth login --setup`,
		Example: `  bree models set anthropic
  pbpaste | bree models set anthropic`,
		Args: usageArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := app.orgClient(cmd.Context())
			if err != nil {
				return err
			}
			credential, err := app.readSecret("Paste the " + args[0] + " credential (input hidden), then Enter: ")
			if err != nil {
				return err
			}
			var r struct {
				Model model `json:"model"`
			}
			if err := c.Do(cmd.Context(), "PUT", "/models/"+args[0], map[string]string{"credential": credential}, &r); err != nil {
				return api.CLIError(err)
			}
			if app.Out.JSON {
				app.Out.Object("model", r.Model, map[string]any{"org": c.Org, "result": "set", "dry_run": false})
				return nil
			}
			app.Out.Printf("Set %s for %s (%s).\n", r.Model.Provider, c.Org, kindLabel(r.Model.Kind))
			return nil
		},
	}, &cobra.Command{
		Use:   "list",
		Short: "List the organization's model credentials (never their values)",
		Args:  usageArgs(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := app.orgClient(cmd.Context())
			if err != nil {
				return err
			}
			var r struct {
				Models []model `json:"models"`
			}
			if err := c.Get(cmd.Context(), "/models", &r); err != nil {
				return api.CLIError(err)
			}
			if app.Out.JSON {
				app.Out.Object("models", r.Models, map[string]any{"org": c.Org, "next_cursor": nil})
				return nil
			}
			if len(r.Models) == 0 {
				app.Out.Printf("%s has no model credentials yet. An owner can add one: bree models set anthropic\n", c.Org)
				return nil
			}
			rows := make([][]string, len(r.Models))
			for i, m := range r.Models {
				rows[i] = []string{m.Provider, kindLabel(m.Kind), day(m.UpdatedAt)}
			}
			app.Out.Table([]string{"provider", "kind", "set"}, rows)
			return nil
		},
	}, &cobra.Command{
		Use:   "remove <provider>",
		Short: "Remove a model credential (owners only); agents that need it stop working",
		Args:  usageArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := app.orgClient(cmd.Context())
			if err != nil {
				return err
			}
			var r struct {
				Model model `json:"model"`
			}
			if err := c.Delete(cmd.Context(), "/models/"+args[0], &r); err != nil {
				return api.CLIError(err)
			}
			if app.Out.JSON {
				app.Out.Object("model", r.Model, map[string]any{"org": c.Org, "result": "deleted", "dry_run": false})
				return nil
			}
			app.Out.Printf("Removed %s from %s.\n", args[0], c.Org)
			return nil
		},
	})
	return cmd
}

func kindLabel(kind string) string {
	switch kind {
	case "anthropic_oauth_token":
		return "Claude token"
	case "anthropic_api_key", "openai_api_key":
		return "API key"
	}
	return kind
}

// readSecret reads a secret from stdin: hidden at a terminal, piped otherwise.
// Secrets never come from arguments, which end up in shell history.
func (a *App) readSecret(prompt string) (string, error) {
	in := a.Stdin
	if in == nil {
		in = os.Stdin
	}
	var value string
	if f, ok := in.(*os.File); ok && term.IsTerminal(int(f.Fd())) {
		a.Out.Note("%s", prompt)
		b, err := term.ReadPassword(int(f.Fd()))
		if err != nil {
			return "", err
		}
		value = string(b)
	} else {
		b, err := io.ReadAll(io.LimitReader(in, 64<<10))
		if err != nil {
			return "", err
		}
		value = string(b)
	}
	value = strings.TrimSpace(value)
	if value == "" {
		return "", clierr.Usage("nothing was given on stdin")
	}
	redact.Register(value)
	return value, nil
}
