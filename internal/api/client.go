// Package api is the CLI's client for the core's public API.
//
// It is hand-written until the core publishes its OpenAPI spec, which the
// design says the client is generated from (P1).
package api

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/breehq/bree-cli/internal/clierr"
	"github.com/breehq/bree-cli/internal/version"
)

// Session supplies the access token and renews it when the server rejects it.
type Session interface {
	AccessToken() string
	// Refresh gets a new access token. It reports false when there's no way to.
	Refresh(ctx context.Context) (bool, error)
}

type Client struct {
	Server  string
	Org     string
	Session Session
	HTTP    *http.Client
}

// Error is an error response from the server.
type Error struct {
	Status     int           `json:"-"`
	Code       string        `json:"error"`
	Message    string        `json:"message"`
	RetryAfter time.Duration `json:"-"`
	// Body is the whole reply, for errors that carry more than a message.
	Body json.RawMessage `json:"-"`
}

func (e *Error) Error() string { return e.Message }

func UserAgent() string {
	return fmt.Sprintf("bree-cli/%s (%s/%s)", version.Version, runtime.GOOS, runtime.GOARCH)
}

func (c *Client) http() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	return &http.Client{Timeout: 30 * time.Second}
}

// Get, Post and Delete call the API under /api/v0 and decode the JSON reply into out.
func (c *Client) Get(ctx context.Context, path string, out any) error {
	return c.Do(ctx, http.MethodGet, path, nil, out)
}

func (c *Client) Post(ctx context.Context, path string, body, out any) error {
	return c.Do(ctx, http.MethodPost, path, body, out)
}

func (c *Client) Delete(ctx context.Context, path string, out any) error {
	return c.Do(ctx, http.MethodDelete, path, nil, out)
}

// Event is one line of an agent's event stream.
type Event struct {
	Seq       int64           `json:"seq"`
	Type      string          `json:"type"`
	RunID     string          `json:"run_id"`
	At        string          `json:"at"`
	Event     json.RawMessage `json:"event"`
	Withdrawn bool            `json:"withdrawn,omitempty"`
}

// Stream long-polls an NDJSON event endpoint once: events after `after`, then
// new ones until the server ends the response after `wait` seconds. Each event
// goes to fn; fn returns true to stop early. It returns the last seq seen.
func (c *Client) Stream(ctx context.Context, path string, after int64, wait int, fn func(Event) bool) (int64, bool, error) {
	refreshed := false
	for {
		last, stopped, status, err := c.streamOnce(ctx, path, after, wait, fn)
		if status == http.StatusUnauthorized && c.Session != nil && !refreshed {
			refreshed = true
			if ok, rerr := c.Session.Refresh(ctx); rerr != nil {
				return after, false, rerr
			} else if ok {
				continue
			}
		}
		return last, stopped, err
	}
}

func (c *Client) streamOnce(ctx context.Context, path string, after int64, wait int, fn func(Event) bool) (int64, bool, int, error) {
	url := fmt.Sprintf("%s/api/v0%s?after=%d&wait=%d", c.Server, path, after, wait)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return after, false, 0, err
	}
	req.Header.Set("User-Agent", UserAgent())
	req.Header.Set("Accept", "application/x-ndjson, application/json")
	if c.Session != nil && c.Session.AccessToken() != "" {
		req.Header.Set("Authorization", "Bearer "+c.Session.AccessToken())
	}
	if c.Org != "" {
		req.Header.Set("Bree-Org", c.Org)
	}
	// Long polls outlive the default request timeout; the context bounds them.
	resp, err := (&http.Client{Transport: c.http().Transport}).Do(req)
	if err != nil {
		return after, false, 0, &transportError{err}
	}
	defer resp.Body.Close()
	if err := CheckVersion(resp.Header); err != nil {
		return after, false, resp.StatusCode, err
	}
	if resp.StatusCode >= 400 {
		data, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<16))
		e := &Error{Status: resp.StatusCode, Body: data}
		if json.Unmarshal(data, e) != nil || e.Code == "" {
			e.Code, e.Message = "http_"+strconv.Itoa(resp.StatusCode), http.StatusText(resp.StatusCode)
		}
		return after, false, resp.StatusCode, e
	}
	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 64<<10), 8<<20)
	for scanner.Scan() {
		var e Event
		if len(bytes.TrimSpace(scanner.Bytes())) == 0 || json.Unmarshal(scanner.Bytes(), &e) != nil {
			continue
		}
		after = e.Seq
		if fn(e) {
			return after, true, resp.StatusCode, nil
		}
	}
	if err := scanner.Err(); err != nil && ctx.Err() == nil {
		return after, false, resp.StatusCode, &transportError{err}
	}
	return after, false, resp.StatusCode, ctx.Err()
}

func (c *Client) Do(ctx context.Context, method, path string, body, out any) error {
	refreshed := false
	for attempt := 1; ; attempt++ {
		status, err := c.once(ctx, method, path, body, out)
		var apiErr *Error
		switch {
		case errors.As(err, &apiErr) && status == http.StatusUnauthorized && c.Session != nil && !refreshed:
			refreshed = true
			ok, rerr := c.Session.Refresh(ctx)
			if rerr != nil {
				return rerr
			}
			if !ok {
				return err
			}
			attempt--
		case retryable(method, status, err) && attempt < 3:
			if werr := wait(ctx, attempt, err); werr != nil {
				return werr
			}
		default:
			return err
		}
	}
}

func (c *Client) once(ctx context.Context, method, path string, body, out any) (int, error) {
	var reader io.Reader
	raw, isRaw := body.(Raw)
	if isRaw {
		reader = bytes.NewReader(raw)
	} else if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return 0, err
		}
		reader = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.Server+"/api/v0"+path, reader)
	if err != nil {
		return 0, err
	}
	req.Header.Set("User-Agent", UserAgent())
	req.Header.Set("Accept", "application/json")
	switch {
	case isRaw:
		req.Header.Set("Content-Type", "application/octet-stream")
	case body != nil:
		req.Header.Set("Content-Type", "application/json")
	}
	if c.Session != nil && c.Session.AccessToken() != "" {
		req.Header.Set("Authorization", "Bearer "+c.Session.AccessToken())
	}
	if c.Org != "" {
		req.Header.Set("Bree-Org", c.Org)
	}

	resp, err := c.http().Do(req)
	if err != nil {
		return 0, &transportError{err}
	}
	defer resp.Body.Close()
	if err := CheckVersion(resp.Header); err != nil {
		return resp.StatusCode, err
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return resp.StatusCode, &transportError{err}
	}
	if resp.StatusCode >= 400 {
		e := &Error{Status: resp.StatusCode, Body: data}
		if json.Unmarshal(data, e) != nil || e.Code == "" {
			e.Code, e.Message = "http_"+strconv.Itoa(resp.StatusCode), strings.TrimSpace(string(data))
		}
		if e.Message == "" {
			e.Message = http.StatusText(resp.StatusCode)
		}
		retryAfter(resp, e)
		return resp.StatusCode, e
	}
	if out != nil && len(data) > 0 {
		if err := json.Unmarshal(data, out); err != nil {
			return resp.StatusCode, fmt.Errorf("unexpected reply from %s: %w", c.Server, err)
		}
	}
	return resp.StatusCode, nil
}

type transportError struct{ err error }

func (t *transportError) Error() string { return t.err.Error() }
func (t *transportError) Unwrap() error { return t.err }

// Only reads are retried until the core accepts idempotency keys (design P2, P3).
func retryable(method string, status int, err error) bool {
	if method != http.MethodGet || err == nil {
		return false
	}
	var t *transportError
	if errors.As(err, &t) {
		return !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded)
	}
	return status == 429 || status == 502 || status == 503 || status == 504
}

func retryAfter(resp *http.Response, e *Error) {
	if s, err := strconv.Atoi(resp.Header.Get("Retry-After")); err == nil && s > 0 {
		e.RetryAfter = time.Duration(s) * time.Second
	}
}

func wait(ctx context.Context, attempt int, err error) error {
	d := time.Duration(250*(1<<attempt)) * time.Millisecond
	var e *Error
	if errors.As(err, &e) && e.RetryAfter > 0 {
		if e.RetryAfter > 10*time.Second {
			return err
		}
		d = e.RetryAfter
	}
	d = time.Duration(float64(d) * (0.8 + 0.4*rand.Float64()))
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(d):
		return nil
	}
}

// CheckVersion refuses to continue against a server that no longer supports this CLI.
func CheckVersion(h http.Header) error {
	min := h.Get("Bree-Cli-Minimum-Version")
	if min == "" || version.Version == "dev" || !older(version.Version, min) {
		return nil
	}
	return clierr.New(clierr.ExitFailed, "cli_unsupported",
		"this server needs bree %s or later; you have %s. Upgrade the CLI, then try again", min, version.Version)
}

func older(a, b string) bool {
	pa, pb := parts(a), parts(b)
	for i := range 3 {
		if pa[i] != pb[i] {
			return pa[i] < pb[i]
		}
	}
	return false
}

func parts(v string) [3]int {
	var out [3]int
	v, _, _ = strings.Cut(strings.TrimPrefix(v, "v"), "-")
	for i, p := range strings.SplitN(v, ".", 3) {
		out[i], _ = strconv.Atoi(p)
	}
	return out
}

// CLIError turns an API or transport error into the CLI's error and exit code.
func CLIError(err error) error {
	if err == nil {
		return nil
	}
	var ce *clierr.Error
	if errors.As(err, &ce) {
		return ce
	}
	var e *Error
	if errors.As(err, &e) {
		exit := clierr.ExitFailed
		switch {
		case e.Status == 401:
			exit = clierr.ExitUnauthorized
		case e.Status == 403:
			exit = clierr.ExitForbidden
		case e.Status == 404:
			exit = clierr.ExitNotFound
		case e.Status == 400 || e.Status == 422:
			exit = clierr.ExitUsage
		case e.Status == 429 || e.Status >= 500:
			exit = clierr.ExitRetryable
		}
		return &clierr.Error{Code: e.Code, Message: e.Message, Exit: exit}
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return clierr.New(clierr.ExitTimeout, "timeout", "timed out: %v", err)
	}
	if errors.Is(err, context.Canceled) {
		return clierr.New(clierr.ExitInterrupted, "cancelled", "cancelled")
	}
	var t *transportError
	var ne net.Error
	if errors.As(err, &t) || errors.As(err, &ne) {
		return clierr.New(clierr.ExitRetryable, "unreachable", "couldn't reach the server: %v", err)
	}
	return clierr.From(err)
}
