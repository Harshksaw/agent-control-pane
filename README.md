# Agentic Control Plane

A self-hosted hub for a personal fleet of machines. Devices join with a
one-time token, dial home over an outbound WebSocket, and are supervised from
one place. Browser-first, so a locked-down laptop is enough to use it.

Working name. Early. Not yet open sourced.

## What exists today

```
hub        FastAPI + PostgreSQL: devices, enrollment, events, tamper-evident audit
protocol   enroll over HTTPS, connect over WSS, heartbeat, revoke  (docs/protocol.md)
agent      reference implementation in Python
sandbox    code-server + Claude Code in a resource-limited, network-isolated container
```

No dashboard yet. No task execution yet. See `docs/milestones.md`.

## Requirements

- Docker with the Compose plugin
- `make`, `curl`, `openssl`
- Linux (tested on aarch64); the agent also runs on macOS

## Quick start

```bash
make install          # writes .env with generated secrets, chmod 600
make up               # builds and starts postgres + hub, applies migrations
make health           # should print RESULT: healthy
```

The hub binds to `127.0.0.1:8080` only. Nothing is publicly reachable until
Phase 2 puts it behind Cloudflare Access.

## Connect your first device

```bash
make token
```

Copy the `token` value, then on the machine you want to enrol:

```bash
cd agent/reference-python
pip install .
acp-agent enroll --hub-url http://127.0.0.1:8080 --token <token>
```

Confirm it landed:

```bash
make devices          # status: online
make audit-verify     # {"valid": true, "broken_at_seq": null}
```

## Start the agent sandbox

```bash
make sandbox-up
sudo make sandbox-isolate
```

`sandbox-isolate` inserts an iptables rule blocking the sandbox subnet from
reaching services on the host. Without it the sandbox can reach any host port
the `INPUT` chain permits, which on a stock Oracle image includes SSH.
**The rule does not survive a reboot yet.**

code-server is then at `http://127.0.0.1:8443`; the password is
`SANDBOX_PASSWORD` in `.env`. Claude Code is installed inside; set
`ANTHROPIC_API_KEY` in `.env` before starting to have it available.

## Everyday commands

```bash
make status logs restart down
make backup                            # gzipped pg_dump into backups/
make restore FILE=backups/acp-....sql.gz
make test
```

## Design

- `docs/product.md` — what this is for, and the rule that decides what gets built
- `docs/architecture.md` — what is core, what is a plugin, and why the original
  milestone order was changed
- `docs/execution-model.md` — how the hub gets work done on a machine it does
  not own: projects, runs, approvals, reconcile, cancel
- `docs/protocol.md` — the device protocol, which is the actual product
- `docs/threat-model.md` — assets, boundaries, mitigations, and open risks

## Backup caveat

`make backup` dumps PostgreSQL, which is consistent. It does **not** snapshot
Docker volumes. Once plugins with embedded databases are added (Grafana,
Portainer, MeshCentral all use SQLite or BoltDB), tarring their volumes while
running produces torn backups. Stop those services first, or snapshot at the
filesystem layer.
