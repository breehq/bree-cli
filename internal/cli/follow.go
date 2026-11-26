package cli

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/benjaminwood/bree-cli/internal/api"
	"github.com/benjaminwood/bree-cli/internal/clierr"
)

// follow streams an agent's events from after. With a turn, it returns when
// that turn ends, failing if the turn failed; without one, it runs until
// interrupted.
func (a *App) follow(ctx context.Context, c *api.Client, path string, after int64, turn string) error {
	var failed string
	misses := 0
	for {
		last, stopped, err := c.Stream(ctx, path, after, 25, func(e api.Event) bool {
			if turn == "" || e.TurnID == turn {
				a.render(e)
			}
			if turn != "" && e.TurnID == turn && (e.Type == "turn_completed" || e.Type == "turn_failed") {
				if e.Type == "turn_failed" {
					failed = field(e.Event, "error")
				}
				return true
			}
			return false
		})
		switch {
		case stopped && failed != "":
			return clierr.New(clierr.ExitFailed, "turn_failed", "the turn failed: %s", failed)
		case stopped:
			return nil
		case ctx.Err() != nil:
			return clierr.New(clierr.ExitInterrupted, "cancelled", "stopped following")
		case err != nil:
			var ce *clierr.Error
			if errors.As(api.CLIError(err), &ce) && ce.Exit != clierr.ExitRetryable {
				return ce
			}
			if misses++; misses > 5 {
				return api.CLIError(err)
			}
			a.Out.Note("%s", a.Out.Dim("connection dropped; reconnecting…"))
			time.Sleep(time.Second)
		default:
			misses = 0
			if a.Out.JSON {
				a.Out.Event("heartbeat", map[string]any{"cursor": last})
			}
		}
		after = last
	}
}

// render prints an event: as NDJSON for programs, as a readable transcript for people.
func (a *App) render(e api.Event) {
	if a.Out.JSON {
		var data any
		json.Unmarshal(e.Event, &data)
		a.Out.Event("agent_event", map[string]any{"seq": e.Seq, "type": e.Type, "turn_id": e.TurnID, "at": e.At, "data": data})
		return
	}
	switch e.Type {
	case "turn_started":
		var s struct {
			Principal struct {
				DisplayName string `json:"display_name"`
			} `json:"principal"`
			Prompt []struct {
				Text string `json:"text"`
			} `json:"prompt"`
		}
		json.Unmarshal(e.Event, &s)
		text := ""
		if len(s.Prompt) > 0 {
			text = s.Prompt[0].Text
		}
		a.Out.Printf("%s\n", a.Out.Dim("── "+s.Principal.DisplayName+": "+summary(text)))
	case "acp_update":
		var u struct {
			ACP struct {
				Update struct {
					Kind    string `json:"sessionUpdate"`
					Title   string `json:"title"`
					Content struct {
						Text string `json:"text"`
					} `json:"content"`
				} `json:"update"`
			} `json:"acp"`
		}
		json.Unmarshal(e.Event, &u)
		switch u.ACP.Update.Kind {
		case "agent_message_chunk":
			a.Out.Printf("%s", u.ACP.Update.Content.Text)
		case "tool_call":
			a.Out.Printf("\n%s\n", a.Out.Dim("→ "+u.ACP.Update.Title))
		}
	case "turn_completed":
		a.Out.Printf("\n%s\n", a.Out.Dim("── done"))
	case "turn_failed":
		a.Out.Printf("\n%s\n", a.Out.Dim("── failed: "+field(e.Event, "error")))
	}
}

// summary is the message itself, without the core's "From X:" framing, on one line.
func summary(prompt string) string {
	lines := []string{}
	for _, l := range strings.Split(prompt, "\n") {
		if l = strings.TrimSpace(l); l != "" && !strings.HasPrefix(l, "From ") {
			lines = append(lines, l)
		}
	}
	s := strings.Join(lines, " ")
	if len(s) > 100 {
		s = s[:100] + "…"
	}
	return s
}

func field(raw json.RawMessage, key string) string {
	var m map[string]any
	json.Unmarshal(raw, &m)
	if s, ok := m[key].(string); ok {
		return s
	}
	return ""
}
