// Package config holds the CLI's profiles in one TOML file (design C3, S4).
// A profile is a server, and optionally a default organization there.
package config

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/BurntSushi/toml"
)

type Profile struct {
	Server string `toml:"server"`
	Org    string `toml:"org,omitempty"`
	User   string `toml:"user,omitempty"`
}

type Config struct {
	CurrentProfile  string              `toml:"current_profile,omitempty"`
	CredentialStore string              `toml:"credential_store,omitempty"`
	Profiles        map[string]*Profile `toml:"profiles"`

	path string
}

// Dir is where the CLI keeps its files: $BREE_CONFIG_DIR, else the OS config dir.
func Dir() (string, error) {
	if d := os.Getenv("BREE_CONFIG_DIR"); d != "" {
		return d, nil
	}
	base, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("can't find a config directory: %w", err)
	}
	return filepath.Join(base, "bree"), nil
}

func Load() (*Config, error) {
	dir, err := Dir()
	if err != nil {
		return nil, err
	}
	c := &Config{Profiles: map[string]*Profile{}, path: filepath.Join(dir, "config.toml")}
	b, err := os.ReadFile(c.path)
	if errors.Is(err, fs.ErrNotExist) {
		return c, nil
	}
	if err != nil {
		return nil, err
	}
	if _, err := toml.Decode(string(b), c); err != nil {
		return nil, fmt.Errorf("%s: %w", c.path, err)
	}
	if c.Profiles == nil {
		c.Profiles = map[string]*Profile{}
	}
	return c, nil
}

func (c *Config) Path() string { return c.path }

// Save writes the file atomically: a crash never leaves it half-written.
func (c *Config) Save() error {
	if err := os.MkdirAll(filepath.Dir(c.path), 0o700); err != nil {
		return err
	}
	var buf bytes.Buffer
	buf.WriteString("# Bree CLI configuration. Edit with care, or use: bree profile\n\n")
	if err := toml.NewEncoder(&buf).Encode(c); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(c.path), ".config-*.toml")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(buf.Bytes()); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), c.path)
}

func (c *Config) Names() []string {
	names := make([]string, 0, len(c.Profiles))
	for n := range c.Profiles {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

// ProfileForServer returns the name of a profile for this server, if there is one.
func (c *Config) ProfileForServer(server string) string {
	for _, n := range c.Names() {
		if c.Profiles[n].Server == server {
			return n
		}
	}
	return ""
}

// NormalizeServer turns what a person typed into a base URL. Bare loopback
// hosts default to http; everything else to https.
func NormalizeServer(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", errors.New("server is empty")
	}
	if !strings.Contains(raw, "://") {
		host := raw
		if h, _, ok := strings.Cut(raw, ":"); ok {
			host = h
		}
		if host == "localhost" || host == "127.0.0.1" || host == "[::1]" {
			raw = "http://" + raw
		} else {
			raw = "https://" + raw
		}
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return "", fmt.Errorf("%q isn't a server URL", raw)
	}
	return u.Scheme + "://" + u.Host + strings.TrimRight(u.Path, "/"), nil
}

// DefaultName suggests a profile name for a server: its host, without the port.
func DefaultName(server string) string {
	u, err := url.Parse(server)
	if err != nil {
		return "default"
	}
	return u.Hostname()
}
