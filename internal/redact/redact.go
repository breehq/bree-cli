// Package redact masks known secrets in everything the CLI prints (design R5).
package redact

import (
	"io"
	"strings"
	"sync"
)

var (
	mu      sync.RWMutex
	secrets []string
)

// Register adds a secret to mask. Short values are ignored: they'd mask ordinary text.
func Register(secret string) {
	if len(secret) < 8 {
		return
	}
	mu.Lock()
	defer mu.Unlock()
	secrets = append(secrets, secret)
}

// String masks every registered secret in s.
func String(s string) string {
	mu.RLock()
	defer mu.RUnlock()
	for _, secret := range secrets {
		s = strings.ReplaceAll(s, secret, "[redacted]")
	}
	return s
}

// Writer masks registered secrets in what's written through it.
func Writer(w io.Writer) io.Writer { return writer{w} }

type writer struct{ w io.Writer }

func (r writer) Write(p []byte) (int, error) {
	if _, err := io.WriteString(r.w, String(string(p))); err != nil {
		return 0, err
	}
	return len(p), nil
}
