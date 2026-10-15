package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"golang.org/x/term"
)

// The CLI signs in like the dashboard does and keeps the session token
// (rols_…, a normal 30-day login session) in cli.json, with the server that
// issued it. The token is sent only to that server.

const cliConfigName = "cli.json"

// cliConfig is the signed-in state: which control plane, and the token.
type cliConfig struct {
	ServerURL string `json:"server_url"`
	Token     string `json:"token"`
}

// Prompt input; tests replace them.
var (
	stdin        io.Reader = os.Stdin
	readPassword           = readTerminalPassword
)

// readTerminalPassword reads a password without echo. Ctrl-C while it waits
// would leave the terminal not echoing, so a signal restores it first.
func readTerminalPassword() (string, error) {
	fd := int(os.Stdin.Fd())
	if !term.IsTerminal(fd) {
		return readLine(stdin)
	}
	old, err := term.GetState(fd)
	if err != nil {
		return "", err
	}
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	done := make(chan struct{})
	defer func() { signal.Stop(sig); close(done) }()
	go func() {
		select {
		case <-sig:
			_ = term.Restore(fd, old)
			fmt.Fprintln(os.Stderr)
			os.Exit(130)
		case <-done:
		}
	}()
	b, err := term.ReadPassword(fd)
	return string(b), err
}

// errUnreadableConfig means cli.json exists but is not valid.
var errUnreadableConfig = errors.New("unreadable " + cliConfigName)

func cliConfigPath() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("find user config dir: %w", err)
	}
	return filepath.Join(dir, "remote-orchestrator", cliConfigName), nil
}

// loadCLIConfig returns the signed-in state, or the zero value if there is
// none.
func loadCLIConfig() (cliConfig, error) {
	path, err := cliConfigPath()
	if err != nil {
		return cliConfig{}, err
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return cliConfig{}, nil
	}
	if err != nil {
		return cliConfig{}, err
	}
	var c cliConfig
	if err := json.Unmarshal(data, &c); err != nil {
		return cliConfig{}, fmt.Errorf("%w %s: %w", errUnreadableConfig, path, err)
	}
	return c, nil
}

// saveCLIConfig writes c readable by its owner only, replacing any older one.
func saveCLIConfig(c cliConfig) error {
	path, err := cliConfigPath()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), cliConfigName+".*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(append(data, '\n')); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

func removeCLIConfig() error {
	path, err := cliConfigPath()
	if err != nil {
		return err
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

func readLine(r io.Reader) (string, error) {
	line, err := bufio.NewReader(r).ReadString('\n')
	if err != nil && line == "" {
		return "", err
	}
	return strings.TrimSpace(line), nil
}

// cmdLogin signs in to the control plane and stores the session token.
func cmdLogin(ctx context.Context, c *client, _ []string) error {
	in := bufio.NewReader(stdin)
	fmt.Fprintf(c.out, "Email: ")
	email, err := prompt(ctx, func() (string, error) {
		line, err := in.ReadString('\n')
		if err != nil && line != "" {
			err = nil
		}
		return line, err
	})
	if err != nil {
		return fmt.Errorf("read email: %w", err)
	}
	stdin = in // the password prompt may read the rest of piped input
	fmt.Fprintf(c.out, "Password: ")
	pw, err := prompt(ctx, readPassword)
	fmt.Fprintln(c.out)
	if err != nil {
		return fmt.Errorf("read password: %w", err)
	}
	body, _ := json.Marshal(map[string]string{"email": strings.TrimSpace(email), "password": pw})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+"/api/v1/auth/login", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	// The control plane refuses state-changing requests from other origins
	// (a browser defence). The CLI is not a browser; it names the server
	// itself, which is the origin that check accepts.
	req.Header.Set("Origin", c.base)
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("control plane unreachable at %s: %w", c.base, err)
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusUnauthorized:
		return errors.New("email or password is incorrect")
	case http.StatusTooManyRequests:
		return errors.New("too many failed sign-ins; wait 15 minutes")
	default:
		detail, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return fmt.Errorf("login: HTTP %d: %s", resp.StatusCode, bytes.TrimSpace(detail))
	}
	var token string
	for _, ck := range resp.Cookies() {
		if ck.Name == "ro_session" {
			token = ck.Value
		}
	}
	var a struct{ Email string }
	_ = json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&a)
	if token == "" {
		return errors.New("login: the control plane returned no session")
	}
	if err := saveCLIConfig(cliConfig{ServerURL: c.base, Token: token}); err != nil {
		return fmt.Errorf("save %s: %w", cliConfigName, err)
	}
	// The token this login replaces would otherwise stay live for its 30
	// days with nothing left here to revoke it.
	if old := c.saved; old.Token != "" && old.Token != token {
		if err := revoke(ctx, c.http, strings.TrimRight(old.ServerURL, "/"), old.Token); err != nil {
			fmt.Fprintf(c.out, "Note: signed in, but the previous session on %s could not be revoked (%v); it expires on its own.\n", old.ServerURL, err)
			if ctx.Err() != nil {
				return ctx.Err() // interrupted: exit 130, though the new login is saved
			}
		}
	}
	fmt.Fprintf(c.out, "Signed in to %s as %s.\n", c.base, a.Email)
	return nil
}

// prompt runs read, which waits for the person, and gives up when ctx ends
// (Ctrl-C). The read is left behind; the process exits soon after.
func prompt(ctx context.Context, read func() (string, error)) (string, error) {
	type result struct {
		s   string
		err error
	}
	done := make(chan result, 1)
	go func() { s, err := read(); done <- result{s, err} }()
	select {
	case r := <-done:
		return r.s, r.err
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

// revoke ends the login session token belongs to on server. A token the
// server no longer knows (401) counts as revoked.
func revoke(ctx context.Context, hc *http.Client, server, token string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, server+"/api/v1/auth/logout", nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := hc.Do(req)
	if err != nil {
		return err
	}
	resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusNoContent, http.StatusOK, http.StatusUnauthorized:
		return nil
	}
	return fmt.Errorf("HTTP %d", resp.StatusCode)
}

// cmdLogout revokes the session on the server and forgets it here. The
// token is forgotten only once the server has revoked it (or says it is
// already dead): forgetting a live token would leave it usable by anyone
// who copied it, with no way left to revoke it from here.
func cmdLogout(ctx context.Context, c *client, _ []string) error {
	if c.token == "" {
		if c.saved.Token != "" {
			return fmt.Errorf("signed in to %s, not %s; run ro --control-plane %s logout", c.saved.ServerURL, c.base, c.saved.ServerURL)
		}
		return removeCLIConfig() // nothing saved, or an unreadable file
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+"/api/v1/auth/logout", nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("control plane unreachable at %s: %w; still signed in", c.base, err)
	}
	resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusNoContent, http.StatusOK, http.StatusUnauthorized: // revoked, or already dead
	default:
		return fmt.Errorf("logout: HTTP %d from %s; still signed in, try again", resp.StatusCode, c.base)
	}
	if err := removeCLIConfig(); err != nil {
		return err
	}
	fmt.Fprintf(c.out, "Signed out of %s.\n", c.base)
	return nil
}
