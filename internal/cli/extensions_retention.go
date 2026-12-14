package cli

import (
	"fmt"
	"math"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/breehq/bree-cli/internal/api"
	"github.com/breehq/bree-cli/internal/clierr"
	"github.com/spf13/cobra"
)

const (
	maxIdleExpiryDays    = 365
	maxWorkflowInstances = 1_000_000
	minStateBytes        = 1 << 20
	maxStateBytes        = 10 << 30
	minPruneSeconds      = 3600
)

type extensionSettings struct {
	IdleExpiryDays int `json:"idle_expiry_days"`
	Defaults       struct {
		IdleExpiryDays bool `json:"idle_expiry_days"`
	} `json:"defaults"`
}

type extensionLimits struct {
	MaxWorkflowInstances int64 `json:"max_workflow_instances"`
	MaxStateBytes        int64 `json:"max_state_bytes"`
	Defaults             struct {
		MaxWorkflowInstances bool `json:"max_workflow_instances"`
		MaxStateBytes        bool `json:"max_state_bytes"`
	} `json:"defaults"`
}

type extensionUsage struct {
	WorkflowInstances struct {
		Active int64 `json:"active"`
		Parked int64 `json:"parked"`
		Done   int64 `json:"done"`
	} `json:"workflow_instances"`
	Live       int64            `json:"live"`
	StateBytes int64            `json:"state_bytes"`
	Largest    *largestInstance `json:"largest"`
	OldestIdle *idleInstance    `json:"oldest_idle"`
	Level      string           `json:"level"`
}

type largestInstance struct {
	ID         string `json:"id"`
	Type       string `json:"type"`
	Key        string `json:"key"`
	StateBytes int64  `json:"state_bytes"`
}

type idleInstance struct {
	ID        string `json:"id"`
	Type      string `json:"type"`
	Key       string `json:"key"`
	IdleSince string `json:"idle_since"`
}

type idleExpiry struct {
	WorkflowInstanceType string `json:"workflow_instance_type"`
	Days                 int    `json:"days"`
	Declared             bool   `json:"declared"`
}

var now = time.Now

func extensionSettingsCmd(app *App) *cobra.Command {
	show := func(s extensionSettings) {
		if app.Out.JSON {
			app.Out.Object("extension_settings", s, nil)
			return
		}
		app.Out.Printf("A workflow instance with nothing to wait for expires after %s idle%s.\n",
			daysText(s.IdleExpiryDays), defaultMark(s.Defaults.IdleExpiryDays))
		app.Out.Printf("It then gets one final delivery, and unless it sets a wait or a timer, it's marked done.\n")
		app.Out.Printf("Done workflow instances are deleted 30 days later. A period an extension declares\n")
		app.Out.Printf("for a workflow instance type, once an owner approves it, takes precedence.\n")
	}
	cmd := &cobra.Command{
		Use:   "settings",
		Short: "How long the organization's workflow instances may stay idle",
		Long: `A workflow instance with nothing queued, no wait and no timer is idle from
its last delivery. After the idle period it gets one final delivery, and
unless it sets a wait or a timer then, it's marked done. Done workflow
instances are deleted 30 days later.

This is the organization's default period. An extension may declare its own
for a workflow instance type, up to 365 days, which an owner approves with
its version; that period takes precedence. See each type's period with:
bree extensions show <name>`,
		Args: usageArgs(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := app.orgClient(cmd.Context())
			if err != nil {
				return err
			}
			var r struct {
				Settings extensionSettings `json:"extension_settings"`
			}
			if err := c.Get(cmd.Context(), "/extension-settings", &r); err != nil {
				return api.CLIError(err)
			}
			show(r.Settings)
			return nil
		},
	}
	var idle string
	var defaultIdle bool
	set := &cobra.Command{
		Use:   "set",
		Short: "Change how long the organization's workflow instances may stay idle (owners only)",
		Long: `--idle-expiry is how long a workflow instance with nothing to wait for may stay
idle before its final delivery, in whole days from 1 to 365, such as 45d.
--default-idle-expiry goes back to the default, 30 days.`,
		Example: "  bree extensions settings set --idle-expiry 45d",
		Args:    usageArgs(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, _ []string) error {
			body := map[string]any{}
			switch {
			case defaultIdle && cmd.Flags().Changed("idle-expiry"):
				return clierr.Usage("give --idle-expiry or --default-idle-expiry, not both")
			case defaultIdle:
				body["idle_expiry_days"] = nil
			case cmd.Flags().Changed("idle-expiry"):
				days, err := parseDays(idle)
				if err != nil {
					return clierr.Usage("--idle-expiry: %v", err)
				}
				body["idle_expiry_days"] = days
			default:
				return clierr.Usage("give --idle-expiry or --default-idle-expiry")
			}
			c, err := app.orgClient(cmd.Context())
			if err != nil {
				return err
			}
			var r struct {
				Settings extensionSettings `json:"extension_settings"`
			}
			if err := c.Patch(cmd.Context(), "/extension-settings", body, &r); err != nil {
				return api.CLIError(err)
			}
			show(r.Settings)
			return nil
		},
	}
	set.Flags().StringVar(&idle, "idle-expiry", "", "how long a workflow instance may stay idle, in whole days such as 45d")
	set.Flags().BoolVar(&defaultIdle, "default-idle-expiry", false, "use the default, 30 days")
	cmd.AddCommand(set)
	return cmd
}

func extensionsLimitsCmd(app *App) *cobra.Command {
	var instances int64
	var state string
	var defaultInstances, defaultState bool
	cmd := &cobra.Command{
		Use:   "limits <name>",
		Short: "Change an extension's limits on its live workflow instances and their state (owners only)",
		Long: `An extension's limits cap its live workflow instances, active and parked, and
the total size of their state. At 80% of either, owners are warned in the
activity feed and the audit log, and bree extensions show says so. At 100%,
new workflow instances are refused; existing ones keep working.

--max-workflow-instances is from 1 to 1,000,000; the default is 10,000.
--max-state is from 1 MB to 10 GB, such as 200MB, 1GB or 512MiB; the
default is 100 MB. Units are binary: KB, MB and GB mean 1,024, 1,048,576
and 1,073,741,824 bytes, the same as KiB, MiB and GiB. The --default flags go
back to the defaults.

Needs the setup scope: bree auth login --setup`,
		Example: `  bree extensions limits triage --max-workflow-instances 20000 --max-state 200MB
  bree extensions limits triage --default-max-state`,
		Args: usageArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			body := map[string]any{}
			switch {
			case defaultInstances && cmd.Flags().Changed("max-workflow-instances"):
				return clierr.Usage("give --max-workflow-instances or --default-max-workflow-instances, not both")
			case defaultInstances:
				body["max_workflow_instances"] = nil
			case cmd.Flags().Changed("max-workflow-instances"):
				if instances < 1 || instances > maxWorkflowInstances {
					return clierr.Usage("--max-workflow-instances: %d isn't from 1 to 1,000,000", instances)
				}
				body["max_workflow_instances"] = instances
			}
			switch {
			case defaultState && cmd.Flags().Changed("max-state"):
				return clierr.Usage("give --max-state or --default-max-state, not both")
			case defaultState:
				body["max_state_bytes"] = nil
			case cmd.Flags().Changed("max-state"):
				n, err := parseSize(state)
				if err != nil {
					return clierr.Usage("--max-state: %v", err)
				}
				if n < minStateBytes || n > maxStateBytes {
					return clierr.Usage("--max-state: %s isn't from 1 MB to 10 GB", state)
				}
				body["max_state_bytes"] = n
			}
			if len(body) == 0 {
				return clierr.Usage("give --max-workflow-instances, --max-state or a --default flag")
			}
			c, err := app.orgClient(cmd.Context())
			if err != nil {
				return err
			}
			var r struct {
				Extension extension `json:"extension"`
			}
			if err := c.Patch(cmd.Context(), "/extensions/"+url.PathEscape(args[0])+"/limits", body, &r); err != nil {
				return api.CLIError(err)
			}
			if app.Out.JSON {
				app.Out.Object("extension", r.Extension, map[string]any{"org": c.Org, "result": "updated", "dry_run": false})
				return nil
			}
			app.Out.Printf("Updated the limits of %s.\n", r.Extension.Name)
			app.printRetention(r.Extension)
			return nil
		},
	}
	cmd.Flags().Int64Var(&instances, "max-workflow-instances", 0, "the most live workflow instances, from 1 to 1,000,000")
	cmd.Flags().StringVar(&state, "max-state", "", "the most state across live workflow instances, such as 200MB or 1GB (binary units)")
	cmd.Flags().BoolVar(&defaultInstances, "default-max-workflow-instances", false, "use the default, 10,000")
	cmd.Flags().BoolVar(&defaultState, "default-max-state", false, "use the default, 100 MB")
	return cmd
}

func extensionsPruneCmd(app *App) *cobra.Command {
	var idleOver string
	var yes bool
	cmd := &cobra.Command{
		Use:   "prune <name>",
		Short: "Mark an extension's workflow instances that have been idle too long done (owners only)",
		Long: `Mark every workflow instance of the extension that has been idle longer than
--idle-over done, at once. They get no final delivery. Done workflow
instances are deleted 30 days later. Use it to make room when an extension
is near or at its limits. Pruning is audited.

--idle-over is at least an hour, such as 6h, 30d or 90m.
You're asked to confirm at a terminal; --yes prunes without asking.

Needs the setup scope: bree auth login --setup`,
		Example: "  bree extensions prune triage --idle-over 30d",
		Args:    usageArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			if idleOver == "" {
				return clierr.Usage("give --idle-over, such as 30d")
			}
			secs, err := parseSeconds(idleOver)
			if err != nil {
				return clierr.Usage("--idle-over: %v", err)
			}
			if secs < minPruneSeconds {
				return clierr.Usage("--idle-over: %s is under an hour", idleOver)
			}
			name := args[0]
			extra := map[string]any{"extension": name, "idle_over_seconds": secs, "dry_run": false}
			if !yes {
				ok, asked, err := app.confirm(fmt.Sprintf("Mark every workflow instance of %s idle over %s done? They get no final delivery. [y/N] ",
					name, secondsText(secs)))
				if err != nil {
					return err
				}
				if !asked {
					return clierr.Usage("there's no terminal to confirm at; add --yes to prune")
				}
				if !ok {
					if app.Out.JSON {
						extra["result"] = "declined"
						app.Out.Object("pruned", 0, extra)
						return nil
					}
					app.Out.Printf("Nothing pruned.\n")
					return nil
				}
			}
			c, err := app.orgClient(cmd.Context())
			if err != nil {
				return err
			}
			var r struct {
				Pruned int `json:"pruned"`
			}
			if err := c.Post(cmd.Context(), "/extensions/"+url.PathEscape(name)+"/prune", map[string]any{"idle_over_seconds": secs}, &r); err != nil {
				return api.CLIError(err)
			}
			if app.Out.JSON {
				extra["org"], extra["result"] = c.Org, "pruned"
				app.Out.Object("pruned", r.Pruned, extra)
				return nil
			}
			app.Out.Printf("Marked %s of %s done.\n", plural(r.Pruned, "idle workflow instance", "idle workflow instances"), name)
			return nil
		},
	}
	cmd.Flags().StringVar(&idleOver, "idle-over", "", "required: prune workflow instances idle longer than this, at least an hour, such as 30d")
	cmd.Flags().BoolVar(&yes, "yes", false, "prune without asking")
	return cmd
}

func (a *App) printRetention(e extension) {
	o := a.Out
	if u := e.Usage; u != nil {
		w := u.WorkflowInstances
		o.Printf("\nWorkflow instances: %s active, %s parked, %s done\n", thousands(w.Active), thousands(w.Parked), thousands(w.Done))
		o.Printf("State: %s\n", sizeText(u.StateBytes))
		if l := u.Largest; l != nil {
			o.Printf("Largest: %s %s, %s %s\n", l.Type, l.Key, sizeText(l.StateBytes), o.Dim("["+l.ID+"]"))
		}
		if i := u.OldestIdle; i != nil {
			o.Printf("Idle longest: %s %s, idle %s %s\n", i.Type, i.Key, idleText(i.IdleSince), o.Dim("["+i.ID+"]"))
		}
	}
	if l := e.Limits; l != nil {
		o.Println("\nLimits, on live workflow instances (active and parked):")
		var live, state int64
		if e.Usage != nil {
			live, state = e.Usage.Live, e.Usage.StateBytes
		}
		o.Printf("  workflow instances  %s of %s (%s)%s\n", thousands(live), thousands(l.MaxWorkflowInstances),
			percent(live, l.MaxWorkflowInstances), defaultMark(l.Defaults.MaxWorkflowInstances))
		o.Printf("  state               %s of %s (%s)%s\n", sizeText(state), sizeText(l.MaxStateBytes),
			percent(state, l.MaxStateBytes), defaultMark(l.Defaults.MaxStateBytes))
	}
	if e.Usage != nil {
		room := fmt.Sprintf("Raise it with bree extensions limits %s, or make room with bree extensions prune %s --idle-over 30d", e.Name, e.Name)
		switch e.Usage.Level {
		case "warning":
			o.Printf("  ! Over 80%% of a limit is used. %s\n", room)
		case "reached":
			o.Printf("  ! A limit is reached: new workflow instances are refused; existing ones keep working. %s\n", room)
		}
	}
	if len(e.IdleExpiry) > 0 {
		o.Println("\nIdle expiry, by workflow instance type:")
		width := 0
		for _, x := range e.IdleExpiry {
			width = max(width, len(x.WorkflowInstanceType))
		}
		for _, x := range e.IdleExpiry {
			from := "the organization's default (bree extensions settings)"
			if x.Declared {
				from = "declared by the extension"
			}
			o.Printf("  %-*s  %s, %s\n", width, x.WorkflowInstanceType, daysText(x.Days), from)
		}
	}
}

// parseDays reads whole days, 1 to 365, from "45d" or whole-day hours such as "48h".
func parseDays(s string) (int, error) {
	hours, err := parseHours(s)
	if err != nil {
		return 0, err
	}
	if hours%24 != 0 {
		return 0, fmt.Errorf("%q isn't a whole number of days", s)
	}
	if days := hours / 24; days >= 1 && days <= maxIdleExpiryDays {
		return days, nil
	}
	return 0, fmt.Errorf("%q isn't from 1 to 365 days", s)
}

// parseSeconds reads whole seconds from "30d" or a Go duration such as "6h" or "90m".
func parseSeconds(s string) (int64, error) {
	if days, ok := strings.CutSuffix(s, "d"); ok {
		n, err := strconv.ParseInt(days, 10, 64)
		if err != nil || n < 0 {
			return 0, fmt.Errorf("%q isn't a number of days", s)
		}
		return n * 86400, nil
	}
	d, err := time.ParseDuration(s)
	if err != nil || d < 0 {
		return 0, fmt.Errorf("%q isn't a duration such as 6h or 30d", s)
	}
	if d%time.Second != 0 {
		return 0, fmt.Errorf("%q isn't a whole number of seconds", s)
	}
	return int64(d / time.Second), nil
}

var sizePattern = regexp.MustCompile(`^(\d+(?:\.\d+)?)\s*([A-Za-z]*)$`)

// parseSize reads a size in binary units: "200MB" and "200MiB" are both 200 × 1,048,576 bytes.
func parseSize(s string) (int64, error) {
	m := sizePattern.FindStringSubmatch(strings.TrimSpace(s))
	if m == nil {
		return 0, fmt.Errorf("%q isn't a size such as 200MB or 1GB", s)
	}
	n, err := strconv.ParseFloat(m[1], 64)
	if err != nil {
		return 0, fmt.Errorf("%q isn't a size such as 200MB or 1GB", s)
	}
	var unit float64
	switch strings.ToLower(m[2]) {
	case "", "b":
		unit = 1
	case "k", "kb", "kib":
		unit = 1 << 10
	case "m", "mb", "mib":
		unit = 1 << 20
	case "g", "gb", "gib":
		unit = 1 << 30
	default:
		return 0, fmt.Errorf("%q has an unknown unit; use B, KB, MB or GB", s)
	}
	bytes := n * unit
	if bytes > math.MaxInt64 || bytes != math.Trunc(bytes) {
		return 0, fmt.Errorf("%q isn't a whole number of bytes", s)
	}
	return int64(bytes), nil
}

// sizeText prints bytes in binary units, such as 100 MB for 104,857,600 bytes.
func sizeText(n int64) string {
	if n < 1<<10 {
		return plural(int(n), "byte", "bytes")
	}
	v, unit := float64(n), ""
	for _, u := range []string{"KB", "MB", "GB", "TB"} {
		if v < 1<<10 {
			break
		}
		v, unit = v/(1<<10), u
	}
	return strings.TrimSuffix(fmt.Sprintf("%.1f", v), ".0") + " " + unit
}

func thousands(n int64) string {
	s := strconv.FormatInt(n, 10)
	neg := strings.HasPrefix(s, "-")
	s = strings.TrimPrefix(s, "-")
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	if neg {
		return "-" + s
	}
	return s
}

func percent(used, limit int64) string {
	if limit <= 0 {
		return "no limit"
	}
	p := used * 100 / limit
	if used > 0 && p == 0 {
		return "<1%"
	}
	return fmt.Sprintf("%d%%", p)
}

func daysText(d int) string {
	if d == 1 {
		return "a day"
	}
	return fmt.Sprintf("%d days", d)
}

func secondsText(s int64) string {
	switch {
	case s%86400 == 0:
		return daysText(int(s / 86400))
	case s%3600 == 0:
		return hoursText(int(s / 3600))
	default:
		return plural(int(s/60), "minute", "minutes")
	}
}

func idleText(since string) string {
	t, err := time.Parse(time.RFC3339, since)
	if err != nil {
		return "since " + since
	}
	d := now().Sub(t)
	switch {
	case d >= 48*time.Hour:
		return fmt.Sprintf("%d days", int(d/(24*time.Hour)))
	case d >= 2*time.Hour:
		return fmt.Sprintf("%d hours", int(d/time.Hour))
	case d >= time.Hour:
		return "an hour"
	default:
		return "under an hour"
	}
}
