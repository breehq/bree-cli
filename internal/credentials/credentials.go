// Package credentials stores a profile's tokens (design C1, C2). Lookup order:
// the BREE_TOKEN env var (never written anywhere), then the OS keychain, then a
// 0600 file. The file is used only where there's no keychain, or when the
// config asks for it.
package credentials

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/benjaminwood/bree-cli/internal/config"
	"github.com/benjaminwood/bree-cli/internal/redact"
	"github.com/zalando/go-keyring"
)

const service = "bree-cli"

type Tokens struct {
	AccessToken  string    `json:"access_token"`
	RefreshToken string    `json:"refresh_token,omitempty"`
	ExpiresAt    time.Time `json:"expires_at,omitzero"`
}

// Source says where tokens came from.
type Source string

const (
	SourceEnv      Source = "env"
	SourceKeychain Source = "keychain"
	SourceFile     Source = "file"
	SourceNone     Source = ""
)

type Store struct {
	// FileOnly skips the keychain (config credential_store = "file").
	FileOnly bool
	// Warn is told when tokens fall back to a file.
	Warn func(string)
}

// Load returns the profile's tokens and where they came from.
func (s *Store) Load(profile string) (*Tokens, Source, error) {
	if t := os.Getenv("BREE_TOKEN"); t != "" {
		redact.Register(t)
		return &Tokens{AccessToken: t}, SourceEnv, nil
	}
	if !s.FileOnly {
		if secret, err := keyring.Get(service, profile); err == nil {
			t, err := decode([]byte(secret))
			return t, SourceKeychain, err
		}
	}
	b, err := os.ReadFile(s.file(profile))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, SourceNone, nil
	}
	if err != nil {
		return nil, SourceNone, err
	}
	t, err := decode(b)
	return t, SourceFile, err
}

// Save stores tokens in the keychain, or in a 0600 file where there's none.
func (s *Store) Save(profile string, t *Tokens) (Source, error) {
	b, err := json.Marshal(t)
	if err != nil {
		return SourceNone, err
	}
	if !s.FileOnly {
		err := keyring.Set(service, profile, string(b))
		if err == nil {
			os.Remove(s.file(profile))
			return SourceKeychain, nil
		}
		if _, statErr := os.Stat(s.file(profile)); s.Warn != nil && statErr != nil {
			s.Warn(fmt.Sprintf("no keychain available (%v); storing the token in %s, readable only by you", err, s.file(profile)))
		}
	}
	if err := os.MkdirAll(filepath.Dir(s.file(profile)), 0o700); err != nil {
		return SourceNone, err
	}
	tmp := s.file(profile) + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return SourceNone, err
	}
	return SourceFile, os.Rename(tmp, s.file(profile))
}

// Delete removes the profile's stored tokens from both places.
func (s *Store) Delete(profile string) error {
	if !s.FileOnly {
		// A missing entry, or no keychain at all, leaves nothing to delete there.
		_ = keyring.Delete(service, profile)
	}
	if err := os.Remove(s.file(profile)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

func (s *Store) file(profile string) string {
	dir, err := config.Dir()
	if err != nil {
		dir = "."
	}
	return filepath.Join(dir, "credentials", profile+".json")
}

func decode(b []byte) (*Tokens, error) {
	var t Tokens
	if err := json.Unmarshal(b, &t); err != nil {
		return nil, fmt.Errorf("stored credentials are unreadable: %w", err)
	}
	redact.Register(t.AccessToken)
	redact.Register(t.RefreshToken)
	return &t, nil
}
