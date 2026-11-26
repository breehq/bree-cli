package source

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRootFilesAndHash(t *testing.T) {
	root := t.TempDir()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.MkdirAll(filepath.Join(root, ".bree", "environments"), 0o755))
	must(os.WriteFile(filepath.Join(root, ".bree", "environments", "demo.yml"), []byte("version: 0\n"), 0o644))
	must(os.MkdirAll(filepath.Join(root, "app", "bin"), 0o755))
	must(os.WriteFile(filepath.Join(root, "app", "bin", "run"), []byte("#!/bin/sh\n"), 0o755))
	must(os.Symlink("bin/run", filepath.Join(root, "app", "run")))
	must(os.MkdirAll(filepath.Join(root, ".git"), 0o755))
	must(os.WriteFile(filepath.Join(root, ".git", "HEAD"), []byte("x"), 0o644))

	got, err := Root(filepath.Join(root, "app", "bin"))
	if err != nil || got != root {
		t.Fatalf("root %q %v", got, err)
	}
	defs, _ := Definitions(root)
	if defs["demo"] != "version: 0\n" {
		t.Fatalf("definitions %v", defs)
	}
	files, err := Files(root)
	must(err)
	want := []string{".bree/environments/demo.yml", "app/bin/run", "app/run"}
	if len(files) != len(want) {
		t.Fatalf("files %v", files)
	}
	entries, err := Hash(root, files)
	must(err)
	if entries[1].Mode != 0o755 || entries[2].Mode&os.ModeSymlink == 0 {
		t.Fatalf("modes %v %v", entries[1].Mode, entries[2].Mode)
	}
	if b, _ := Read(root, entries[2]); string(b) != "bin/run" {
		t.Fatalf("symlink blob %q", b)
	}
}
