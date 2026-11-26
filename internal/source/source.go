// Package source turns a project directory into a tree the core stores by
// content (ADR 0016): each file's sha256, uploaded only if the organization
// doesn't have it yet, then a manifest naming them. Nothing is committed or
// pushed; the files are read as they are on disk.
package source

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
)

// Entry is one file in a tree. A symlink's blob is its target.
type Entry struct {
	Path string      `json:"path"`
	Mode fs.FileMode `json:"mode"`
	Hash string      `json:"hash"`
	Size int64       `json:"size"`
}

// Root finds the project: the nearest directory, from dir up, with a .bree directory.
func Root(dir string) (string, error) {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	for d := dir; ; d = filepath.Dir(d) {
		if st, err := os.Stat(filepath.Join(d, ".bree")); err == nil && st.IsDir() {
			return d, nil
		}
		if filepath.Dir(d) == d {
			return "", fmt.Errorf("no .bree directory in %s or above it", dir)
		}
	}
}

// Definitions reads .bree/environments/*.yml, by environment name.
func Definitions(root string) (map[string]string, error) {
	paths, err := filepath.Glob(filepath.Join(root, ".bree", "environments", "*.yml"))
	if err != nil {
		return nil, err
	}
	defs := map[string]string{}
	for _, p := range paths {
		b, err := os.ReadFile(p)
		if err != nil {
			return nil, err
		}
		defs[strings.TrimSuffix(filepath.Base(p), ".yml")] = string(b)
	}
	return defs, nil
}

// Files lists the project's files, relative and slash-separated. In a git
// repository that's what git would see: tracked files and untracked ones that
// aren't ignored, committed or not. Elsewhere, everything but .git.
func Files(root string) ([]string, error) {
	cmd := exec.Command("git", "-C", root, "ls-files", "-z", "--cached", "--others", "--exclude-standard")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if out, err := cmd.Output(); err == nil {
		seen := map[string]bool{}
		var files []string
		for _, p := range strings.Split(string(out), "\x00") {
			if p == "" || seen[p] {
				continue
			}
			seen[p] = true
			// Deleted but still tracked.
			if _, err := os.Lstat(filepath.Join(root, filepath.FromSlash(p))); errors.Is(err, fs.ErrNotExist) {
				continue
			}
			files = append(files, p)
		}
		sort.Strings(files)
		return files, nil
	}
	var files []string
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && d.Name() == ".git" {
			return filepath.SkipDir
		}
		if d.Type().IsRegular() || d.Type()&fs.ModeSymlink != 0 {
			rel, _ := filepath.Rel(root, p)
			files = append(files, filepath.ToSlash(rel))
		}
		return nil
	})
	sort.Strings(files)
	return files, err
}

// Hash hashes each file. Modes are normalized to what builds care about:
// executable or not, and symlinks.
func Hash(root string, files []string) ([]Entry, error) {
	entries := make([]Entry, 0, len(files))
	for _, rel := range files {
		p := filepath.Join(root, filepath.FromSlash(rel))
		st, err := os.Lstat(p)
		if err != nil {
			return nil, err
		}
		var e Entry
		switch {
		case st.Mode()&fs.ModeSymlink != 0:
			target, err := os.Readlink(p)
			if err != nil {
				return nil, err
			}
			sum := sha256.Sum256([]byte(target))
			e = Entry{Mode: fs.ModeSymlink | 0o777, Hash: hex.EncodeToString(sum[:]), Size: int64(len(target))}
		case st.Mode().IsRegular():
			h, err := hashFile(p)
			if err != nil {
				return nil, err
			}
			mode := fs.FileMode(0o644)
			if st.Mode()&0o111 != 0 {
				mode = 0o755
			}
			e = Entry{Mode: mode, Hash: h, Size: st.Size()}
		default:
			continue
		}
		e.Path = rel
		entries = append(entries, e)
	}
	return entries, nil
}

func hashFile(p string) (string, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// Read returns a blob's content: the file, or a symlink's target.
func Read(root string, e Entry) ([]byte, error) {
	p := filepath.Join(root, filepath.FromSlash(e.Path))
	if e.Mode&fs.ModeSymlink != 0 {
		t, err := os.Readlink(p)
		return []byte(t), err
	}
	return os.ReadFile(p)
}
