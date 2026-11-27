package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync"

	"github.com/benjaminwood/bree-cli/internal/api"
	"github.com/benjaminwood/bree-cli/internal/clierr"
	"github.com/benjaminwood/bree-cli/internal/source"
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

func envBuildCmd(app *App) *cobra.Command {
	var dir, repo, ref string
	cmd := &cobra.Command{
		Use:   "build <name>",
		Short: "Build an environment from the project's files as they are (owners only)",
		Long: `Build an environment from .bree/environments/<name>.yml and the project's
files as they are on disk, committed or not. Only files Bree doesn't have yet
are uploaded. Steps whose inputs haven't changed are cached.

When the build is ready, the environment's new workspaces start from it: its
image, with its services running and its warm stage done.`,
		Example: `  bree environments build demo
  bree environments build api --dir ./services/api --json
  bree environments build api --repo acme/api --ref main`,
		Args: usageArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			name := args[0]
			if repo != "" {
				c, err := app.orgClient(cmd.Context())
				if err != nil {
					return err
				}
				if !app.Out.JSON {
					at := ref
					if at == "" {
						at = "its default branch"
					}
					app.Out.Printf("%s %s at %s\n", app.Out.Dim("source"), repo, at)
				}
				return app.followBuild(cmd.Context(), c, name, map[string]any{"repository": repo, "ref": ref})
			}
			if ref != "" {
				return clierr.Usage("--ref needs --repo")
			}
			root, err := source.Root(dir)
			if err != nil {
				return clierr.New(clierr.ExitUsage, "no_project", "%s", err)
			}
			defs, err := source.Definitions(root)
			if err != nil {
				return err
			}
			if _, ok := defs[name]; !ok {
				return clierr.New(clierr.ExitNotFound, "not_found", "no .bree/environments/%s.yml in %s", name, root)
			}
			c, err := app.orgClient(cmd.Context())
			if err != nil {
				return err
			}
			tree, stats, err := upload(cmd.Context(), c, root)
			if err != nil {
				return api.CLIError(err)
			}
			if app.Out.JSON {
				app.Out.Event("uploaded", map[string]any{"tree": tree, "files": stats.files, "uploaded": stats.uploaded, "bytes": stats.bytes})
			} else {
				app.Out.Printf("%s %d files, %d uploaded (%s)\n", app.Out.Dim("source"), stats.files, stats.uploaded, size(stats.bytes))
			}
			return app.followBuild(cmd.Context(), c, name, map[string]any{"tree": tree})
		},
	}
	cmd.Flags().StringVar(&dir, "dir", ".", "the project directory, or one inside it")
	cmd.Flags().StringVar(&repo, "repo", "", "build from one of the organization's repositories instead (owner/name)")
	cmd.Flags().StringVar(&ref, "ref", "", "with --repo, the branch or tag (default: the repository's default branch)")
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

type uploadStats struct {
	files, uploaded int
	bytes           int64
}

const uploadWorkers = 8

func upload(ctx context.Context, c *api.Client, root string) (string, uploadStats, error) {
	files, err := source.Files(root)
	if err != nil {
		return "", uploadStats{}, err
	}
	entries, err := source.Hash(root, files)
	if err != nil {
		return "", uploadStats{}, err
	}
	byHash := map[string]source.Entry{}
	hashes := make([]string, 0, len(entries))
	for _, e := range entries {
		if _, ok := byHash[e.Hash]; !ok {
			byHash[e.Hash] = e
			hashes = append(hashes, e.Hash)
		}
	}
	stats := uploadStats{files: len(entries)}
	var missing []string
	for i := 0; i < len(hashes); i += 1000 {
		var r struct {
			Missing []string `json:"missing"`
		}
		if err := c.Post(ctx, "/sources/missing", map[string]any{"hashes": hashes[i:min(i+1000, len(hashes))]}, &r); err != nil {
			return "", stats, err
		}
		missing = append(missing, r.Missing...)
	}

	work := make(chan string)
	errs := make(chan error, uploadWorkers)
	var mu sync.Mutex
	var wg sync.WaitGroup
	for range uploadWorkers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for h := range work {
				data, err := source.Read(root, byHash[h])
				if err == nil {
					err = c.Put(ctx, "/sources/blobs/"+h, api.Raw(data), nil)
				}
				if err != nil {
					errs <- fmt.Errorf("uploading %s: %w", byHash[h].Path, err)
					return
				}
				mu.Lock()
				stats.uploaded++
				stats.bytes += int64(len(data))
				mu.Unlock()
			}
		}()
	}
	go func() {
		defer close(work)
		for _, h := range missing {
			select {
			case work <- h:
			case <-ctx.Done():
				return
			}
		}
	}()
	wg.Wait()
	close(errs)
	if err := <-errs; err != nil {
		return "", stats, err
	}

	var r struct {
		Tree string `json:"tree"`
	}
	if err := c.Post(ctx, "/sources/trees", map[string]any{"entries": entries}, &r); err != nil {
		return "", stats, err
	}
	return r.Tree, stats, nil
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

func (a *App) followBuild(ctx context.Context, c *api.Client, name string, source map[string]any) error {
	var failed string
	done := false
	err := c.PostStream(ctx, "/environments/"+name+"/builds", withFollow(source), func(line json.RawMessage) bool {
		var e buildEvent
		if json.Unmarshal(line, &e) != nil {
			return false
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
			return true
		}
		return false
	})
	switch {
	case err != nil:
		return api.CLIError(err)
	case failed != "":
		return clierr.New(clierr.ExitFailed, "build_failed", "the build failed: %s", failed)
	case !done:
		return clierr.New(clierr.ExitRetryable, "disconnected", "lost the build's events; it may still be running: bree environments builds %s", name)
	}
	return nil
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

func size(n int64) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MiB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KiB", float64(n)/(1<<10))
	}
	return fmt.Sprintf("%d B", n)
}

type build struct {
	ID         string         `json:"id"`
	Status     string         `json:"status"`
	Tree       string         `json:"tree"`
	Steps      map[string]any `json:"steps"`
	WarmTag    string         `json:"warm_tag"`
	Error      string         `json:"error"`
	InsertedAt string         `json:"inserted_at"`
	FinishedAt string         `json:"finished_at"`
}

func envBuildsCmd(app *App) *cobra.Command {
	return &cobra.Command{
		Use:   "builds <name>",
		Short: "List an environment's recent builds",
		Args:  usageArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := app.orgClient(cmd.Context())
			if err != nil {
				return err
			}
			var r struct {
				Builds []build `json:"builds"`
			}
			if err := c.Get(cmd.Context(), "/environments/"+args[0]+"/builds", &r); err != nil {
				return api.CLIError(err)
			}
			if app.Out.JSON {
				app.Out.Object("builds", r.Builds, map[string]any{"next_cursor": nil})
				return nil
			}
			if len(r.Builds) == 0 {
				app.Out.Printf("No builds. Build it: bree environments build %s\n", args[0])
				return nil
			}
			rows := make([][]string, len(r.Builds))
			for i, b := range r.Builds {
				status := b.Status
				if b.Error != "" {
					status += ": " + strings.SplitN(b.Error, "\n", 2)[0]
				}
				rows[i] = []string{b.ID, b.InsertedAt, status}
			}
			sort.SliceStable(rows, func(i, j int) bool { return rows[i][1] > rows[j][1] })
			app.Out.Table([]string{"build", "started", "status"}, rows)
			return nil
		},
	}
}
