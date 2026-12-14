package cli

import (
	"net/url"
	"strings"
	"testing"
)

func TestApprovalsListFiltersAndDefaultsToPending(t *testing.T) {
	n := setupTools(t)

	r := run(t, "approvals", "list")
	if r.code != 0 || lines(t, r.stdout)[0]["approvals"].([]any)[0].(map[string]any)["id"] != "a1" {
		t.Fatalf("list: %d %s %s", r.code, r.stdout, r.err)
	}
	if q := n.queries["GET /api/v0/approvals"]; q != "status=pending" {
		t.Errorf("default query: %q", q)
	}
	run(t, "approvals", "list", "--status", "all", "--kind", "tool_call", "--task", "t1", "--conversation", "c1")
	q, _ := url.ParseQuery(n.queries["GET /api/v0/approvals"])
	if q.Get("status") != "all" || q.Get("kind") != "tool_call" || q.Get("task") != "t1" || q.Get("conversation") != "c1" {
		t.Errorf("filtered query: %v", q)
	}
}

func TestApprovalsAreShownApprovedAndDeclined(t *testing.T) {
	n := setupTools(t)

	r := run(t, "approvals", "show", "a1")
	if r.code != 0 || lines(t, r.stdout)[0]["approval"].(map[string]any)["deciders"] != "person_or_owners" {
		t.Fatalf("show: %d %s", r.code, r.stdout)
	}
	r = run(t, "approvals", "approve", "a1")
	if r.code != 0 || len(n.bodies["POST /api/v0/approvals/a1/approve"]) != 0 || lines(t, r.stdout)[0]["result"] != "approved" {
		t.Errorf("approve: %d %s %v", r.code, r.stdout, n.bodies)
	}
	r = run(t, "approvals", "approve", "a1", "--option", "session")
	if r.code != 0 || n.bodies["POST /api/v0/approvals/a1/approve"]["option"] != "session" ||
		lines(t, r.stdout)[0]["approval"].(map[string]any)["decision"] != "session" {
		t.Errorf("approve --option: %d %s", r.code, r.stdout)
	}
	r = run(t, "approvals", "decline", "a1")
	if r.code != 0 || lines(t, r.stdout)[0]["approval"].(map[string]any)["status"] != "declined" {
		t.Errorf("decline: %d %s", r.code, r.stdout)
	}
	r = run(t, "approvals", "approve", "a2")
	if r.code == 0 || lines(t, r.stdout)[0]["error"] != "not_pending" {
		t.Errorf("approving a decided one: %d %s", r.code, r.stdout)
	}
}

func TestAnApprovalReadsAsTheDeciderNeedsIt(t *testing.T) {
	app, out := textApp()
	who, expires := "Bob", "2026-12-14T05:10:00Z"
	a := approvalView{ID: "a1", Kind: "tool_call", Status: "pending", Title: "linear__create_issue in acme/api",
		Summary: "Create an issue titled Flaky test", For: &who, Deciders: "person_or_owners", MayDecide: true,
		Options: []string{"once", "session"}, ExpiresAt: &expires}
	a.Context.AgentKind, a.Context.Repository, a.Context.Recent = "task", "acme/api", []string{"ran: go test ./..."}
	a.Context.Task = &struct {
		ID    string `json:"id"`
		Title string `json:"title"`
	}{"t1", "Fix CI"}
	showApproval(app, a)
	text := out.String()
	for _, want := range []string{"linear__create_issue in acme/api", "Create an issue titled Flaky test", "For:      Bob", "Fix CI (t1)",
		"  ran: go test ./...", "the person the agent acts for, or an owner", "Open until 2026-12-14T05:10:00Z", "--option once", "--option session"} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q in:\n%s", want, text)
		}
	}

	app, out = textApp()
	a.MayDecide, a.Options = false, nil
	showApproval(app, a)
	if !strings.Contains(out.String(), "You can't decide this one.") {
		t.Errorf("undecidable:\n%s", out.String())
	}
	r := run(t, "approvals", "--help")
	for _, want := range []string{"tool_call", "network_access", "extension_version", "10 minutes by default", "declined when nobody answers"} {
		if !strings.Contains(r.stdout, want) {
			t.Errorf("help missing %q", want)
		}
	}
}
