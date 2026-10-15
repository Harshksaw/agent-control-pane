//go:build linux

// Command spike runs the ACP compatibility spike and writes evidence to
// results/.
//
//	go run ./cmd/spike            # mock matrix only (no network, no model)
//	go run ./cmd/spike -real      # also handshake-only probe of real adapters
//	go run ./cmd/spike -mock=false -real
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"syscall"

	"github.com/Harshksaw/agent-control-pane/experiments/acp-compatibility/internal/matrix"
)

func moduleDir() string {
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		wd, _ := os.Getwd()
		return wd
	}
	return filepath.Clean(filepath.Join(filepath.Dir(file), "..", ".."))
}

func main() {
	mock := flag.Bool("mock", true, "run the mock matrix")
	real := flag.Bool("real", false, "run the handshake-only real adapter probe (needs npx and network)")
	out := flag.String("out", filepath.Join(moduleDir(), "results"), "results directory")
	claudePkg := flag.String("claude", "@agentclientprotocol/claude-agent-acp@0.90.0", "Claude adapter package@version")
	claudePub := flag.String("claude-published", "2026-10-13T16:57:17Z", "npm publish time of -claude")
	codexPkg := flag.String("codex", "@agentclientprotocol/codex-acp@2.2.2", "Codex adapter package@version")
	codexPub := flag.String("codex-published", "2026-10-10T03:31:09Z", "npm publish time of -codex")
	flag.Parse()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	log.SetFlags(0)

	if *mock {
		tmp, err := os.MkdirTemp("", "acp-spike-mock-")
		if err != nil {
			log.Fatal(err)
		}
		defer os.RemoveAll(tmp)
		bin, err := matrix.BuildMock(moduleDir(), tmp, false)
		if err != nil {
			log.Fatal(err)
		}
		stderr := &matrix.SyncWriter{W: os.Stderr}
		if os.Getenv("ACP_SPIKE_VERBOSE") == "" {
			stderr.W = devNull()
		}
		results := matrix.RunMock(ctx, matrix.Drivers(), bin, tmp, stderr)
		pass := 0
		for _, r := range results {
			status := "FAIL"
			if r.Pass {
				status, pass = "PASS", pass+1
			}
			fmt.Printf("%-6s %-36s %s\n", r.SDK, r.Scenario, status)
		}
		fmt.Printf("mock: %d/%d passed\n", pass, len(results))
		if err := matrix.WriteMockReport(results, *out); err != nil {
			log.Fatal(err)
		}
		if left := matrix.Leftovers(bin); len(left) > 0 {
			log.Printf("WARNING: leftover mock processes: %v", left)
		}
	}

	if *real {
		adapters := []matrix.Adapter{
			adapter("claude-agent-acp", *claudePkg, *claudePub),
			adapter("codex-acp", *codexPkg, *codexPub),
		}
		results := matrix.RunReal(ctx, matrix.Drivers(), adapters)
		for _, r := range results {
			fmt.Printf("%-6s %-18s init=%q session=%q survivors=%d left=%d prompt=%v\n",
				r.SDK, r.Adapter.Name, r.InitErr, r.SessionErr, len(r.SurvivorsAfterSDK), len(r.LeftAtEnd), r.PromptSent)
		}
		if err := matrix.WriteRealReport(results, *out); err != nil {
			log.Fatal(err)
		}
	}
}

func adapter(name, pkgAtVersion, published string) matrix.Adapter {
	i := len(pkgAtVersion) - 1
	for i > 0 && pkgAtVersion[i] != '@' {
		i--
	}
	return matrix.Adapter{
		Name:      name,
		Package:   pkgAtVersion[:i],
		Version:   pkgAtVersion[i+1:],
		Published: published,
		Why:       "newest non-prerelease version published at least 24h before the run (2026-10-15); newer releases and -preview builds excluded",
	}
}

func devNull() *os.File {
	f, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		return os.Stderr
	}
	return f
}
