package cli

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/breehq/bree-cli/internal/clierr"
	"github.com/breehq/bree-cli/internal/output"
	"github.com/zalando/go-keyring"
)

// fakeCore is just enough of the core's API to drive the CLI's flows.
type fakeCore struct {
	mu           sync.Mutex
	polls        int
	approveAfter int
	access       string
	refresh      string
	orgs         []map[string]string
	requests     []string
	idle         bool
	building     bool
	bodies       map[string]map[string]any
}

func (f *fakeCore) handler(t *testing.T) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.requests = append(f.requests, r.Method+" "+r.URL.Path+" org="+r.Header.Get("Bree-Org"))
		if !strings.HasPrefix(r.Header.Get("User-Agent"), "bree-cli/") {
			t.Errorf("missing User-Agent on %s", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		var body map[string]any
		json.NewDecoder(r.Body).Decode(&body)

		reply := func(status int, v any) {
			w.WriteHeader(status)
			json.NewEncoder(w).Encode(v)
		}
		authed := r.Header.Get("Authorization") == "Bearer "+f.access
		if f.bodies == nil {
			f.bodies = map[string]map[string]any{}
		}
		f.bodies[r.Method+" "+r.URL.Path] = body

		switch r.URL.Path {
		case "/api/v0/auth/device":
			if body["setup_code"] == "WRONG" {
				reply(400, map[string]string{"error": "invalid_setup_code", "error_description": "the setup code is wrong, used or expired"})
				return
			}
			reply(200, map[string]any{"device_code": "bree_dc_secretdevicecode", "user_code": "BCDF-GHJK",
				"verification_uri": "http://core/device", "verification_uri_complete": "http://core/device?code=BCDF-GHJK",
				"expires_in": 600, "interval": 1})
		case "/api/v0/auth/token":
			if body["grant_type"] == "refresh_token" {
				if body["refresh_token"] != f.refresh {
					reply(400, map[string]string{"error": "invalid_grant", "error_description": "no"})
					return
				}
				f.access, f.refresh = "bree_at_second", "bree_rt_second"
				reply(200, map[string]any{"access_token": f.access, "refresh_token": f.refresh, "expires_in": 3600, "scope": "read write"})
				return
			}
			f.polls++
			if f.polls <= f.approveAfter {
				reply(400, map[string]string{"error": "authorization_pending", "error_description": "waiting"})
				return
			}
			f.access, f.refresh = "bree_at_first", "bree_rt_first"
			reply(200, map[string]any{"access_token": f.access, "refresh_token": f.refresh, "expires_in": 3600, "scope": "read write setup"})
		case "/api/v0/auth/revoke":
			f.access = ""
			reply(200, map[string]any{})
		default:
			if !authed {
				reply(401, map[string]string{"error": "unauthenticated", "message": "sign in with: bree auth login"})
				return
			}
			switch r.URL.Path {
			case "/api/v0/me":
				reply(200, map[string]any{"user": map[string]string{"id": "u1", "name": "Ada"}, "emails": []string{"ada@acme.test"}, "web_url": "https://bree.example.test",
					"instance_admin": true, "memberships": f.orgs, "session": map[string]any{"scopes": []string{"read", "write"}}})
			case "/api/v0/me/invitations":
				reply(200, map[string]any{"invitations": []any{}})
			case "/api/v0/invitations":
				inv := map[string]any{"id": "i1", "email": body["email"], "role": "member", "status": "pending"}
				out := map[string]any{"invitation": inv, "result": "created", "url": "http://core/invite/bi_link"}
				if body["slack"] == "@ana" {
					out["slack"] = map[string]any{"status": "sent", "user": "UANA"}
				} else if body["slack"] != nil {
					out["slack"] = map[string]any{"status": "failed", "error": "nobody in Acme goes by " + body["slack"].(string)}
				}
				reply(201, out)
			case "/api/v0/task-settings":
				settings := map[string]any{"pull_request_closed_hours": 24, "inactive_hours": 336,
					"defaults": map[string]any{"pull_request_closed_hours": true, "inactive_hours": true}}
				if r.Method == http.MethodPatch {
					if v, ok := body["inactive_hours"].(float64); ok {
						settings["inactive_hours"] = v
						settings["defaults"].(map[string]any)["inactive_hours"] = false
					}
				}
				reply(200, map[string]any{"task_settings": settings})
			case "/api/v0/extension-settings":
				settings := map[string]any{"idle_expiry_days": 30, "defaults": map[string]any{"idle_expiry_days": true}}
				if r.Method == http.MethodPatch {
					if body["idle_expiry_days"] == 7.0 {
						reply(403, map[string]string{"error": "forbidden", "message": "only owners can change extension settings"})
						return
					}
					if v, ok := body["idle_expiry_days"].(float64); ok {
						settings["idle_expiry_days"] = v
						settings["defaults"].(map[string]any)["idle_expiry_days"] = false
					}
				}
				reply(200, map[string]any{"extension_settings": settings})
			case "/api/v0/extensions/triage/limits":
				limits := map[string]any{"max_workflow_instances": 10000, "max_state_bytes": 104857600,
					"defaults": map[string]any{"max_workflow_instances": true, "max_state_bytes": true}}
				if v, ok := body["max_workflow_instances"].(float64); ok {
					limits["max_workflow_instances"] = v
					limits["defaults"].(map[string]any)["max_workflow_instances"] = false
				}
				reply(200, map[string]any{"extension": map[string]any{"name": "triage", "status": "active", "limits": limits,
					"usage": map[string]any{"workflow_instances": map[string]any{"active": 12, "parked": 1, "done": 40}, "live": 13, "state_bytes": 123456,
						"largest": nil, "oldest_idle": nil, "level": "ok"}}})
			case "/api/v0/extensions/triage/prune":
				reply(200, map[string]any{"pruned": 7})
			case "/api/v0/orgs":
				reply(200, map[string]any{"organizations": f.orgs})
			case "/api/v0/secrets/seed-key":
				reply(200, map[string]any{"secret": map[string]any{"name": "seed-key", "version": 2, "grant": body["grant"]}, "result": "set"})
			case "/api/v0/builds/b1/approve":
				reply(202, map[string]any{"build": map[string]any{"id": "b2", "status": "building"}})
			case "/api/v0/secrets/anthropic":
				if body["value_base64"] != base64.StdEncoding.EncodeToString([]byte("sk-ant-oat01-secret")) || body["grant"] != nil {
					reply(422, map[string]string{"error": "invalid", "message": "bad credential"})
					return
				}
				reply(200, map[string]any{"secret": map[string]any{"name": "anthropic", "kind": "anthropic_oauth_token", "version": 1, "model": map[string]string{"harness": "claude-code"}}, "result": "set"})
			case "/api/v0/slack/app":
				if body["configuration_token"] != "xoxe.xoxp-1-secret" {
					reply(422, map[string]string{"error": "invalid", "message": "bad token"})
					return
				}
				if r.Method == http.MethodPatch {
					reply(200, map[string]any{"app": map[string]string{"app_id": "A1", "name": "Bree"}, "scopes": []string{"chat:write", "channels:read", "groups:read"}})
					return
				}
				reply(201, map[string]any{"app": map[string]string{"app_id": "A1", "name": "Bree"}})
			case "/api/v0/slack/channels":
				f.requests[len(f.requests)-1] += " ?" + r.URL.RawQuery
				reply(200, map[string]any{"channels": []map[string]any{
					{"id": "C0REVIEW", "name": "pr-reviews", "private": false, "bree_member": true},
					{"id": "C0SECRET", "name": "pr-secret", "private": true, "bree_member": true}}})
			case "/api/v0/slack":
				reply(200, map[string]any{"app": map[string]string{"app_id": "A1", "name": "Bree"},
					"connections": []map[string]string{{"team_id": "T1", "team": "Acme", "status": "active"}},
					"install_url": "http://core/slack/install?org=acme"})
			case "/api/v0/conversations":
				reply(201, map[string]any{"id": "c1", "front_agent": map[string]any{"status": "pending", "last_seq": 0}})
			case "/api/v0/conversations/c1/messages":
				reply(202, map[string]any{"message": map[string]string{"id": "m1"}})
			case "/api/v0/conversations/c2/messages", "/api/v0/conversations/c3/messages", "/api/v0/tasks/t2/messages":
				reply(202, map[string]any{"message": map[string]string{"id": "m2"}})
			case "/api/v0/conversations/c2", "/api/v0/conversations/c3", "/api/v0/tasks/t2":
				reply(200, map[string]any{"id": "c2", "front_agent": map[string]any{"status": "ready", "last_seq": 0}})
			case "/api/v0/conversations/c2/events", "/api/v0/conversations/c3/events", "/api/v0/tasks/t2/events":
				w.Header().Set("Content-Type", "application/x-ndjson")
			case "/api/v0/conversations/c2/messages/m2", "/api/v0/tasks/t2/messages/m2":
				reply(200, map[string]any{"message": map[string]any{"id": "m2", "status": "failed", "error": "the sandbox could not be set up"}})
			case "/api/v0/conversations/c3/messages/m2":
				reply(200, map[string]any{"message": map[string]any{"id": "m2", "status": "cancelled", "error": nil}})
			case "/api/v0/conversations/c1/events", "/api/v0/tasks/t1/events":
				w.Header().Set("Content-Type", "application/x-ndjson")
				for _, e := range []string{
					`{"seq":1,"type":"acp","event":{"from":"client","message":{"jsonrpc":"2.0","id":"m1","method":"session/prompt","params":{"prompt":[{"type":"text","text":"From Ada:\n\nhello"}]}}}}`,
					`{"seq":2,"type":"acp","run_id":"r1","event":{"from":"agent","message":{"jsonrpc":"2.0","id":"m1","result":{"messageId":"u1"}}}}`,
					`{"seq":3,"type":"acp","run_id":"r1","event":{"from":"agent","message":{"jsonrpc":"2.0","method":"session/update","params":{"update":{"sessionUpdate":"agent_message_chunk","messageId":"a1","content":{"type":"text","text":"Hi Ada."}}}}}}`,
					`{"seq":4,"type":"acp","run_id":"r1","event":{"from":"agent","message":{"jsonrpc":"2.0","method":"session/update","params":{"update":{"sessionUpdate":"state_update","state":"idle","stopReason":"end_turn"}}}}}`,
				} {
					var ev struct{ Seq int }
					json.Unmarshal([]byte(e), &ev)
					if after, _ := strconv.Atoi(r.URL.Query().Get("after")); ev.Seq > after {
						w.Write([]byte(e + "\n"))
					}
				}
			case "/api/v0/tasks":
				if body["new"] == true {
					reply(201, map[string]any{"id": "t1", "title": body["title"], "status": "working", "message_id": "m1"})
					return
				}
				reply(409, map[string]any{
					"error": "existing", "message": "tasks already work on this branch",
					"existing": []map[string]any{{"task_id": "t0", "title": "Earlier", "status": "idle", "repository": "acme/api", "branch": "feature/x"}},
				})
			case "/api/v0/builds/b1/events", "/api/v0/builds/b2/events":
				w.Header().Set("Content-Type", "application/x-ndjson")
				status, errText := "ready", ""
				if strings.Contains(r.URL.Path, "b2") {
					status, errText = "failed", "the build was cancelled"
				}
				id := strings.Split(r.URL.Path, "/")[4]
				w.Write([]byte(`{"event":"started","build":{"id":"` + id + `","status":"building"}}` + "\n"))
				w.Write([]byte(`{"event":"step","step":"tools","status":"cached"}` + "\n"))
				w.Write([]byte(`{"event":"build","build":{"id":"` + id + `","status":"` + status + `","error":"` + errText + `"}}` + "\n"))
			case "/api/v0/builds/b1":
				if r.Method != http.MethodDelete {
					reply(405, map[string]string{"error": "method"})
					return
				}
				reply(200, map[string]any{"build": map[string]any{"id": "b1", "status": "failed", "error": "the build was cancelled"}})
			case "/api/v0/git/connections":
				reply(200, map[string]any{"connections": []map[string]any{
					{"id": "g1", "provider": "github", "host": "github.com", "external_id": "7", "account": "acme", "status": "suspended"}}})
			case "/api/v0/git/repositories":
				reply(200, map[string]any{"repositories": []map[string]any{
					{"id": "r1", "provider": "github", "host": "github.com", "path": "acme/api", "default_branch": "main", "push_branches": []string{"bree/*"}, "status": "removed"}}})
			case "/api/v0/tool-caches":
				reply(200, map[string]any{"tool_caches": []map[string]any{{"name": "npm", "layers": 2, "bytes": 2500000, "created": "2026-11-28T12:00:00Z"}}})
			case "/api/v0/tool-caches/npm":
				if r.Method != http.MethodDelete {
					reply(405, map[string]string{"error": "method"})
					return
				}
				w.WriteHeader(204)
			case "/api/v0/tasks/t1/environment":
				reply(200, map[string]any{
					"environment":      "demo",
					"build":            map[string]any{"id": "b1", "environment": "demo", "status": "ready", "source": "branch", "commit": "c0ffee"},
					"branch":           map[string]any{"name": "main", "commit": "deadbeef", "environments": []string{"demo"}, "same_as_workspace": false},
					"requested_builds": []map[string]any{{"id": "b2", "environment": "demo", "status": "building", "source": "workspace"}},
				})
			case "/api/v0/tasks/t1":
				run := map[string]any{"status": "running"}
				if f.idle {
					run["status"] = "completed"
				}
				t := map[string]any{
					"id": "t1", "title": "Bump deps", "status": "working", "runs": 1, "current_run": run,
					"pending_messages": 0, "last_seq": 1, "sandbox": "ready",
					"recent_runs": []map[string]any{{"id": "r1", "status": run["status"]}},
					"messages":    []map[string]any{{"id": "m1", "from": "Bob", "via": "direct", "status": "inserted", "run_id": "r1", "body": "go left"}},
				}
				if f.building {
					t["sandbox"] = "pending"
					t["build"] = map[string]any{"id": "b1", "environment": "demo", "status": "building"}
				}
				reply(200, t)
			case "/api/v0/extensions":
				if r.Method == http.MethodPost {
					if body["secret"] != "worker-secret-at-least-32-bytes-long" {
						reply(422, map[string]string{"error": "invalid", "message": "the worker refused the signature"})
						return
					}
					reply(200, map[string]any{
						"version": map[string]any{"id": "v2", "digest": "url:abcdef0123456789", "status": "pending", "origin": "url",
							"permissions": []map[string]string{{"area": "github", "detail": "write pull_requests"}, {"area": "slack", "detail": "post in #eng"}}},
						"new_permissions": []map[string]string{{"area": "slack", "detail": "post in #eng"}},
					})
					return
				}
				reply(200, map[string]any{"extensions": []map[string]any{{"name": "triage", "status": "active", "version": "url:abcdef0123456789",
					"permissions": []map[string]string{{"area": "github", "detail": "write pull_requests"}}}}})
			case "/api/v0/extensions/triage":
				reply(200, map[string]any{"extension": map[string]any{"name": "triage", "status": "active", "version": "url:abc",
					"sdk":           map[string]string{"name": "bree-ts", "version": "0.1.0"},
					"permissions":   []map[string]string{{"area": "github", "detail": "write pull_requests"}},
					"subscriptions": []map[string]any{{"workflow_instance_type": "pull_request", "id": "opened", "source": "github", "type": "pull_request", "actions": []string{"opened"}, "start": true}},
					"tools":         []string{"triage_now"}, "schedules": []map[string]string{{"id": "nightly", "cron": "0 3 * * *"}}, "connectors": []string{},
					"versions": []map[string]any{{"id": "v1", "digest": "url:abc", "status": "active", "origin": "url"}},
					"manifest": map[string]any{"name": "triage"},
					"parked":   []map[string]any{{"id": "a1", "type": "pull_request", "key": "acme/api#7", "status": "parked", "parked_reason": "retries exhausted"}},
					"limits": map[string]any{"max_workflow_instances": 10000, "max_state_bytes": 104857600,
						"defaults": map[string]any{"max_workflow_instances": true, "max_state_bytes": true}},
					"usage": map[string]any{"workflow_instances": map[string]any{"active": 12, "parked": 1, "done": 40}, "live": 13, "state_bytes": 123456,
						"largest":     map[string]any{"id": "w1", "type": "pr", "key": "pr:1#2", "state_bytes": 2048},
						"oldest_idle": nil, "level": "ok"},
					"idle_expiry": []map[string]any{{"workflow_instance_type": "pr", "days": 90, "declared": true}},
				}})
			case "/api/v0/extensions/triage/pause", "/api/v0/extensions/triage/resume":
				status := "active"
				if strings.HasSuffix(r.URL.Path, "pause") {
					status = "paused"
				}
				reply(200, map[string]any{"extension": map[string]any{"name": "triage", "status": status}})
			case "/api/v0/extensions/triage/workflow-instances":
				f.requests[len(f.requests)-1] += " ?" + r.URL.RawQuery
				reply(200, map[string]any{"workflow_instances": []map[string]any{{"id": "a1", "type": "pull_request", "key": "acme/api#7", "status": "parked", "parked_reason": "retries exhausted"}}})
			case "/api/v0/extension-versions/v2/approve", "/api/v0/extension-versions/v2/decline":
				status := "active"
				if strings.HasSuffix(r.URL.Path, "decline") {
					status = "declined"
				}
				reply(200, map[string]any{"version": map[string]any{"id": "v2", "digest": "url:abcdef0123456789", "status": status}})
			case "/api/v0/extension-versions/v1/approve":
				reply(200, map[string]any{"version": map[string]any{"id": "v1", "digest": "build:0123456789abcdef", "status": "pending"}})
			case "/api/v0/workflow-instances/a1":
				reply(200, map[string]any{
					"workflow_instance": map[string]any{"id": "a1", "type": "pull_request", "key": "acme/api#7", "status": "parked", "parked_reason": "retries exhausted", "state": map[string]any{"stage": "review"}},
					"deliveries": []map[string]any{{"id": "d1", "kind": "event", "subscription": "opened", "status": "failed", "attempts": 5, "last_error": "boom",
						"calls": []map[string]any{{"seq": 1, "action": "github.comment", "status": "error", "request": map[string]any{"body": "hi"}, "response": map[string]any{"status": 403}}}}},
				})
			case "/api/v0/workflow-instances/a1/unpark":
				reply(200, map[string]any{"workflow_instance": map[string]any{"id": "a1", "type": "pull_request", "key": "acme/api#7", "status": "active"}})
			case "/api/v0/event-types":
				reply(200, map[string]any{"types": []map[string]any{{"source": "github", "type": "pull_request", "actions": []string{"opened"}, "count": 3, "last": "2026-12-10T00:00:00Z"}}})
			case "/api/v0/event-samples":
				f.requests[len(f.requests)-1] += " ?" + r.URL.RawQuery
				reply(200, map[string]any{"samples": []map[string]any{{"action": "opened", "pull_request": map[string]any{"number": 7}}},
					"shape": []map[string]string{{"path": "pull_request.number", "type": "number"}}})
			case "/api/v0/catalog":
				f.requests[len(f.requests)-1] += " ?" + r.URL.RawQuery
				reply(200, map[string]any{"entries": []map[string]any{{
					"id": "open_pull_request", "type": "tool", "section": "repositories", "title": "open_pull_request",
					"what": "Pull request: opens one.", "when": "After pushing a branch.", "cli": []string{},
					"agents": map[string]any{"front": map[string]any{"status": "not_offered"}, "task": map[string]any{"status": "available"}},
				}}})
			case "/api/v0/members":
				if r.Header.Get("Bree-Org") == "" {
					reply(400, map[string]string{"error": "org_required", "message": "name an organization"})
					return
				}
				reply(200, map[string]any{"members": []map[string]string{{"handle": "ada", "name": "Ada", "role": "owner"}}})
			default:
				reply(404, map[string]string{"error": "not_found", "message": "nothing here"})
			}
		}
	})
}

type result struct {
	code        int
	stdout, err string
}

func run(t *testing.T, args ...string) result {
	t.Helper()
	var out, errOut bytes.Buffer
	code := Execute(args, Options{Stdout: &out, Stderr: &errOut})
	return result{code, out.String(), errOut.String()}
}

func setup(t *testing.T, f interface{ handler(*testing.T) http.Handler }) *httptest.Server {
	t.Helper()
	keyring.MockInit()
	t.Setenv("BREE_CONFIG_DIR", t.TempDir())
	t.Setenv("BREE_NO_BROWSER", "1")
	t.Setenv("BREE_TOKEN", "")
	t.Setenv("BREE_ORG", "")
	t.Setenv("BREE_PROFILE", "")
	t.Setenv("BREE_SERVER", "")
	srv := httptest.NewServer(f.handler(t))
	t.Cleanup(srv.Close)
	return srv
}

func lines(t *testing.T, s string) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, l := range strings.Split(strings.TrimSpace(s), "\n") {
		var m map[string]any
		if err := json.Unmarshal([]byte(l), &m); err != nil {
			t.Fatalf("not JSON: %q", l)
		}
		if m["v"] != float64(1) {
			t.Fatalf("missing envelope version: %q", l)
		}
		out = append(out, m)
	}
	return out
}

func TestLoginStreamsEventsAndStoresTheToken(t *testing.T) {
	f := &fakeCore{approveAfter: 1}
	srv := setup(t, f)

	r := run(t, "auth", "login", "--server", srv.URL, "--setup")
	if r.code != 0 {
		t.Fatalf("exit %d: %s", r.code, r.err)
	}
	events := lines(t, r.stdout)
	if events[0]["event"] != "authorize" || events[0]["user_code"] != "BCDF-GHJK" || events[0]["browser_opened"] != false {
		t.Fatalf("first event: %v", events[0])
	}
	if events[1]["event"] != "heartbeat" {
		t.Fatalf("expected a heartbeat while pending: %v", events[1])
	}
	last := events[len(events)-1]
	if last["event"] != "logged_in" || last["credential_store"] != "keychain" || last["instance_admin"] != true {
		t.Fatalf("last event: %v", last)
	}
	if strings.Contains(r.stdout+r.err, "bree_dc_secretdevicecode") {
		t.Fatal("the device code leaked into output")
	}

	cfg, _ := os.ReadFile(filepath.Join(os.Getenv("BREE_CONFIG_DIR"), "config.toml"))
	if !strings.Contains(string(cfg), srv.URL) || strings.Contains(string(cfg), "bree_at_") {
		t.Fatalf("config: %s", cfg)
	}
}

func TestSignupWithABadSetupCodeIsAUsageError(t *testing.T) {
	srv := setup(t, &fakeCore{})
	r := run(t, "auth", "signup", "--server", srv.URL, "--setup-code", "WRONG")
	if r.code != clierr.ExitUsage {
		t.Fatalf("exit %d", r.code)
	}
	if e := lines(t, r.stdout)[0]; e["error"] != "invalid_setup_code" {
		t.Fatalf("error: %v", e)
	}
}

func TestA401RefreshesOnceAndRetries(t *testing.T) {
	f := &fakeCore{orgs: []map[string]string{{"slug": "acme", "name": "Acme", "role": "owner", "handle": "ada"}}}
	srv := setup(t, f)
	if r := run(t, "auth", "login", "--server", srv.URL); r.code != 0 {
		t.Fatalf("login: %s", r.err)
	}
	// The server stops accepting the stored token; refreshing yields one it accepts.
	f.mu.Lock()
	f.access = "bree_at_second"
	f.mu.Unlock()
	r := run(t, "members", "list")
	if r.code != 0 {
		t.Fatalf("exit %d: %s", r.code, r.err)
	}
	m := lines(t, r.stdout)[0]
	if m["org"] != "acme" {
		t.Fatalf("expected the only organization to be chosen: %v", m)
	}
}

func TestBreeServerOverridesTheProfilesServerForOneRun(t *testing.T) {
	f := &fakeCore{orgs: []map[string]string{{"slug": "acme", "role": "owner"}}}
	srv := setup(t, f)
	if r := run(t, "auth", "login", "--server", srv.URL); r.code != 0 {
		t.Fatalf("login: %s", r.err)
	}
	var viaOther atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		viaOther.Add(1)
		f.handler(t).ServeHTTP(w, r)
	}))
	t.Cleanup(other.Close)

	t.Setenv("BREE_SERVER", other.URL)
	if r := run(t, "members", "list"); r.code != 0 {
		t.Fatalf("exit %d: %s", r.code, r.err)
	}
	if viaOther.Load() == 0 {
		t.Fatal("no request went to BREE_SERVER")
	}
	cfg, _ := os.ReadFile(filepath.Join(os.Getenv("BREE_CONFIG_DIR"), "config.toml"))
	if strings.Contains(string(cfg), other.URL) || !strings.Contains(string(cfg), srv.URL) {
		t.Fatalf("BREE_SERVER was saved to the profile: %s", cfg)
	}
}

func TestOrganizationChoiceAndErrors(t *testing.T) {
	f := &fakeCore{orgs: []map[string]string{{"slug": "a"}, {"slug": "b"}}}
	srv := setup(t, f)
	run(t, "auth", "login", "--server", srv.URL)

	r := run(t, "members", "list")
	if r.code != clierr.ExitUsage || !strings.Contains(r.err, "several organizations (a, b)") {
		t.Fatalf("exit %d: %s", r.code, r.err)
	}
	if r := run(t, "members", "list", "--org", "b"); r.code != 0 {
		t.Fatalf("exit %d: %s", r.code, r.err)
	}
	if r := run(t, "nope"); r.code != clierr.ExitUsage {
		t.Fatalf("unknown command exit %d", r.code)
	}
}

func TestSignedOutAndLogout(t *testing.T) {
	f := &fakeCore{}
	srv := setup(t, f)
	if r := run(t, "auth", "status"); r.code != clierr.ExitUnauthorized {
		t.Fatalf("exit %d", r.code)
	}
	run(t, "auth", "login", "--server", srv.URL)
	r := run(t, "auth", "logout")
	if r.code != 0 || lines(t, r.stdout)[0]["result"] != "signed_out" {
		t.Fatalf("logout: %d %s", r.code, r.stdout)
	}
	if r := run(t, "auth", "status"); r.code != clierr.ExitUnauthorized {
		t.Fatalf("after logout exit %d", r.code)
	}

	t.Setenv("BREE_TOKEN", "bree_at_from_env")
	if r := run(t, "auth", "logout"); r.code != clierr.ExitUsage {
		t.Fatalf("logout with BREE_TOKEN exit %d", r.code)
	}
}

func runWithStdin(t *testing.T, stdin string, args ...string) result {
	t.Helper()
	var out, errOut bytes.Buffer
	code := Execute(args, Options{Stdin: strings.NewReader(stdin), Stdout: &out, Stderr: &errOut})
	return result{code, out.String(), errOut.String()}
}

func TestModelCredentialsComeFromStdinAndNeverEcho(t *testing.T) {
	f := &fakeCore{orgs: []map[string]string{{"slug": "acme"}}}
	srv := setup(t, f)
	run(t, "auth", "login", "--server", srv.URL)

	r := runWithStdin(t, "sk-ant-oat01-secret\n", "secrets", "set", "anthropic")
	if r.code != 0 {
		t.Fatalf("exit %d: %s", r.code, r.err)
	}
	if strings.Contains(r.stdout+r.err, "sk-ant-oat01-secret") {
		t.Fatal("the credential was echoed")
	}
	if r := runWithStdin(t, "", "secrets", "set", "anthropic"); r.code != clierr.ExitUsage {
		t.Fatalf("empty stdin: exit %d", r.code)
	}
}

func TestSlackAppTokenComesFromStdinAndLinksPointAtTheCore(t *testing.T) {
	f := &fakeCore{orgs: []map[string]string{{"slug": "acme"}}}
	srv := setup(t, f)
	run(t, "auth", "login", "--server", srv.URL)
	t.Setenv("BREE_NO_BROWSER", "1")

	if r := runWithStdin(t, "xoxb-wrong\n", "slack", "app", "create"); r.code != clierr.ExitUsage {
		t.Fatalf("a bot token was taken: exit %d", r.code)
	}
	r := runWithStdin(t, "xoxe.xoxp-1-secret\n", "slack", "app", "create")
	if r.code != 0 || strings.Contains(r.stdout+r.err, "secret") {
		t.Fatalf("exit %d, or the token was echoed: %s%s", r.code, r.stdout, r.err)
	}
	if r := run(t, "slack", "connect"); !strings.Contains(r.stdout, "http://core/slack/install?org=acme") {
		t.Fatalf("connect: %s %s", r.stdout, r.err)
	}
	// Links open in a browser, at the server's public URL rather than the CLI's address for it.
	if r := run(t, "slack", "link"); !strings.Contains(r.stdout, "https://bree.example.test/slack/link?team=T1") {
		t.Fatalf("link: %s %s", r.stdout, r.err)
	}
	if r := run(t, "auth", "link", "github"); !strings.Contains(r.stdout, "https://bree.example.test/link/github") {
		t.Fatalf("auth link: %s %s", r.stdout, r.err)
	}
}

func TestSlackChannelsAndAppUpdate(t *testing.T) {
	f := &fakeCore{orgs: []map[string]string{{"slug": "acme"}}}
	srv := setup(t, f)
	run(t, "auth", "login", "--server", srv.URL)

	r := run(t, "slack", "channels", "--name", "#pr")
	chans := lines(t, r.stdout)[0]["channels"].([]any)
	if r.code != 0 || len(chans) != 2 || chans[1].(map[string]any)["id"] != "C0SECRET" {
		t.Fatalf("channels: exit %d: %s %s", r.code, r.stdout, r.err)
	}
	if last := f.requests[len(f.requests)-1]; !strings.HasSuffix(last, "?name=%23pr") {
		t.Errorf("channels query: %s", last)
	}

	r = runWithStdin(t, "xoxe.xoxp-1-secret\n", "slack", "app", "update")
	if r.code != 0 || strings.Contains(r.stdout+r.err, "secret") {
		t.Fatalf("update: exit %d, or the token was echoed: %s%s", r.code, r.stdout, r.err)
	}
	if f.bodies["PATCH /api/v0/slack/app"]["configuration_token"] != "xoxe.xoxp-1-secret" {
		t.Errorf("update sent %v", f.bodies["PATCH /api/v0/slack/app"])
	}
	if r := runWithStdin(t, "xoxb-wrong\n", "slack", "app", "update"); r.code != clierr.ExitUsage {
		t.Errorf("a bot token was taken: exit %d", r.code)
	}
}

func TestANewConversationStreamsTheReplyAndStopsWhenTheRunEnds(t *testing.T) {
	f := &fakeCore{orgs: []map[string]string{{"slug": "acme"}}}
	srv := setup(t, f)
	run(t, "auth", "login", "--server", srv.URL)

	r := run(t, "conversations", "new", "--message", "hello")
	if r.code != 0 {
		t.Fatalf("exit %d: %s", r.code, r.err)
	}
	var types []string
	for _, e := range lines(t, r.stdout) {
		if e["event"] == "agent_event" {
			types = append(types, e["type"].(string))
		}
	}
	if strings.Join(types, ",") != "acp,acp,acp,acp" {
		t.Fatalf("events: %v", types)
	}
}

func TestWatchUntilIdleFollowsTheWorkInProgressFromNowOrReturnsAtOnce(t *testing.T) {
	f := &fakeCore{orgs: []map[string]string{{"slug": "acme"}}}
	srv := setup(t, f)
	run(t, "auth", "login", "--server", srv.URL)

	r := run(t, "tasks", "watch", "t1", "--until-idle")
	if r.code != 0 {
		t.Fatalf("exit %d: %s", r.code, r.err)
	}
	var seqs []any
	for _, e := range lines(t, r.stdout) {
		if e["event"] == "agent_event" {
			seqs = append(seqs, e["seq"])
		}
	}
	if fmt.Sprint(seqs) != "[2 3 4]" {
		t.Fatalf("followed %v, want the events after last_seq up to the run's end", seqs)
	}

	f.idle = true
	r = run(t, "tasks", "watch", "t1", "--until-idle")
	if r.code != 0 || lines(t, r.stdout)[0]["event"] != "idle" {
		t.Fatalf("idle: %d %s", r.code, r.stdout)
	}

	r = run(t, "tasks", "show", "t1")
	msgs := lines(t, r.stdout)[0]["task"].(map[string]any)["messages"].([]any)
	if m := msgs[0].(map[string]any); m["from"] != "Bob" || m["run_id"] != "r1" || m["status"] != "inserted" {
		t.Fatalf("messages: %v", msgs)
	}
}

func TestStartingATaskOnABranchWithTasksListsThemUnlessNew(t *testing.T) {
	f := &fakeCore{orgs: []map[string]string{{"slug": "acme"}}}
	srv := setup(t, f)
	run(t, "auth", "login", "--server", srv.URL)

	r := run(t, "tasks", "start", "acme/api", "--base", "feature/x", "fix", "the", "build")
	if r.code != clierr.ExitPending {
		t.Fatalf("exit %d: %s", r.code, r.err)
	}
	if got := lines(t, r.stdout)[0]["existing"].([]any)[0].(map[string]any)["task_id"]; got != "t0" {
		t.Fatalf("existing: %v", r.stdout)
	}

	r = run(t, "tasks", "start", "acme/api", "--base", "feature/x", "--new", "fix", "the", "build")
	if r.code != 0 {
		t.Fatalf("exit %d: %s", r.code, r.err)
	}
	if !strings.Contains(r.stdout, `"title":"fix the build"`) || !strings.Contains(r.stdout, `"stopReason":"end_turn"`) {
		t.Fatalf("output: %s", r.stdout)
	}
}

func TestLoginNeverSwitchesTheCurrentProfile(t *testing.T) {
	srv := setup(t, &fakeCore{})
	other := httptest.NewServer((&fakeCore{}).handler(t))
	defer other.Close()

	run(t, "auth", "login", "--server", srv.URL)
	run(t, "auth", "login", "--server", other.URL)
	r := run(t, "profile", "list")
	var current []string
	for _, p := range lines(t, r.stdout)[0]["profiles"].([]any) {
		if p.(map[string]any)["current"] == true {
			current = append(current, p.(map[string]any)["server"].(string))
		}
	}
	if len(current) != 1 || current[0] != srv.URL {
		t.Fatalf("current profile changed: %v", current)
	}
}

func TestTasksEnvironmentShowsTheBuildAndWhatTheBranchDefines(t *testing.T) {
	f := &fakeCore{orgs: []map[string]string{{"slug": "acme"}}}
	srv := setup(t, f)
	run(t, "auth", "login", "--server", srv.URL)
	r := run(t, "tasks", "environment", "t1")
	if r.code != 0 {
		t.Fatalf("exit %d: %s", r.code, r.err)
	}
	e := lines(t, r.stdout)[0]["environment"].(map[string]any)
	if e["branch"].(map[string]any)["same_as_workspace"] != false || len(e["requested_builds"].([]any)) != 1 {
		t.Fatalf("environment: %v", e)
	}
}

func TestToolCachesListAndEvict(t *testing.T) {
	f := &fakeCore{orgs: []map[string]string{{"slug": "acme"}}}
	srv := setup(t, f)
	run(t, "auth", "login", "--server", srv.URL)
	r := run(t, "environments", "tool-caches")
	if r.code != 0 {
		t.Fatalf("exit %d: %s", r.code, r.err)
	}
	caches := lines(t, r.stdout)[0]["tool_caches"].([]any)
	if len(caches) != 1 || caches[0].(map[string]any)["name"] != "npm" {
		t.Fatalf("tool caches: %v", caches)
	}
	if r := run(t, "environments", "tool-caches", "evict", "npm"); r.code != 0 {
		t.Fatalf("evict: exit %d: %s", r.code, r.err)
	}
}

func TestGitConnectionsAndReposShowTheirStatus(t *testing.T) {
	f := &fakeCore{orgs: []map[string]string{{"slug": "acme"}}}
	srv := setup(t, f)
	run(t, "auth", "login", "--server", srv.URL)
	r := run(t, "git", "connections")
	if r.code != 0 {
		t.Fatalf("exit %d: %s", r.code, r.err)
	}
	if c := lines(t, r.stdout)[0]["connections"].([]any)[0].(map[string]any); c["status"] != "suspended" {
		t.Fatalf("connection: %v", c)
	}
	r = run(t, "git", "repos", "list")
	if r.code != 0 {
		t.Fatalf("exit %d: %s", r.code, r.err)
	}
	if repo := lines(t, r.stdout)[0]["repositories"].([]any)[0].(map[string]any); repo["status"] != "removed" {
		t.Fatalf("repository: %v", repo)
	}

	rows := connectionRows([]connection{{Account: "acme", Provider: "github", Host: "github.com", ExternalID: "7", Status: "suspended"}})
	if got := strings.Join(rows[0], " "); got != "acme github github.com 7 suspended" {
		t.Fatalf("connection row: %q", got)
	}
	rows = repositoryRows([]repository{{Path: "acme/api", Host: "github.com", DefaultBranch: "main", PushBranches: []string{"bree/*"}, Status: "removed"}})
	if got := strings.Join(rows[0], " "); got != "acme/api github.com main bree/* removed" {
		t.Fatalf("repository row: %q", got)
	}
}

func TestTaskSettingsShowAndSet(t *testing.T) {
	f := &fakeCore{orgs: []map[string]string{{"slug": "acme"}}}
	srv := setup(t, f)
	run(t, "auth", "login", "--server", srv.URL)
	if r := run(t, "tasks", "settings"); r.code != 0 || lines(t, r.stdout)[0]["task_settings"].(map[string]any)["inactive_hours"] != 336.0 {
		t.Fatalf("settings: exit %d: %s %s", r.code, r.stdout, r.err)
	}
	if r := run(t, "tasks", "settings", "set", "--after-inactive", "30d", "--default-after-pr-closed"); r.code != 0 {
		t.Fatalf("set: exit %d: %s", r.code, r.err)
	}
	f.mu.Lock()
	body := f.bodies["PATCH /api/v0/task-settings"]
	f.mu.Unlock()
	if v, ok := body["pull_request_closed_hours"]; body["inactive_hours"] != 720.0 || !ok || v != nil {
		t.Fatalf("patched %v", body)
	}
	if r := run(t, "tasks", "settings", "set", "--after-inactive", "90m"); r.code == 0 {
		t.Fatalf("a part of an hour should be refused")
	}
	if r := run(t, "tasks", "settings", "set"); r.code == 0 {
		t.Fatalf("setting nothing should be refused")
	}
}

func TestParseHours(t *testing.T) {
	for in, want := range map[string]int{"14d": 336, "36h": 36, "0h": 0, "1h0m": 1} {
		if got, err := parseHours(in); err != nil || got != want {
			t.Errorf("parseHours(%q) = %d, %v; want %d", in, got, err, want)
		}
	}
	for _, in := range []string{"1.5d", "-2d", "30m", "soon"} {
		if _, err := parseHours(in); err == nil {
			t.Errorf("parseHours(%q) should fail", in)
		}
	}
}

func TestBuildsFollowAndCancel(t *testing.T) {
	f := &fakeCore{orgs: []map[string]string{{"slug": "acme"}}}
	srv := setup(t, f)
	run(t, "auth", "login", "--server", srv.URL)
	if r := run(t, "builds", "follow", "b1"); r.code != 0 {
		t.Fatalf("following a ready build: exit %d: %s", r.code, r.err)
	}
	if r := run(t, "builds", "follow", "b2"); r.code == 0 || !strings.Contains(r.err+r.stdout, "cancelled") {
		t.Fatalf("following a cancelled build should fail: exit %d: %s %s", r.code, r.stdout, r.err)
	}
	if r := run(t, "builds", "cancel", "b1"); r.code != 0 {
		t.Fatalf("cancel: exit %d: %s", r.code, r.err)
	}
}

func TestSecretsGoInFromStdinWithTheirGrant(t *testing.T) {
	f := &fakeCore{orgs: []map[string]string{{"slug": "acme"}}}
	srv := setup(t, f)
	run(t, "auth", "login", "--server", srv.URL)

	r := runWithStdin(t, "correct-horse\n", "secrets", "set", "seed-key", "--mount", "--egress-host", "npm.example.com", "--for", "builds,agents", "--header", "Authorization", "--prefix", "Bearer ", "--repository", "acme/api")
	if r.code != 0 {
		t.Fatalf("exit %d: %s", r.code, r.err)
	}
	if strings.Contains(r.stdout+r.err, "correct-horse") {
		t.Fatal("the value was echoed")
	}
	body := f.bodies["PUT /api/v0/secrets/seed-key"]
	if body["value_base64"] != base64.StdEncoding.EncodeToString([]byte("correct-horse")) {
		t.Errorf("value: %v", body["value_base64"])
	}
	grant, _ := json.Marshal(body["grant"])
	if string(grant) != `{"egress":{"for":["builds","agents"],"header":"Authorization","hosts":["npm.example.com"],"prefix":"Bearer "},"mount":true,"repositories":["acme/api"]}` {
		t.Errorf("grant: %s", grant)
	}
	if !strings.Contains(r.stdout, `"result":"set"`) {
		t.Errorf("stdout: %s", r.stdout)
	}

	if r := runWithStdin(t, "", "secrets", "grant", "seed-key", "--none"); r.code != 0 {
		t.Fatalf("grant --none: exit %d: %s", r.code, r.err)
	}
	if g, ok := f.bodies["PUT /api/v0/secrets/seed-key"]["grant"]; !ok || g != nil {
		t.Errorf("--none sends a null grant: %v", f.bodies["PUT /api/v0/secrets/seed-key"])
	}
	if r := runWithStdin(t, "x\n", "secrets", "set", "seed-key", "--egress-host", "a.example.com", "--for", "builds"); r.code != clierr.ExitUsage {
		t.Errorf("an egress host without a header: exit %d", r.code)
	}
	if r := runWithStdin(t, "x\n", "secrets", "set", "seed-key", "--egress-host", "a.example.com", "--header", "X"); r.code != clierr.ExitUsage || !strings.Contains(r.err, "--for") {
		t.Errorf("an egress host without --for: exit %d %s", r.code, r.err)
	}

	r = run(t, "builds", "approve", "b1", "--secret", "seed-key")
	if r.code != 0 || !strings.Contains(r.stdout, "b2") {
		t.Fatalf("approve: exit %d: %s %s", r.code, r.stdout, r.err)
	}
	if got, _ := json.Marshal(f.bodies["POST /api/v0/builds/b1/approve"]); string(got) != `{"secrets":["seed-key"]}` {
		t.Errorf("approve body: %s", got)
	}
}

func TestAnInvitationGivesItsLinkAndCanBeSentInSlack(t *testing.T) {
	f := &fakeCore{orgs: []map[string]string{{"slug": "acme"}}}
	srv := setup(t, f)
	run(t, "auth", "login", "--server", srv.URL)

	r := run(t, "invites", "create", "--email", "ana@acme.test", "--slack", "@ana", "--json")
	if r.code != 0 {
		t.Fatalf("exit %d: %s", r.code, r.err)
	}
	if f.bodies["POST /api/v0/invitations"]["slack"] != "@ana" {
		t.Errorf("body: %v", f.bodies["POST /api/v0/invitations"])
	}
	out := lines(t, r.stdout)[0]
	if out["url"] != "http://core/invite/bi_link" || out["slack"].(map[string]any)["status"] != "sent" {
		t.Errorf("stdout: %s", r.stdout)
	}

	r = run(t, "invites", "create", "--email", "bo@acme.test", "--slack", "@bo", "--json")
	if r.code != 1 || !strings.Contains(r.err, "sending it in Slack failed: nobody in Acme goes by @bo. Share the link instead") {
		t.Errorf("exit %d: %s", r.code, r.err)
	}
	if !strings.Contains(r.stdout, "http://core/invite/bi_link") {
		t.Errorf("the link is still given: %s", r.stdout)
	}
}

func TestFollowingATaskShowsItsBuildFirst(t *testing.T) {
	f := &fakeCore{orgs: []map[string]string{{"slug": "acme"}}, building: true}
	srv := setup(t, f)
	run(t, "auth", "login", "--server", srv.URL)

	for _, args := range [][]string{
		{"tasks", "start", "acme/api", "--new", "fix", "the", "build"},
		{"tasks", "watch", "t1", "--until-idle"},
	} {
		r := run(t, args...)
		if r.code != 0 {
			t.Fatalf("%v: exit %d: %s", args, r.code, r.err)
		}
		var events []string
		for _, e := range lines(t, r.stdout) {
			if e["event"] != "agent_event" || events[len(events)-1] != "agent_event" {
				events = append(events, e["event"].(string))
			}
		}
		want := "[build.started build.step build.build agent_event]"
		if args[1] == "start" {
			want = "[started " + want[1:]
		}
		if fmt.Sprint(events) != want {
			t.Fatalf("%v: events %v, want %s", args, events, want)
		}
	}
}

func TestABuildsProgressFitsOnOneLine(t *testing.T) {
	p := &buildProgress{id: "b1", environment: "demo", running: map[string]bool{}}
	if got := p.line(); got != "building demo: starting · bree builds follow b1" {
		t.Fatalf("line: %q", got)
	}
	for _, e := range []buildEvent{
		{Event: "step", Step: "postgres", Status: "running"},
		{Event: "step", Step: "postgres", Status: "done"},
		{Event: "step", Step: "tools", Status: "cached"},
		{Event: "step", Step: "seed", Status: "running"},
		{Event: "log", Step: "seed", Output: "inserting"},
	} {
		p.apply(e)
	}
	if got := p.line(); got != "building demo: seed (2 steps done) · bree builds follow b1" {
		t.Fatalf("line: %q", got)
	}
	p.apply(buildEvent{Event: "warming"})
	if got := p.line(); !strings.Contains(got, "booting its workspace") {
		t.Fatalf("line: %q", got)
	}
}

func TestRegisteringAnExtensionApprovesOnlyWhenAsked(t *testing.T) {
	f := &fakeCore{orgs: []map[string]string{{"slug": "acme"}}}
	srv := setup(t, f)
	run(t, "auth", "login", "--server", srv.URL)
	secret := "worker-secret-at-least-32-bytes-long"

	r := runWithStdin(t, secret+"\n", "extensions", "register", "http://localhost:8787")
	if r.code != clierr.ExitPending || !strings.Contains(r.err, "bree extensions approve v2") {
		t.Fatalf("without a terminal or --yes: exit %d: %s", r.code, r.err)
	}
	out := lines(t, r.stdout)[0]
	if out["result"] != "pending" || len(out["new_permissions"].([]any)) != 1 {
		t.Fatalf("stdout: %s", r.stdout)
	}
	if strings.Contains(r.stdout+r.err, secret) {
		t.Fatal("the secret was echoed")
	}
	if f.bodies["POST /api/v0/extension-versions/v2/approve"] != nil {
		t.Fatal("approved without being asked")
	}

	t.Setenv("BREE_WORKER_SECRET", secret)
	r = run(t, "extensions", "register", "http://localhost:8787", "--yes")
	if r.code != 0 || lines(t, r.stdout)[0]["result"] != "approved" {
		t.Fatalf("--yes: exit %d: %s %s", r.code, r.stdout, r.err)
	}
	if got := f.bodies["POST /api/v0/extensions"]; got["url"] != "http://localhost:8787" || got["secret"] != secret {
		t.Errorf("register body: %v", got)
	}

	t.Setenv("BREE_WORKER_SECRET", "")
	if r := run(t, "extensions", "register", "http://localhost:8787", "--secret", "short", "--yes"); r.code != clierr.ExitUsage || !strings.Contains(r.err, "refused") {
		t.Errorf("a refused secret: exit %d: %s", r.code, r.err)
	}
}

func TestExtensionsShowListAndDecide(t *testing.T) {
	f := &fakeCore{orgs: []map[string]string{{"slug": "acme"}}}
	srv := setup(t, f)
	run(t, "auth", "login", "--server", srv.URL)

	r := run(t, "extensions", "list")
	if r.code != 0 || lines(t, r.stdout)[0]["extensions"].([]any)[0].(map[string]any)["name"] != "triage" {
		t.Fatalf("list: exit %d: %s %s", r.code, r.stdout, r.err)
	}
	r = run(t, "extensions", "show", "triage")
	e := lines(t, r.stdout)[0]["extension"].(map[string]any)
	if r.code != 0 || e["manifest"] == nil || len(e["parked"].([]any)) != 1 || e["sdk"].(map[string]any)["name"] != "bree-ts" {
		t.Fatalf("show: exit %d: %s", r.code, r.stdout)
	}
	if r := run(t, "extensions", "show", "nope"); r.code != clierr.ExitNotFound {
		t.Errorf("show of an unknown extension: exit %d", r.code)
	}

	for verb, want := range map[string]string{"approve": "active", "decline": "declined"} {
		r := run(t, "extensions", verb, "v2")
		if r.code != 0 || lines(t, r.stdout)[0]["version"].(map[string]any)["status"] != want {
			t.Errorf("%s: exit %d: %s", verb, r.code, r.stdout)
		}
	}
	if r := run(t, "extensions", "approve", "v1"); r.code != 0 || lines(t, r.stdout)[0]["version"].(map[string]any)["status"] != "pending" {
		t.Errorf("approving a version whose worker is starting: exit %d: %s", r.code, r.stdout)
	}
	for verb, want := range map[string]string{"pause": "paused", "resume": "active"} {
		r := run(t, "extensions", verb, "triage")
		if r.code != 0 || lines(t, r.stdout)[0]["extension"].(map[string]any)["status"] != want {
			t.Errorf("%s: exit %d: %s", verb, r.code, r.stdout)
		}
	}
}

func TestWorkflowInstancesAndUnpark(t *testing.T) {
	f := &fakeCore{orgs: []map[string]string{{"slug": "acme"}}}
	srv := setup(t, f)
	run(t, "auth", "login", "--server", srv.URL)

	r := run(t, "extensions", "workflow-instances", "triage", "--status", "parked", "--type", "pull_request")
	if r.code != 0 || len(lines(t, r.stdout)[0]["workflow_instances"].([]any)) != 1 {
		t.Fatalf("workflow-instances: exit %d: %s %s", r.code, r.stdout, r.err)
	}
	if last := f.requests[len(f.requests)-1]; !strings.HasSuffix(last, "?status=parked&type=pull_request") {
		t.Errorf("workflow-instances query: %s", last)
	}
	if r := run(t, "extensions", "instances", "triage"); r.code != 0 {
		t.Errorf("instances alias: exit %d: %s", r.code, r.err)
	}

	r = run(t, "extensions", "workflow-instance", "a1")
	out := lines(t, r.stdout)[0]
	if r.code != 0 || out["workflow_instance"].(map[string]any)["state"].(map[string]any)["stage"] != "review" {
		t.Fatalf("workflow-instance: exit %d: %s", r.code, r.stdout)
	}
	if r := run(t, "extensions", "instance", "a1"); r.code != 0 {
		t.Errorf("instance alias: exit %d: %s", r.code, r.err)
	}
	call := out["deliveries"].([]any)[0].(map[string]any)["calls"].([]any)[0].(map[string]any)
	if call["action"] != "github.comment" || call["response"].(map[string]any)["status"] != float64(403) {
		t.Errorf("calls: %v", call)
	}

	for _, skip := range []bool{false, true} {
		args := []string{"extensions", "unpark", "a1"}
		if skip {
			args = append(args, "--skip")
		}
		if r := run(t, args...); r.code != 0 {
			t.Fatalf("unpark: exit %d: %s", r.code, r.err)
		}
		if got := f.bodies["POST /api/v0/workflow-instances/a1/unpark"]["skip"]; got != skip {
			t.Errorf("unpark skip=%v sent %v", skip, got)
		}
	}
}

func TestEventTypesAndSamples(t *testing.T) {
	f := &fakeCore{orgs: []map[string]string{{"slug": "acme"}}}
	srv := setup(t, f)
	run(t, "auth", "login", "--server", srv.URL)

	r := run(t, "events", "types")
	if r.code != 0 || lines(t, r.stdout)[0]["types"].([]any)[0].(map[string]any)["type"] != "pull_request" {
		t.Fatalf("types: exit %d: %s %s", r.code, r.stdout, r.err)
	}
	r = run(t, "events", "samples", "github", "pull_request", "--action", "opened", "--limit", "2")
	out := lines(t, r.stdout)[0]
	if r.code != 0 || len(out["samples"].([]any)) != 1 || out["shape"].([]any)[0].(map[string]any)["path"] != "pull_request.number" {
		t.Fatalf("samples: exit %d: %s", r.code, r.stdout)
	}
	if last := f.requests[len(f.requests)-1]; !strings.HasSuffix(last, "?action=opened&limit=2&source=github&type=pull_request") {
		t.Errorf("samples query: %s", last)
	}
	if r := run(t, "events", "samples", "github"); r.code != clierr.ExitUsage {
		t.Errorf("missing type: exit %d", r.code)
	}
}

func TestExtensionTextOutput(t *testing.T) {
	var out, errOut bytes.Buffer
	app := &App{}
	app.Out = output.New(&out, &errOut, false)
	app.Out.JSON = false
	app.printExtension(extension{Name: "triage", Status: "active", Version: "url:abcdef0123456789abcdef",
		Permissions: []permission{{"github", "write pull_requests"}}, Tools: []string{"triage_now"}})
	app.printWorkflowInstance(workflowInstance{ID: "a1", Type: "pull_request", Key: "acme/api#7", Status: "parked", ParkedReason: "retries exhausted",
		State: json.RawMessage(`{"stage":"review"}`)}, []delivery{{Kind: "event", Status: "failed", Attempts: 5, LastError: "boom",
		Calls: []journalCall{{Seq: 1, Action: "github.comment", Status: "error", Request: json.RawMessage(`{"body":"hi"}`)}}}})
	app.printExtension(extension{Name: "triage", Status: "active", Versions: []extensionVersion{
		{ID: "v2", Digest: "build:0123456789abcdef", Status: "pending", Approval: &approval{Error: "no owner has linked their Slack account (bree slack link)",
			New: []permission{{"Slack", "post in #pr-reviews (C0REVIEW)"}}}},
		{ID: "v3", Digest: "build:fedcba9876543210", Status: "pending", Approval: &approval{Asked: []string{"ada", "carol"}}}}})
	if err := printHosting(app, "acme", &hosting{Repository: "acme/ext", Environment: "extensions", Status: "deployed",
		Waiting: []waitingVersion{{Extension: "triage", VersionID: "v2", Version: "build:0123456789abcdef", Error: "Slack isn't connected"}}}); err != nil {
		t.Fatal(err)
	}
	app.printSlackChannels([]slackChannel{{ID: "C0REVIEW", Name: "pr-reviews", BreeMember: true}, {ID: "C0SECRET", Name: "pr-secret", Private: true}})
	text := out.String()
	for _, want := range []string{"version url:abcdef012345", "github  write pull_requests", "triage_now", "bree extensions unpark a1", `"stage": "review"`, "1. github.comment error", "error boom",
		"Waiting for approval: v2 (build:0123456789ab)", "Slack  post in #pr-reviews (C0REVIEW)", "! Nobody was asked: no owner has linked their Slack account",
		"bree extensions approve v2", "Asked in Slack: ada, carol", "triage build:0123456789ab (v2)", "! Nobody was asked: Slack isn't connected",
		"#pr-reviews", "C0SECRET", "private"} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q in:\n%s", want, text)
		}
	}
}

func TestActivityLines(t *testing.T) {
	snap := json.RawMessage(`{"organization":{"name":"acme"},"sandboxes":[{"state":"running"},{"state":"suspended"}],"workers":[{}]}`)
	if got := snapshotLine(snap); got != "Following acme: 1 sandboxes awake, 1 frozen, 1 workers." {
		t.Errorf("snapshot: %q", got)
	}
	got := eventLine(map[string]any{"kind": "sandbox", "sandbox": "f-abc", "state": "running", "previous": "resuming", "previous_ms": 420.0, "node": "core1"})
	if !strings.HasSuffix(got, "core1  f-abc: awake in 420 ms") {
		t.Errorf("event: %q", got)
	}
	got = eventLine(map[string]any{"kind": "app.message", "app": "crm", "from": "Ana", "bytes": 12.0, "node": "core1"})
	if !strings.HasSuffix(got, "core1  app crm: message from Ana, text withheld") {
		t.Errorf("app message: %q", got)
	}
}

func TestHelpAnswersCommandsFromTheCLIAndQuestionsFromTheCatalog(t *testing.T) {
	f := &fakeCore{orgs: []map[string]string{{"slug": "acme", "role": "owner"}}}
	srv := setup(t, f)
	if r := run(t, "auth", "login", "--server", srv.URL); r.code != 0 {
		t.Fatalf("login: %s", r.err)
	}
	before := len(f.requests)
	r := run(t, "help", "members", "list")
	if r.code != 0 || !strings.Contains(r.stdout, "List the organization's members") {
		t.Fatalf("command help: exit %d: %s %s", r.code, r.stdout, r.err)
	}
	if len(f.requests) != before {
		t.Fatalf("command help called the core: %v", f.requests[before:])
	}

	r = run(t, "help", "--json", "open a pull request")
	if r.code != 0 {
		t.Fatalf("exit %d: %s", r.code, r.err)
	}
	m := lines(t, r.stdout)[0]
	entries, _ := m["entries"].([]any)
	if m["question"] != "open a pull request" || len(entries) != 1 {
		t.Fatalf("unexpected catalog answer: %v", m)
	}
	if got := f.requests[len(f.requests)-1]; got != "GET /api/v0/catalog org=acme ?q=open+a+pull+request" {
		t.Fatalf("unexpected request: %s", got)
	}

	r = run(t, "help", "connect", "slack")
	if r.code != 0 || !strings.Contains(r.stdout, `"question":"connect slack"`) {
		t.Fatalf("a question without --json reads the catalog: exit %d: %s %s", r.code, r.stdout, r.err)
	}

	var out bytes.Buffer
	app := &App{Out: output.New(&out, &out, false)}
	app.Out.JSON = false
	printCatalog(app, "q", []catalogEntry{{Title: "request_network_access", Type: "tool", What: "Asks.",
		Agents: map[string]catalogAgent{"task": {Status: "needs_setup", Missing: []catalogNeed{{Need: "requests on", Setup: "bree network requests enable --kind task"}}}}}})
	if !strings.Contains(out.String(), "task: needs setup (requests on: bree network requests enable --kind task)") {
		t.Fatalf("text catalog: %s", out.String())
	}
}

func TestSayFailsWhenTheMessageNeverReachesTheAgent(t *testing.T) {
	srv := setup(t, &fakeCore{orgs: []map[string]string{{"slug": "acme"}}})
	run(t, "auth", "login", "--server", srv.URL)
	for _, tc := range []struct{ group, id, why string }{
		{"conversations", "c2", "the sandbox could not be set up"},
		{"tasks", "t2", "the sandbox could not be set up"},
		{"conversations", "c3", "the message was cancelled before the agent took it in"},
	} {
		r := make(chan result, 1)
		go func() { r <- run(t, tc.group, "say", tc.id, "hello") }()
		select {
		case got := <-r:
			if got.code != clierr.ExitFailed || !strings.Contains(got.err, tc.why) || !strings.Contains(got.stdout, "message_failed") {
				t.Errorf("%s: %d %s%s", tc.id, got.code, got.stdout, got.err)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("%s: still waiting for a message that failed", tc.id)
		}
	}
}
