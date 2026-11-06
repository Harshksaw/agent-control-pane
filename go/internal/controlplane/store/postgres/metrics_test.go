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
}
