// Package source finds a project's environment definitions on disk (ADR 0016),
// for checking them before they're pushed.
package source

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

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
