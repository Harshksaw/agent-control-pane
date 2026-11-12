// Package ci checks commits on the VPS and reports them to GitHub as commit
// statuses (D-036). GitHub is only the git host: ro-ci polls it for the head
// of main and of each open pull request into main, runs the five checks of
// the retired ci.yml on each new commit, and posts the results under the
// same names, so branch protection keeps working.
package ci

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Status states, as GitHub names them.
const (
	StatePending = "pending"
	StateSuccess = "success"
	StateFailure = "failure"
	StateError   = "error"
)

// Pull is an open pull request into main.
type Pull struct {
	Number    int
	HeadSHA   string
	UpdatedAt time.Time
}

// GitHub is what ro-ci needs from GitHub.
type GitHub interface {
	// MainHead is the commit main points at.
	MainHead(ctx context.Context) (string, error)
	// OpenPulls lists the open pull requests into main, most recently
	// updated first.
	OpenPulls(ctx context.Context) ([]Pull, error)
	// PullHead is the current head of one pull request, and whether it is
	// still open.
	PullHead(ctx context.Context, number int) (sha string, open bool, err error)
	// Statuses is the latest state of each status context on a commit.
	Statuses(ctx context.Context, sha string) (map[string]string, error)
	// SetStatus posts one status.
	SetStatus(ctx context.Context, sha, context, state, description string) error
}

// RESTClient is GitHub over its REST API, with a fine-grained token that
// may read contents and pull requests and write commit statuses.
type RESTClient struct {
	BaseURL string // https://api.github.com
	Repo    string // owner/name
	Token   string
	HTTP    *http.Client
}

func (c *RESTClient) do(ctx context.Context, method, path string, body, into any) error {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimSuffix(c.BaseURL, "/")+"/repos/"+c.Repo+path, rd)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	req.Header.Set("Authorization", "Bearer "+c.Token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	hc := c.HTTP
	if hc == nil {
		hc = &http.Client{Timeout: 30 * time.Second}
	}
	resp, err := hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("github %s %s: %s: %s", method, path, resp.Status, bytes.TrimSpace(msg))
	}
	if into == nil {
		return nil
	}
	return json.NewDecoder(resp.Body).Decode(into)
}

// MainHead implements GitHub.
func (c *RESTClient) MainHead(ctx context.Context) (string, error) {
	var ref struct {
		Object struct {
			SHA string `json:"sha"`
		} `json:"object"`
	}
	if err := c.do(ctx, http.MethodGet, "/git/ref/heads/main", nil, &ref); err != nil {
		return "", err
	}
	return ref.Object.SHA, nil
}

type pullJSON struct {
	Number    int       `json:"number"`
	State     string    `json:"state"`
	UpdatedAt time.Time `json:"updated_at"`
	Head      struct {
		SHA string `json:"sha"`
	} `json:"head"`
}

// OpenPulls implements GitHub, least recently updated first, so a pull
// request waiting for its check is not passed by ones pushed after it. One
// page of 100 is plenty for this repository; more open pull requests than
// that is a problem of its own.
func (c *RESTClient) OpenPulls(ctx context.Context) ([]Pull, error) {
	var pulls []pullJSON
	q := url.Values{"state": {"open"}, "base": {"main"}, "sort": {"updated"}, "direction": {"asc"}, "per_page": {"100"}}
	if err := c.do(ctx, http.MethodGet, "/pulls?"+q.Encode(), nil, &pulls); err != nil {
		return nil, err
	}
	out := make([]Pull, 0, len(pulls))
	for _, p := range pulls {
		out = append(out, Pull{Number: p.Number, HeadSHA: p.Head.SHA, UpdatedAt: p.UpdatedAt})
	}
	return out, nil
}

// PullHead implements GitHub.
func (c *RESTClient) PullHead(ctx context.Context, number int) (string, bool, error) {
	var p pullJSON
	if err := c.do(ctx, http.MethodGet, fmt.Sprintf("/pulls/%d", number), nil, &p); err != nil {
		return "", false, err
	}
	return p.Head.SHA, p.State == "open", nil
}

// Statuses implements GitHub. The combined status lists the latest status
// of each context.
func (c *RESTClient) Statuses(ctx context.Context, sha string) (map[string]string, error) {
	var combined struct {
		Statuses []struct {
			Context string `json:"context"`
			State   string `json:"state"`
		} `json:"statuses"`
	}
	if err := c.do(ctx, http.MethodGet, "/commits/"+url.PathEscape(sha)+"/status?per_page=100", nil, &combined); err != nil {
		return nil, err
	}
	out := make(map[string]string, len(combined.Statuses))
	for _, s := range combined.Statuses {
		out[s.Context] = s.State
	}
	return out, nil
}

// SetStatus implements GitHub.
func (c *RESTClient) SetStatus(ctx context.Context, sha, context, state, description string) error {
	body := map[string]string{"state": state, "context": context, "description": truncate(description, 140)}
	return c.do(ctx, http.MethodPost, "/statuses/"+url.PathEscape(sha), body, nil)
}

// truncate cuts s to at most n characters, marking a cut with "…".
func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "…"
}
