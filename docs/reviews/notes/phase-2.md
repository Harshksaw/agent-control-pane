# Phase 2 notes — baseline (build, tests, linters, codegen)

Date: 2026-10-17. Environment: `GOTOOLCHAIN=auto` resolves `go 1.26.0`;
`task`/`buf`/`golangci-lint` live in `$(go env GOPATH)/bin` (added to PATH).
Postgres: `remote-orchestrator-postgres-1` on `127.0.0.1:5432` (the repo's
compose container — see the deviation note in Phase 6). Test URL:
`RO_TEST_DATABASE_URL=postgres://ro:ro_dev_password@127.0.0.1:5432/remote_orchestrator_test?sslmode=disable`.

| Command | Result | Notes |
|---|---|---|
| `cd go && go build ./...` | **pass** | |
| `cd go && go vet ./...` | **pass** | |
| `cd go && go test -race -count=1 ./...` | **pass** (38.5 s) | Real Postgres contract ran: `store/postgres ok 7.9s`. e2e `ok 5.3s`. Placeholders report `[no test files]`. |
| `task test:web` | **pass** | 58 tests: api-client 10, protocol 4, web 44. |
| `task test:python` | **pass** | 12 tests. One Starlette deprecation warning. |
| `task generate && git diff --exit-code` | **pass, no drift** | `buf generate` + `openapi-typescript`; `git diff --stat` empty after. |
| `task proto:breaking` | **pass** | `buf breaking --against main` exit 0. |
| `task lint` | **not run in full** | Phase 6 ran `lint:names`/`proto:lint` (pass) and CI runs the sub-tasks; golangci-lint full run skipped to avoid interfering with the flake hunt (CPU). See "not covered". |
| `govulncheck` / `pnpm audit` | **not run** | Not installed; out of the review's core scope. |
| Coverage | **not run** | |

## Flake hunt (race detector, repetition)

| Command | Result |
|---|---|
| `go test -race -count=50 ./internal/controlplane/workers/gateway/...` | **FAIL** — 1 data race (`TestConnectingNeedsALiveCredential`) in 50 runs (~2 %) |
| `go test -race -count=30 ./internal/controlplane/terminals/...` | pass |
| gateway race single test, `-count=120` | see `F-01` (failure rate in the report) |

### F-01 (main) — the gateway `WaitGroup` race, reproduced

`go test -race -count=50 ./internal/controlplane/workers/gateway/...` fails:

```
WARNING: DATA RACE
Write at 0x… by goroutine 7876:
  gateway.(*Handler).Drain.func1()   gateway.go:133
Previous read at 0x… by goroutine 7863:
  gateway.(*Handler).ServeHTTP()     gateway.go:110
--- FAIL: TestConnectingNeedsALiveCredential
FAIL  …/workers/gateway  35.925s
```

`ServeHTTP` calls `h.conns.Add(1)` (`gateway.go:110`) while `Drain`
(`gateway.go:131-140`) has a goroutine in `h.conns.Wait()`. This is the
`sync.WaitGroup` misuse the race detector flags. It passes at `-count=1` (the
CI default at `Taskfile.yml:138`) but is real and can flake CI. This confirms
Phase 4's P4-06 on `main` (not just the runs branch). Also see the terminals
note: it does not reproduce there.

Everything else in the baseline is green. This is a **Verified** finding
against `main`.
