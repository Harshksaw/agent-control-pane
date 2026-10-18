package auth

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/Harshksaw/agent-control-pane/go/internal/platform/logging"
)

// The logging package masks tokens by prefix without importing this package;
// this keeps its copy of the prefixes in step.
func TestLoggingRedactsTokens(t *testing.T) {
	var buf bytes.Buffer
	log, err := logging.New(&buf, logging.Options{Service: "control-plane", Level: "info"})
	if err != nil {
		t.Fatal(err)
	}
	for _, prefix := range []string{LoginTokenPrefix, WorkerSecretPrefix, ConnectPollPrefix} {
		tok, _ := NewToken(prefix)
		log.Info("got "+tok, "token", tok, "err", fmt.Errorf("lookup %s: %w", tok, errors.New("boom")))
		if strings.Contains(buf.String(), strings.TrimPrefix(tok, prefix)) {
			t.Errorf("log line leaks a %s token: %s", prefix, buf.String())
		}
		buf.Reset()
	}
}
