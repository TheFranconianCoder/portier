package control

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"time"
)

// Client talks to the daemon over the control socket.
type Client struct {
	http *http.Client
	base string
}

// NewClient builds a client for socket. The timeout applies to register, which
// waits for the app to become ready.
func NewClient(socket string) *Client {
	transport := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", socket)
		},
		DisableKeepAlives: true,
	}
	return &Client{
		http: &http.Client{Transport: transport, Timeout: 5 * time.Minute},
		base: "http://portier",
	}
}

// List returns every registered app.
func (c *Client) List(ctx context.Context) ([]AppStatus, error) {
	var out struct {
		Apps []AppStatus `json:"apps"`
	}
	if err := c.do(ctx, http.MethodGet, "/v1/apps", nil, &out); err != nil {
		return nil, err
	}
	return out.Apps, nil
}

// Get returns one app.
func (c *Client) Get(ctx context.Context, name string) (AppStatus, error) {
	var out AppStatus
	err := c.do(ctx, http.MethodGet, "/v1/apps/"+name, nil, &out)
	return out, err
}

// Register adds or updates an app and waits for its first start.
func (c *Client) Register(ctx context.Context, req RegisterRequest) (AppStatus, error) {
	var out RegisterResponse
	if err := c.do(ctx, http.MethodPost, "/v1/register", req, &out); err != nil {
		return AppStatus{}, err
	}
	return out.App, nil
}

// Unregister removes an app and stops it.
func (c *Client) Unregister(ctx context.Context, name string) error {
	return c.do(ctx, http.MethodDelete, "/v1/apps/"+name, nil, nil)
}

// Start starts an app.
func (c *Client) Start(ctx context.Context, name string) error {
	return c.do(ctx, http.MethodPost, "/v1/apps/"+name+"/start", nil, nil)
}

// Stop stops an app.
func (c *Client) Stop(ctx context.Context, name string) error {
	return c.do(ctx, http.MethodPost, "/v1/apps/"+name+"/stop", nil, nil)
}

// Restart restarts an app.
func (c *Client) Restart(ctx context.Context, name string) error {
	return c.do(ctx, http.MethodPost, "/v1/apps/"+name+"/restart", nil, nil)
}

// Doctor returns the daemon's checks.
func (c *Client) Doctor(ctx context.Context) (DoctorReport, error) {
	var out DoctorReport
	err := c.do(ctx, http.MethodGet, "/v1/doctor", nil, &out)
	return out, err
}

// Version returns the running daemon version.
func (c *Client) Version(ctx context.Context) (string, error) {
	var out struct {
		Version string `json:"version"`
	}
	if err := c.do(ctx, http.MethodGet, "/v1/version", nil, &out); err != nil {
		return "", err
	}
	return out.Version, nil
}

func (c *Client) do(ctx context.Context, method, path string, body, out any) error {
	var reader io.Reader
	if body != nil {
		blob, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(blob)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, reader)
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("portier is not running: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	blob, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var apiErr ErrorResponse
		if json.Unmarshal(blob, &apiErr) == nil && apiErr.Error != "" {
			return fmt.Errorf("%s", apiErr.Error)
		}
		return fmt.Errorf("%s: %s", resp.Status, strings.TrimSpace(string(blob)))
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(blob, out); err != nil {
		return fmt.Errorf("decode response: %w", err)
	}
	return nil
}
