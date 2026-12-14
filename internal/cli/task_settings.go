package cli

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/breehq/bree-cli/internal/api"
	"github.com/spf13/cobra"
)

type taskSettings struct {
	PullRequestClosedHours int `json:"pull_request_closed_hours"`
	InactiveHours          int `json:"inactive_hours"`
	Defaults               struct {
		PullRequestClosedHours bool `json:"pull_request_closed_hours"`
		InactiveHours          bool `json:"inactive_hours"`
	} `json:"defaults"`
}

func taskSettingsCmd(app *App) *cobra.Command {
	show := func(s taskSettings) {
		if app.Out.JSON {
			app.Out.Object("task_settings", s, nil)
			return
		}
		app.Out.Printf("A task expires %s after its pull request is merged or closed%s,\n",
			hoursText(s.PullRequestClosedHours), defaultMark(s.Defaults.PullRequestClosedHours))
		app.Out.Printf("and after %s without activity%s. Its sandbox is then deleted.\n",
			hoursText(s.InactiveHours), defaultMark(s.Defaults.InactiveHours))
	}
	cmd := &cobra.Command{
		Use:   "settings",
		Short: "When the organization's tasks expire",
		Long: `A task expires a while after its pull request is merged or closed, or after a
time without activity, and never while it works. Its sandbox is deleted; its
record and history stay, and a new task on its branch carries on its work.`,
		Args: usageArgs(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := app.orgClient(cmd.Context())
			if err != nil {
				return err
			}
			var r struct {
				Settings taskSettings `json:"task_settings"`
			}
			if err := c.Get(cmd.Context(), "/task-settings", &r); err != nil {
				return api.CLIError(err)
			}
			show(r.Settings)
			return nil
		},
	}
	var closed, inactive string
	var defaultClosed, defaultInactive bool
	set := &cobra.Command{
		Use:   "set",
		Short: "Change when the organization's tasks expire (owners only)",
		Long: `--after-pr-closed is how long after its pull request is merged or closed a
task expires; --after-inactive is how long a task can go without activity.
Give whole hours or days, such as 12h or 14d. The --default flags go back to
the defaults: a day, and 14 days.`,
		Example: "  bree tasks settings set --after-pr-closed 2d --after-inactive 30d",
		Args:    usageArgs(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, _ []string) error {
			body := map[string]any{}
			for _, f := range []struct {
				flag, field, value string
				reset              bool
			}{
				{"after-pr-closed", "pull_request_closed_hours", closed, defaultClosed},
				{"after-inactive", "inactive_hours", inactive, defaultInactive},
			} {
				switch {
				case f.reset:
					body[f.field] = nil
				case cmd.Flags().Changed(f.flag):
					hours, err := parseHours(f.value)
					if err != nil {
						return fmt.Errorf("--%s: %w", f.flag, err)
					}
					body[f.field] = hours
				}
			}
			if len(body) == 0 {
				return fmt.Errorf("give --after-pr-closed, --after-inactive or a --default flag")
			}
			c, err := app.orgClient(cmd.Context())
			if err != nil {
				return err
			}
			var r struct {
				Settings taskSettings `json:"task_settings"`
			}
			if err := c.Patch(cmd.Context(), "/task-settings", body, &r); err != nil {
				return api.CLIError(err)
			}
			show(r.Settings)
			return nil
		},
	}
	set.Flags().StringVar(&closed, "after-pr-closed", "", "how long after its pull request closes a task expires, such as 1d")
	set.Flags().StringVar(&inactive, "after-inactive", "", "how long a task can go without activity, such as 14d")
	set.Flags().BoolVar(&defaultClosed, "default-after-pr-closed", false, "use the default, a day")
	set.Flags().BoolVar(&defaultInactive, "default-after-inactive", false, "use the default, 14 days")
	cmd.AddCommand(set)
	return cmd
}

// parseHours reads whole hours from "36h", "14d" or a Go duration such as "1h0m".
func parseHours(s string) (int, error) {
	if days, ok := strings.CutSuffix(s, "d"); ok {
		n, err := strconv.Atoi(days)
		if err != nil || n < 0 {
			return 0, fmt.Errorf("%q isn't a number of days", s)
		}
		return n * 24, nil
	}
	d, err := time.ParseDuration(s)
	if err != nil || d < 0 {
		return 0, fmt.Errorf("%q isn't a duration such as 12h or 14d", s)
	}
	if d%time.Hour != 0 {
		return 0, fmt.Errorf("%q isn't a whole number of hours", s)
	}
	return int(d / time.Hour), nil
}

func hoursText(h int) string {
	switch {
	case h == 1:
		return "an hour"
	case h == 24:
		return "a day"
	case h >= 48 && h%24 == 0:
		return fmt.Sprintf("%d days", h/24)
	default:
		return fmt.Sprintf("%d hours", h)
	}
}

func defaultMark(isDefault bool) string {
	if isDefault {
		return " (the default)"
	}
	return ""
}
