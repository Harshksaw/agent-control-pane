package postgres_test

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/store"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/store/postgres"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/store/storetest"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/ids"
)

// TestContract runs the store contract against a real PostgreSQL. It needs
// RO_TEST_DATABASE_URL; each subtest migrates and uses its own schema, which
// is dropped afterwards, so the target database is left as it was.
func TestContract(t *testing.T) {
	url := os.Getenv("RO_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("RO_TEST_DATABASE_URL not set; skipping PostgreSQL contract tests")
	}
	storetest.Run(t, func(t *testing.T) store.Store { return openIsolated(t, url) })
}

func openIsolated(t *testing.T, url string) *postgres.Store {
	t.Helper()
	ctx := context.Background()
	schema := "test_" + ids.New(ids.Project)[len("proj_"):]

	admin, err := pgx.Connect(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := admin.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = admin.Exec(context.Background(), fmt.Sprintf("DROP SCHEMA %s CASCADE", schema))
		_ = admin.Close(context.Background())
	})

	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		t.Fatal(err)
	}
	cfg.ConnConfig.RuntimeParams["search_path"] = schema
	s, err := postgres.OpenConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	if err := s.Migrate(ctx, slog.New(slog.NewTextHandler(io.Discard, nil))); err != nil {
		t.Fatal(err)
	}
	return s
}
