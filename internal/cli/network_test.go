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

// networkCore answers the network API and hands everything else to fakeCore.
type networkCore struct {
	mu      sync.Mutex
	core    *fakeCore
	ceiling []string
	bodies  map[string]map[string]any
}

func (n *networkCore) handler(t *testing.T) http.Handler {
	rest := n.core.handler(t)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/api/v0/network") && !strings.HasSuffix(r.URL.Path, "/network") {
			rest.ServeHTTP(w, r)
			return
		}
		n.mu.Lock()
		defer n.mu.Unlock()
		var body map[string]any
		json.NewDecoder(r.Body).Decode(&body)
		n.bodies[r.Method+" "+r.URL.Path] = body
		reply := func(status int, v any) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			json.NewEncoder(w).Encode(v)
		}
		policy := func() map[string]any {
			return map[string]any{"network": map[string]any{
				"settings": map[string]any{"ceiling": n.ceiling, "member_ceiling": []string{},
					"requests": map[string]any{"enabled": false, "kinds": []string{"task"}, "repositories": []string{}}},
				"rules": []map[string]any{{"id": "r1", "preset": "package-registries", "hosts": []string{"pypi.org"}, "ports": []int{443},
					"mode": "passthrough", "kinds": []string{"task", "run"}, "repositories": []string{}, "open": false}},
				"presets": []map[string]any{{"name": "package-registries", "description": "registries", "hosts": []string{"pypi.org"}, "ports": []int{443}, "mode": "passthrough"}},
			}}
		}
		request := func(status, scope string) map[string]any {
			return map[string]any{"request": map[string]any{"id": "q1", "status": status, "scope": scope, "hosts": []string{"api.example.com"}, "ports": []int{443}, "mode": "inspect"}}
		}
		switch r.Method + " " + r.URL.Path {
		case "GET /api/v0/network":
			reply(200, policy())
		case "PATCH /api/v0/network":
			if c, ok := body["ceiling"].([]any); ok {
				n.ceiling = nil
				for _, p := range c {
					n.ceiling = append(n.ceiling, p.(string))
				}
			}
			reply(200, policy())
		case "POST /api/v0/network/rules":
			hosts, _ := body["hosts"].([]any)
			open := len(hosts) == 1 && hosts[0] == "*"
			if open && body["open"] != true {
				reply(422, map[string]string{"error": "invalid", "message": "* opens every host; say so explicitly (--open)"})
				return
			}
			reply(201, map[string]any{"rule": map[string]any{"id": "r2", "hosts": hosts, "ports": []int{443}, "mode": "passthrough",
				"kinds": []string{"task"}, "repositories": []string{}, "open": open}})
		case "DELETE /api/v0/network/rules/r1":
			reply(200, map[string]any{"rule": map[string]any{"id": "r1", "preset": "package-registries"}, "result": "removed"})
		case "GET /api/v0/network/requests":
			reply(200, map[string]any{"requests": []any{request("pending", "")["request"]}})
		case "POST /api/v0/network/requests/q1/approve":
			reply(200, request("approved", body["scope"].(string)))
		case "POST /api/v0/network/requests/q1/decline":
			reply(200, request("declined", ""))
		case "GET /api/v0/tasks/t1/network":
			reply(200, map[string]any{"task_id": "t1", "network": map[string]any{
				"rules": []map[string]any{{"source": map[string]any{"type": "preset", "why": "the organization's baseline: preset package-registries"},
					"hosts": []string{"pypi.org"}, "ports": []int{443}, "mode": "passthrough", "credential": false}},
				"shadowed": []any{}, "refused": []map[string]any{{"path": "network.allow[0].hosts[0]", "why": "outside the ceiling"}}, "requests_enabled": false}})
		default:
			reply(404, map[string]string{"error": "not_found", "message": "nothing here"})
		}
	})
}

func setupNetwork(t *testing.T) *networkCore {
	t.Helper()
	n := &networkCore{core: &fakeCore{orgs: []map[string]string{{"slug": "acme"}}}, ceiling: []string{"b.example.com"}, bodies: map[string]map[string]any{}}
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

func TestNetworkShowAndBaselineRules(t *testing.T) {
	n := setupNetwork(t)

	r := run(t, "network", "show")
	got := lines(t, r.stdout)[0]["network"].(map[string]any)
	if r.code != 0 || got["rules"].([]any)[0].(map[string]any)["preset"] != "package-registries" {
		t.Fatalf("show: %d %s", r.code, r.stdout)
	}

	r = run(t, "network", "rules", "add", "--host", "api.stripe.com", "--kind", "task", "--repository", "acme/api", "--port", "443", "--port", "8443", "--mode", "inspect")
	if r.code != 0 {
		t.Fatalf("add: %d %s", r.code, r.err)
	}
	b := n.bodies["POST /api/v0/network/rules"]
	if b["hosts"].([]any)[0] != "api.stripe.com" || len(b["ports"].([]any)) != 2 || b["kinds"].([]any)[0] != "task" ||
		b["repositories"].([]any)[0] != "acme/api" || b["mode"] != "inspect" || b["open"] != nil {
		t.Errorf("add body: %v", b)
	}

	if r := run(t, "network", "rules", "add", "--host", "*"); r.code == 0 || !strings.Contains(r.err, "--open") {
		t.Errorf("* without --open: %d %s", r.code, r.err)
	}
	r = run(t, "network", "rules", "add", "--host", "*", "--mode", "passthrough", "--open")
	if r.code != 0 || !strings.Contains(r.err, "Warning: * opens every host") {
		t.Errorf("* with --open: %d %s", r.code, r.err)
	}
	if r := run(t, "network", "rules", "add", "--preset", "package-registries", "--host", "a.example.com"); r.code != clierr.ExitUsage {
		t.Errorf("preset and hosts: %d", r.code)
	}
	if r := run(t, "network", "rules", "remove", "r1"); r.code != 0 {
		t.Errorf("remove: %d %s", r.code, r.err)
	}
}

func TestNetworkCeilingAddsAndRemovesPatterns(t *testing.T) {
	n := setupNetwork(t)

	if r := run(t, "network", "ceiling", "add", "API.example.com", "*.stripe.com"); r.code != 0 {
		t.Fatalf("add: %d %s", r.code, r.err)
	}
	got, _ := json.Marshal(n.bodies["PATCH /api/v0/network"])
	if string(got) != `{"ceiling":["*.stripe.com","api.example.com","b.example.com"]}` {
		t.Errorf("patch: %s", got)
	}
	if r := run(t, "network", "ceiling", "remove", "b.example.com"); r.code != 0 {
		t.Fatalf("remove: %d %s", r.code, r.err)
	}
	got, _ = json.Marshal(n.bodies["PATCH /api/v0/network"])
	if string(got) != `{"ceiling":["*.stripe.com","api.example.com"]}` {
		t.Errorf("patch: %s", got)
	}
	if r := run(t, "network", "ceiling", "remove", "nope.example.com"); r.code != clierr.ExitUsage {
		t.Errorf("removing what isn't there: %d", r.code)
	}
	r := run(t, "network", "ceiling", "add", "*", "--open")
	got, _ = json.Marshal(n.bodies["PATCH /api/v0/network"])
	if r.code != 0 || !strings.Contains(string(got), `"open":true`) || !strings.Contains(r.err, "Warning") {
		t.Errorf("open: %d %s %s", r.code, got, r.err)
	}
	if r := run(t, "network", "member-ceiling", "add", "*.example.com"); r.code != 0 {
		t.Errorf("member ceiling: %d %s", r.code, r.err)
	}
	if _, ok := n.bodies["PATCH /api/v0/network"]["member_ceiling"]; !ok {
		t.Errorf("member ceiling patch: %v", n.bodies["PATCH /api/v0/network"])
	}
}

func TestNetworkRequestsAreListedDecidedAndEnabled(t *testing.T) {
	n := setupNetwork(t)

	r := run(t, "network", "requests", "list", "--status", "pending")
	if r.code != 0 || lines(t, r.stdout)[0]["requests"].([]any)[0].(map[string]any)["id"] != "q1" {
		t.Fatalf("list: %d %s %s", r.code, r.stdout, r.err)
	}
	r = run(t, "network", "requests", "approve", "q1")
	if r.code != 0 || n.bodies["POST /api/v0/network/requests/q1/approve"]["scope"] != "task" {
		t.Errorf("approve: %d %v", r.code, n.bodies)
	}
	r = run(t, "network", "requests", "approve", "q1", "--baseline")
	if r.code != 0 || lines(t, r.stdout)[0]["request"].(map[string]any)["scope"] != "baseline" {
		t.Errorf("approve --baseline: %d %s", r.code, r.stdout)
	}
	if r := run(t, "network", "requests", "decline", "q1"); r.code != 0 {
		t.Errorf("decline: %d %s", r.code, r.err)
	}
	if r := run(t, "network", "requests", "enable", "--kind", "task", "--kind", "front", "--repository", "acme/api"); r.code != 0 {
		t.Errorf("enable: %d %s", r.code, r.err)
	}
	got, _ := json.Marshal(n.bodies["PATCH /api/v0/network"])
	if string(got) != `{"requests":{"enabled":true,"kinds":["task","front"],"repositories":["acme/api"]}}` {
		t.Errorf("enable body: %s", got)
	}
	run(t, "network", "requests", "disable")
	got, _ = json.Marshal(n.bodies["PATCH /api/v0/network"])
	if string(got) != `{"requests":{"enabled":false}}` {
		t.Errorf("disable body: %s", got)
	}
}

func TestNetworkEffectiveShowsWhyEachRuleApplies(t *testing.T) {
	setupNetwork(t)
	r := run(t, "network", "effective", "t1")
	got := lines(t, r.stdout)[0]["network"].(map[string]any)
	if r.code != 0 || !strings.Contains(got["rules"].([]any)[0].(map[string]any)["source"].(map[string]any)["why"].(string), "package-registries") ||
		len(got["refused"].([]any)) != 1 {
		t.Fatalf("effective: %d %s", r.code, r.stdout)
	}
}

func TestANetworkRequestReadsAsTheDeciderNeedsIt(t *testing.T) {
	var out, errOut bytes.Buffer
	app := &App{}
	app.Out = output.New(&out, &errOut, false)
	app.Out.JSON = false
	repo := "acme/api"
	showRequest(app, networkRequest{ID: "q1", Status: "pending", Hosts: []string{"api.rates.example.com"}, Ports: []int{443}, Mode: "inspect",
		Reason: "the tests call it", Repository: &repo, For: "Bob", MemberMayApprove: true, ExpiresAt: "2026-12-14T05:00:00Z",
		Context: map[string]any{"task": map[string]any{"id": "t1", "title": "Fix billing"}, "recent": []any{"says: fetching rates"}}})
	text := out.String()
	for _, want := range []string{"api.rates.example.com (inspect, ports 443)", "Bob, in acme/api", "Fix billing (t1)", "the tests call it", "  says: fetching rates", "the person it's for, or an owner"} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q in:\n%s", want, text)
		}
	}
}
