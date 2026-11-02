package hometools

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// RenewToken writes a new Home token to the state directory: 32 random
// bytes, hex, 0600. The worker renews it at each Home start, so an MCP
// server left from an earlier Home agent is refused (check 3).
func RenewToken(stateDir string) error {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(stateDir, TokenFile+".*")
	if err != nil {
		return fmt.Errorf("write the Home token: %w", err)
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	// CreateTemp makes the file 0600.
	_, werr := tmp.WriteString(hex.EncodeToString(b) + "\n")
	if err := tmp.Close(); werr != nil || err != nil {
		return fmt.Errorf("write the Home token: %w", firstErr(werr, err))
	}
	if err := os.Rename(tmp.Name(), filepath.Join(stateDir, TokenFile)); err != nil {
		return fmt.Errorf("write the Home token: %w", err)
	}
	return nil
}

// readToken returns the current Home token.
func readToken(stateDir string) (string, error) {
	b, err := os.ReadFile(filepath.Join(stateDir, TokenFile))
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(b)), nil
}

// tokenMatches compares a token a client sent with the current one, in
// constant time. An empty current token matches nothing.
func tokenMatches(sent, current string) bool {
	return current != "" && subtle.ConstantTimeCompare([]byte(sent), []byte(current)) == 1
}

func firstErr(errs ...error) error {
	for _, err := range errs {
		if err != nil {
			return err
		}
	}
	return nil
}
