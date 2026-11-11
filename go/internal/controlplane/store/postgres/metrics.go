package postgres

import (
	"context"
	"time"

	"github.com/prometheus/client_golang/prometheus"
)

// Collectors returns the store's metrics (D-070): the connection pool,
// product counts read at scrape time, and the database's own statistics.
// Every count is across the whole service; nothing is labelled by account,
// worker, email or name.
func (s *Store) Collectors() []prometheus.Collector {
	return []prometheus.Collector{&poolCollector{s: s}, &countsCollector{s: s}, &dbStatsCollector{s: s}}
}

var (
	poolAcquired = prometheus.NewDesc("ro_db_pool_acquired_connections", "Connections in use now.", nil, nil)
	poolIdle     = prometheus.NewDesc("ro_db_pool_idle_connections", "Idle connections in the pool.", nil, nil)
	poolTotal    = prometheus.NewDesc("ro_db_pool_total_connections", "Connections open, in use or idle.", nil, nil)
	poolMax      = prometheus.NewDesc("ro_db_pool_max_connections", "The pool's limit.", nil, nil)
	poolWaits    = prometheus.NewDesc("ro_db_pool_acquire_waits_total", "Acquires that had to wait for a connection.", nil, nil)
	poolWaitSecs = prometheus.NewDesc("ro_db_pool_acquire_wait_seconds_total", "Time spent waiting for a connection.", nil, nil)
	poolCanceled = prometheus.NewDesc("ro_db_pool_canceled_acquires_total", "Acquires given up before a connection came.", nil, nil)
)

type poolCollector struct{ s *Store }

func (c *poolCollector) Describe(ch chan<- *prometheus.Desc) {
	for _, d := range []*prometheus.Desc{poolAcquired, poolIdle, poolTotal, poolMax, poolWaits, poolWaitSecs, poolCanceled} {
		ch <- d
	}
}

func (c *poolCollector) Collect(ch chan<- prometheus.Metric) {
	st := c.s.pool.Stat()
	ch <- prometheus.MustNewConstMetric(poolAcquired, prometheus.GaugeValue, float64(st.AcquiredConns()))
	ch <- prometheus.MustNewConstMetric(poolIdle, prometheus.GaugeValue, float64(st.IdleConns()))
	ch <- prometheus.MustNewConstMetric(poolTotal, prometheus.GaugeValue, float64(st.TotalConns()))
	ch <- prometheus.MustNewConstMetric(poolMax, prometheus.GaugeValue, float64(st.MaxConns()))
	ch <- prometheus.MustNewConstMetric(poolWaits, prometheus.CounterValue, float64(st.EmptyAcquireCount()))
	ch <- prometheus.MustNewConstMetric(poolWaitSecs, prometheus.CounterValue, st.EmptyAcquireWaitTime().Seconds())
	ch <- prometheus.MustNewConstMetric(poolCanceled, prometheus.CounterValue, float64(st.CanceledAcquireCount()))
}

var (
	accounts       = prometheus.NewDesc("ro_accounts", "Accounts.", nil, nil)
	activeAccounts = prometheus.NewDesc("ro_accounts_active", "Accounts with a login session seen within the window.", []string{"window"}, nil)
	loginSessions  = prometheus.NewDesc("ro_login_sessions_live", "Login sessions neither expired nor revoked.", nil, nil)
	workersKnown   = prometheus.NewDesc("ro_workers", "Workers not removed, by operating system and release.", []string{"os", "version"}, nil)
	workersOnline  = prometheus.NewDesc("ro_worker_sessions_open", "Worker connections the ledger has open.", nil, nil)
	terminalsOpen  = prometheus.NewDesc("ro_terminal_sessions_open", "Terminal sessions not ended, by agent type.", []string{"agent_type"}, nil)
	runsByState    = prometheus.NewDesc("ro_agent_runs", "Supervised runs by state.", []string{"state"}, nil)
	execsUnended   = prometheus.NewDesc("ro_executions_unended", "Executions not ended.", nil, nil)
	approvalsOpen  = prometheus.NewDesc("ro_approvals_pending", "Approval requests waiting for a decision, not yet expired.", nil, nil)
	approvalsDone  = prometheus.NewDesc("ro_approvals_decided_24h", "Approval requests decided in the last 24 hours, by outcome.", []string{"outcome"}, nil)
	countsUp       = prometheus.NewDesc("ro_db_counts_up", "1 when the product counts could be read at this scrape.", nil, nil)
)

// countsTimeout bounds a scrape's queries; a slow database must not hold
// the collector.
const countsTimeout = 3 * time.Second

// labelCap bounds a grouped count's series: anything past it is summed
// under "other". Versions and agent types are few; this is a guard.
const labelCap = 20

type countsCollector struct{ s *Store }

func (c *countsCollector) Describe(ch chan<- *prometheus.Desc) {
	for _, d := range []*prometheus.Desc{accounts, activeAccounts, loginSessions, workersKnown, workersOnline,
		terminalsOpen, runsByState, execsUnended, approvalsOpen, approvalsDone, countsUp} {
		ch <- d
	}
}

func (c *countsCollector) Collect(ch chan<- prometheus.Metric) {
	ctx, cancel := context.WithTimeout(context.Background(), countsTimeout)
	defer cancel()
	if err := c.collect(ctx, ch); err != nil {
		ch <- prometheus.MustNewConstMetric(countsUp, prometheus.GaugeValue, 0)
		return
	}
	ch <- prometheus.MustNewConstMetric(countsUp, prometheus.GaugeValue, 1)
}

func (c *countsCollector) collect(ctx context.Context, ch chan<- prometheus.Metric) error {
	var nAccounts, a1, a7, a30, nLogin, nOpen, nExec, nPending int64
	err := c.s.pool.QueryRow(ctx, `
		SELECT
			(SELECT count(*) FROM accounts),
			(SELECT count(DISTINCT account_id) FROM login_sessions WHERE last_seen_at > now() - interval '1 day'),
			(SELECT count(DISTINCT account_id) FROM login_sessions WHERE last_seen_at > now() - interval '7 days'),
			(SELECT count(DISTINCT account_id) FROM login_sessions WHERE last_seen_at > now() - interval '30 days'),
			(SELECT count(*) FROM login_sessions WHERE revoked_at IS NULL AND expires_at > now()),
			(SELECT count(*) FROM worker_sessions WHERE ended_at IS NULL),
			(SELECT count(*) FROM executions WHERE ended_at IS NULL),
			(SELECT count(*) FROM approval_requests WHERE outcome IS NULL AND expires_at > now())`).
		Scan(&nAccounts, &a1, &a7, &a30, &nLogin, &nOpen, &nExec, &nPending)
	if err != nil {
		return err
	}
	gauge := func(d *prometheus.Desc, v int64, labels ...string) {
		ch <- prometheus.MustNewConstMetric(d, prometheus.GaugeValue, float64(v), labels...)
	}
	gauge(accounts, nAccounts)
	gauge(activeAccounts, a1, "1d")
	gauge(activeAccounts, a7, "7d")
	gauge(activeAccounts, a30, "30d")
	gauge(loginSessions, nLogin)
	gauge(workersOnline, nOpen)
	gauge(execsUnended, nExec)
	gauge(approvalsOpen, nPending)

	if err := c.grouped(ctx, ch, workersKnown,
		`SELECT os, worker_version, count(*) FROM workers WHERE removed_at IS NULL GROUP BY 1, 2 ORDER BY 3 DESC`, 2); err != nil {
		return err
	}
	if err := c.grouped(ctx, ch, terminalsOpen,
		`SELECT agent_type, count(*) FROM terminal_sessions WHERE ended_at IS NULL GROUP BY 1 ORDER BY 2 DESC`, 1); err != nil {
		return err
	}
	if err := c.grouped(ctx, ch, runsByState,
		`SELECT state, count(*) FROM agent_runs GROUP BY 1 ORDER BY 2 DESC`, 1); err != nil {
		return err
	}
	return c.grouped(ctx, ch, approvalsDone,
		`SELECT outcome, count(*) FROM approval_requests WHERE decided_at > now() - interval '1 day' GROUP BY 1 ORDER BY 2 DESC`, 1)
}

// grouped emits one gauge per row: nLabels text columns, then a count. Rows
// past labelCap are summed into one series whose labels are all "other".
func (c *countsCollector) grouped(ctx context.Context, ch chan<- prometheus.Metric, d *prometheus.Desc, q string, nLabels int) error {
	rows, err := c.s.pool.Query(ctx, q)
	if err != nil {
		return err
	}
	defer rows.Close()
	var other int64
	n := 0
	for rows.Next() {
		labels := make([]string, nLabels)
		dest := make([]any, 0, nLabels+1)
		for i := range labels {
			dest = append(dest, &labels[i])
		}
		var count int64
		dest = append(dest, &count)
		if err := rows.Scan(dest...); err != nil {
			return err
		}
		if n >= labelCap {
			other += count
			continue
		}
		n++
		for i, l := range labels {
			if l == "" {
				labels[i] = "unknown"
			}
		}
		ch <- prometheus.MustNewConstMetric(d, prometheus.GaugeValue, float64(count), labels...)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if other > 0 {
		labels := make([]string, nLabels)
		for i := range labels {
			labels[i] = "other"
		}
		ch <- prometheus.MustNewConstMetric(d, prometheus.GaugeValue, float64(other), labels...)
	}
	return nil
}

// The database's statistics, from its own connection (D-079): Vector's
// postgresql_metrics source cannot read Postgres 17, and the control plane
// stays the only component that talks to Postgres. pg_stat_database and
// pg_locks need no extra grant for the database's own row.
var (
	pgConnections = prometheus.NewDesc("ro_pg_connections", "Connections to this database, from every client.", nil, nil)
	pgCommits     = prometheus.NewDesc("ro_pg_xact_commit_total", "Transactions committed in this database.", nil, nil)
	pgRollbacks   = prometheus.NewDesc("ro_pg_xact_rollback_total", "Transactions rolled back in this database.", nil, nil)
	pgDeadlocks   = prometheus.NewDesc("ro_pg_deadlocks_total", "Deadlocks detected in this database.", nil, nil)
	pgBlocksHit   = prometheus.NewDesc("ro_pg_blocks_hit_total", "Disk blocks found in Postgres's buffer cache.", nil, nil)
	pgBlocksRead  = prometheus.NewDesc("ro_pg_blocks_read_total", "Disk blocks read because they were not in the cache.", nil, nil)
	pgSize        = prometheus.NewDesc("ro_pg_database_size_bytes", "This database's size on disk.", nil, nil)
	pgLocksWait   = prometheus.NewDesc("ro_pg_locks_waiting", "Lock requests in this database not yet granted.", nil, nil)
	pgStatsUp     = prometheus.NewDesc("ro_pg_stats_up", "1 when the database's statistics could be read at this scrape.", nil, nil)
)

type dbStatsCollector struct{ s *Store }

func (c *dbStatsCollector) Describe(ch chan<- *prometheus.Desc) {
	for _, d := range []*prometheus.Desc{pgConnections, pgCommits, pgRollbacks, pgDeadlocks,
		pgBlocksHit, pgBlocksRead, pgSize, pgLocksWait, pgStatsUp} {
		ch <- d
	}
}

func (c *dbStatsCollector) Collect(ch chan<- prometheus.Metric) {
	ctx, cancel := context.WithTimeout(context.Background(), countsTimeout)
	defer cancel()
	var conns, commits, rollbacks, deadlocks, hit, read, size, waiting int64
	err := c.s.pool.QueryRow(ctx, `
		SELECT d.numbackends, d.xact_commit, d.xact_rollback, d.deadlocks, d.blks_hit, d.blks_read,
			pg_database_size(d.datid),
			(SELECT count(*) FROM pg_locks l WHERE l.database = d.datid AND NOT l.granted)
		FROM pg_stat_database d WHERE d.datname = current_database()`).
		Scan(&conns, &commits, &rollbacks, &deadlocks, &hit, &read, &size, &waiting)
	if err != nil {
		ch <- prometheus.MustNewConstMetric(pgStatsUp, prometheus.GaugeValue, 0)
		return
	}
	emit := func(d *prometheus.Desc, t prometheus.ValueType, v int64) {
		ch <- prometheus.MustNewConstMetric(d, t, float64(v))
	}
	emit(pgConnections, prometheus.GaugeValue, conns)
	emit(pgCommits, prometheus.CounterValue, commits)
	emit(pgRollbacks, prometheus.CounterValue, rollbacks)
	emit(pgDeadlocks, prometheus.CounterValue, deadlocks)
	emit(pgBlocksHit, prometheus.CounterValue, hit)
	emit(pgBlocksRead, prometheus.CounterValue, read)
	emit(pgSize, prometheus.GaugeValue, size)
	emit(pgLocksWait, prometheus.GaugeValue, waiting)
	emit(pgStatsUp, prometheus.GaugeValue, 1)
}
