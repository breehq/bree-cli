package cli

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/spf13/cobra"

	"github.com/breehq/bree-cli/internal/clierr"
)

type appsCore struct {
	mu     sync.Mutex
	core   *fakeCore
	bodies map[string]map[string]any
}

func (n *appsCore) handler(t *testing.T) http.Handler {
	rest := n.core.handler(t)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		if !strings.HasPrefix(p, "/api/v0/apps") && !strings.HasPrefix(p, "/api/v0/approvals") {
			rest.ServeHTTP(w, r)
			return
		}
		n.mu.Lock()
		defer n.mu.Unlock()
		var body map[string]any
		json.NewDecoder(r.Body).Decode(&body)
		n.bodies[r.Method+" "+p] = body
		reply := func(status int, v any) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			json.NewEncoder(w).Encode(v)
		}
		app := map[string]any{"id": "p1", "name": "crm", "scope": "organization", "jwks_url": "https://crm.example/jwks.json",
			"keys": []string{"k1"}, "mcp_url": "https://crm.example/mcp", "profiles": []string{}, "link_email_domains": []string{},
			"disabled_at": nil, "created_at": "2026-12-22T00:00:00Z",
			"access": map[string]any{"tools": []string{"get_record", "add_note"}, "tools_without_asking": []string{"get_record"},
				"unattended_tools": []string{}, "enabled_by": "Ada", "enabled_at": "2026-12-22T00:00:00Z"}}
		withheld := map[string]any{"id": "a9", "kind": "tool_call", "status": "pending", "title": "crm__add_note", "summary": "",
			"details": nil, "withheld": true, "context": map[string]any{"agent_kind": "front", "surface": "app:crm"},
			"deciders": "person", "may_decide": false, "options": []string{}, "created_at": "2026-12-22T00:00:00Z"}
		switch r.Method + " " + p {
		case "GET /api/v0/apps":
			reply(200, map[string]any{"apps": []any{app}})
		case "POST /api/v0/apps":
			reply(201, map[string]any{"app": app})
		case "GET /api/v0/apps/crm", "PATCH /api/v0/apps/crm", "PUT /api/v0/apps/crm/access", "DELETE /api/v0/apps/crm/access",
			"POST /api/v0/apps/crm/disable", "POST /api/v0/apps/crm/enable":
			reply(200, map[string]any{"app": app})
		case "PATCH /api/v0/apps/theirs":
			reply(403, map[string]string{"error": "forbidden", "message": "only an instance admin can change it"})
		case "GET /api/v0/approvals/a9":
			reply(200, map[string]any{"approval": withheld})
		case "GET /api/v0/approvals":
			reply(200, map[string]any{"approvals": []any{withheld}})
		default:
			reply(404, map[string]string{"error": "not_found", "message": "nothing here"})
		}
	})
}

func setupApps(t *testing.T) *appsCore {
	t.Helper()
	n := &appsCore{core: &fakeCore{orgs: []map[string]string{{"slug": "acme"}}}, bodies: map[string]map[string]any{}}
	srv := setup(t, n)
	if r := run(t, "auth", "login", "--server", srv.URL); r.code != 0 {
		t.Fatalf("login: %d %s", r.code, r.err)
	}
	return n
}

func sentBody(n *appsCore, request string) string {
	b, _ := json.Marshal(n.bodies[request])
	return string(b)
}

func TestAppsListAndShow(t *testing.T) {
	setupApps(t)

	r := run(t, "apps", "list")
	if r.code != 0 || lines(t, r.stdout)[0]["apps"].([]any)[0].(map[string]any)["name"] != "crm" {
		t.Fatalf("list: %d %s %s", r.code, r.stdout, r.err)
	}
	r = run(t, "apps", "show", "crm")
	got := lines(t, r.stdout)[0]
	if r.code != 0 || got["org"] != "acme" || got["app"].(map[string]any)["access"].(map[string]any)["enabled_by"] != "Ada" {
		t.Fatalf("show: %d %s", r.code, r.stdout)
	}
	if r := run(t, "apps", "show", "nope"); r.code != clierr.ExitNotFound {
		t.Errorf("show of an unknown app: %d %s", r.code, r.stdout)
	}
}

func TestAppsAddSendsItsRegistration(t *testing.T) {
	n := setupApps(t)

	r := run(t, "apps", "add", "crm", "--jwks-url", "https://crm.example/jwks.json", "--mcp-url", "https://crm.example/mcp",
		"--tool", "get_record", "--tool", "add_note", "--no-ask", "get_record", "--unattended", "get_record", "--agent-profile", "support")
	if r.code != 0 || lines(t, r.stdout)[0]["result"] != "created" {
		t.Fatalf("add: %d %s %s", r.code, r.stdout, r.err)
	}
	want := `{"jwks_url":"https://crm.example/jwks.json","mcp_url":"https://crm.example/mcp","name":"crm","profiles":["support"],"tools":["get_record","add_note"],"tools_without_asking":["get_record"],"unattended_tools":["get_record"]}`
	if got := sentBody(n, "POST /api/v0/apps"); got != want {
		t.Errorf("add body: %s", got)
	}

	keys := filepath.Join(t.TempDir(), "keys.json")
	if err := os.WriteFile(keys, []byte(`{"keys":[{"kid":"k1"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	r = run(t, "apps", "add", "desk", "--instance", "--jwks-file", keys, "--mcp-url", "https://desk.example/mcp")
	if got := sentBody(n, "POST /api/v0/apps"); r.code != 0 || got != `{"instance":true,"jwks":{"keys":[{"kid":"k1"}]},"mcp_url":"https://desk.example/mcp","name":"desk"}` {
		t.Errorf("add from a file: %d %s %s", r.code, r.err, got)
	}

	notJSON := filepath.Join(t.TempDir(), "keys.pem")
	if err := os.WriteFile(notJSON, []byte("-----BEGIN PUBLIC KEY-----"), 0o600); err != nil {
		t.Fatal(err)
	}
	base := []string{"apps", "add", "x", "--mcp-url", "https://x.example/mcp"}
	for _, args := range [][]string{
		base,
		{"apps", "add", "x", "--jwks-url", "https://x.example/jwks"},
		append(base, "--jwks-url", "https://x.example/jwks", "--jwks-file", keys),
		append(base, "--jwks-file", notJSON),
		append(base, "--jwks-file", keys+".missing"),
		append(base, "--jwks-url", "https://x.example/jwks", "--instance", "--tool", "t"),
	} {
		if r := run(t, args...); r.code != clierr.ExitUsage {
			t.Errorf("%v: %d %s", args, r.code, r.err)
		}
	}
}

func TestAppsUpdateSendsOnlyWhatChangedAndClearsAList(t *testing.T) {
	n := setupApps(t)

	if r := run(t, "apps", "update", "crm", "--mcp-url", "https://new.example/mcp", "--link-email-domain", "example.com"); r.code != 0 {
		t.Fatalf("update: %d %s", r.code, r.err)
	}
	if got := sentBody(n, "PATCH /api/v0/apps/crm"); got != `{"link_email_domains":["example.com"],"mcp_url":"https://new.example/mcp"}` {
		t.Errorf("update body: %s", got)
	}
	if r := run(t, "apps", "update", "crm", "--link-email-domain", "", "--agent-profile", ""); r.code != 0 {
		t.Fatalf("clear: %d %s", r.code, r.err)
	}
	if got := sentBody(n, "PATCH /api/v0/apps/crm"); got != `{"link_email_domains":[],"profiles":[]}` {
		t.Errorf("clearing body: %s", got)
	}
	if r := run(t, "apps", "update", "crm"); r.code != clierr.ExitUsage {
		t.Errorf("update of nothing: %d", r.code)
	}
	if r := run(t, "apps", "update", "theirs", "--agent-profile", "p"); r.code != clierr.ExitForbidden {
		t.Errorf("update refused by the core: %d %s", r.code, r.stdout)
	}
	if r := run(t, "apps", "update", "crm", "--tool", "t"); r.code != clierr.ExitUsage {
		t.Errorf("update of the tool lists, which access set changes: %d", r.code)
	}
}

func TestAppsAccessAndEnableDisable(t *testing.T) {
	n := setupApps(t)

	r := run(t, "apps", "access", "set", "crm", "--tool", "get_record")
	if r.code != 0 || lines(t, r.stdout)[0]["result"] != "updated" {
		t.Fatalf("access set: %d %s %s", r.code, r.stdout, r.err)
	}
	if got := sentBody(n, "PUT /api/v0/apps/crm/access"); got != `{"tools":["get_record"],"tools_without_asking":[],"unattended_tools":[]}` {
		t.Errorf("access body: %s", got)
	}
	if r := run(t, "apps", "access", "set", "crm"); r.code != clierr.ExitUsage {
		t.Errorf("access set of nothing would empty every list: %d", r.code)
	}
	for args, want := range map[string]string{"access off": "off", "disable": "disabled", "enable": "enabled"} {
		r := run(t, append(append([]string{"apps"}, strings.Fields(args)...), "crm")...)
		if r.code != 0 || lines(t, r.stdout)[0]["result"] != want {
			t.Errorf("%s: %d %s %s", args, r.code, r.stdout, r.err)
		}
	}
	for _, request := range []string{"DELETE /api/v0/apps/crm/access", "POST /api/v0/apps/crm/disable", "POST /api/v0/apps/crm/enable"} {
		if _, ok := n.bodies[request]; !ok {
			t.Errorf("never sent %s", request)
		}
	}
}

func TestAnAppShowsWhatItMayDo(t *testing.T) {
	app, out := textApp()
	a := connectedApp{Name: "crm", Scope: "organization", Keys: []string{"k1"}, MCPURL: "https://crm.example/mcp",
		Access: &appAccess{Tools: []string{"get_record", "add_note"}, ToolsWithoutAsking: []string{"get_record"}, EnabledBy: "Ada"}}
	showApp(app, "acme", a)
	for _, want := range []string{"Asks the person first:    add_note\n", "Runs without asking:      get_record\n", "Runs with nobody present: none\n", "registered with the app (k1)"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("missing %q in:\n%s", want, out.String())
		}
	}

	app, out = textApp()
	when := "2026-12-22T00:00:00Z"
	showApp(app, "acme", connectedApp{Name: "desk", Scope: "instance", DisabledAt: &when})
	for _, want := range []string{"Disabled 2026-12-22: it has no access", "Off in acme", "bree apps access set desk"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("missing %q in:\n%s", want, out.String())
		}
	}
}

func TestAWithheldApprovalSaysSo(t *testing.T) {
	setupApps(t)

	r := run(t, "approvals", "show", "a9")
	got := lines(t, r.stdout)[0]["approval"].(map[string]any)
	if r.code != 0 || got["withheld"] != true || got["details"] != nil {
		t.Fatalf("show: %d %s", r.code, r.stdout)
	}

	app, out := textApp()
	showApproval(app, approvalView{ID: "a9", Title: "crm__add_note", Status: "pending", Withheld: true})
	if !strings.Contains(out.String(), "Text withheld: this is from an app's conversation") {
		t.Errorf("show doesn't say the text is withheld:\n%s", out.String())
	}
}

func TestNoCommandShadowsAGlobalFlag(t *testing.T) {
	var walk func(*cobra.Command)
	seen := 0
	walk = func(cmd *cobra.Command) {
		for _, c := range cmd.Commands() {
			seen++
			for _, name := range []string{"profile", "org", "json"} {
				if c.Flags().Lookup(name) != nil || c.PersistentFlags().Lookup(name) != nil {
					t.Errorf("%s has its own --%s, hiding the global one", c.CommandPath(), name)
				}
			}
			walk(c)
		}
	}
	walk(newRoot(&App{}))
	if seen < 50 {
		t.Errorf("walked only %d commands", seen)
	}
}
