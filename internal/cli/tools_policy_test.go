package cli

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/breehq/bree-cli/internal/clierr"
)

func TestToolPolicyShowSetAndServerSwitch(t *testing.T) {
	n := setupTools(t)

	r := run(t, "tools", "policy", "show")
	got := lines(t, r.stdout)[0]["policy"].(map[string]any)
	if r.code != 0 || got["settings"].(map[string]any)["mode"] != "listed" || got["rules"].([]any)[0].(map[string]any)["id"] != "p1" {
		t.Fatalf("show: %d %s %s", r.code, r.stdout, r.err)
	}

	if r := run(t, "tools", "policy", "set", "--mode", "listed", "--allow", "whoami,linear__*"); r.code != 0 {
		t.Fatalf("set: %d %s", r.code, r.err)
	}
	b, _ := json.Marshal(n.bodies["PATCH /api/v0/tool-policy"])
	if string(b) != `{"allowed":["whoami","linear__*"],"mode":"listed"}` {
		t.Errorf("set body: %s", b)
	}
	run(t, "tools", "policy", "set", "--mode", "all")
	b, _ = json.Marshal(n.bodies["PATCH /api/v0/tool-policy"])
	if string(b) != `{"mode":"all"}` {
		t.Errorf("set all body: %s", b)
	}
	if r := run(t, "tools", "policy", "server", "linear", "--mode", "listed", "--allow", "create_issue"); r.code != 0 {
		t.Fatalf("server: %d %s", r.code, r.err)
	}
	b, _ = json.Marshal(n.bodies["PATCH /api/v0/tool-policy/servers/linear"])
	if string(b) != `{"allowed":["create_issue"],"mode":"listed"}` {
		t.Errorf("server body: %s", b)
	}
	for _, args := range [][]string{
		{"tools", "policy", "set", "--mode", "inherit"},
		{"tools", "policy", "set", "--mode", "all", "--allow", "whoami"},
		{"tools", "policy", "server", "linear", "--mode", "some"},
	} {
		if r := run(t, args...); r.code != clierr.ExitUsage {
			t.Errorf("%v: %d %s", args, r.code, r.err)
		}
	}
}

func TestToolPolicyRulesAreAddedRemovedAndChecked(t *testing.T) {
	n := setupTools(t)

	r := run(t, "tools", "policy", "add", "--tool", "linear__*", "--outcome", "ask", "--kinds", "task", "--repos", "acme/api",
		"--environments", "demo", "--roles", "member", "--surfaces", "slack,api", "--extension", "false", "--approvers", "owners", "--timeout", "30m")
	if r.code != 0 {
		t.Fatalf("add: %d %s", r.code, r.err)
	}
	b, _ := json.Marshal(n.bodies["POST /api/v0/tool-policy/rules"])
	if string(b) != `{"approvers":"owners","environments":["demo"],"extension":false,"kinds":["task"],"outcome":"ask","repositories":["acme/api"],"roles":["member"],"surfaces":["slack","api"],"timeout_seconds":1800,"tool":"linear__*"}` {
		t.Errorf("add body: %s", b)
	}
	run(t, "tools", "policy", "add", "--tool", "*", "--outcome", "deny")
	b, _ = json.Marshal(n.bodies["POST /api/v0/tool-policy/rules"])
	if string(b) != `{"outcome":"deny","tool":"*"}` {
		t.Errorf("add deny body: %s", b)
	}
	for _, args := range [][]string{
		{"tools", "policy", "add", "--outcome", "deny"},
		{"tools", "policy", "add", "--tool", "x", "--outcome", "maybe"},
		{"tools", "policy", "add", "--tool", "x", "--outcome", "deny", "--timeout", "5m"},
		{"tools", "policy", "add", "--tool", "x", "--outcome", "allow", "--approvers", "owners"},
		{"tools", "policy", "add", "--tool", "x", "--outcome", "ask", "--approvers", "anyone"},
		{"tools", "policy", "add", "--tool", "x", "--outcome", "ask", "--timeout", "1500ms"},
		{"tools", "policy", "add", "--tool", "x", "--outcome", "ask", "--extension", "maybe"},
		{"tools", "policy", "check", "--tool", "x"},
	} {
		if r := run(t, args...); r.code != clierr.ExitUsage {
			t.Errorf("%v: %d %s", args, r.code, r.err)
		}
	}
	r = run(t, "tools", "policy", "remove", "p1")
	if r.code != 0 || lines(t, r.stdout)[0]["rule"].(map[string]any)["id"] != "p1" {
		t.Errorf("remove: %d %s", r.code, r.stdout)
	}

	r = run(t, "tools", "policy", "check", "--tool", "linear__create_issue", "--kind", "task", "--repo", "acme/api",
		"--environment", "demo", "--role", "member", "--extension", "true", "--surface", "slack")
	if r.code != 0 || lines(t, r.stdout)[0]["decision"].(map[string]any)["outcome"] != "ask" {
		t.Fatalf("check: %d %s %s", r.code, r.stdout, r.err)
	}
	b, _ = json.Marshal(n.bodies["POST /api/v0/tool-policy/check"])
	if string(b) != `{"environment":"demo","extension":true,"kind":"task","repository":"acme/api","role":"member","surface":"slack","tool":"linear__create_issue"}` {
		t.Errorf("check body: %s", b)
	}
}

func TestToolPolicyReadsWithItsPrecedence(t *testing.T) {
	app, out := textApp()
	approvers, timeout, ext := "owners", 1800, true
	printToolPolicy(app, toolPolicy{
		Settings: toolSwitch{Mode: "listed", Allowed: []string{"whoami", "linear__*"}},
		Servers:  []toolSwitch{{Name: "linear", Mode: "none"}},
		Rules: []toolRule{{ID: "p1", Tool: "linear__*", Outcome: "ask", Kinds: []string{"task"}, Extension: &ext,
			Approvers: &approvers, TimeoutSeconds: &timeout, Specificity: []int{1, 2}}, {ID: "p2", Tool: "*", Outcome: "deny", Specificity: []int{0, 0}}},
	})
	text := out.String()
	for _, want := range []string{"Organization: listed: whoami, linear__*", "linear", "none", "kinds task; started by an extension", "owners, 30m", "1.2", "any"} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q in:\n%s", want, text)
		}
	}
	r := run(t, "tools", "policy", "--help")
	for _, want := range []string{"the most specific wins", "deny beats ask, and ask beats allow", "<server>__*, then *"} {
		if !strings.Contains(r.stdout, want) {
			t.Errorf("help missing %q:\n%s", want, r.stdout)
		}
	}
}
