# Threat Model

Scope: the hub, the device protocol, and the local agent sandbox as built in
Milestone 1. Plugins are out of scope until they are added.

## Assets

| Asset | Why it matters |
|-------|----------------|
| Device secrets | Grant a persistent control channel to a machine |
| Enrollment tokens | Grant the ability to become a device |
| Admin token | Grants token minting, device listing, revocation |
| Audit log | The only record of what happened and who asked |
| Production workloads on the host | BrightBridge and its containers share this machine |

## Trust boundaries

```
internet ── Cloudflare Access ── hub ── postgres
                                  │
                                  └── WSS ── devices (semi-trusted)

host ── docker ── sandbox container (untrusted: an agent runs here)
```

The sandbox is treated as hostile. It runs an LLM-driven agent that executes
commands; the assumption is that it will eventually do something unintended.

## Threats and current mitigations

| # | Threat | Mitigation | Residual risk |
|---|--------|-----------|---------------|
| 1 | Enrollment token leaks (chat, logs, shell history) | Single use, short TTL, hashed at rest, redemption audited | A token stolen inside its TTL and before use still enrolls. Accepted; revoke the device. |
| 2 | Device secret stolen from a device | Stored `0600`, revocable via `/devices/{id}/revoke`, revoked devices refused at `hello` with 4403 | No secret rotation yet |
| 3 | Admin token leaks | Bound to `127.0.0.1` until the tunnel exists; Cloudflare Access + MFA after | Single shared admin token, no per-user identity yet |
| 4 | Application compromise erases audit history | `acp_app` lacks `UPDATE/DELETE/TRUNCATE` on `audit_events`; hash chain makes owner-level deletion detectable | Owner credentials can still rewrite the whole chain. Offsite backups are the answer. |
| 5 | Agent in sandbox reaches services on the host | Dedicated `172.30.0.0/24` bridge; the host `INPUT` chain already REJECTs by default | **Measured:** the sandbox can reach host port 22, and the INPUT chain also permits 80, 443, 3000, 6000, 9090, 9091 from any source including containers. `make sandbox-isolate` closes these; it is not applied yet and does not survive a reboot. |
| 6 | Agent escapes the container | Non-root uid 10002, `cap_drop: ALL`, `no-new-privileges`, no `docker.sock`, no `privileged` | Kernel escapes remain possible; a separate machine is the real fix |
| 7 | Agent exhausts the host | `cpus: 2`, `mem_limit: 8g`, `pids_limit: 512`, log rotation | No disk quota on the workspace volume yet |
| 8 | Postgres exposed | Bound to `127.0.0.1:5433`, never published | Anything on the host can reach it |
| 9 | Replayed enrollment | `SELECT ... FOR UPDATE` on the token row, `used_at` set in the same transaction | None known |
| 10 | Stale socket hijack after reconnect | New connection displaces the old, old closed with 4400 | None known |

## Explicitly not addressed yet

- Secret brokering for agents (brief section 29)
- Multi-user identity and per-principal permissions
- Rate limiting on enrollment and connect
- mTLS between agent and hub
- Signed agent releases

## Host findings, unrelated to this project

Measured on the machine this was built on, not assumed.

`rpcbind` (111), CUPS (631) and Netdata (19999) bind `0.0.0.0`, but the host
`INPUT` chain ends in `REJECT ... icmp-host-prohibited`, and none of those
ports have an ACCEPT rule. They are therefore **not** reachable from off-host
or from containers. Binding them to localhost would still be tidier, but this
is not an open exposure.

What the `INPUT` chain does permit from any source, containers included:

```
22, 80, 443, 3000, 6000, 9090, 9091
```

Port 22 was confirmed reachable from inside the sandbox container. That is the
concrete finding: an agent in the sandbox can open a TCP connection to the
host's SSH port. It still needs credentials, but the reachability is real and
`make sandbox-isolate` is what removes it.
