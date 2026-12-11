package cli

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strings"

	"github.com/breehq/bree-cli/internal/api"
	"github.com/breehq/bree-cli/internal/clierr"
	"github.com/spf13/cobra"
)

type eventType struct {
	Source    string   `json:"source"`
	Type      string   `json:"type"`
	Connector string   `json:"connector"`
	Actions   []string `json:"actions"`
	Count     int      `json:"count"`
	Last      string   `json:"last"`
}

type shapePath struct {
	Path string `json:"path"`
	Type string `json:"type"`
}

func eventsCmd(app *App) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "events",
		Short: "The events your organization receives, for writing extensions",
		Long: `Bree receives events from GitHub, Slack, Linear and connectors, and extensions
subscribe to them by source and type. Use types to see what arrives, and
samples to see real events of a type and the paths in them, before writing
an extension's subscriptions and handlers. You see only events from places
you can see.`,
	}
	cmd.AddCommand(eventsTypesCmd(app), eventsSamplesCmd(app))
	return cmd
}

func eventsTypesCmd(app *App) *cobra.Command {
	return &cobra.Command{
		Use:   "types",
		Short: "List the event types the organization receives, with their actions and counts",
		Args:  usageArgs(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := app.orgClient(cmd.Context())
			if err != nil {
				return err
			}
			var r struct {
				Types []eventType `json:"types"`
			}
			if err := c.Get(cmd.Context(), "/event-types", &r); err != nil {
				return api.CLIError(err)
			}
			if app.Out.JSON {
				app.Out.Object("types", r.Types, map[string]any{"org": c.Org, "next_cursor": nil})
				return nil
			}
			if len(r.Types) == 0 {
				app.Out.Printf("%s hasn't received any events yet.\n", c.Org)
				return nil
			}
			rows := make([][]string, len(r.Types))
			for i, t := range r.Types {
				rows[i] = []string{t.Source, t.Type, strings.Join(t.Actions, ", "), t.Connector, fmt.Sprint(t.Count), t.Last}
			}
			app.Out.Table([]string{"source", "type", "actions", "connector", "count", "last"}, rows)
			return nil
		},
	}
}

func eventsSamplesCmd(app *App) *cobra.Command {
	var action string
	var limit int
	cmd := &cobra.Command{
		Use:   "samples <source> <type>",
		Short: "Show recent events of a type, redacted, and the paths their payloads have",
		Long: `Show recent events of a source and type, redacted, and every path found in
their payloads with its JSON type. Write an extension's handlers against
these paths. Find sources and types with: bree events types`,
		Example: `  bree events samples github pull_request --action opened
  bree events samples slack message --limit 1`,
		Args: usageArgs(cobra.ExactArgs(2)),
		RunE: func(cmd *cobra.Command, args []string) error {
			if limit < 0 {
				return clierr.Usage("--limit must be positive")
			}
			c, err := app.orgClient(cmd.Context())
			if err != nil {
				return err
			}
			q := url.Values{"source": {args[0]}, "type": {args[1]}}
			if action != "" {
				q.Set("action", action)
			}
			if limit > 0 {
				q.Set("limit", fmt.Sprint(limit))
			}
			var r struct {
				Samples []json.RawMessage `json:"samples"`
				Shape   []shapePath       `json:"shape"`
			}
			if err := c.Get(cmd.Context(), "/event-samples?"+q.Encode(), &r); err != nil {
				return api.CLIError(err)
			}
			if app.Out.JSON {
				app.Out.Object("samples", r.Samples, map[string]any{"org": c.Org, "shape": r.Shape})
				return nil
			}
			if len(r.Samples) == 0 {
				app.Out.Printf("No %s %s events to show.\n", args[0], args[1])
			}
			for i, s := range r.Samples {
				app.Out.Printf("%s\n%s\n\n", app.Out.Dim(fmt.Sprintf("sample %d of %d", i+1, len(r.Samples))), pretty(s))
			}
			if len(r.Shape) > 0 {
				app.Out.Println("Paths:")
				rows := make([][]string, len(r.Shape))
				for i, p := range r.Shape {
					rows[i] = []string{p.Path, p.Type}
				}
				app.Out.Table([]string{"path", "type"}, rows)
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&action, "action", "", "only events with this action, such as opened")
	cmd.Flags().IntVar(&limit, "limit", 0, "how many samples (default: the core's)")
	return cmd
}
