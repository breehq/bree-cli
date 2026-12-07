package cli

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/breehq/bree-cli/internal/api"
	"github.com/breehq/bree-cli/internal/clierr"
	"github.com/breehq/bree-cli/internal/config"
	"github.com/breehq/bree-cli/internal/credentials"
	"github.com/breehq/bree-cli/internal/deviceflow"
	"github.com/breehq/bree-cli/internal/output"
)

// App is what every command shares: flags, config, credentials and output.
type App struct {
	Out   *output.Printer
	Cfg   *config.Config
	Creds *credentials.Store
	HTTP  *http.Client
	Stdin io.Reader

	ProfileFlag string
	OrgFlag     string
	JSON        bool

	// statusShown is whether the terminal's last line is a status that the next output replaces.
	statusShown bool
}

// status shows s on a line that the next status, or any output, replaces.
// People see it; programs, which get JSON, don't.
func (a *App) status(s string) {
	if a.Out.JSON {
		return
	}
	fmt.Fprintf(a.Out.Out, "\r\033[K%s", a.Out.Dim(s))
	a.statusShown = true
}

func (a *App) clearStatus() {
	if a.statusShown {
		fmt.Fprint(a.Out.Out, "\r\033[K")
		a.statusShown = false
	}
}

// profileName picks the profile: --profile, then $BREE_PROFILE, then the current one.
func (a *App) profileName() string {
	if a.ProfileFlag != "" {
		return a.ProfileFlag
	}
	if p := os.Getenv("BREE_PROFILE"); p != "" {
		return p
	}
	return a.Cfg.CurrentProfile
}

func (a *App) profile() (string, *config.Profile, error) {
	name := a.profileName()
	if name == "" {
		return "", nil, clierr.NotSignedIn("not signed in; run: bree auth login --server <url>")
	}
	p, ok := a.Cfg.Profiles[name]
	if !ok {
		return "", nil, clierr.Usage("no profile %q; see: bree profile list", name)
	}
	// $BREE_SERVER sends this run's requests elsewhere, such as a proxy in front of the same core.
	if s := os.Getenv("BREE_SERVER"); s != "" {
		o := *p
		o.Server = s
		return name, &o, nil
	}
	return name, p, nil
}

// session supplies tokens and refreshes them, saving the new pair (design C4).
type session struct {
	app     *App
	profile string
	server  string
	tokens  *credentials.Tokens
	source  credentials.Source
}

func (s *session) AccessToken() string { return s.tokens.AccessToken }

func (s *session) Refresh(ctx context.Context) (bool, error) {
	if s.source == credentials.SourceEnv || s.tokens.RefreshToken == "" {
		return false, nil
	}
	t, err := (&deviceflow.Client{Server: s.server, HTTP: s.app.HTTP}).Refresh(ctx, s.tokens.RefreshToken)
	if err != nil {
		return false, err
	}
	s.tokens = t.Tokens()
	if _, err := s.app.Creds.Save(s.profile, s.tokens); err != nil {
		return false, fmt.Errorf("saving refreshed credentials: %w", err)
	}
	return true, nil
}

// staticSession is a token that was just issued, so there's nothing to refresh.
type staticSession string

func (s staticSession) AccessToken() string                   { return string(s) }
func (s staticSession) Refresh(context.Context) (bool, error) { return false, nil }

// client returns an API client for the profile, signed in.
func (a *App) client(ctx context.Context) (*api.Client, *session, error) {
	name, p, err := a.profile()
	if err != nil {
		return nil, nil, err
	}
	tokens, source, err := a.Creds.Load(name)
	if err != nil {
		return nil, nil, err
	}
	if tokens == nil {
		return nil, nil, clierr.NotSignedIn("not signed in to %s; run: bree auth login --profile %s", p.Server, name)
	}
	s := &session{app: a, profile: name, server: p.Server, tokens: tokens, source: source}
	if source != credentials.SourceEnv && !tokens.ExpiresAt.IsZero() && time.Until(tokens.ExpiresAt) < 30*time.Second {
		if _, err := s.Refresh(ctx); err != nil {
			return nil, nil, err
		}
	}
	return &api.Client{Server: p.Server, Session: s, HTTP: a.HTTP}, s, nil
}

type membership struct {
	ID     string `json:"id"`
	Slug   string `json:"slug"`
	Name   string `json:"name"`
	Role   string `json:"role"`
	Handle string `json:"handle"`
}

// orgClient returns a client for commands that act in an organization. The
// organization is --org, then $BREE_ORG, then the profile's, then the only one
// the person belongs to (design O4).
func (a *App) orgClient(ctx context.Context) (*api.Client, error) {
	c, _, err := a.client(ctx)
	if err != nil {
		return nil, err
	}
	_, p, _ := a.profile()
	switch {
	case a.OrgFlag != "":
		c.Org = a.OrgFlag
	case os.Getenv("BREE_ORG") != "":
		c.Org = os.Getenv("BREE_ORG")
	case p.Org != "":
		c.Org = p.Org
	default:
		var r struct {
			Organizations []membership `json:"organizations"`
		}
		if err := c.Get(ctx, "/orgs", &r); err != nil {
			return nil, api.CLIError(err)
		}
		switch len(r.Organizations) {
		case 0:
			return nil, clierr.New(clierr.ExitNotFound, "no_organization",
				"you aren't a member of any organization yet; create one (bree orgs create) or accept an invitation (bree invites received)")
		case 1:
			c.Org = r.Organizations[0].Slug
		default:
			slugs := make([]string, len(r.Organizations))
			for i, o := range r.Organizations {
				slugs[i] = o.Slug
			}
			return nil, clierr.Usage("you're in several organizations (%s); choose one with --org, or: bree orgs use <slug>", strings.Join(slugs, ", "))
		}
	}
	return c, nil
}
