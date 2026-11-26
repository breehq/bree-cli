// Package output prints results for people (text and tables) or for programs
// (versioned JSON), and errors in both forms (design R1–R3).
package output

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"unicode/utf8"

	"github.com/benjaminwood/bree-cli/internal/clierr"
	"github.com/benjaminwood/bree-cli/internal/redact"
	"golang.org/x/term"
)

// Version of the JSON envelope. Every JSON object the CLI prints carries it as "v".
const Version = 1

type Printer struct {
	Out, Err io.Writer
	JSON     bool
	color    bool
}

// New prints JSON when asked to, or when stdout isn't a terminal.
func New(out, errOut io.Writer, forceJSON bool) *Printer {
	tty := isTerminal(out)
	return &Printer{
		Out:   redact.Writer(out),
		Err:   redact.Writer(errOut),
		JSON:  forceJSON || !tty,
		color: tty && os.Getenv("NO_COLOR") == "",
	}
}

func isTerminal(w io.Writer) bool {
	f, ok := w.(*os.File)
	return ok && term.IsTerminal(int(f.Fd()))
}

// Object prints {"v":1,"<key>":value, ...extra}.
func (p *Printer) Object(key string, value any, extra map[string]any) {
	m := map[string]any{"v": Version, key: value}
	for k, v := range extra {
		m[k] = v
	}
	p.writeJSON(m)
}

// Event prints one NDJSON event line: {"v":1,"event":name,...fields}.
func (p *Printer) Event(name string, fields map[string]any) {
	m := map[string]any{"v": Version, "event": name}
	for k, v := range fields {
		m[k] = v
	}
	p.writeJSON(m)
}

func (p *Printer) writeJSON(v any) {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	fmt.Fprintln(p.Out, string(b))
}

// Println prints a line of text for people.
func (p *Printer) Println(a ...any) { fmt.Fprintln(p.Out, a...) }

// Printf prints text for people.
func (p *Printer) Printf(format string, a ...any) { fmt.Fprintf(p.Out, format, a...) }

// Note prints a line to stderr for people: progress and hints that aren't the result.
func (p *Printer) Note(format string, a ...any) { fmt.Fprintf(p.Err, format+"\n", a...) }

// Bold wraps s in bold when printing to a color terminal.
func (p *Printer) Bold(s string) string {
	if p.color {
		return "\033[1m" + s + "\033[0m"
	}
	return s
}

// Dim wraps s in a muted color when printing to a color terminal.
func (p *Printer) Dim(s string) string {
	if p.color {
		return "\033[2m" + s + "\033[0m"
	}
	return s
}

// Table prints rows under headers, aligned. Widths are measured before color
// is added, so escape codes don't skew the columns.
func (p *Printer) Table(headers []string, rows [][]string) {
	widths := make([]int, len(headers))
	for i, h := range headers {
		widths[i] = utf8.RuneCountInString(h)
	}
	for _, r := range rows {
		for i, cell := range r {
			widths[i] = max(widths[i], utf8.RuneCountInString(cell))
		}
	}
	line := func(cells []string, style func(string) string) {
		var b strings.Builder
		for i, cell := range cells {
			if i == len(cells)-1 {
				b.WriteString(style(cell))
				break
			}
			b.WriteString(style(cell + strings.Repeat(" ", widths[i]-utf8.RuneCountInString(cell)+2)))
		}
		fmt.Fprintln(p.Out, strings.TrimRight(b.String(), " "))
	}
	upper := make([]string, len(headers))
	for i, h := range headers {
		upper[i] = strings.ToUpper(h)
	}
	line(upper, p.Dim)
	for _, r := range rows {
		line(r, func(s string) string { return s })
	}
}

// Error reports err: always on stderr, and also as JSON on stdout in JSON mode.
func (p *Printer) Error(err *clierr.Error) {
	fmt.Fprintf(p.Err, "Error: %s\n", err.Message)
	if p.JSON {
		msg := err.Message
		if len(msg) > 512 {
			msg = msg[:512]
		}
		p.writeJSON(map[string]any{"v": Version, "error": err.Code, "message": msg})
	}
}
