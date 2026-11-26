// Package deviceflow signs the CLI in with the OAuth device authorization grant
// (RFC 8628; design A1–A3). Each token request asks the server to hold it until
// the person decides, so approval shows up at once; a server that answers
// straight away is polled at the interval it asks for.
package deviceflow

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/benjaminwood/bree-cli/internal/api"
	"github.com/benjaminwood/bree-cli/internal/clierr"
	"github.com/benjaminwood/bree-cli/internal/credentials"
	"github.com/benjaminwood/bree-cli/internal/redact"
)

// Hold is how long each token request asks the server to wait for a decision.
const Hold = 25 * time.Second

const grantType = "urn:ietf:params:oauth:grant-type:device_code"

type Authorization struct {
	DeviceCode              string `json:"device_code"`
	UserCode                string `json:"user_code"`
	VerificationURI         string `json:"verification_uri"`
	VerificationURIComplete string `json:"verification_uri_complete"`
	ExpiresIn               int    `json:"expires_in"`
	Interval                int    `json:"interval"`
}

type Request struct {
	ClientLabel string   `json:"client_label"`
	Scopes      []string `json:"scopes,omitempty"`
	SetupCode   string   `json:"setup_code,omitempty"`
}

type TokenResponse struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	ExpiresIn    int    `json:"expires_in"`
	Scope        string `json:"scope"`
}

func (t *TokenResponse) Tokens() *credentials.Tokens {
	return &credentials.Tokens{
		AccessToken:  t.AccessToken,
		RefreshToken: t.RefreshToken,
		ExpiresAt:    time.Now().Add(time.Duration(t.ExpiresIn) * time.Second),
	}
}

type oauthError struct {
	Code        string `json:"error"`
	Description string `json:"error_description"`
}

type Client struct {
	Server string
	HTTP   *http.Client
}

func (c *Client) http() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	return &http.Client{Timeout: Hold + 15*time.Second}
}

// Start asks the server for a device and user code.
func (c *Client) Start(ctx context.Context, r Request) (*Authorization, error) {
	var a Authorization
	if oe, err := c.post(ctx, "/auth/device", r, &a); err != nil {
		return nil, err
	} else if oe != nil {
		exit := clierr.ExitUsage
		return nil, clierr.New(exit, oe.Code, "%s", oe.Description)
	}
	redact.Register(a.DeviceCode)
	return &a, nil
}

// Wait polls until the person approves, denies, or the code expires. tick is
// called after every pending reply, for heartbeats.
func (c *Client) Wait(ctx context.Context, a *Authorization, tick func()) (*TokenResponse, error) {
	interval := time.Duration(max(a.Interval, 1)) * time.Second
	deadline := time.Now().Add(time.Duration(a.ExpiresIn) * time.Second)
	ctx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()

	body := map[string]any{"grant_type": grantType, "device_code": a.DeviceCode, "wait": int(Hold / time.Second)}
	for {
		started := time.Now()
		var t TokenResponse
		oe, err := c.post(ctx, "/auth/token", body, &t)
		switch {
		case errors.Is(err, context.DeadlineExceeded) || (ctx.Err() != nil && errors.Is(ctx.Err(), context.DeadlineExceeded)):
			return nil, expired()
		case errors.Is(err, context.Canceled):
			return nil, clierr.New(clierr.ExitInterrupted, "cancelled", "sign-in cancelled")
		case err != nil:
			// A dropped connection just means asking again.
			if !sleep(ctx, interval) {
				return nil, ctxErr(ctx)
			}
			continue
		case oe == nil:
			redact.Register(t.AccessToken)
			redact.Register(t.RefreshToken)
			return &t, nil
		}

		switch oe.Code {
		case "authorization_pending":
			if tick != nil {
				tick()
			}
			if time.Since(started) < interval && !sleep(ctx, interval-time.Since(started)) {
				return nil, ctxErr(ctx)
			}
		case "slow_down":
			interval += 5 * time.Second
			if !sleep(ctx, interval) {
				return nil, ctxErr(ctx)
			}
		case "access_denied":
			return nil, clierr.New(clierr.ExitFailed, "access_denied", "the sign-in was denied in the browser")
		case "expired_token":
			return nil, expired()
		default:
			return nil, clierr.New(clierr.ExitFailed, oe.Code, "%s", oe.Description)
		}
	}
}

// Refresh exchanges a refresh token for a new pair (design C4).
func (c *Client) Refresh(ctx context.Context, refreshToken string) (*TokenResponse, error) {
	var t TokenResponse
	oe, err := c.post(ctx, "/auth/token", map[string]string{"grant_type": "refresh_token", "refresh_token": refreshToken}, &t)
	if err != nil {
		return nil, err
	}
	if oe != nil {
		return nil, clierr.NotSignedIn("your session has ended (%s); sign in again with: bree auth login", oe.Description)
	}
	redact.Register(t.AccessToken)
	redact.Register(t.RefreshToken)
	return &t, nil
}

// Revoke ends the session behind a token (RFC 7009).
func (c *Client) Revoke(ctx context.Context, token string) error {
	oe, err := c.post(ctx, "/auth/revoke", map[string]string{"token": token}, nil)
	if err != nil {
		return err
	}
	if oe != nil {
		return fmt.Errorf("%s", oe.Description)
	}
	return nil
}

func expired() error {
	return clierr.New(clierr.ExitTimeout, "expired_token", "the sign-in expired before it was approved; start again with: bree auth login")
}

func ctxErr(ctx context.Context) error {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return expired()
	}
	return clierr.New(clierr.ExitInterrupted, "cancelled", "sign-in cancelled")
}

func sleep(ctx context.Context, d time.Duration) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(d):
		return true
	}
}

// post returns an OAuth error reply separately from transport errors.
func (c *Client) post(ctx context.Context, path string, body, out any) (*oauthError, error) {
	b, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.Server+"/api/v0"+path, bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", api.UserAgent())
	resp, err := c.http().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if err := api.CheckVersion(resp.Header); err != nil {
		return nil, err
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode == http.StatusOK {
		if out != nil {
			return nil, json.Unmarshal(data, out)
		}
		return nil, nil
	}
	var oe oauthError
	if json.Unmarshal(data, &oe) == nil && oe.Code != "" {
		return &oe, nil
	}
	return nil, clierr.New(clierr.ExitRetryable, "http_error", "the server answered %d", resp.StatusCode)
}
