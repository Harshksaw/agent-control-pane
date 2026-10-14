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
	"path/filepath"
	"strings"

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
	readPassword           = func() (string, error) {
		if !term.IsTerminal(int(os.Stdin.Fd())) {
			return readLine(stdin)
		}
		b, err := term.ReadPassword(int(os.Stdin.Fd()))
		return string(b), err
	}
)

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
		return cliConfig{}, fmt.Errorf("parse %s: %w", path, err)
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
	email, err := in.ReadString('\n')
	if err != nil && email == "" {
		return fmt.Errorf("read email: %w", err)
	}
	stdin = in // the password prompt may read the rest of piped input
	fmt.Fprintf(c.out, "Password: ")
	pw, err := readPassword()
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
	fmt.Fprintf(c.out, "Signed in to %s as %s.\n", c.base, a.Email)
	return nil
}

// cmdLogout revokes the session on the server and forgets it here.
func cmdLogout(ctx context.Context, c *client, _ []string) error {
	if c.token == "" {
		return removeCLIConfig()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+"/api/v1/auth/logout", nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("control plane unreachable at %s: %w", c.base, err)
	}
	resp.Body.Close()
	if err := removeCLIConfig(); err != nil {
		return err
	}
	fmt.Fprintf(c.out, "Signed out of %s.\n", c.base)
	return nil
}
