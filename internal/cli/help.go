package cli

import (
	"net/url"
	"strconv"
	"strings"

	"github.com/breehq/bree-cli/internal/api"
	"github.com/spf13/cobra"
)

type catalogNeed struct {
	Need  string `json:"need"`
	Setup string `json:"setup"`
}

type catalogAgent struct {
	Status  string        `json:"status"`
	Missing []catalogNeed `json:"missing"`
	Why     string        `json:"why"`
}

type catalogEntry struct {
	ID      string                  `json:"id"`
	Type    string                  `json:"type"`
	Section string                  `json:"section"`
	Title   string                  `json:"title"`
	What    string                  `json:"what"`
	When    string                  `json:"when"`
	Needs   []catalogNeed           `json:"needs"`
	Agents  map[string]catalogAgent `json:"agents"`
	CLI     []string                `json:"cli"`
	API     []string                `json:"api"`
	Steps   string                  `json:"steps"`
}

func helpCmd(app *App, root *cobra.Command) *cobra.Command {
	return &cobra.Command{
		Use:   "help [command | question]",
		Short: "Help about a command, or what Bree can do",
		Long: `Help about a command, like bree <command> --help. Anything else is a question
for Bree's capability catalog: what Bree can do, which agents can do it in your
organization, what each needs and the command that sets it up. With --json,
help always answers from the catalog: every entry, or those answering the
question.`,
		Example: `  bree help tasks start
  bree help "connect slack"
  bree help --json "open a pull request"`,
		RunE: func(cmd *cobra.Command, args []string) error {
			if !app.JSON {
				if c, rest, err := root.Find(args); err == nil && len(rest) == 0 {
					return c.Help()
				}
			}
			c, err := app.orgClient(cmd.Context())
			if err != nil {
				return err
			}
			q := strings.Join(args, " ")
			var r struct {
				Entries []catalogEntry `json:"entries"`
			}
			if err := c.Get(cmd.Context(), "/catalog?q="+url.QueryEscape(q), &r); err != nil {
				return api.CLIError(err)
			}
			if app.Out.JSON {
				app.Out.Object("entries", r.Entries, map[string]any{"question": q})
				return nil
			}
			printCatalog(app, q, r.Entries)
			return nil
		},
	}
}

func printCatalog(app *App, q string, entries []catalogEntry) {
	if len(entries) == 0 {
		app.Out.Println("Nothing in the catalog answers " + strconv.Quote(q) + ". Try other words, or a section: tasks, repositories, environments, network, slack, extensions, people, procedures.")
		return
	}
	for i, e := range entries {
		if i > 0 {
			app.Out.Println()
		}
		app.Out.Printf("%s %s\n", app.Out.Bold(e.Title), app.Out.Dim("("+e.Type+")"))
		app.Out.Println(e.What)
		if e.When != "" {
			app.Out.Println("When: " + e.When)
		}
		if len(e.CLI) > 0 {
			app.Out.Println("CLI: " + strings.Join(e.CLI, "; "))
		}
		var agents []string
		for _, kind := range []string{"front", "task", "run"} {
			a, ok := e.Agents[kind]
			if !ok || a.Status == "not_offered" || a.Status == "people" {
				continue
			}
			s := kind + ": " + strings.ReplaceAll(a.Status, "_", " ")
			for _, m := range a.Missing {
				s += " (" + m.Need + ": " + m.Setup + ")"
			}
			if a.Why != "" {
				s += " (" + a.Why + ")"
			}
			agents = append(agents, s)
		}
		if len(agents) > 0 {
			app.Out.Println("Agents: " + strings.Join(agents, "; "))
		}
	}
}
