package cli

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/breehq/bree-cli/internal/clierr"
	"github.com/breehq/bree-cli/internal/output"
)

func TestExtensionSettingsShowAndSet(t *testing.T) {
	f := &fakeCore{orgs: []map[string]string{{"slug": "acme"}}}
	srv := setup(t, f)
	run(t, "auth", "login", "--server", srv.URL)

	r := run(t, "extensions", "settings")
	if r.code != 0 || lines(t, r.stdout)[0]["extension_settings"].(map[string]any)["idle_expiry_days"] != 30.0 {
		t.Fatalf("settings: exit %d: %s %s", r.code, r.stdout, r.err)
	}
	r = run(t, "extensions", "settings", "set", "--idle-expiry", "45d")
	if r.code != 0 || lines(t, r.stdout)[0]["extension_settings"].(map[string]any)["idle_expiry_days"] != 45.0 {
		t.Fatalf("set: exit %d: %s %s", r.code, r.stdout, r.err)
	}
	if body := f.bodies["PATCH /api/v0/extension-settings"]; body["idle_expiry_days"] != 45.0 {
		t.Errorf("patched %v", body)
	}
	if r := run(t, "extensions", "settings", "set", "--default-idle-expiry"); r.code != 0 {
		t.Fatalf("default: exit %d: %s", r.code, r.err)
	}
	if v, ok := f.bodies["PATCH /api/v0/extension-settings"]["idle_expiry_days"]; !ok || v != nil {
		t.Errorf("default should send null: %v", f.bodies["PATCH /api/v0/extension-settings"])
	}
	if r := run(t, "extensions", "settings", "set", "--idle-expiry", "7d"); r.code != clierr.ExitForbidden {
		t.Errorf("a member: exit %d: %s", r.code, r.err)
	}
	for _, args := range [][]string{{}, {"--idle-expiry", "0d"}, {"--idle-expiry", "366d"}, {"--idle-expiry", "36h"},
		{"--idle-expiry", "soon"}, {"--idle-expiry", "45d", "--default-idle-expiry"}} {
		if r := run(t, append([]string{"extensions", "settings", "set"}, args...)...); r.code != clierr.ExitUsage {
			t.Errorf("set %v: exit %d, want usage", args, r.code)
		}
	}
}

func TestExtensionLimits(t *testing.T) {
	f := &fakeCore{orgs: []map[string]string{{"slug": "acme"}}}
	srv := setup(t, f)
	run(t, "auth", "login", "--server", srv.URL)

	r := run(t, "extensions", "limits", "triage", "--max-workflow-instances", "20000", "--max-state", "200MB")
	if r.code != 0 {
		t.Fatalf("limits: exit %d: %s", r.code, r.err)
	}
	out := lines(t, r.stdout)[0]
	e := out["extension"].(map[string]any)
	if out["result"] != "updated" || e["limits"].(map[string]any)["max_workflow_instances"] != 20000.0 || e["usage"].(map[string]any)["live"] != 13.0 {
		t.Fatalf("stdout: %s", r.stdout)
	}
	if body := f.bodies["PATCH /api/v0/extensions/triage/limits"]; body["max_workflow_instances"] != 20000.0 || body["max_state_bytes"] != 209715200.0 {
		t.Errorf("patched %v", body)
	}
	if r := run(t, "extensions", "limits", "triage", "--default-max-state"); r.code != 0 {
		t.Fatalf("default: exit %d: %s", r.code, r.err)
	}
	body := f.bodies["PATCH /api/v0/extensions/triage/limits"]
	if v, ok := body["max_state_bytes"]; !ok || v != nil || len(body) != 1 {
		t.Errorf("default should send only max_state_bytes: null: %v", body)
	}
	if r := run(t, "extensions", "limits", "nope", "--max-state", "1GB"); r.code != clierr.ExitNotFound {
		t.Errorf("unknown extension: exit %d", r.code)
	}
	for _, args := range [][]string{{}, {"--max-workflow-instances", "0"}, {"--max-workflow-instances", "1000001"},
		{"--max-state", "512KB"}, {"--max-state", "11GB"}, {"--max-state", "lots"}, {"--max-state", "1TB"},
		{"--max-state", "1GB", "--default-max-state"}, {"--max-workflow-instances", "5", "--default-max-workflow-instances"}} {
		if r := run(t, append([]string{"extensions", "limits", "triage"}, args...)...); r.code != clierr.ExitUsage {
			t.Errorf("limits %v: exit %d, want usage", args, r.code)
		}
	}
}

func TestExtensionPrune(t *testing.T) {
	f := &fakeCore{orgs: []map[string]string{{"slug": "acme"}}}
	srv := setup(t, f)
	run(t, "auth", "login", "--server", srv.URL)

	r := run(t, "extensions", "prune", "triage", "--idle-over", "30d")
	if r.code != clierr.ExitUsage || !strings.Contains(r.err, "--yes") {
		t.Fatalf("without a terminal or --yes: exit %d: %s", r.code, r.err)
	}
	if f.bodies["POST /api/v0/extensions/triage/prune"] != nil {
		t.Fatal("pruned without confirmation")
	}
	r = run(t, "extensions", "prune", "triage", "--idle-over", "30d", "--yes")
	if r.code != 0 {
		t.Fatalf("prune: exit %d: %s", r.code, r.err)
	}
	if out := lines(t, r.stdout)[0]; out["pruned"] != 7.0 || out["result"] != "pruned" || out["idle_over_seconds"] != 2592000.0 {
		t.Errorf("stdout: %s", r.stdout)
	}
	if body := f.bodies["POST /api/v0/extensions/triage/prune"]; body["idle_over_seconds"] != 2592000.0 {
		t.Errorf("body %v", body)
	}
	if r := run(t, "extensions", "prune", "triage", "--idle-over", "90m", "--yes"); r.code != 0 {
		t.Errorf("90m: exit %d: %s", r.code, r.err)
	}
	if body := f.bodies["POST /api/v0/extensions/triage/prune"]; body["idle_over_seconds"] != 5400.0 {
		t.Errorf("body %v", body)
	}
	if r := run(t, "extensions", "prune", "nope", "--idle-over", "1h", "--yes"); r.code != clierr.ExitNotFound {
		t.Errorf("unknown extension: exit %d", r.code)
	}
	for _, args := range [][]string{{}, {"--idle-over", "59m"}, {"--idle-over", "soon"}, {"--idle-over", "-1d"}} {
		if r := run(t, append([]string{"extensions", "prune", "triage", "--yes"}, args...)...); r.code != clierr.ExitUsage {
			t.Errorf("prune %v: exit %d, want usage", args, r.code)
		}
	}
}

func TestExtensionShowPassesRetentionThrough(t *testing.T) {
	f := &fakeCore{orgs: []map[string]string{{"slug": "acme"}}}
	srv := setup(t, f)
	run(t, "auth", "login", "--server", srv.URL)
	r := run(t, "extensions", "show", "triage")
	e := lines(t, r.stdout)[0]["extension"].(map[string]any)
	u := e["usage"].(map[string]any)
	if r.code != 0 || u["largest"].(map[string]any)["key"] != "pr:1#2" || u["oldest_idle"] != nil || u["level"] != "ok" ||
		e["idle_expiry"].([]any)[0].(map[string]any)["declared"] != true || e["limits"].(map[string]any)["max_state_bytes"] != 104857600.0 {
		t.Fatalf("show: exit %d: %s", r.code, r.stdout)
	}
}

func TestRetentionTextOutput(t *testing.T) {
	now = func() time.Time { return time.Date(2026, 12, 14, 0, 0, 0, 0, time.UTC) }
	t.Cleanup(func() { now = time.Now })
	var out, errOut bytes.Buffer
	app := &App{}
	app.Out = output.New(&out, &errOut, false)
	app.Out.JSON = false
	e := extension{Name: "triage", Status: "active",
		Limits: &extensionLimits{MaxWorkflowInstances: 10000, MaxStateBytes: 104857600},
		Usage: &extensionUsage{Live: 8500, StateBytes: 1536, Level: "warning",
			Largest:    &largestInstance{ID: "w1", Type: "pr", Key: "pr:1#2", StateBytes: 2048},
			OldestIdle: &idleInstance{ID: "w2", Type: "pr", Key: "pr:1#3", IdleSince: "2026-11-01T00:00:00Z"}},
		IdleExpiry: []idleExpiry{{WorkflowInstanceType: "pr", Days: 90, Declared: true}, {WorkflowInstanceType: "repo", Days: 30}}}
	e.Limits.Defaults.MaxStateBytes = true
	e.Usage.WorkflowInstances.Active, e.Usage.WorkflowInstances.Parked, e.Usage.WorkflowInstances.Done = 8400, 100, 40
	app.printExtension(e)
	e.Usage.Level = "reached"
	app.printRetention(e)
	text := out.String()
	for _, want := range []string{"Workflow instances: 8,400 active, 100 parked, 40 done", "State: 1.5 KB", "Largest: pr pr:1#2, 2 KB",
		"Idle longest: pr pr:1#3, idle 43 days", "workflow instances  8,500 of 10,000 (85%)\n", "state               1.5 KB of 100 MB (<1%) (the default)",
		"! Over 80% of a limit is used.", "bree extensions prune triage --idle-over 30d",
		"! A limit is reached: new workflow instances are refused; existing ones keep working.",
		"pr    90 days, declared by the extension", "repo  30 days, the organization's default"} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q in:\n%s", want, text)
		}
	}
}

func TestParseSizeAndDurations(t *testing.T) {
	for in, want := range map[string]int64{"200MB": 209715200, "1GB": 1 << 30, "512MiB": 512 << 20, "1.5gb": 3 << 29, "100 MB": 104857600, "4096": 4096, "2k": 2048} {
		if got, err := parseSize(in); err != nil || got != want {
			t.Errorf("parseSize(%q) = %d, %v; want %d", in, got, err, want)
		}
	}
	for _, in := range []string{"", "MB", "1.5", "1TB", "-1MB", "1e3MB"} {
		if _, err := parseSize(in); err == nil {
			t.Errorf("parseSize(%q) should fail", in)
		}
	}
	for in, want := range map[string]int64{"30d": 2592000, "1h": 3600, "90m": 5400} {
		if got, err := parseSeconds(in); err != nil || got != want {
			t.Errorf("parseSeconds(%q) = %d, %v; want %d", in, got, err, want)
		}
	}
	for in, want := range map[string]int{"45d": 45, "1d": 1, "365d": 365, "48h": 2} {
		if got, err := parseDays(in); err != nil || got != want {
			t.Errorf("parseDays(%q) = %d, %v; want %d", in, got, err, want)
		}
	}
	for in, want := range map[int64]string{0: "0 bytes", 1023: "1023 bytes", 104857600: "100 MB", 10 << 30: "10 GB", 123456: "120.6 KB"} {
		if got := sizeText(in); got != want {
			t.Errorf("sizeText(%d) = %q; want %q", in, got, want)
		}
	}
	if got := thousands(1000000); got != "1,000,000" {
		t.Errorf("thousands: %q", got)
	}
}
