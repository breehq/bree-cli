package cli

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/breehq/bree-cli/internal/api"
	"github.com/breehq/bree-cli/internal/clierr"
)

// follow streams an agent's events from after. With a message, it returns
// when the run that took the message in ends, failing if the message didn't
// reach the agent or the run failed; without one, it runs until interrupted.
func (a *App) follow(ctx context.Context, c *api.Client, path string, after int64, message string) error {
	if message == "" {
		return a.followUntil(ctx, c, path, after, nil, nil)
	}
	var run string
	undelivered := func() (bool, string) {
		if run != "" {
			return false, ""
		}
		return true, undeliveredReason(ctx, c, strings.TrimSuffix(path, "/events")+"/messages/"+message)
	}
	return a.followUntil(ctx, c, path, after, undelivered, func(e api.Event, en entry) (bool, string) {
		if run == "" && en.answers(message) {
			if en.Message.Error != nil {
				return true, en.Message.Error.Message
			}
			run = e.RunID
		}
		if run != "" && e.RunID == run {
			return runEnded(en)
		}
		return false, ""
	})
}

// followUntilIdle streams an agent's events from after until a run ends.
func (a *App) followUntilIdle(ctx context.Context, c *api.Client, path string, after int64) error {
	return a.followUntil(ctx, c, path, after, nil, func(_ api.Event, en entry) (bool, string) { return runEnded(en) })
}

// undeliveredReason says why the message at path won't reach the agent, or ""
// while it may. No event says so. A core too old to be asked reads as "".
func undeliveredReason(ctx context.Context, c *api.Client, path string) string {
	var r struct {
		Message struct {
			Status string `json:"status"`
			Error  string `json:"error"`
		} `json:"message"`
	}
	if err := c.Get(ctx, path, &r); err != nil {
		return ""
	}
	switch r.Message.Status {
	case "failed":
		if r.Message.Error == "" {
			return "the message didn't reach the agent"
		}
		return r.Message.Error
	case "cancelled":
		return "the message was cancelled before the agent took it in"
	}
	return ""
}

// runEnded reports whether this entry ends a run, and why it failed if it did.
func runEnded(en entry) (bool, string) {
	reason, ok := en.runEnd()
	if !ok {
		return false, ""
	}
	if reason == "error" {
		return true, "the agent stopped with an error"
	}
	return true, ""
}

// followUntil streams an agent's events from after, rendering each, until
// stop says so (with a failure, or "" for success). A nil stop runs until
// interrupted. When the stream goes quiet it asks undelivered, unless nil,
// whether a message is still to be taken in, and why it never will be if so.
func (a *App) followUntil(ctx context.Context, c *api.Client, path string, after int64, undelivered func() (bool, string), stop func(api.Event, entry) (bool, string)) error {
	var failed string
	misses, wait := 0, 25
	if undelivered != nil {
		wait = 5
	}
	for {
		last, stopped, err := c.Stream(ctx, path, after, wait, func(e api.Event) bool {
			a.render(e)
			if stop == nil {
				return false
			}
			done, why := stop(e, parse(e))
			failed = why
			return done
		})
		switch {
		case stopped && failed != "":
			return clierr.New(clierr.ExitFailed, "run_failed", "%s", failed)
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
			a.clearStatus()
			a.Out.Note("%s", a.Out.Dim("connection dropped; reconnecting…"))
			time.Sleep(time.Second)
		default:
			misses = 0
			if a.Out.JSON {
				a.Out.Event("heartbeat", map[string]any{"cursor": last})
			}
			if undelivered != nil {
				waiting, why := undelivered()
				if why != "" {
					a.clearStatus()
					return clierr.New(clierr.ExitFailed, "message_failed", "%s", why)
				}
				if !waiting {
					undelivered, wait = nil, 25
				}
			}
		}
		after = last
	}
}

// entry is a line of the runner's log: an ACP message on the wire, or the runner's own event (ADR 0020).
type entry struct {
	From    string `json:"from"`
	Message struct {
		ID     json.RawMessage `json:"id"`
		Method string          `json:"method"`
		Result json.RawMessage `json:"result"`
		Error  *struct {
			Message string `json:"message"`
		} `json:"error"`
		Params struct {
			Title  string `json:"title"`
			Prompt []struct {
				Text string `json:"text"`
			} `json:"prompt"`
			Update struct {
				Kind       string `json:"sessionUpdate"`
				Title      string `json:"title"`
				State      string `json:"state"`
				StopReason string `json:"stopReason"`
				Content    struct {
					Text string `json:"text"`
				} `json:"content"`
			} `json:"update"`
		} `json:"params"`
	} `json:"message"`
	Resumed bool `json:"resumed"`
}

func parse(e api.Event) entry {
	var en entry
	json.Unmarshal(e.Event, &en)
	return en
}

// answers reports whether this is the agent's answer to the prompt the core sent for message.
func (en entry) answers(message string) bool {
	var id string
	return en.Message.Method == "" && json.Unmarshal(en.Message.ID, &id) == nil && id == message
}

// runEnd reports the stop reason when this is the end of a run: idle, with a reason.
func (en entry) runEnd() (string, bool) {
	u := en.Message.Params.Update
	if en.Message.Method == "session/update" && u.Kind == "state_update" && u.State == "idle" && u.StopReason != "" {
		return u.StopReason, true
	}
	return "", false
}

// render prints an event: as NDJSON for programs, as a readable transcript for people.
func (a *App) render(e api.Event) {
	if a.Out.JSON {
		var data any
		json.Unmarshal(e.Event, &data)
		a.Out.Event("agent_event", map[string]any{"seq": e.Seq, "type": e.Type, "run_id": e.RunID, "at": e.At, "data": data})
		return
	}
	a.clearStatus()
	en := parse(e)
	switch {
	case e.Type == "harness_started" && en.Resumed:
		a.Out.Printf("%s\n", a.Out.Dim("── resumed"))
	case e.Type != "acp":
	case en.From == "client" && en.Message.Method == "session/prompt":
		text := ""
		if len(en.Message.Params.Prompt) > 0 {
			text = en.Message.Params.Prompt[0].Text
		}
		a.Out.Printf("%s\n", a.Out.Dim("── "+sender(text)+summary(text)))
	case en.Message.Method == "session/request_permission":
		a.Out.Printf("\n%s\n", a.Out.Dim("? "+en.Message.Params.Title))
	case en.Message.Method == "session/update":
		u := en.Message.Params.Update
		switch u.Kind {
		case "agent_message_chunk":
			a.Out.Printf("%s", u.Content.Text)
		case "tool_call_update":
			if u.Title != "" {
				a.Out.Printf("\n%s\n", a.Out.Dim("→ "+u.Title))
			}
		}
		if reason, ok := en.runEnd(); ok {
			a.Out.Printf("\n%s\n", a.Out.Dim("── "+reason))
		}
	}
}

// sender is who a message is from, as the core frames it: "From Ada:".
func sender(prompt string) string {
	first, _, _ := strings.Cut(prompt, "\n")
	if name, ok := strings.CutPrefix(strings.TrimSuffix(strings.TrimSpace(first), ":"), "From "); ok {
		return name + ": "
	}
	return ""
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
