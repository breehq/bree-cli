package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/breehq/bree-cli/internal/api"
	"github.com/breehq/bree-cli/internal/clierr"
	"github.com/breehq/bree-cli/internal/source"
	"github.com/spf13/cobra"
)

type problem struct {
	Path    string `json:"path"`
	Message string `json:"message"`
}

type validation struct {
	Name     string    `json:"name"`
	Problems []problem `json:"problems"`
}

func envValidateCmd(app *App) *cobra.Command {
	var dir string
	cmd := &cobra.Command{
		Use:   "validate [name...]",
		Short: "Check the project's environment definitions",
		Long: `Check the definitions in .bree/environments/ against the format, without
building anything. With names, only those.`,
		Example: `  bree environments validate
  bree environments validate api --dir ./services/api`,
		RunE: func(cmd *cobra.Command, args []string) error {
			root, err := source.Root(dir)
			if err != nil {
				return clierr.New(clierr.ExitUsage, "no_project", "%s", err)
			}
			defs, err := source.Definitions(root)
			if err != nil {
				return err
			}
			if len(args) > 0 {
				picked := map[string]string{}
				for _, n := range args {
					d, ok := defs[n]
					if !ok {
						return clierr.New(clierr.ExitNotFound, "not_found", "no .bree/environments/%s.yml in %s", n, root)
					}
					picked[n] = d
				}
				defs = picked
			}
			if len(defs) == 0 {
				return clierr.New(clierr.ExitNotFound, "not_found", "no definitions in %s/.bree/environments", root)
			}
			c, err := app.orgClient(cmd.Context())
			if err != nil {
				return err
			}
			var r struct {
				Environments []validation `json:"environments"`
			}
			if err := c.Post(cmd.Context(), "/environments/validate", map[string]any{"environments": defs}, &r); err != nil {
				return api.CLIError(err)
			}
			bad := 0
			for _, v := range r.Environments {
				if len(v.Problems) > 0 {
					bad++
				}
			}
			if app.Out.JSON {
				app.Out.Object("environments", r.Environments, map[string]any{"valid": bad == 0})
			} else {
				for _, v := range r.Environments {
					if len(v.Problems) == 0 {
						app.Out.Printf("✓ %s\n", v.Name)
						continue
					}
					app.Out.Printf("✗ %s\n", app.Out.Bold(v.Name))
					for _, p := range v.Problems {
						app.Out.Printf("    %s\n", problemText(p))
					}
				}
			}
			if bad > 0 {
				return clierr.New(clierr.ExitFailed, "invalid", "%d of %d definitions have problems", bad, len(r.Environments))
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&dir, "dir", ".", "the project directory, or one inside it")
	return cmd
}

func problemText(p problem) string {
	if p.Path == "" {
		return p.Message
	}
	return p.Path + ": " + p.Message
}

func gitReposBuildCmd(app *App) *cobra.Command {
	var ref, env string
	var noCache bool
	var rerun []string
	cmd := &cobra.Command{
		Use:   "build <owner/name>",
		Short: "Build an environment of a repository ahead of time (owners only)",
		Long: `Build an environment the repository's .bree/ defines, at a branch or tag
(the default branch when left out). Tasks build what they need when they
start; building ahead of time makes their workspaces start sooner, and shows
why a definition fails. Steps whose inputs haven't changed are cached:
--rerun runs the steps named again, --no-cache every step.`,
		Example: `  bree git repos build acme/api
  bree git repos build acme/api --ref feature/x --environment web
  bree git repos build acme/api --rerun seed`,
		Args: usageArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := app.orgClient(cmd.Context())
			if err != nil {
				return err
			}
			if !app.Out.JSON {
				at := ref
				if at == "" {
					at = "its default branch"
				}
				app.Out.Printf("%s %s at %s\n", app.Out.Dim("source"), args[0], at)
			}
			source := map[string]any{"repository": args[0], "ref": ref, "environment": env}
			if noCache {
				source["no_cache"] = true
			}
			if len(rerun) > 0 {
				source["rerun"] = rerun
			}
			return app.followBuild(cmd.Context(), c, args[0], source)
		},
	}
	cmd.Flags().StringVar(&ref, "ref", "", "the branch or tag (default: the repository's default branch)")
	cmd.Flags().StringVar(&env, "environment", "", "the environment, when the repository defines several")
	cmd.Flags().BoolVar(&noCache, "no-cache", false, "run every step, using no recorded result")
	cmd.Flags().StringSliceVar(&rerun, "rerun", nil, "steps to run again, using no recorded result (repeat or comma-separate)")
	return cmd
}

func withFollow(source map[string]any) map[string]any {
	body := map[string]any{"follow": true}
	for k, v := range source {
		if v != "" {
			body[k] = v
		}
	}
	return body
}

type buildEvent struct {
	Event    string          `json:"event"`
	Step     string          `json:"step"`
	Status   string          `json:"status"`
	Seconds  float64         `json:"seconds"`
	Output   string          `json:"output"`
	Message  string          `json:"message"`
	Template string          `json:"template"`
	WarmTag  string          `json:"warm_tag"`
	Build    json.RawMessage `json:"build"`
}

func (a *App) followBuild(ctx context.Context, c *api.Client, repo string, source map[string]any) error {
	return a.renderStream(repo, func(fn func(json.RawMessage) bool) error {
		return c.PostStream(ctx, "/git/repositories/builds", withFollow(source), fn)
	})
}

// renderStream shows a build's events until it's ready or failed. repo
// names where to look for its builds, when known.
func (a *App) renderStream(repo string, stream func(func(json.RawMessage) bool) error) error {
	var failed, id string
	done := false
	err := stream(func(line json.RawMessage) bool {
		var e buildEvent
		if json.Unmarshal(line, &e) != nil {
			return false
		}
		var b struct {
			ID     string `json:"id"`
			Status string `json:"status"`
			Error  string `json:"error"`
		}
		_ = json.Unmarshal(e.Build, &b)
		if b.ID != "" {
			id = b.ID
		}
		if a.Out.JSON {
			var m map[string]any
			_ = json.Unmarshal(line, &m)
			delete(m, "event")
			a.Out.Event("build."+e.Event, m)
		} else {
			a.renderBuild(e)
		}
		switch e.Event {
		case "failed":
			failed = e.Message
		case "build":
			done = true
			if b.Status != "" && b.Status != "ready" && failed == "" {
				failed = firstNonEmpty(b.Error, b.Status)
			}
			return true
		}
		return false
	})
	switch {
	case err != nil:
		return api.CLIError(err)
	case failed != "":
		return clierr.New(clierr.ExitFailed, "build_failed", "the build failed: %s", failed)
	case !done && id != "":
		return clierr.New(clierr.ExitRetryable, "disconnected", "lost the build's events; it's still running: bree builds follow %s", id)
	case !done:
		return clierr.New(clierr.ExitRetryable, "disconnected", "lost the build's events; it may still be running: bree git repos builds %s", repo)
	}
	return nil
}

func buildsCmd(app *App) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "builds",
		Short: "Follow or cancel an environment build",
		Long: `An environment build runs whether or not anyone follows it, and survives a
restart of Bree. Follow one again by its id, or cancel it.`,
	}
	cmd.AddCommand(&cobra.Command{
		Use:   "follow <build>",
		Short: "Follow a build until it's ready or failed",
		Args:  usageArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := app.orgClient(cmd.Context())
			if err != nil {
				return err
			}
			return app.renderStream("", func(fn func(json.RawMessage) bool) error {
				return c.GetStream(cmd.Context(), "/builds/"+url.PathEscape(args[0])+"/events", fn)
			})
		},
	}, &cobra.Command{
		Use:   "cancel <build>",
		Short: "Cancel a running build (owners, or whoever started it)",
		Args:  usageArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := app.orgClient(cmd.Context())
			if err != nil {
				return err
			}
			var r struct {
				Build build `json:"build"`
			}
			if err := c.Delete(cmd.Context(), "/builds/"+url.PathEscape(args[0]), &r); err != nil {
				return api.CLIError(err)
			}
			if app.Out.JSON {
				app.Out.Object("build", r.Build, nil)
				return nil
			}
			app.Out.Printf("Cancelled build %s.\n", args[0])
			return nil
		},
	}, buildsApproveCmd(app), buildsApprovalsCmd(app))
	return cmd
}

func buildsApproveCmd(app *App) *cobra.Command {
	var secrets []string
	cmd := &cobra.Command{
		Use:   "approve <build>",
		Short: "Approve secrets for a build's environment, and build it again (owners only)",
		Long: `Only builds of a repository's default branch that no task started receive
mounted secrets, and egress credentials limited to such builds. Approving a
secret for an environment gives it to every later build of that environment
in that repository, whoever starts it and whatever branch it builds, until
you revoke it (bree builds approvals revoke) or delete the secret.

Agents that build the environment can change its steps, so they can read an
approved secret. Approve what you'd hand anyone who works in the repository.

The build named runs again, with the same source and task.

Needs the setup scope: bree auth login --setup`,
		Example: `  bree builds approve 0193... --secret seed-key`,
		Args:    usageArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(secrets) == 0 {
				return clierr.Usage("name the secrets to release with --secret")
			}
			c, err := app.orgClient(cmd.Context())
			if err != nil {
				return err
			}
			var r struct {
				Build build `json:"build"`
			}
			if err := c.Post(cmd.Context(), "/builds/"+url.PathEscape(args[0])+"/approve", map[string]any{"secrets": secrets}, &r); err != nil {
				return api.CLIError(err)
			}
			if app.Out.JSON {
				app.Out.Object("build", r.Build, map[string]any{"org": c.Org, "result": "started", "dry_run": false})
				return nil
			}
			app.Out.Printf("Approved %s for every build of the %s environment. Started build %s: bree builds follow %s\n", strings.Join(secrets, ", "), r.Build.Environment, r.Build.ID, r.Build.ID)
			return nil
		},
	}
	cmd.Flags().StringSliceVar(&secrets, "secret", nil, "a secret to approve for the environment (repeat)")
	return cmd
}

func (a *App) renderBuild(e buildEvent) {
	o := a.Out
	switch e.Event {
	case "started":
		var b struct {
			ID string `json:"id"`
		}
		_ = json.Unmarshal(e.Build, &b)
		o.Printf("%s %s\n", o.Dim("build"), b.ID)
	case "step":
		switch e.Status {
		case "running":
			o.Printf("  %s %s\n", o.Dim("·"), e.Step)
		case "cached":
			o.Printf("  ✓ %s %s\n", e.Step, o.Dim("cached"))
		case "done":
			o.Printf("  ✓ %s %s\n", e.Step, o.Dim(fmt.Sprintf("%.1fs", e.Seconds)))
		case "failed":
			o.Printf("  ✗ %s\n", e.Step)
		}
	case "log":
		if out := strings.TrimRight(e.Output, "\n"); out != "" {
			for _, l := range strings.Split(out, "\n") {
				o.Printf("    %s\n", o.Dim(l))
			}
		}
	case "warming":
		o.Printf("%s booting the workspace template\n", o.Dim("warm"))
	case "reused":
		o.Printf("%s same image and runtime as a ready build; reusing its warm workspace\n", o.Dim("warm"))
	case "ready":
		o.Printf("%s workspaces start from %s\n", o.Bold("ready"), firstNonEmpty(e.WarmTag, e.Template))
	}
}

func firstNonEmpty(s ...string) string {
	for _, v := range s {
		if v != "" {
			return v
		}
	}
	return ""
}

type build struct {
	ID          string         `json:"id"`
	Environment string         `json:"environment"`
	Ref         string         `json:"ref"`
	Commit      string         `json:"commit"`
	Status      string         `json:"status"`
	Tree        string         `json:"tree"`
	Steps       map[string]any `json:"steps"`
	WarmTag     string         `json:"warm_tag"`
	Error       string         `json:"error"`
	InsertedAt  string         `json:"inserted_at"`
	FinishedAt  string         `json:"finished_at"`
}

func gitReposBuildsCmd(app *App) *cobra.Command {
	return &cobra.Command{
		Use:   "builds <owner/name>",
		Short: "List a repository's recent environment builds",
		Args:  usageArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := app.orgClient(cmd.Context())
			if err != nil {
				return err
			}
			var r struct {
				Builds []build `json:"builds"`
			}
			if err := c.Get(cmd.Context(), "/git/repositories/builds?repository="+url.QueryEscape(args[0]), &r); err != nil {
				return api.CLIError(err)
			}
			if app.Out.JSON {
				app.Out.Object("builds", r.Builds, map[string]any{"next_cursor": nil})
				return nil
			}
			if len(r.Builds) == 0 {
				app.Out.Printf("No builds yet. Build one: bree git repos build %s\n", args[0])
				return nil
			}
			rows := make([][]string, len(r.Builds))
			for i, b := range r.Builds {
				status := b.Status
				if b.Error != "" {
					status += ": " + strings.SplitN(b.Error, "\n", 2)[0]
				}
				rows[i] = []string{b.ID, b.Environment, shortRef(b.Ref), short(b.Commit), b.InsertedAt, status}
			}
			sort.SliceStable(rows, func(i, j int) bool { return rows[i][4] > rows[j][4] })
			app.Out.Table([]string{"build", "environment", "ref", "commit", "started", "status"}, rows)
			return nil
		},
	}
}

func shortRef(ref string) string {
	return strings.TrimPrefix(strings.TrimPrefix(ref, "refs/heads/"), "refs/tags/")
}

func short(commit string) string {
	if len(commit) > 12 {
		return commit[:12]
	}
	return commit
}

// buildProgress is where a running build is, on one line.
type buildProgress struct {
	id, environment string
	running         map[string]bool
	done            int
	warming         bool
}

func (p *buildProgress) apply(e buildEvent) {
	switch e.Event {
	case "step":
		switch e.Status {
		case "running":
			p.running[e.Step] = true
		case "done", "cached":
			delete(p.running, e.Step)
			p.done++
		case "failed":
			delete(p.running, e.Step)
		}
	case "warming":
		p.warming = true
	}
}

// line reads "building demo: seed (2 steps done) · bree builds follow <id>".
func (p *buildProgress) line() string {
	now := "starting"
	switch {
	case p.warming:
		now = "booting its workspace"
	case len(p.running) > 0:
		names := make([]string, 0, len(p.running))
		for n := range p.running {
			names = append(names, n)
		}
		sort.Strings(names)
		now = strings.Join(names, ", ")
	case p.done > 0:
		now = "between steps"
	}
	count := ""
	switch p.done {
	case 0:
	case 1:
		count = " (1 step done)"
	default:
		count = fmt.Sprintf(" (%d steps done)", p.done)
	}
	return fmt.Sprintf("building %s: %s%s · bree builds follow %s", p.environment, now, count, p.id)
}

// followTaskBuild shows a task's build until it ends: on one updating line
// for people, as build.* events for programs. The task waits for it anyway,
// so a lost stream only ends the display.
func (a *App) followTaskBuild(ctx context.Context, c *api.Client, b taskBuild) {
	p := &buildProgress{id: b.ID, environment: b.Environment, running: map[string]bool{}}
	a.status(p.line())
	err := c.GetStream(ctx, "/builds/"+url.PathEscape(b.ID)+"/events", func(line json.RawMessage) bool {
		var e buildEvent
		if json.Unmarshal(line, &e) != nil {
			return false
		}
		if a.Out.JSON {
			var m map[string]any
			_ = json.Unmarshal(line, &m)
			delete(m, "event")
			a.Out.Event("build."+e.Event, m)
			return e.Event == "build"
		}
		p.apply(e)
		switch e.Event {
		case "ready":
			a.clearStatus()
			a.Out.Printf("%s %s\n", a.Out.Dim("✓ built"), b.Environment)
		case "failed":
			a.clearStatus()
			a.Out.Printf("✗ the %s build failed: %s\n", b.Environment, firstNonEmpty(e.Message, "see bree builds follow "+b.ID))
		case "build":
			return true
		default:
			a.status(p.line())
		}
		return false
	})
	if err != nil && ctx.Err() == nil {
		a.clearStatus()
		a.Out.Note("%s", a.Out.Dim("stopped following the build: "+api.CLIError(err).Error()))
	}
}

type buildApproval struct {
	ID          string    `json:"id"`
	Repository  string    `json:"repository"`
	Environment string    `json:"environment"`
	Secret      string    `json:"secret"`
	ApprovedAt  time.Time `json:"approved_at"`
}

func buildsApprovalsCmd(app *App) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "approvals",
		Short: "List the secrets approved for environments",
		Args:  usageArgs(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := app.orgClient(cmd.Context())
			if err != nil {
				return err
			}
			var r struct {
				Approvals []buildApproval `json:"approvals"`
			}
			if err := c.Get(cmd.Context(), "/build-approvals", &r); err != nil {
				return api.CLIError(err)
			}
			if app.Out.JSON {
				app.Out.Object("approvals", r.Approvals, map[string]any{"next_cursor": nil})
				return nil
			}
			if len(r.Approvals) == 0 {
				app.Out.Printf("No secrets approved for environments.\n")
				return nil
			}
			rows := make([][]string, len(r.Approvals))
			for i, a := range r.Approvals {
				rows[i] = []string{a.Repository, a.Environment, a.Secret, a.ApprovedAt.Local().Format("2006-01-02 15:04"), a.ID}
			}
			app.Out.Table([]string{"repository", "environment", "secret", "since", "id"}, rows)
			return nil
		},
	}
	cmd.AddCommand(&cobra.Command{
		Use:   "revoke <id>",
		Short: "Stop giving a secret to an environment's builds (owners only)",
		Args:  usageArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := app.orgClient(cmd.Context())
			if err != nil {
				return err
			}
			var r struct {
				Revoked buildApproval `json:"revoked"`
			}
			if err := c.Delete(cmd.Context(), "/build-approvals/"+url.PathEscape(args[0]), &r); err != nil {
				return api.CLIError(err)
			}
			if app.Out.JSON {
				app.Out.Object("approval", r.Revoked, map[string]any{"revoked": true})
				return nil
			}
			app.Out.Printf("Revoked: builds of %s in %s no longer receive %s.\n", r.Revoked.Environment, r.Revoked.Repository, r.Revoked.Secret)
			return nil
		},
	})
	return cmd
}
