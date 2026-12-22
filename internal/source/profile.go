package source

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/BurntSushi/toml"
)

// AgentProfile is an agent profile as a directory defines it (ADR 0040), in the
// shape a push sends. Nil Tools narrow nothing; a nil Model is the default one.
type AgentProfile struct {
	Name         string      `json:"-"`
	DisplayName  string      `json:"display_name"`
	Instructions string      `json:"instructions"`
	Procedures   []Procedure `json:"procedures"`
	Tools        []string    `json:"tools"`
	Model        *string     `json:"model"`
	Delegates    bool        `json:"delegates"`
}

// Procedure is one of a profile's procedures: a SKILL.md, whose description
// says when to use it.
type Procedure struct {
	Name string `json:"name"`
	When string `json:"when"`
	Body string `json:"body"`
}

// Profile reads the profile in dir: profile.toml, instructions.md and
// procedures/<name>/SKILL.md. It follows no symlinks, so it reads nothing
// outside dir.
func Profile(dir string) (*AgentProfile, error) {
	manifest, err := readWithin(dir, "profile.toml")
	if err != nil {
		return nil, err
	}
	var m struct {
		Name        string   `toml:"name"`
		DisplayName string   `toml:"display_name"`
		Tools       []string `toml:"tools"`
		Model       *string  `toml:"model"`
		Delegates   bool     `toml:"delegates"`
	}
	md, err := toml.Decode(manifest, &m)
	if err != nil {
		return nil, fmt.Errorf("profile.toml: %w", err)
	}
	if unknown := md.Undecoded(); len(unknown) > 0 {
		return nil, fmt.Errorf("profile.toml: unknown key %q; it takes name, display_name, tools, model and delegates", unknown[0].String())
	}
	if m.Name == "" {
		return nil, errors.New("profile.toml: name is missing")
	}
	instructions, err := readWithin(dir, "instructions.md")
	if err != nil {
		return nil, err
	}
	procedures, err := procedures(dir)
	if err != nil {
		return nil, err
	}
	return &AgentProfile{Name: m.Name, DisplayName: m.DisplayName, Instructions: instructions,
		Procedures: procedures, Tools: m.Tools, Model: m.Model, Delegates: m.Delegates}, nil
}

func readWithin(dir string, path ...string) (string, error) {
	at := dir
	for i, part := range path {
		at = filepath.Join(at, part)
		st, err := os.Lstat(at)
		if err != nil {
			return "", err
		}
		name := filepath.Join(path[:i+1]...)
		switch {
		case st.Mode()&fs.ModeSymlink != 0:
			return "", fmt.Errorf("%s is a symlink; a profile holds its own files", name)
		case i < len(path)-1 && !st.IsDir():
			return "", fmt.Errorf("%s isn't a directory", name)
		case i == len(path)-1 && !st.Mode().IsRegular():
			return "", fmt.Errorf("%s isn't a file", name)
		}
	}
	b, err := os.ReadFile(at)
	return string(b), err
}

func entries(dir string) ([]fs.DirEntry, error) {
	st, err := os.Lstat(dir)
	if err != nil {
		return nil, err
	}
	if !st.IsDir() {
		return nil, fmt.Errorf("%s isn't a directory (symlinks aren't followed)", dir)
	}
	all, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var visible []fs.DirEntry
	for _, e := range all {
		if !strings.HasPrefix(e.Name(), ".") {
			visible = append(visible, e)
		}
	}
	return visible, nil
}

func procedures(dir string) ([]Procedure, error) {
	found := []Procedure{}
	names, err := entries(filepath.Join(dir, "procedures"))
	if errors.Is(err, fs.ErrNotExist) {
		return found, nil
	}
	if err != nil {
		return nil, err
	}
	for _, e := range names {
		where := filepath.Join("procedures", e.Name())
		files, err := entries(filepath.Join(dir, where))
		if err != nil {
			return nil, err
		}
		for _, f := range files {
			if f.Name() != "SKILL.md" {
				return nil, fmt.Errorf("%s: only SKILL.md is sent, so %s can't be there", where, f.Name())
			}
		}
		text, err := readWithin(dir, "procedures", e.Name(), "SKILL.md")
		if err != nil {
			return nil, err
		}
		p, err := skill(text)
		if err != nil {
			return nil, fmt.Errorf("%s/SKILL.md: %w", where, err)
		}
		if p.Name != e.Name() {
			return nil, fmt.Errorf("%s/SKILL.md: its name is %q; name it after its directory", where, p.Name)
		}
		found = append(found, p)
	}
	return found, nil
}

func skill(text string) (Procedure, error) {
	var p Procedure
	rest, opened := strings.CutPrefix(strings.ReplaceAll(text, "\r\n", "\n"), "---\n")
	front, body, closed := strings.Cut(rest, "\n---\n")
	if !opened || !closed {
		return p, errors.New("start it with front matter between --- lines, giving name and description")
	}
	for _, line := range strings.Split(front, "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		key, value, ok := strings.Cut(line, ":")
		value = strings.TrimSpace(value)
		if !ok || (key != "name" && key != "description") {
			return p, fmt.Errorf("front matter takes name and description, each on one line, not %q", line)
		}
		switch {
		case value == "" || strings.HasPrefix(value, "|") || strings.HasPrefix(value, ">"):
			return p, fmt.Errorf("give %s on its own line", key)
		case strings.HasPrefix(value, `"`):
			unquoted, err := strconv.Unquote(value)
			if err != nil {
				return p, fmt.Errorf("%s has a quote that doesn't close", key)
			}
			value = unquoted
		case len(value) > 1 && strings.HasPrefix(value, "'") && strings.HasSuffix(value, "'"):
			value = strings.ReplaceAll(value[1:len(value)-1], "''", "'")
		}
		if key == "name" {
			p.Name = value
		} else {
			p.When = value
		}
	}
	p.Body = strings.TrimSpace(body)
	if p.Name == "" || p.When == "" {
		return p, errors.New("front matter needs both name and description")
	}
	return p, nil
}
