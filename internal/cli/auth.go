package cli

import (
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/breehq/bree-cli/internal/api"
	"github.com/breehq/bree-cli/internal/browser"
	"github.com/breehq/bree-cli/internal/clierr"
	"github.com/breehq/bree-cli/internal/config"
	"github.com/breehq/bree-cli/internal/credentials"
	"github.com/breehq/bree-cli/internal/deviceflow"
	"github.com/breehq/bree-cli/internal/version"
	"github.com/spf13/cobra"
)

func authCmd(app *App) *cobra.Command {
	cmd := &cobra.Command{Use: "auth", Short: "Sign in, sign out, and see who you're signed in as"}
	cmd.AddCommand(
		loginCmd(app, false),
		loginCmd(app, true),
		statusCmd(app),
		logoutCmd(app),
		sessionsCmd(app),
		authLinkCmd(app),
	)
	return cmd
}

type loginFlags struct {
	server    string
	write     bool
	setup     bool
	setupCode string
	noBrowser bool
}

func loginCmd(app *App, signup bool) *cobra.Command {
	var f loginFlags
	cmd := &cobra.Command{
		Use:   "login",
		Short: "Sign in to a Bree server in your browser",
		Long: `Sign in to a Bree server. The CLI shows a code and opens your browser,
where you sign in, check the code and approve.

A plain sign-in can read. Add --write to act (send messages, steer tasks), or
--setup to also manage organizations and invitations.

In scripts and agents, add --json: the sign-in link arrives as an "authorize"
event, and "logged_in" follows when a person approves.`,
		Example: `  bree auth login --server https://bree.example.com
  bree auth login --write
  bree auth login --setup --json`,
		Args: usageArgs(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, _ []string) error { return login(cmd, app, f, signup) },
	}
	if signup {
		cmd.Use = "signup"
		cmd.Short = "Create your Bree account in your browser"
		cmd.Long = `Create your account on a Bree server and sign in.

Signup is by invitation: ask an owner to invite your email first. On a fresh
install, the person who runs the server has a setup code instead; signing up
with it makes you the install's admin.

Your account can act (--write) by default.`
		cmd.Example = `  bree auth signup --server https://bree.example.com
  bree auth signup --server https://bree.example.com --setup-code BCDF-GHJK-LMNP`
	}
	cmd.Flags().StringVar(&f.server, "server", "", "Bree server URL")
	cmd.Flags().BoolVar(&f.write, "write", signup, "allow acting: send messages, steer and cancel tasks")
	cmd.Flags().BoolVar(&f.setup, "setup", false, "allow managing organizations, members and invitations")
	cmd.Flags().StringVar(&f.setupCode, "setup-code", "", "the install's one-time setup code (fresh installs only)")
	cmd.Flags().BoolVar(&f.noBrowser, "no-browser", false, "don't open a browser; print the link")
	return cmd
}

func login(cmd *cobra.Command, app *App, f loginFlags, signup bool) error {
	ctx := cmd.Context()
	name, server, err := loginTarget(app, f.server)
	if err != nil {
		return err
	}

	var scopes []string
	if f.write || f.setup {
		scopes = append(scopes, "write")
	}
	if f.setup || f.setupCode != "" {
		scopes = append(scopes, "setup")
	}
	host, _ := os.Hostname()
	if host == "" {
		host = "unknown host"
	}

	df := &deviceflow.Client{Server: server, HTTP: app.HTTP}
	auth, err := df.Start(ctx, deviceflow.Request{
		ClientLabel: fmt.Sprintf("bree %s on %s", version.Version, host),
		Scopes:      scopes,
		SetupCode:   f.setupCode,
	})
	if err != nil {
		ce := clierr.From(api.CLIError(err))
		if ce.Code == "unreachable" && !strings.Contains(f.server, "://") {
			ce.Message += fmt.Sprintf("\nIf the server uses plain HTTP, say so: --server http://%s", f.server)
		}
		return ce
	}

	opened := false
	why := "--no-browser"
	if !f.noBrowser {
		if why = browser.Disabled(); why == "" {
			opened = browser.Open(auth.VerificationURIComplete)
			if !opened {
				why = "it didn't start"
			}
		}
	}

	if app.Out.JSON {
		app.Out.Event("authorize", map[string]any{
			"url":              auth.VerificationURIComplete,
			"verification_uri": auth.VerificationURI,
			"user_code":        auth.UserCode,
			"expires_in":       auth.ExpiresIn,
			"browser_opened":   opened,
		})
	} else {
		verb := "sign in"
		if signup {
			verb = "create your account"
		}
		app.Out.Note("To %s, open this link and check that it shows the code %s:", verb, app.Out.Bold(auth.UserCode))
		app.Out.Note("")
		app.Out.Note("  %s", auth.VerificationURIComplete)
		app.Out.Note("")
		if opened {
			app.Out.Note("%s", app.Out.Dim("Opened it in your browser. Waiting for you to approve…"))
		} else {
			app.Out.Note("%s", app.Out.Dim(fmt.Sprintf("Not opening a browser (%s). Waiting for you to approve…", why)))
		}
	}

	tokens, err := df.Wait(ctx, auth, func() {
		if app.Out.JSON {
			app.Out.Event("heartbeat", map[string]any{"waiting_for": "approval"})
		}
	})
	if err != nil {
		return err
	}

	store, err := app.Creds.Save(name, tokens.Tokens())
	if err != nil {
		return fmt.Errorf("saving credentials: %w", err)
	}

	fresh := &api.Client{Server: server, Session: staticSession(tokens.AccessToken), HTTP: app.HTTP}
	me, err := fetchMe(ctx, fresh)
	if err != nil {
		return api.CLIError(err)
	}

	p := app.Cfg.Profiles[name]
	if p == nil {
		p = &config.Profile{Server: server}
		app.Cfg.Profiles[name] = p
	}
	p.User = me.User.Name
	becameCurrent := false
	if app.Cfg.CurrentProfile == "" {
		app.Cfg.CurrentProfile = name
		becameCurrent = true
	}
	if err := app.Cfg.Save(); err != nil {
		return err
	}

	invites, _ := fetchReceived(ctx, fresh)

	if app.Out.JSON {
		app.Out.Event("logged_in", map[string]any{
			"profile":          name,
			"server":           server,
			"user":             me.User,
			"emails":           me.Emails,
			"scopes":           strings.Fields(tokens.Scope),
			"instance_admin":   me.InstanceAdmin,
			"memberships":      me.Memberships,
			"invitations":      len(invites),
			"credential_store": store,
		})
		return nil
	}

	app.Out.Println()
	app.Out.Printf("Signed in to %s as %s%s.\n", server, app.Out.Bold(me.User.Name), emailSuffix(me.Emails))
	app.Out.Printf("Profile %s · access: %s\n", app.Out.Bold(name), strings.ReplaceAll(tokens.Scope, " ", ", "))
	if !becameCurrent && app.Cfg.CurrentProfile != name {
		app.Out.Printf("Your current profile is still %s. Switch with: bree profile use %s\n", app.Cfg.CurrentProfile, name)
	}
	nextSteps(app, me, len(invites))
	return nil
}

func emailSuffix(emails []string) string {
	if len(emails) == 0 {
		return ""
	}
	return " (" + emails[0] + ")"
}

func nextSteps(app *App, me *meResponse, invitations int) {
	switch {
	case invitations > 0:
		if invitations == 1 {
			app.Out.Println("\nYou have an invitation. Join with: bree invites accept")
		} else {
			app.Out.Printf("\nYou have %d invitations. See them with: bree invites received\n", invitations)
		}
	case len(me.Memberships) == 0 && me.InstanceAdmin:
		app.Out.Println("\nYou're an admin of this install. Next, create your organization:")
		app.Out.Println("  bree orgs create --name \"Acme\" --slug acme")
	case len(me.Memberships) == 0:
		app.Out.Println("\nYou aren't in an organization yet. Ask an owner to invite you: bree invites create --email <you>")
	}
}

// loginTarget picks the profile to sign in to: --profile, or the profile for
// --server, or a new one named after the server. It never changes the current profile.
func loginTarget(app *App, serverFlag string) (string, string, error) {
	var server string
	if serverFlag != "" {
		s, err := config.NormalizeServer(serverFlag)
		if err != nil {
			return "", "", clierr.Usage("%v", err)
		}
		server = s
	}
	name := app.profileName()
	if app.ProfileFlag == "" && server != "" {
		name = app.Cfg.ProfileForServer(server)
		if name == "" {
			name = freeName(app.Cfg, config.DefaultName(server))
		}
	}
	if p, ok := app.Cfg.Profiles[name]; ok && name != "" {
		if server != "" && server != p.Server {
			return "", "", clierr.Usage("profile %q is for %s; choose another with --profile", name, p.Server)
		}
		return name, p.Server, nil
	}
	if server == "" {
		return "", "", clierr.Usage("which server? run: bree auth login --server <url>")
	}
	if name == "" {
		name = freeName(app.Cfg, config.DefaultName(server))
	}
	return name, server, nil
}

func freeName(cfg *config.Config, base string) string {
	name := base
	for i := 2; cfg.Profiles[name] != nil; i++ {
		name = fmt.Sprintf("%s-%d", base, i)
	}
	return name
}

type meResponse struct {
	User struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	} `json:"user"`
	WebURL        string       `json:"web_url"`
	Emails        []string     `json:"emails"`
	Identities    []any        `json:"identities"`
	InstanceAdmin bool         `json:"instance_admin"`
	Memberships   []membership `json:"memberships"`
	Session       struct {
		ID        string   `json:"id"`
		Client    string   `json:"client"`
		Scopes    []string `json:"scopes"`
		ExpiresAt string   `json:"expires_at"`
	} `json:"session"`
}

// webURL is where a browser reaches the server: its public URL, which can differ
// from the address this CLI uses.
func webURL(ctx context.Context, c *api.Client, server string) string {
	if me, err := fetchMe(ctx, c); err == nil && me.WebURL != "" {
		return strings.TrimRight(me.WebURL, "/")
	}
	return strings.TrimRight(server, "/")
}

func fetchMe(ctx context.Context, c *api.Client) (*meResponse, error) {
	var me meResponse
	return &me, c.Get(ctx, "/me", &me)
}

func statusCmd(app *App) *cobra.Command {
	return &cobra.Command{
		Use:   "status",
		Short: "Show who you're signed in as, and where",
		Args:  usageArgs(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, _ []string) error {
			name, p, err := app.profile()
			if err != nil {
				return err
			}
			c, s, err := app.client(cmd.Context())
			if err != nil {
				return err
			}
			me, err := fetchMe(cmd.Context(), c)
			if err != nil {
				return api.CLIError(err)
			}
			if app.Out.JSON {
				app.Out.Object("status", map[string]any{
					"profile":        name,
					"server":         p.Server,
					"org":            p.Org,
					"token_source":   s.source,
					"user":           me.User,
					"emails":         me.Emails,
					"instance_admin": me.InstanceAdmin,
					"memberships":    me.Memberships,
					"scopes":         me.Session.Scopes,
				}, nil)
				return nil
			}
			app.Out.Printf("%s%s\n", app.Out.Bold(me.User.Name), emailSuffix(me.Emails))
			app.Out.Printf("Server     %s (profile %s)\n", p.Server, name)
			app.Out.Printf("Access     %s\n", strings.Join(me.Session.Scopes, ", "))
			app.Out.Printf("Token      from the %s\n", s.source)
			if me.InstanceAdmin {
				app.Out.Println("Admin      of this install")
			}
			if len(me.Memberships) == 0 {
				app.Out.Println("Orgs       none yet")
			}
			for i, m := range me.Memberships {
				label := "Orgs"
				if i > 0 {
					label = ""
				}
				marker := ""
				if m.Slug == p.Org {
					marker = " (default)"
				}
				app.Out.Printf("%-10s %s · %s as @%s%s\n", label, m.Slug, m.Role, m.Handle, marker)
			}
			return nil
		},
	}
}

func logoutCmd(app *App) *cobra.Command {
	var dryRun bool
	cmd := &cobra.Command{
		Use:   "logout",
		Short: "Sign out: end this session on the server and forget its token",
		Args:  usageArgs(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, _ []string) error {
			name, p, err := app.profile()
			if err != nil {
				return err
			}
			tokens, source, err := app.Creds.Load(name)
			if err != nil {
				return err
			}
			if source == credentials.SourceEnv {
				return clierr.Usage("the token comes from BREE_TOKEN, which bree didn't store; unset it instead")
			}
			if tokens == nil {
				return clierr.NotSignedIn("profile %s isn't signed in", name)
			}
			if !dryRun {
				revokeWith := tokens.RefreshToken
				if revokeWith == "" {
					revokeWith = tokens.AccessToken
				}
				if err := (&deviceflow.Client{Server: p.Server, HTTP: app.HTTP}).Revoke(cmd.Context(), revokeWith); err != nil {
					app.Out.Note("Warning: couldn't end the session on the server (%v); revoke it later with: bree auth sessions revoke", err)
				}
				if err := app.Creds.Delete(name); err != nil {
					return err
				}
				p.User = ""
				if err := app.Cfg.Save(); err != nil {
					return err
				}
			}
			if app.Out.JSON {
				app.Out.Object("profile", name, map[string]any{"result": "signed_out", "dry_run": dryRun})
				return nil
			}
			if dryRun {
				app.Out.Printf("Would sign out of %s (profile %s).\n", p.Server, name)
			} else {
				app.Out.Printf("Signed out of %s (profile %s).\n", p.Server, name)
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "show what would happen without doing it")
	return cmd
}

type sessionInfo struct {
	ID         string   `json:"id"`
	Client     string   `json:"client"`
	Scopes     []string `json:"scopes"`
	CreatedAt  string   `json:"created_at"`
	LastUsedAt *string  `json:"last_used_at"`
	ExpiresAt  string   `json:"expires_at"`
	Current    bool     `json:"current"`
}

func sessionsCmd(app *App) *cobra.Command {
	cmd := &cobra.Command{Use: "sessions", Short: "See and end your signed-in sessions"}
	cmd.AddCommand(&cobra.Command{
		Use:   "list",
		Short: "List your active sessions, on every device",
		Args:  usageArgs(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, _, err := app.client(cmd.Context())
			if err != nil {
				return err
			}
			var r struct {
				Sessions []sessionInfo `json:"sessions"`
			}
			if err := c.Get(cmd.Context(), "/me/sessions", &r); err != nil {
				return api.CLIError(err)
			}
			if app.Out.JSON {
				app.Out.Object("sessions", r.Sessions, map[string]any{"next_cursor": nil})
				return nil
			}
			rows := make([][]string, len(r.Sessions))
			for i, s := range r.Sessions {
				client := s.Client
				if s.Current {
					client += " (this one)"
				}
				rows[i] = []string{s.ID, client, strings.Join(s.Scopes, ","), day(s.CreatedAt)}
			}
			app.Out.Table([]string{"id", "client", "access", "since"}, rows)
			return nil
		},
	}, &cobra.Command{
		Use:   "revoke <id>",
		Short: "End a session; that device must sign in again",
		Args:  usageArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, _, err := app.client(cmd.Context())
			if err != nil {
				return err
			}
			var r struct {
				Session sessionInfo `json:"session"`
			}
			if err := c.Delete(cmd.Context(), "/me/sessions/"+args[0], &r); err != nil {
				return api.CLIError(err)
			}
			if app.Out.JSON {
				app.Out.Object("session", r.Session, map[string]any{"result": "revoked", "dry_run": false})
				return nil
			}
			app.Out.Printf("Ended the session for %s.\n", r.Session.Client)
			return nil
		},
	})
	return cmd
}

func day(ts string) string {
	if len(ts) >= 10 {
		return ts[:10]
	}
	return ts
}
