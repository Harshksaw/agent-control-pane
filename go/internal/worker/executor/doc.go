// Package executor runs supervised executions on the worker
// (docs/superpowers/specs/2026-10-15-supervised-runs-design.md). For each
// execution it:
//
//   - writes and fsyncs a record before any process starts, and answers a
//     repeat dispatch from it, so nothing starts twice (design §3, Q3);
//   - gives it its own branch, ro/<execution id>, which survives every
//     end: in a git worktree as the worker's user (IsolationHost, design
//     §7), or in the run user's own clone, fetched back at the end, as the
//     run user ro-run (IsolationRunUser, D-049; runuser.go);
//   - gives the agent its own config directory, deleted at the end
//     (design §8), and its sign-in, found when the dispatch is checked:
//     a dispatch with none that outlives the run is refused before
//     anything starts (Config.Credentials, D-077);
//   - starts the ACP adapter through the supervisor's launcher, so the
//     worker owns its PID and its containment, and talks ACP to it over
//     stdio with github.com/caelis-labs/acp-go-sdk (design §12);
//   - pins the session mode and checks the agent reports it back
//     (design §6), and keeps a repository's own agent settings out, or
//     refuses the repository where the adapter cannot be told to ignore
//     them (AgentSpec.SessionMeta, RefuseRepoPaths);
//   - decides every permission request the agent makes by the run's
//     approval policy, on this host's resolved paths, and sends the ones
//     it cannot place to a person, with one expiry rule (approvals.go,
//     design §6);
//   - turns session updates into seq-numbered events, fsynced to a bounded
//     on-disk buffer before the sender sees them; at the bound, the oldest
//     tool progress folds into gap events that cover their seq range;
//     acknowledgements trim the buffer, which survives a restart (design
//     §3, failure model F9). Once the end report and every event up to
//     it are acknowledged, or at once for an end that may not be
//     reported, the execution's buffer, sender pump and containment are
//     released, and only its record is kept;
//   - stops it with one escalation whatever the reason (cancel, deadline,
//     revoke, the worker's shutdown, an execution the control plane does
//     not know): session/cancel, then the containment's SIGTERM, SIGKILL and
//     verification (stop.go, design §5). The containment's own deadline
//     holds even if the worker dies, and a restarted worker reports what it
//     can verify of what an earlier process on this machine left, or the
//     end that process recorded, unchanged; a record from another machine
//     it leaves alone, whatever its state (failure model F4, F12; D-064).
//
// ACP is a structured protocol, not terminal output: the executor reads its
// typed messages and never parses bytes a terminal would show. Tool output
// bodies and intermediate message text are never recorded.
//
// The wire messages are plan task A4's; this package has its own types and
// a Sender interface, so wiring it to the connection is a translation.
package executor
