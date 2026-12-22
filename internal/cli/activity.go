package cli

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/breehq/bree-cli/internal/api"
)

func activityCmd(app *App) *cobra.Command {
	return &cobra.Command{
		Use:   "activity",
		Short: "Follow what's happening in the organization, live (owners only)",
		Long: `Follow the organization's activity as it happens: Slack messages and replies,
agents' runs and tool calls, their sandboxes waking and freezing on Agent
Substrate, tasks, environment builds and the git gateway's decisions. It
prints a summary of what's running, then one line per event, until you stop
it. --json prints the stream as it comes: a snapshot, then events.

The same stream draws the activity page: <server>/activity?org=<organization>.`,
		Example: `  bree activity
  bree activity --json | jq 'select(.type == "event") | .event'`,
		Args: usageArgs(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := app.orgClient(cmd.Context())
			if err != nil {
				return err
			}
			for cmd.Context().Err() == nil {
				err := c.GetStream(cmd.Context(), "/activity?wait=600", func(raw json.RawMessage) bool {
					if app.Out.JSON {
						app.Out.Printf("%s\n", raw)
						return false
					}
					var line struct {
						Type     string          `json:"type"`
						Snapshot json.RawMessage `json:"snapshot"`
						Event    map[string]any  `json:"event"`
					}
					if json.Unmarshal(raw, &line) != nil {
						return false
					}
					switch line.Type {
					case "snapshot":
						app.Out.Printf("%s\n", snapshotLine(line.Snapshot))
					case "event":
						if s := eventLine(line.Event); s != "" {
							app.Out.Printf("%s\n", s)
						}
					}
					return false
				})
				if err != nil {
					return api.CLIError(err)
				}
			}
			return nil
		},
	}
}

func snapshotLine(raw json.RawMessage) string {
	var s struct {
		Organization struct{ Name string } `json:"organization"`
		Sandboxes    []struct {
			State string `json:"state"`
		} `json:"sandboxes"`
		Workers []any `json:"workers"`
	}
	_ = json.Unmarshal(raw, &s)
	running, frozen := 0, 0
	for _, a := range s.Sandboxes {
		switch a.State {
		case "running", "resuming":
			running++
		case "suspended":
			frozen++
		}
	}
	return fmt.Sprintf("Following %s: %d sandboxes awake, %d frozen, %d workers.", s.Organization.Name, running, frozen, len(s.Workers))
}

func eventLine(e map[string]any) string {
	str := func(k string) string { v, _ := e[k].(string); return v }
	num := func(k string) float64 { v, _ := e[k].(float64); return v }
	at := time.Now().Format("15:04:05")
	if t, err := time.Parse(time.RFC3339Nano, str("at")); err == nil {
		at = t.Local().Format("15:04:05")
	}
	who := str("sandbox")
	var text string
	switch str("kind") {
	case "slack.message":
		text = fmt.Sprintf("Slack: %s wrote %q", str("from"), clip(str("text"), 80))
	case "slack.reply":
		text = "Slack: Bree replied"
	case "app.message":
		text = fmt.Sprintf("app %s: message from %s, text withheld", str("app"), str("from"))
	case "agent.setting_up":
		text = fmt.Sprintf("%s: creating its sandbox", who)
	case "agent.created":
		text = fmt.Sprintf("%s: sandbox ready", who)
	case "sandbox":
		state, prev := str("state"), str("previous")
		switch {
		case state == "running" && prev == "resuming":
			text = fmt.Sprintf("%s: awake in %s", who, dur(num("previous_ms")))
		case state == "suspended" && prev == "suspending":
			text = fmt.Sprintf("%s: frozen in %s", who, dur(num("previous_ms")))
		default:
			text = fmt.Sprintf("%s: %s", who, state)
		}
	case "run.started":
		text = fmt.Sprintf("%s: started working", who)
		if v := num("version"); v > 0 {
			text += fmt.Sprintf(" (%s version %.0f)", str("profile"), v)
		}
	case "run.ended":
		text = fmt.Sprintf("agent %s: run %s", clip(str("agent_id"), 8), str("status"))
	case "agent.tool":
		text = fmt.Sprintf("%s: %s", who, clip(str("title"), 90))
	case "agent.writing":
		text = fmt.Sprintf("%s: writing a reply", who)
	case "agent.waiting":
		text = fmt.Sprintf("%s: waiting (%s)", who, str("reason"))
	case "task.started":
		text = fmt.Sprintf("task started: %q in %s", str("title"), str("repository"))
	case "task.status":
		text = fmt.Sprintf("task %s: %s", clip(str("task_id"), 8), str("status"))
		if r := str("reason"); r != "" {
			text += " (" + strings.ReplaceAll(r, "_", " ") + ")"
		}
	case "build":
		if step := str("step"); step != "" {
			text = fmt.Sprintf("build %s: %s %s", str("environment"), step, str("status"))
		} else {
			text = fmt.Sprintf("build %s: %s", str("environment"), str("event"))
		}
	case "gateway.git":
		verdict := "allowed"
		if allowed, _ := e["allowed"].(bool); !allowed {
			verdict = "denied: " + str("reason")
		}
		text = fmt.Sprintf("git gateway: %s %s %s", strings.TrimPrefix(str("action"), "git."), str("repository"), verdict)
	default:
		return ""
	}
	return fmt.Sprintf("%s  %-6s %s", at, str("node"), text)
}

func dur(ms float64) string {
	if ms < 1000 {
		return fmt.Sprintf("%.0f ms", ms)
	}
	return fmt.Sprintf("%.2f s", ms/1000)
}

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n-1] + "…"
}
