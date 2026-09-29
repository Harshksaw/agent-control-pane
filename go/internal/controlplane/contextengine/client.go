// Package contextengine is the control plane's client for the Python context
// engine. The dependency points this way on purpose: the context engine
// produces proposals, and the control plane decides what becomes
// authoritative (ADR 0002). Today the only call is a health probe.
package contextengine

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"
)

// Client talks to the context engine's HTTP API.
type Client struct {
	baseURL string
	http    *http.Client
}

// New returns a client for the context engine at baseURL.
func New(baseURL string) *Client {
	return &Client{baseURL: strings.TrimRight(baseURL, "/"), http: &http.Client{Timeout: 2 * time.Second}}
}

// Health returns nil when the context engine reports healthy.
func (c *Client) Health(ctx context.Context) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+"/health", nil)
	if err != nil {
		return err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("context engine health: HTTP %d", resp.StatusCode)
	}
	return nil
}
