package cli

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/breehq/bree-cli/internal/api"
	"github.com/breehq/bree-cli/internal/clierr"
)

type profilesCore struct {
	mu     sync.Mutex
	core   *fakeCore
	bodies map[string]map[string]any
}

func (n *profilesCore) handler(t *testing.T) http.Handler {
	rest := n.core.handler(t)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		if !strings.HasPrefix(p, "/api/v0/profiles") && !strings.HasPrefix(p, "/api/v0/slack/channels/") &&
			!(r.Method == "POST" && p == "/api/v0/conversations") {
			rest.ServeHTTP(w, r)
			return
		}
		n.mu.Lock()
		defer n.mu.Unlock()
		var body map[string]any
		json.NewDecoder(r.Body).Decode(&body)
		request := r.Method + " " + p
		if r.URL.RawQuery != "" {
			request += "?" + r.URL.RawQuery
		}
		n.bodies[request] = body
		reply := func(status int, v any) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			json.NewEncoder(w).Encode(v)
		}
		refuse := func(status int, code, message string) {
			reply(status, map[string]string{"error": code, "message": message})
		}
		version := map[string]any{"version": 3, "display_name": "Sam", "instructions": "Help.", "procedures": []any{},
			"tools": nil, "model": nil, "delegates": false, "created_at": "2026-12-22T00:00:00Z"}
		side := func(status string, answer any) map[string]any {
			return map[string]any{"conversation_id": "c1", "status": status, "answer": answer}
		}
		trial := func(cases ...any) map[string]any {
			return map[string]any{"trial": map[string]any{"id": "tr1", "version": 3, "active_version": 2, "tools": []string{},
				"expires_at": "2026-12-22T01:00:00Z", "cases": cases}}
		}
		refund := func(version, active map[string]any) map[string]any {
			return map[string]any{"name": "refund", "context": "Order 12", "message": "Money back?", "version": version, "active": active}
		}
		switch r.Method + " " + p {
		case "GET /api/v0/profiles":
			reply(200, map[string]any{"default": "support", "profiles": []any{map[string]any{"name": "support", "app": nil,
				"display_name": "Sam", "active_version": 2, "latest_version": 3}}})
		case "GET /api/v0/profiles/support":
			reply(200, map[string]any{"profile": map[string]any{"name": "support", "active_version": 2, "latest_version": 3,
				"versions": []any{version}, "addition": nil}})
		case "POST /api/v0/profiles/support/versions":
			reply(201, map[string]any{"version": version})
		case "POST /api/v0/profiles/long/versions":
			refuse(422, "invalid", "instructions is 12 tokens too long: 912 estimated, at most 900")
		case "POST /api/v0/profiles/support/versions/3/activate", "POST /api/v0/profiles/support/versions/3/withdraw":
			reply(200, map[string]any{"version": version})
		case "POST /api/v0/profiles/support/versions/9/activate", "POST /api/v0/profiles/support/versions/9/withdraw":
			refuse(404, "not_found", "the profile has no version by that number")
		case "PUT /api/v0/profiles/helpdesk/addition":
			reply(200, map[string]any{"addition": body["text"]})
		case "PUT /api/v0/profiles/support/addition":
			refuse(403, "forbidden", "only an owner of this organization can change its profiles")
		case "PUT /api/v0/profiles/default":
			if body["name"] == "nope" {
				refuse(404, "not_found", "no profile or app by that name")
				return
			}
			reply(200, map[string]any{"default": body["name"]})
		case "PUT /api/v0/slack/channels/C0123ABC/profile":
			reply(200, map[string]any{"channel": "C0123ABC", "profile": body["name"]})
		case "PUT /api/v0/slack/channels/general/profile":
			refuse(422, "invalid", "a Slack channel's id, such as C0123ABC (bree slack channels)")
		case "POST /api/v0/profiles/support/trials":
			if body["version"] == 9.0 {
				refuse(404, "not_found", "the profile has no version by that number")
				return
			}
			if body["app"] != nil {
				reply(201, trial())
				return
			}
			reply(201, trial(refund(side("completed", "Yes."), side("waiting", nil))))
		case "GET /api/v0/profiles/support/trials/tr1":
			reply(200, trial(refund(side("completed", "Yes."), side("failed", "the agent stopped"))))
		case "POST /api/v0/conversations":
			if body["version"] != nil && body["profile"] == nil {
				refuse(422, "invalid", "name the profile the version is of")
				return
			}
			reply(201, map[string]any{"id": "c1"})
		default:
			refuse(404, "not_found", "nothing here")
		}
	})
}

func setupProfiles(t *testing.T) *profilesCore {
	t.Helper()
	n := &profilesCore{core: &fakeCore{orgs: []map[string]string{{"slug": "acme"}}}, bodies: map[string]map[string]any{}}
	srv := setup(t, n)
	if r := run(t, "auth", "login", "--server", srv.URL); r.code != 0 {
		t.Fatalf("login: %d %s", r.code, r.err)
	}
	return n
}

func sentToProfiles(n *profilesCore, request string) string {
	b, _ := json.Marshal(n.bodies[request])
	return string(b)
}

func profileDir(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, text := range files {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func supportDir(t *testing.T, manifest string) string {
	return profileDir(t, map[string]string{
		"profile.toml":                manifest,
		"instructions.md":             "Help.\n",
		"procedures/refunds/SKILL.md": "---\nname: refunds\ndescription: \"When money comes back: refunds\"\n---\n\n1. Look it up.\n",
	})
}

func TestProfilesListAndShow(t *testing.T) {
	n := setupProfiles(t)

	r := run(t, "profiles", "list")
	got := lines(t, r.stdout)[0]
	if r.code != 0 || got["default"] != "support" || got["profiles"].([]any)[0].(map[string]any)["name"] != "support" {
		t.Fatalf("list: %d %s %s", r.code, r.stdout, r.err)
	}
	if r := run(t, "profiles", "show", "support"); r.code != 0 || lines(t, r.stdout)[0]["profile"].(map[string]any)["active_version"] != 2.0 {
		t.Fatalf("show: %d %s", r.code, r.stdout)
	}
	run(t, "profiles", "show", "support", "--app", "desk")
	if _, ok := n.bodies["GET /api/v0/profiles/support?app=desk"]; !ok {
		t.Errorf("show didn't name the app: %v", n.bodies)
	}
	if r := run(t, "profiles", "show", "nope"); r.code != clierr.ExitNotFound {
		t.Errorf("show of an unknown profile: %d %s", r.code, r.stdout)
	}
}

func TestProfilesPushSendsTheWholeDirectory(t *testing.T) {
	n := setupProfiles(t)
	const request = "POST /api/v0/profiles/support/versions"

	r := run(t, "profiles", "push", supportDir(t, "name = \"support\"\ndisplay_name = \"Sam\"\n"))
	if r.code != 0 || lines(t, r.stdout)[0]["result"] != "published" {
		t.Fatalf("push: %d %s %s", r.code, r.stdout, r.err)
	}
	want := `{"delegates":false,"display_name":"Sam","instructions":"Help.\n","model":null,"procedures":[{"body":"1. Look it up.","name":"refunds","when":"When money comes back: refunds"}],"tools":null}`
	if got := sentToProfiles(n, request); got != want {
		t.Errorf("body: %s", got)
	}

	full := supportDir(t, "name = \"support\"\ndisplay_name = \"Sam\"\ntools = []\nmodel = \"m-1\"\ndelegates = true\n")
	r = run(t, "profiles", "push", full, "--app", "desk", "--activate")
	if r.code != 0 || lines(t, r.stdout)[0]["result"] != "activated" {
		t.Fatalf("push --activate: %d %s %s", r.code, r.stdout, r.err)
	}
	if got := sentToProfiles(n, request); !strings.Contains(got, `"app":"desk"`) || !strings.Contains(got, `"tools":[]`) ||
		!strings.Contains(got, `"model":"m-1"`) || !strings.Contains(got, `"delegates":true`) {
		t.Errorf("body with everything set: %s", got)
	}
	if got := sentToProfiles(n, "POST /api/v0/profiles/support/versions/3/activate"); got != `{"app":"desk","move_open":false}` {
		t.Errorf("activation body: %s", got)
	}

	r = run(t, "profiles", "push", supportDir(t, "name = \"long\"\n"))
	if r.code != clierr.ExitUsage || !strings.Contains(r.err, "912 estimated, at most 900") {
		t.Errorf("over a limit: %d %s", r.code, r.err)
	}
}

func TestProfilesPushRefusesWhatItWouldNotSend(t *testing.T) {
	n := setupProfiles(t)
	const manifest = "name = \"support\"\n"
	outside := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(outside, []byte("---\nname: refunds\ndescription: d\n---\nsecret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	linked := func(at, target string) string {
		dir := supportDir(t, manifest)
		path := filepath.Join(dir, at)
		if err := os.RemoveAll(path); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, path); err != nil {
			t.Fatal(err)
		}
		return dir
	}
	elsewhere := supportDir(t, manifest)
	skill := func(text string) string {
		return profileDir(t, map[string]string{"profile.toml": manifest, "instructions.md": "Help.", "procedures/refunds/SKILL.md": text})
	}
	for name, c := range map[string]struct{ dir, says string }{
		"unknown key":             {supportDir(t, manifest+"harness = \"x\"\n"), `unknown key "harness"`},
		"no name":                 {supportDir(t, "display_name = \"Sam\"\n"), "name is missing"},
		"not TOML":                {supportDir(t, "name: support"), "profile.toml"},
		"no instructions":         {profileDir(t, map[string]string{"profile.toml": manifest}), "instructions.md"},
		"linked manifest":         {linked("profile.toml", filepath.Join(elsewhere, "profile.toml")), "symlink"},
		"linked instructions":     {linked("instructions.md", outside), "symlink"},
		"linked procedures":       {linked("procedures", filepath.Join(elsewhere, "procedures")), "symlink"},
		"linked procedure":        {linked("procedures/refunds", filepath.Join(elsewhere, "procedures", "refunds")), "symlink"},
		"linked SKILL.md":         {linked("procedures/refunds/SKILL.md", outside), "symlink"},
		"no front matter":         {skill("1. Look it up."), "front matter"},
		"unknown front matter":    {skill("---\nname: refunds\ndescription: d\nmodel: x\n---\nb"), "name and description"},
		"block description":       {skill("---\nname: refunds\ndescription: >\n---\nb"), "on its own line"},
		"no description":          {skill("---\nname: refunds\n---\nb"), "both name and description"},
		"name unlike its folder":  {skill("---\nname: returns\ndescription: d\n---\nb"), "after its directory"},
		"a file beside the skill": {profileDir(t, map[string]string{"profile.toml": manifest, "instructions.md": "Help.", "procedures/refunds/run.sh": "x"}), "only SKILL.md"},
	} {
		r := run(t, "profiles", "push", c.dir)
		if r.code != clierr.ExitUsage || !strings.Contains(r.err, c.says) {
			t.Errorf("%s: %d %s", name, r.code, r.err)
		}
	}
	for request := range n.bodies {
		t.Errorf("sent %s", request)
	}
}

func TestProfilesActivateAndWithdraw(t *testing.T) {
	n := setupProfiles(t)

	r := run(t, "profiles", "activate", "support", "3", "--move-open")
	if r.code != 0 || lines(t, r.stdout)[0]["result"] != "activated" {
		t.Fatalf("activate: %d %s %s", r.code, r.stdout, r.err)
	}
	if got := sentToProfiles(n, "POST /api/v0/profiles/support/versions/3/activate"); got != `{"move_open":true}` {
		t.Errorf("activate body: %s", got)
	}
	r = run(t, "profiles", "withdraw", "support", "3", "--activate", "2", "--app", "desk")
	if r.code != 0 || lines(t, r.stdout)[0]["result"] != "withdrawn" {
		t.Fatalf("withdraw: %d %s %s", r.code, r.stdout, r.err)
	}
	if got := sentToProfiles(n, "POST /api/v0/profiles/support/versions/3/withdraw"); got != `{"activate":2,"app":"desk"}` {
		t.Errorf("withdraw body: %s", got)
	}
	run(t, "profiles", "withdraw", "support", "3")
	if got := sentToProfiles(n, "POST /api/v0/profiles/support/versions/3/withdraw"); got != `{}` {
		t.Errorf("plain withdraw body: %s", got)
	}
	for _, args := range [][]string{
		{"activate", "support", "latest"}, {"activate", "support", "0"}, {"withdraw", "support", "x"},
		{"withdraw", "support", "3", "--activate", "0"},
	} {
		if r := run(t, append([]string{"profiles"}, args...)...); r.code != clierr.ExitUsage {
			t.Errorf("%v: %d %s", args, r.code, r.err)
		}
	}
	for _, verb := range []string{"activate", "withdraw"} {
		if r := run(t, "profiles", verb, "support", "9"); r.code != clierr.ExitNotFound {
			t.Errorf("%s of a version there isn't: %d %s", verb, r.code, r.err)
		}
	}
}

func TestProfilesAdditionDefaultAndChannel(t *testing.T) {
	n := setupProfiles(t)
	const addition = "PUT /api/v0/profiles/helpdesk/addition"
	file := filepath.Join(t.TempDir(), "add.md")
	if err := os.WriteFile(file, []byte("From a file."), 0o600); err != nil {
		t.Fatal(err)
	}

	for flags, want := range map[string]string{
		"--text=Escalate.": `{"app":"desk","text":"Escalate."}`,
		"--file=" + file:   `{"app":"desk","text":"From a file."}`,
		"--clear":          `{"app":"desk","text":""}`,
	} {
		r := run(t, "profiles", "addition", "helpdesk", "--app", "desk", flags)
		if got := sentToProfiles(n, addition); r.code != 0 || got != want {
			t.Errorf("%s: %d %s %s", flags, r.code, r.err, got)
		}
	}
	for _, args := range [][]string{
		{"helpdesk", "--text", "x"},
		{"helpdesk", "--app", "desk"},
		{"helpdesk", "--app", "desk", "--text", "x", "--clear"},
		{"helpdesk", "--app", "desk", "--text", " "},
		{"helpdesk", "--app", "desk", "--file", file + ".missing"},
	} {
		if r := run(t, append([]string{"profiles", "addition"}, args...)...); r.code != clierr.ExitUsage {
			t.Errorf("%v: %d %s", args, r.code, r.err)
		}
	}
	if r := run(t, "profiles", "addition", "support", "--app", "desk", "--text", "x"); r.code != clierr.ExitForbidden {
		t.Errorf("addition by a member: %d %s", r.code, r.err)
	}

	if r := run(t, "profiles", "default"); r.code != 0 || lines(t, r.stdout)[0]["default"] != "support" {
		t.Errorf("default: %d %s", r.code, r.stdout)
	}
	r := run(t, "profiles", "default", "bree")
	if got := sentToProfiles(n, "PUT /api/v0/profiles/default"); r.code != 0 || got != `{"name":"bree"}` || lines(t, r.stdout)[0]["result"] != "updated" {
		t.Errorf("set default: %d %s %s", r.code, r.stdout, got)
	}
	if r := run(t, "profiles", "default", "nope"); r.code != clierr.ExitNotFound {
		t.Errorf("unknown default: %d %s", r.code, r.err)
	}

	const channel = "PUT /api/v0/slack/channels/C0123ABC/profile"
	if r := run(t, "profiles", "channel", "C0123ABC", "support"); r.code != 0 || sentToProfiles(n, channel) != `{"name":"support"}` {
		t.Errorf("channel: %d %s %s", r.code, r.err, sentToProfiles(n, channel))
	}
	if r := run(t, "profiles", "channel", "C0123ABC", "--clear"); r.code != 0 || sentToProfiles(n, channel) != `{"name":null}` {
		t.Errorf("channel --clear: %d %s %s", r.code, r.err, sentToProfiles(n, channel))
	}
	for _, args := range [][]string{{"C0123ABC"}, {"C0123ABC", "support", "--clear"}, {"general", "support"}} {
		if r := run(t, append([]string{"profiles", "channel"}, args...)...); r.code != clierr.ExitUsage {
			t.Errorf("%v: %d %s", args, r.code, r.err)
		}
	}
}

func TestProfilesTryWaitsAndShowsBothAnswers(t *testing.T) {
	n := setupProfiles(t)
	cases := filepath.Join(profileDir(t, map[string]string{
		"cases.json": `[{"name":"refund","context":"Order 12","message":"Money back?"}]`,
		"extra.json": `[{"name":"a","message":"m","tools":[]}]`,
		"empty.json": `[]`,
		"two.json":   `[{"name":"a","message":"m"}][]`,
		"blank.json": `[{"name":"a"}]`,
	}), "cases.json")

	r := run(t, "profiles", "try", "support", "--version", "3", "--cases", cases)
	got := lines(t, r.stdout)
	if r.code != clierr.ExitFailed || got[0]["event"] != "heartbeat" || got[1]["trial"].(map[string]any)["cases"].([]any)[0].(map[string]any)["active"].(map[string]any)["answer"] != "the agent stopped" {
		t.Fatalf("try: %d %s %s", r.code, r.stdout, r.err)
	}
	if !strings.Contains(r.err, "No tools are offered") {
		t.Errorf("didn't say there are no tools: %s", r.err)
	}
	want := `{"cases":[{"context":"Order 12","message":"Money back?","name":"refund"}],"tools":[],"version":3}`
	if body := sentToProfiles(n, "POST /api/v0/profiles/support/trials"); body != want {
		t.Errorf("trial body: %s", body)
	}

	r = run(t, "profiles", "try", "support", "--version", "9", "--cases", cases, "--tool", "a__b,c__*")
	if body := sentToProfiles(n, "POST /api/v0/profiles/support/trials"); r.code != clierr.ExitNotFound ||
		!strings.Contains(body, `"tools":["a__b","c__*"]`) {
		t.Errorf("try refused: %d %s %s", r.code, r.err, body)
	}

	r = run(t, "profiles", "try", "support", "--version", "3", "--tool", "desk__reply", "--app", "desk")
	if body := sentToProfiles(n, "POST /api/v0/profiles/support/trials"); r.code != 0 || body != `{"app":"desk","tools":["desk__reply"],"version":3}` {
		t.Errorf("an app's trial: %d %s %s", r.code, r.err, body)
	}

	dir := filepath.Dir(cases)
	for _, args := range [][]string{
		{"--cases", cases},
		{"--version", "3"},
		{"--version", "3", "--cases", cases, "--app", "desk"},
		{"--version", "3", "--cases", filepath.Join(dir, "extra.json")},
		{"--version", "3", "--cases", filepath.Join(dir, "empty.json")},
		{"--version", "3", "--cases", filepath.Join(dir, "two.json")},
		{"--version", "3", "--cases", filepath.Join(dir, "blank.json")},
		{"--version", "3", "--cases", filepath.Join(dir, "missing.json")},
	} {
		if r := run(t, append([]string{"profiles", "try", "support"}, args...)...); r.code != clierr.ExitUsage {
			t.Errorf("%v: %d %s", args, r.code, r.err)
		}
	}
}

func TestANewConversationNamesItsProfile(t *testing.T) {
	n := setupProfiles(t)

	r := run(t, "conversations", "new", "--agent-profile", "support", "--version", "3")
	if got := sentToProfiles(n, "POST /api/v0/conversations"); r.code != 0 || got != `{"profile":"support","version":3}` {
		t.Errorf("new: %d %s %s", r.code, r.err, got)
	}
	run(t, "conversations", "new")
	if got := sentToProfiles(n, "POST /api/v0/conversations"); got != `{}` {
		t.Errorf("new without a profile: %s", got)
	}
	if r := run(t, "conversations", "new", "--version", "3"); r.code != clierr.ExitUsage {
		t.Errorf("a version of no profile: %d %s", r.code, r.err)
	}
}

func TestProfilesAndTrialsReadForPeople(t *testing.T) {
	app, out := textApp()
	active, gone, addition := 2, "2026-12-22T00:00:00Z", "Escalate."
	showAgentProfile(app, agentProfile{Name: "support", ActiveVersion: &active, Addition: &addition, Versions: []profileVersion{
		{Version: 3, WithdrawnAt: &gone, Tools: []string{}}, {Version: 2, Delegates: true},
	}})
	two, yes, no, boom := 2, "Yes.", "No.", "boom"
	showTrial(app, profileTrial{Version: 3, ActiveVersion: &two, Cases: []trialCase{
		{Name: "refund", Tried: &trialAnswer{Status: "completed", Answer: &yes}, Active: &trialAnswer{Status: "failed", Answer: &boom}},
		{Name: "new", Tried: &trialAnswer{Status: "completed", Answer: &no}},
	}})
	showTrial(app, profileTrial{Version: 3, ActiveVersion: &two, ExpiresAt: "2026-12-22T01:00:00Z"})
	for _, want := range []string{"the app may open conversations on version 3 or version 2 (active)", "withdrawn 2026-12-22", "active", "all offered", "none", "Your organization adds:\n  Escalate.",
		"version 3\n    Yes.", "version 2 (active)\n    failed: boom", "no version is active to compare with"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("missing %q in:\n%s", want, out.String())
		}
	}

	app, out = textApp()
	showApproval(app, approvalView{ID: "a4", Kind: "profile_activation", Status: "pending", Title: "support: activate version 4",
		Summary: "Open conversations keep theirs.", Deciders: "owners", MayDecide: true, Options: []string{"approve"}})
	for _, want := range []string{"support: activate version 4", "Open conversations keep theirs.", "Decided by an owner.", "--option approve   what's described above"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("missing %q in:\n%s", want, out.String())
		}
	}
}

func TestRunsSayTheirProfileAndAWithdrawnVersion(t *testing.T) {
	var conv conversation
	if err := json.Unmarshal([]byte(`{"runs":[{"id":"r2","status":"completed","profile":"support","version":3,"withdrawn":true},{"id":"r1","status":"completed","profile":"bree","version":null,"withdrawn":false}]}`), &conv); err != nil {
		t.Fatal(err)
	}
	app, out := textApp()
	showRuns(app, conv.Runs)
	for _, want := range []string{"completed support version 3 (withdrawn)\n", "completed bree\n"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("missing %q in:\n%s", want, out.String())
		}
	}

	started := eventLine(map[string]any{"kind": "run.started", "sandbox": "f-1", "profile": "support", "version": 3.0})
	if !strings.HasSuffix(started, "started working (support version 3)") {
		t.Errorf("activity: %s", started)
	}

	var e api.Event
	if err := json.Unmarshal([]byte(`{"seq":1,"run_id":"r2","type":"acp","withdrawn":true}`), &e); err != nil {
		t.Fatal(err)
	}
	app, out = textApp()
	app.Out.JSON = true
	app.render(e)
	if !strings.Contains(out.String(), `"withdrawn":true`) {
		t.Errorf("event: %s", out.String())
	}
}
