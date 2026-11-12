package postgres_test

import (
	"os"
	"strings"
	"testing"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
)

func TestCollectorsReadTheProductCounts(t *testing.T) {
	url := os.Getenv("RO_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("RO_TEST_DATABASE_URL not set")
	}
	s := openIsolated(t, url)
	f := newLockFixture(t, s)
	_ = f

	reg := prometheus.NewPedanticRegistry()
	reg.MustRegister(s.Collectors()...)

	want := `
# HELP ro_accounts Accounts.
# TYPE ro_accounts gauge
ro_accounts 1
# HELP ro_db_counts_up 1 when the product counts could be read at this scrape.
# TYPE ro_db_counts_up gauge
ro_db_counts_up 1
# HELP ro_executions_unended Executions not ended.
# TYPE ro_executions_unended gauge
ro_executions_unended 1
# HELP ro_worker_sessions_open Worker connections the ledger has open.
# TYPE ro_worker_sessions_open gauge
ro_worker_sessions_open 1
# HELP ro_workers Workers not removed, by operating system and release.
# TYPE ro_workers gauge
ro_workers{os="linux",version="0.1.0"} 1
`
	if err := testutil.GatherAndCompare(reg, strings.NewReader(want),
		"ro_accounts", "ro_db_counts_up", "ro_executions_unended", "ro_worker_sessions_open", "ro_workers"); err != nil {
		t.Fatal(err)
	}
	if n, err := testutil.GatherAndCount(reg, "ro_agent_runs"); err != nil || n != 1 {
		t.Fatalf("ro_agent_runs: %d series, %v; want one state", n, err)
	}
	if n, err := testutil.GatherAndCount(reg, "ro_accounts_active"); err != nil || n != 3 {
		t.Fatalf("ro_accounts_active: %d series, %v; want 1d, 7d, 30d", n, err)
	}
	if n, err := testutil.GatherAndCount(reg, "ro_db_pool_max_connections"); err != nil || n != 1 {
		t.Fatalf("pool metrics missing: %d, %v", n, err)
	}

	// The database's own statistics (D-079), read with the store's own role.
	if err := testutil.GatherAndCompare(reg, strings.NewReader(`
# HELP ro_pg_stats_up 1 when the database's statistics could be read at this scrape.
# TYPE ro_pg_stats_up gauge
ro_pg_stats_up 1
`), "ro_pg_stats_up"); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"ro_pg_connections", "ro_pg_xact_commit_total", "ro_pg_xact_rollback_total",
		"ro_pg_deadlocks_total", "ro_pg_blocks_hit_total", "ro_pg_blocks_read_total",
		"ro_pg_database_size_bytes", "ro_pg_locks_waiting"} {
		if n, err := testutil.GatherAndCount(reg, name); err != nil || n != 1 {
			t.Errorf("%s: %d series, %v; want 1", name, n, err)
		}
	}
	mfs, err := reg.Gather()
	if err != nil {
		t.Fatal(err)
	}
	for _, mf := range mfs {
		switch mf.GetName() {
		case "ro_pg_connections", "ro_pg_database_size_bytes", "ro_pg_xact_commit_total":
			if v := mf.GetMetric()[0]; v.GetGauge().GetValue()+v.GetCounter().GetValue() <= 0 {
				t.Errorf("%s = 0; this test's own connection and commits should show", mf.GetName())
			}
		}
	}
}
