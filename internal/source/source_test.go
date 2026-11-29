package source

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRootAndDefinitions(t *testing.T) {
	root := t.TempDir()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.MkdirAll(filepath.Join(root, ".bree", "environments"), 0o755))
	must(os.WriteFile(filepath.Join(root, ".bree", "environments", "demo.yml"), []byte("version: 1\n"), 0o644))
	must(os.MkdirAll(filepath.Join(root, "app", "bin"), 0o755))

	got, err := Root(filepath.Join(root, "app", "bin"))
	if err != nil || got != root {
		t.Fatalf("root %q %v", got, err)
	}
	defs, _ := Definitions(root)
	if defs["demo"] != "version: 1\n" {
		t.Fatalf("definitions %v", defs)
	}
}
