package cli

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/breehq/bree-cli/internal/clierr"
	"github.com/breehq/bree-cli/internal/output"
	"github.com/zalando/go-keyring"
)

// toolsCore answers the MCP server, tool policy and approvals APIs and hands
// everything else to fakeCore.
type toolsCore struct {
	mu      sync.Mutex
	core    *fakeCore
	bodies  map[string]map[string]any
	queries map[string]string
}

func (n *toolsCore) handler(t *testing.T) http.Handler {
	rest := n.core.handler(t)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		if !strings.HasPrefix(p, "/api/v0/mcp-servers") && !strings.HasPrefix(p, "/api/v0/tool-policy") && !strings.HasPrefix(p, "/api/v0/approvals") {
			rest.ServeHTTP(w, r)
			return
		}
		n.mu.Lock()
		defer n.mu.Unlock()
		var body map[string]any
		json.NewDecoder(r.Body).Decode(&body)
		n.bodies[r.Method+" "+p] = body
		n.queries[r.Method+" "+p] = r.URL.RawQuery
		reply := func(status int, v any) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			json.NewEncoder(w).Encode(v)
		}
		server := map[string]any{"id": "s1", "name": "linear", "url": "https://mcp.linear.example/mcp", "auth": "person", "secret": nil,
			"kinds": []string{"front", "task"}, "tools_mode": "inherit", "tools_allowed": []string{}, "protocol_version": "2025-06-18",
			"tools":      []map[string]any{{"name": "linear__create_issue", "description": "Create an issue\nwith details", "input_schema": map[string]any{}}},
			"last_error": "token expired", "oauth": map[string]any{"issuer": "https://auth.linear.example", "client_id": "c1", "registered": true},
			"linked": false, "link_url": "https://bree.example/mcp-servers/link/acme/linear"}
		policy := map[string]any{"policy": map[string]any{
			"settings": map[string]any{"mode": "listed", "allowed": []string{"whoami", "linear__*"}},
			"servers":  []map[string]any{{"name": "linear", "mode": "inherit", "allowed": []string{}}},
			"rules": []map[string]any{{"id": "p1", "tool": "linear__*", "outcome": "ask", "kinds": []string{"task"}, "repositories": []string{},
				"environments": []string{}, "roles": []string{}, "surfaces": []string{}, "extension": true, "approvers": "owners",
				"timeout_seconds": 1800, "specificity": []int{1, 2}}},
			"tools": []map[string]any{{"name": "whoami", "source": "bree"}, {"name": "linear__create_issue", "source": "linear"}},
		}}
		approval := func(status string, decision any) map[string]any {
			return map[string]any{"id": "a1", "kind": "tool_call", "status": status, "title": "linear__create_issue in acme/api",
				"summary": "Create an issue titled Flaky test", "context": map[string]any{"agent_kind": "task", "repository": "acme/api",
					"task": map[string]any{"id": "t1", "title": "Fix CI"}, "recent": []string{"ran: go test ./..."}, "surface": "slack"},
				"for": "Bob", "deciders": "person_or_owners", "may_decide": true, "options": []string{"once", "session"},
				"decision": decision, "expires_at": "2026-12-14T05:10:00Z", "created_at": "2026-12-14T05:00:00Z"}
		}
		switch r.Method + " " + p {
		case "GET /api/v0/mcp-servers":
			reply(200, map[string]any{"servers": []any{server}})
		case "POST /api/v0/mcp-servers":
			s := map[string]any{"id": "s2", "name": body["name"], "url": body["url"], "auth": body["auth"], "kinds": []string{"task"}, "tools": []any{}}
			reply(201, map[string]any{"server": s})
		case "GET /api/v0/mcp-servers/linear", "PATCH /api/v0/mcp-servers/linear", "POST /api/v0/mcp-servers/linear/refresh":
			reply(200, map[string]any{"server": server})
		case "DELETE /api/v0/mcp-servers/linear":
			reply(200, map[string]any{"server": server, "result": "removed"})
		case "GET /api/v0/mcp-servers/linear/authorization":
			reply(200, map[string]any{"authorization": map[string]any{"linked": false, "expires_at": nil, "link_url": "https://bree.example/mcp-servers/link/acme/linear"}})
		case "DELETE /api/v0/mcp-servers/linear/authorization":
			reply(200, map[string]any{"authorization": map[string]any{"linked": false, "expires_at": nil, "link_url": "https://bree.example/mcp-servers/link/acme/linear"}})
		case "POST /api/v0/mcp-servers/down/refresh":
			reply(502, map[string]string{"error": "unreachable", "message": "down answered 503"})
		case "GET /api/v0/tool-policy", "PATCH /api/v0/tool-policy", "PATCH /api/v0/tool-policy/servers/linear":
			reply(200, policy)
		case "POST /api/v0/tool-policy/rules":
			rule := map[string]any{"id": "p2", "specificity": []int{2, 0}}
			for k, v := range body {
				rule[k] = v
			}
			reply(201, map[string]any{"rule": rule})
		case "DELETE /api/v0/tool-policy/rules/p1":
			reply(200, map[string]any{"rule": policy["policy"].(map[string]any)["rules"].([]map[string]any)[0], "result": "removed"})
		case "POST /api/v0/tool-policy/check":
			reply(200, map[string]any{"decision": map[string]any{"outcome": "ask", "rule": policy["policy"].(map[string]any)["rules"].([]map[string]any)[0],
				"why": "rule p1 matches linear__*", "approvers": "owners", "timeout_seconds": 1800}})
		case "GET /api/v0/approvals":
			reply(200, map[string]any{"approvals": []any{approval("pending", nil)}})
		case "GET /api/v0/approvals/a1":
			reply(200, map[string]any{"approval": approval("pending", nil)})
		case "POST /api/v0/approvals/a1/approve":
			option, _ := body["option"].(string)
			if option == "" {
				option = "once"
			}
			reply(200, map[string]any{"approval": approval("approved", option)})
		case "POST /api/v0/approvals/a1/decline":
			reply(200, map[string]any{"approval": approval("declined", nil)})
		case "POST /api/v0/approvals/a2/approve":
			reply(409, map[string]string{"error": "not_pending", "message": "it was already declined"})
		default:
			reply(404, map[string]string{"error": "not_found", "message": "nothing here"})
		}
	})
}

func setupTools(t *testing.T) *toolsCore {
	t.Helper()
	n := &toolsCore{core: &fakeCore{orgs: []map[string]string{{"slug": "acme"}}}, bodies: map[string]map[string]any{}, queries: map[string]string{}}
	keyring.MockInit()
	t.Setenv("BREE_CONFIG_DIR", t.TempDir())
	t.Setenv("BREE_NO_BROWSER", "1")
	t.Setenv("BREE_TOKEN", "")
	t.Setenv("BREE_ORG", "")
	t.Setenv("BREE_PROFILE", "")
	t.Setenv("BREE_SERVER", "")
	srv := httptest.NewServer(n.handler(t))
	t.Cleanup(srv.Close)
	if r := run(t, "auth", "login", "--server", srv.URL); r.code != 0 {
		t.Fatalf("login: %d %s", r.code, r.err)
	}
	return n
}

func textApp() (*App, *bytes.Buffer) {
	var out, errOut bytes.Buffer
	app := &App{}
	app.Out = output.New(&out, &errOut, false)
	app.Out.JSON = false
	return app, &out
}

func TestMCPServersListShowAndRefresh(t *testing.T) {
	setupTools(t)

	r := run(t, "mcp", "list")
	if r.code != 0 || lines(t, r.stdout)[0]["servers"].([]any)[0].(map[string]any)["name"] != "linear" {
		t.Fatalf("list: %d %s %s", r.code, r.stdout, r.err)
	}
	r = run(t, "mcp", "show", "linear")
	got := lines(t, r.stdout)[0]["server"].(map[string]any)
	if r.code != 0 || got["tools"].([]any)[0].(map[string]any)["name"] != "linear__create_issue" || got["linked"] != false {
		t.Fatalf("show: %d %s", r.code, r.stdout)
	}
	if r := run(t, "mcp", "refresh", "linear"); r.code != 0 {
		t.Errorf("refresh: %d %s", r.code, r.err)
	}
	r = run(t, "mcp", "refresh", "down")
	if r.code != clierr.ExitRetryable || lines(t, r.stdout)[0]["error"] != "unreachable" {
		t.Errorf("refresh of a failing server: %d %s", r.code, r.stdout)
	}
}

func TestMCPAddSendsItsAuthAndReadsTheClientSecretFromStdin(t *testing.T) {
	n := setupTools(t)

	r := run(t, "mcp", "add", "sentry", "--url", "https://mcp.sentry.example/mcp", "--auth", "secret", "--secret", "SENTRY_TOKEN",
		"--header", "x-token", "--prefix", "Bearer ", "--kinds", "task")
	if r.code != 0 {
		t.Fatalf("add secret: %d %s", r.code, r.err)
	}
	got, _ := json.Marshal(n.bodies["POST /api/v0/mcp-servers"])
	if string(got) != `{"auth":"secret","header":"x-token","kinds":["task"],"name":"sentry","prefix":"Bearer ","secret":"SENTRY_TOKEN","url":"https://mcp.sentry.example/mcp"}` {
		t.Errorf("add secret body: %s", got)
	}

	r = runWithStdin(t, "client-secret-value\n", "mcp", "add", "internal", "--url", "https://mcp.acme.example/mcp", "--auth", "person",
		"--client-id", "bree", "--client-secret-stdin", "--scopes", "read,write")
	if r.code != 0 || strings.Contains(r.stdout+r.err, "client-secret-value") {
		t.Fatalf("add person: %d %s %s", r.code, r.stdout, r.err)
	}
	b := n.bodies["POST /api/v0/mcp-servers"]
	if b["auth"] != "person" || b["client_id"] != "bree" || b["client_secret"] != "client-secret-value" || len(b["scopes"].([]any)) != 2 {
		t.Errorf("add person body: %v", b)
	}

	r = run(t, "mcp", "add", "docs", "--url", "https://docs.example/mcp")
	if r.code != 0 || n.bodies["POST /api/v0/mcp-servers"]["auth"] != "none" {
		t.Errorf("add with no auth: %d %v", r.code, n.bodies["POST /api/v0/mcp-servers"])
	}

	for _, args := range [][]string{
		{"mcp", "add", "x"},
		{"mcp", "add", "x", "--url", "https://x.example", "--auth", "secret"},
		{"mcp", "add", "x", "--url", "https://x.example", "--secret", "S"},
		{"mcp", "add", "x", "--url", "https://x.example", "--client-id", "c"},
		{"mcp", "add", "x", "--url", "https://x.example", "--auth", "oauth"},
		{"mcp", "update", "linear"},
	} {
		if r := run(t, args...); r.code != clierr.ExitUsage {
			t.Errorf("%v: %d %s", args, r.code, r.err)
		}
	}
}

func TestMCPUpdateSendsOnlyWhatChangedAndRemoveDeletes(t *testing.T) {
	n := setupTools(t)

	if r := run(t, "mcp", "update", "linear", "--kinds", "front", "--url", "https://new.example/mcp"); r.code != 0 {
		t.Fatalf("update: %d %s", r.code, r.err)
	}
	got, _ := json.Marshal(n.bodies["PATCH /api/v0/mcp-servers/linear"])
	if string(got) != `{"kinds":["front"],"url":"https://new.example/mcp"}` {
		t.Errorf("update body: %s", got)
	}
	r := run(t, "mcp", "remove", "linear")
	if r.code != 0 || lines(t, r.stdout)[0]["result"] != "deleted" {
		t.Errorf("remove: %d %s", r.code, r.stdout)
	}
}

func TestMCPLinkPrintsTheLinkAndUnlinkForgetsIt(t *testing.T) {
	n := setupTools(t)

	r := run(t, "mcp", "link", "linear", "--no-browser")
	ev := lines(t, r.stdout)[0]
	if r.code != 0 || ev["event"] != "link" || ev["url"] != "https://bree.example/mcp-servers/link/acme/linear" || ev["browser_opened"] != false {
		t.Fatalf("link: %d %s", r.code, r.stdout)
	}
	if _, ok := n.queries["GET /api/v0/mcp-servers/linear/authorization"]; !ok {
		t.Errorf("link didn't read the authorization")
	}
	r = run(t, "mcp", "unlink", "linear")
	if r.code != 0 || lines(t, r.stdout)[0]["authorization"].(map[string]any)["linked"] != false {
		t.Errorf("unlink: %d %s", r.code, r.stdout)
	}
}

func TestAnMCPServerReadsAsAnOwnerNeedsIt(t *testing.T) {
	app, out := textApp()
	protocol, lastErr, linked := "2025-06-18", "token expired", false
	s := mcpServer{Name: "linear", URL: "https://mcp.linear.example/mcp", Auth: "person", Kinds: []string{"front", "task"},
		ToolsMode: "inherit", ProtocolVersion: &protocol, LastError: &lastErr, Linked: &linked,
		Tools: []mcpTool{{Name: "linear__create_issue", Description: "Create an issue\nwith details"}}}
	showMCPServer(app, s)
	text := out.String()
	for _, want := range []string{"each person's own account", "not linked; calls made for you fail until you run: bree mcp link linear",
		"Agents:    front, task", "Protocol:  2025-06-18", "Last error: token expired", "Tools (1)", "linear__create_issue", "Create an issue"} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q in:\n%s", want, text)
		}
	}
	if strings.Contains(text, "with details") {
		t.Errorf("printed more than a description's first line:\n%s", text)
	}

	app, out = textApp()
	secret := "SENTRY_TOKEN"
	showMCPServer(app, mcpServer{Name: "sentry", Auth: "secret", Secret: &secret, Header: "authorization", Prefix: "Bearer ", ToolsMode: "listed", ToolsAllowed: []string{"search"}})
	for _, want := range []string{`the organization secret SENTRY_TOKEN, in the authorization header after "Bearer "`, "Policy:    only search", "bree mcp refresh sentry"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("missing %q in:\n%s", want, out.String())
		}
	}
}

func TestMCPDescriptionIsSentShownAndCleared(t *testing.T) {
	n := setupTools(t)

	r := run(t, "mcp", "add", "docs", "--url", "https://docs.example/mcp", "--description", "The product's public documentation")
	if r.code != 0 || n.bodies["POST /api/v0/mcp-servers"]["description"] != "The product's public documentation" {
		t.Fatalf("add: %d %v %s", r.code, n.bodies["POST /api/v0/mcp-servers"], r.err)
	}
	if _, ok := n.bodies["POST /api/v0/mcp-servers"]["kinds"]; ok {
		t.Errorf("add sent a setting it wasn't given: %v", n.bodies["POST /api/v0/mcp-servers"])
	}

	if r := run(t, "mcp", "update", "linear", "--description", ""); r.code != 0 {
		t.Fatalf("update: %d %s", r.code, r.err)
	}
	got, _ := json.Marshal(n.bodies["PATCH /api/v0/mcp-servers/linear"])
	if string(got) != `{"description":""}` {
		t.Errorf("update body: %s", got)
	}

	app, out := textApp()
	d := "Issues and projects in the team's Linear workspace"
	showMCPServer(app, mcpServer{Name: "linear", Description: &d, Auth: "none"})
	if !strings.Contains(out.String(), "linear \n"+d+"\n") {
		t.Errorf("show without the description:\n%s", out.String())
	}
	app, out = textApp()
	showMCPServer(app, mcpServer{Name: "sentry", Auth: "none"})
	if !strings.Contains(out.String(), "bree mcp update sentry --description <text>") {
		t.Errorf("show without a description doesn't say how to add one:\n%s", out.String())
	}

	if got := shorten(strings.Repeat("é", 70), 60); len([]rune(got)) != 60 || !strings.HasSuffix(got, "...") {
		t.Errorf("shorten: %q", got)
	}
}

func TestCatalogSaysWhyAnMCPServerIsNotAvailable(t *testing.T) {
	app, out := textApp()
	printCatalog(app, "linear", []catalogEntry{{Title: "linear MCP server", Type: "mcp_server", What: "Linear.",
		Agents: map[string]catalogAgent{
			"front": {Status: "needs_setup", Missing: []catalogNeed{{Need: "your account linked", Setup: "bree mcp link linear"}}},
			"task":  {Status: "not_available", Why: "An owner's tool policy blocks linear's tools here."},
		}}})
	for _, want := range []string{"front: needs setup (your account linked: bree mcp link linear)", "task: not available (An owner's tool policy blocks linear's tools here.)"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("missing %q in:\n%s", want, out.String())
		}
	}
}
