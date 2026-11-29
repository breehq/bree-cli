package cli

import (
	"io"
	"os"
	"strings"

	"github.com/benjaminwood/bree-cli/internal/clierr"
	"github.com/benjaminwood/bree-cli/internal/redact"
	"golang.org/x/term"
)

func kindLabel(kind string) string {
	switch kind {
	case "anthropic_oauth_token":
		return "Claude token"
	case "anthropic_api_key", "openai_api_key":
		return "API key"
	}
	return kind
}

// readSecret reads a secret from stdin: hidden at a terminal, piped otherwise.
// Secrets never come from arguments, which end up in shell history.
func (a *App) readSecret(prompt string) (string, error) {
	in := a.Stdin
	if in == nil {
		in = os.Stdin
	}
	var value string
	if f, ok := in.(*os.File); ok && term.IsTerminal(int(f.Fd())) {
		a.Out.Note("%s", prompt)
		b, err := term.ReadPassword(int(f.Fd()))
		if err != nil {
			return "", err
		}
		value = string(b)
	} else {
		b, err := io.ReadAll(io.LimitReader(in, 64<<10))
		if err != nil {
			return "", err
		}
		value = string(b)
	}
	value = strings.TrimSpace(value)
	if value == "" {
		return "", clierr.Usage("nothing was given on stdin")
	}
	redact.Register(value)
	return value, nil
}
