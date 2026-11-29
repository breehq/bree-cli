package cli

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"io"
	"net/url"
	"os"
	"sort"
	"strings"

	"github.com/benjaminwood/bree-cli/internal/api"
	"github.com/benjaminwood/bree-cli/internal/clierr"
	"github.com/benjaminwood/bree-cli/internal/redact"
	"github.com/spf13/cobra"
	"golang.org/x/term"
)

type secret struct {
	Name  string `json:"name"`
	Kind  string `json:"kind"`
	Model *struct {
		Harness string `json:"harness"`
	} `json:"model"`
	Version   int            `json:"version"`
	Grant     map[string]any `json:"grant"`
	UpdatedAt string         `json:"updated_at"`
}

// grantFlags are what may use a secret (ADR 0025).
type grantFlags struct {
	none                     bool
	mount, anyRef            bool
	egressHosts              []string
	egressFor                []string
	header, prefix, username string
	registries               []string
	registryUser             string
	repositories             []string
}

func (g *grantFlags) bind(cmd *cobra.Command) {
	f := cmd.Flags()
	f.BoolVar(&g.mount, "mount", false, "steps that list it receive it as /run/secrets/<name> (default-branch builds only)")
	f.StringSliceVar(&g.egressHosts, "egress-host", nil, "add it to HTTPS requests to this host (repeat, or *.example.com)")
	f.StringSliceVar(&g.egressFor, "for", nil, "whose requests carry it, with --egress-host: builds, agents, or both")
	f.StringVar(&g.header, "header", "", "the header it's sent in, with --egress-host")
	f.StringVar(&g.prefix, "prefix", "", `what goes before it in the header, such as "Bearer "`)
	f.StringVar(&g.username, "username", "", "send it as basic auth with this username, with --egress-host")
	f.StringSliceVar(&g.registries, "registry", nil, "pull service and base images from this registry with it (repeat)")
	f.StringVar(&g.registryUser, "registry-username", "", "the username for --registry")
	f.StringSliceVar(&g.repositories, "repository", nil, "only builds of this repository may use it (repeat; default: all)")
	f.BoolVar(&g.anyRef, "any-ref", false, "egress and registry use in builds of any branch or task, not only the default branch")
}

func (g *grantFlags) given(cmd *cobra.Command) bool {
	for _, n := range []string{"none", "mount", "egress-host", "for", "header", "prefix", "username", "registry", "registry-username", "repository", "any-ref"} {
		if f := cmd.Flags().Lookup(n); f != nil && f.Changed {
			return true
		}
	}
	return false
}

// grant is the grant to send, or nil to clear it.
func (g *grantFlags) grant() (map[string]any, error) {
	if g.none {
		return nil, nil
	}
	out := map[string]any{}
	if g.mount {
		out["mount"] = true
	}
	if len(g.egressHosts) > 0 {
		if len(g.egressFor) == 0 {
			return nil, clierr.Usage("--egress-host needs --for: builds, agents, or both (--for builds,agents)")
		}
		e := map[string]any{"hosts": g.egressHosts, "for": g.egressFor}
		switch {
		case g.username != "" && g.header == "" && g.prefix == "":
			e["username"] = g.username
		case g.header != "" && g.username == "":
			e["header"] = g.header
			if g.prefix != "" {
				e["prefix"] = g.prefix
			}
		default:
			return nil, clierr.Usage("--egress-host needs --header (and optionally --prefix) or --username")
		}
		out["egress"] = e
	} else if g.header != "" || g.prefix != "" || g.username != "" || len(g.egressFor) > 0 {
		return nil, clierr.Usage("--for, --header, --prefix and --username go with --egress-host")
	}
	if len(g.registries) > 0 {
		if g.registryUser == "" {
			return nil, clierr.Usage("--registry needs --registry-username")
		}
		out["images"] = map[string]any{"registries": g.registries, "username": g.registryUser}
	}
	if len(g.repositories) > 0 {
		out["repositories"] = g.repositories
	}
	if g.anyRef {
		out["refs"] = "any"
	}
	return out, nil
}

func secretsCmd(app *App) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "secrets",
		Short: "Your organization's secrets, for agents and builds",
		Long: `Secrets are stored encrypted in Bree and never shown again. A secret is used
only as its grant says:

  --egress-host --for agents   Bree's egress gateway adds it to agents' HTTPS
                               requests to those hosts; agents never see it
  --egress-host --for builds   the build's egress proxy adds it to steps'
                               HTTPS requests to those hosts
  --mount                      steps that list it in "secrets" read it from
                               /run/secrets/<name>; only default-branch builds
                               receive it, unless an owner approves a build
  --registry                   the builder pulls images from those registries

A secret with no grant is used by nothing.

The model credentials are secrets too, named after their provider:
"bree secrets set anthropic" takes an API key or a Claude token from
"claude setup-token", and "bree secrets set openai" an API key. Their agents
use them; their grant is fixed.`,
	}

	var g grantFlags
	var fromFile string
	set := &cobra.Command{
		Use:   "set <name>",
		Short: "Set a secret's value, and its grant when grant flags are given (owners only)",
		Long: `Set a secret's value. It's read from stdin, never from an argument: at a
terminal you're prompted with input hidden; piped input loses one trailing
newline. --from-file reads a file's exact bytes, for keys and certificates.

Grant flags replace the secret's grant; without any, it keeps the one it has.

Needs the setup scope: bree auth login --setup`,
		Example: `  bree secrets set anthropic
  bree secrets set linear --egress-host api.linear.app --for agents --header Authorization
  bree secrets set npm-token --egress-host registry.npmjs.org --for builds --header Authorization --prefix "Bearer "
  bree secrets set seed-key --mount --repository acme/api
  bree secrets set deploy-key --from-file ~/.ssh/deploy_key --mount
  gh auth token | bree secrets set ghcr --registry ghcr.io --registry-username me`,
		Args: usageArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := app.orgClient(cmd.Context())
			if err != nil {
				return err
			}
			body := map[string]any{}
			if g.given(cmd) {
				grant, err := g.grant()
				if err != nil {
					return err
				}
				body["grant"] = grant
			}
			value, err := app.readSecretBytes(fromFile, "Paste the value of "+args[0]+" (input hidden), then Enter: ")
			if err != nil {
				return err
			}
			body["value_base64"] = base64.StdEncoding.EncodeToString(value)
			return app.putSecret(cmd, c, args[0], body, "Set")
		},
	}
	g.bind(set)
	set.Flags().StringVar(&fromFile, "from-file", "", "read the value from this file, exactly")

	var gg grantFlags
	grant := &cobra.Command{
		Use:   "grant <name>",
		Short: "Change what may use a secret, keeping its value (owners only)",
		Example: `  bree secrets grant npm-token --egress-host registry.npmjs.org --for builds,agents --header Authorization --prefix "Bearer " --any-ref
  bree secrets grant seed-key --none`,
		Args: usageArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			if !gg.given(cmd) {
				return clierr.Usage("give the new grant's flags, or --none to clear it")
			}
			c, err := app.orgClient(cmd.Context())
			if err != nil {
				return err
			}
			g, err := gg.grant()
			if err != nil {
				return err
			}
			return app.putSecret(cmd, c, args[0], map[string]any{"grant": g}, "Granted")
		},
	}
	gg.bind(grant)
	grant.Flags().BoolVar(&gg.none, "none", false, "clear the grant: nothing may use the secret")

	cmd.AddCommand(set, grant, &cobra.Command{
		Use:   "list",
		Short: "List the organization's secrets and their grants (never their values)",
		Args:  usageArgs(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := app.orgClient(cmd.Context())
			if err != nil {
				return err
			}
			var r struct {
				Secrets []secret `json:"secrets"`
			}
			if err := c.Get(cmd.Context(), "/secrets", &r); err != nil {
				return api.CLIError(err)
			}
			if app.Out.JSON {
				app.Out.Object("secrets", r.Secrets, map[string]any{"org": c.Org, "next_cursor": nil})
				return nil
			}
			if len(r.Secrets) == 0 {
				app.Out.Printf("%s has no secrets. An owner can add one: bree secrets set <name>\n", c.Org)
				return nil
			}
			rows := make([][]string, len(r.Secrets))
			for i, s := range r.Secrets {
				rows[i] = []string{s.Name, fmt.Sprint(s.Version), usedBy(s), day(s.UpdatedAt)}
			}
			app.Out.Table([]string{"name", "version", "used by", "set"}, rows)
			return nil
		},
	}, &cobra.Command{
		Use:   "show <name>",
		Short: "Show a secret's version and grant (never its value)",
		Args:  usageArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := app.orgClient(cmd.Context())
			if err != nil {
				return err
			}
			var r struct {
				Secret secret `json:"secret"`
			}
			if err := c.Get(cmd.Context(), "/secrets/"+url.PathEscape(args[0]), &r); err != nil {
				return api.CLIError(err)
			}
			if app.Out.JSON {
				app.Out.Object("secret", r.Secret, map[string]any{"org": c.Org})
				return nil
			}
			app.Out.Printf("%s, version %d, set %s\n%s\n", r.Secret.Name, r.Secret.Version, day(r.Secret.UpdatedAt), detail(r.Secret))
			return nil
		},
	}, &cobra.Command{
		Use:   "remove <name>",
		Short: "Remove a secret (owners only); builds that use it fail",
		Args:  usageArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := app.orgClient(cmd.Context())
			if err != nil {
				return err
			}
			var r struct {
				Secret secret `json:"secret"`
			}
			if err := c.Delete(cmd.Context(), "/secrets/"+url.PathEscape(args[0]), &r); err != nil {
				return api.CLIError(err)
			}
			if app.Out.JSON {
				app.Out.Object("secret", r.Secret, map[string]any{"org": c.Org, "result": "deleted", "dry_run": false})
				return nil
			}
			app.Out.Printf("Removed %s from %s.\n", args[0], c.Org)
			return nil
		},
	})
	return cmd
}

func (a *App) putSecret(cmd *cobra.Command, c *api.Client, name string, body map[string]any, verb string) error {
	var r struct {
		Secret secret `json:"secret"`
		Result string `json:"result"`
	}
	if err := c.Do(cmd.Context(), "PUT", "/secrets/"+url.PathEscape(name), body, &r); err != nil {
		return api.CLIError(err)
	}
	if a.Out.JSON {
		a.Out.Object("secret", r.Secret, map[string]any{"org": c.Org, "result": r.Result, "dry_run": false})
		return nil
	}
	a.Out.Printf("%s %s for %s (version %d).\n%s\n", verb, name, c.Org, r.Secret.Version, detail(r.Secret))
	return nil
}

// readSecretBytes reads a secret from a file exactly, or from stdin: hidden
// at a terminal, piped otherwise less one trailing newline.
func (a *App) readSecretBytes(file, prompt string) ([]byte, error) {
	var value []byte
	switch {
	case file != "":
		b, err := os.ReadFile(file)
		if err != nil {
			return nil, clierr.Usage("%v", err)
		}
		value = b
	default:
		in := a.Stdin
		if in == nil {
			in = os.Stdin
		}
		if f, ok := in.(*os.File); ok && term.IsTerminal(int(f.Fd())) {
			a.Out.Note("%s", prompt)
			b, err := term.ReadPassword(int(f.Fd()))
			if err != nil {
				return nil, err
			}
			value = b
		} else {
			b, err := io.ReadAll(io.LimitReader(in, 64<<10))
			if err != nil {
				return nil, err
			}
			b = bytes.TrimSuffix(b, []byte("\n"))
			value = bytes.TrimSuffix(b, []byte("\r"))
		}
	}
	if len(value) == 0 {
		return nil, clierr.Usage("the value is empty")
	}
	if len(value) >= 4 {
		redact.Register(string(value))
	}
	return value, nil
}

func usedBy(s secret) string {
	if s.Model != nil {
		return s.Model.Harness + " agents (" + kindLabel(s.Kind) + ")"
	}
	return grantSummary(s.Grant)
}

func detail(s secret) string {
	if s.Model != nil {
		return "  the model credential of " + s.Model.Harness + " agents, sent to its API at egress (" + kindLabel(s.Kind) + ")"
	}
	return grantDetail(s.Grant)
}

func grantSummary(g map[string]any) string {
	var uses []string
	if g["mount"] == true {
		uses = append(uses, "mount")
	}
	if e, ok := g["egress"].(map[string]any); ok {
		uses = append(uses, joinAny(e["for"])+" egress "+joinAny(e["hosts"]))
	}
	if i, ok := g["images"].(map[string]any); ok {
		uses = append(uses, "images "+joinAny(i["registries"]))
	}
	if len(uses) == 0 {
		return "nothing"
	}
	return strings.Join(uses, "; ")
}

func grantDetail(g map[string]any) string {
	if len(g) == 0 {
		return "Nothing may use it: give it a grant with bree secrets grant."
	}
	var lines []string
	if g["mount"] == true {
		lines = append(lines, "  mounted at /run/secrets/<name> in steps that list it")
	}
	if e, ok := g["egress"].(map[string]any); ok {
		how := fmt.Sprintf("header %v", e["header"])
		if p, ok := e["prefix"].(string); ok && p != "" {
			how += fmt.Sprintf(" (after %q)", p)
		}
		if u, ok := e["username"].(string); ok {
			how = "basic auth as " + u
		}
		lines = append(lines, "  added to "+joinAny(e["for"])+"' requests to "+joinAny(e["hosts"])+", in "+how)
	}
	if i, ok := g["images"].(map[string]any); ok {
		lines = append(lines, fmt.Sprintf("  pulls images from %s as %v", joinAny(i["registries"]), i["username"]))
	}
	repos := "every repository's"
	if r := joinAny(g["repositories"]); r != "" {
		repos = r + "'s"
	}
	refs := "default-branch builds"
	if g["refs"] == "any" {
		refs = "builds of any branch or task (mounts: default branch only)"
	}
	lines = append(lines, "  for "+repos+" "+refs)
	return strings.Join(lines, "\n")
}

func joinAny(v any) string {
	list, _ := v.([]any)
	out := make([]string, 0, len(list))
	for _, x := range list {
		out = append(out, fmt.Sprint(x))
	}
	sort.Strings(out)
	return strings.Join(out, ", ")
}
