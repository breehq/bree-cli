package api

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
)

// Raw is a request body sent as application/octet-stream.
type Raw []byte

// Put sends body, JSON or Raw, with PUT.
func (c *Client) Put(ctx context.Context, path string, body, out any) error {
	return c.Do(ctx, http.MethodPut, path, body, out)
}

// PostStream posts body and calls fn with each NDJSON line of the reply until
// fn returns true or the reply ends. It isn't retried: the request starts work.
func (c *Client) PostStream(ctx context.Context, path string, body any, fn func(json.RawMessage) bool) error {
	return c.stream(ctx, http.MethodPost, path, body, fn)
}

// GetStream is PostStream with GET and no body, for following something
// that's already running.
func (c *Client) GetStream(ctx context.Context, path string, fn func(json.RawMessage) bool) error {
	return c.stream(ctx, http.MethodGet, path, nil, fn)
}

func (c *Client) stream(ctx context.Context, method, path string, body any, fn func(json.RawMessage) bool) error {
	refreshed := false
	for {
		status, err := c.postStreamOnce(ctx, method, path, body, fn)
		if status == http.StatusUnauthorized && c.Session != nil && !refreshed {
			refreshed = true
			if ok, rerr := c.Session.Refresh(ctx); rerr != nil {
				return rerr
			} else if ok {
				continue
			}
		}
		return err
	}
}

func (c *Client) postStreamOnce(ctx context.Context, method, path string, body any, fn func(json.RawMessage) bool) (int, error) {
	var rdr io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return 0, err
		}
		rdr = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.Server+"/api/v0"+path, rdr)
	if err != nil {
		return 0, err
	}
	req.Header.Set("User-Agent", UserAgent())
	req.Header.Set("Accept", "application/x-ndjson, application/json")
	req.Header.Set("Content-Type", "application/json")
	if c.Session != nil && c.Session.AccessToken() != "" {
		req.Header.Set("Authorization", "Bearer "+c.Session.AccessToken())
	}
	if c.Org != "" {
		req.Header.Set("Bree-Org", c.Org)
	}
	// Builds outlive the default request timeout; the context bounds them.
	resp, err := (&http.Client{Transport: c.http().Transport}).Do(req)
	if err != nil {
		return 0, &transportError{err}
	}
	defer resp.Body.Close()
	if err := CheckVersion(resp.Header); err != nil {
		return resp.StatusCode, err
	}
	if resp.StatusCode >= 400 {
		data, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<16))
		e := &Error{Status: resp.StatusCode}
		if json.Unmarshal(data, e) != nil || e.Code == "" {
			e.Code, e.Message = "http_"+strconv.Itoa(resp.StatusCode), http.StatusText(resp.StatusCode)
		}
		return resp.StatusCode, e
	}
	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 64<<10), 8<<20)
	for scanner.Scan() {
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 {
			continue
		}
		if fn(json.RawMessage(append([]byte(nil), line...))) {
			return resp.StatusCode, nil
		}
	}
	if err := scanner.Err(); err != nil && ctx.Err() == nil {
		return resp.StatusCode, &transportError{err}
	}
	return resp.StatusCode, ctx.Err()
}

// Patch sends body as JSON with PATCH.
func (c *Client) Patch(ctx context.Context, path string, body, out any) error {
	return c.Do(ctx, http.MethodPatch, path, body, out)
}
