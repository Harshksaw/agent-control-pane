# Device Protocol v0.1

The protocol is the product. Everything else in this repository is replaceable;
this contract is what a device SDK in any language has to implement.

## Design constraints

1. **Outbound only.** A managed device never accepts an inbound connection. It
   dials the hub. This is what makes NAT, corporate firewalls, and laptops work
   without port forwarding or a VPN.
2. **No transport-specific auth.** Credentials travel in the first application
   message, not in an HTTP header, so the same protocol works from a browser,
   a Go binary, or an embedded runtime.
3. **The hub is not required for the device to keep working.** Losing the hub
   loses control and visibility, never the workload.

## 1. Enrollment (one time, HTTPS)

The operator mints a single-use token on the hub, then hands it to the device.

```
POST /api/v1/devices/enroll
{
  "enrollment_token": "<one-time token>",
  "name": "lab-01",
  "hostname": "lab-01.internal",
  "os": "linux",
  "arch": "aarch64",
  "agent_version": "0.1.0"
}

201 Created
{
  "device_id": "dev_9f2c...",
  "device_secret": "<long lived secret>",
  "heartbeat_interval_seconds": 30
}
```

Rules:

- The token is hashed at rest (SHA-256); the plaintext exists only in the
  response that created it.
- Single use. A second redemption returns `409`.
- Expiry is enforced server side; an expired token returns `410`.
- The device stores `device_secret` at `~/.config/acp-agent/identity.json`
  with mode `0600`. It is never sent anywhere except the hub.

## 2. Connect (long lived, WSS)

```
GET /api/v1/devices/connect      (WebSocket upgrade)
```

First frame from the device must be `hello`:

```json
{
  "type": "hello",
  "device_id": "dev_9f2c...",
  "secret": "<device_secret>",
  "observed_state": { "cpu_percent": 4.1, "memory_percent": 38.0 }
}
```

Hub replies with one of:

```json
{ "type": "hello.ok", "device_id": "...", "heartbeat_interval_seconds": 30, "desired_state": {} }
{ "type": "hello.error", "reason": "unauthorized" }
```

Close codes:

| Code | Meaning |
|------|---------|
| 4400 | protocol violation (bad frame, missing hello) |
| 4401 | unknown device or bad secret |
| 4403 | device revoked |

## 3. Steady state

Device sends, every `heartbeat_interval_seconds`:

```json
{ "type": "heartbeat", "observed_state": { ... } }
```

Hub replies `{"type": "heartbeat.ack"}` and updates `devices.observed_state`,
`observed_at`, `last_seen_at`, and `status`.

A device that reconnects while an old socket is still registered wins; the
stale socket is closed with `4400`. This makes agent restarts safe.

## 4. Reserved for the next version

Named now so SDK authors can plan for them. **Not** implemented in v0.1.
Naming a message costs nothing; changing the protocol after other people's SDKs
exist is expensive.

### Task assignment

```
task.assign      hub    -> device    goal, budget, policy, project
task.accept      device -> hub       lease claimed
task.progress    device -> hub       tool calls, tokens, cost, output
task.result      device -> hub       status, diff, summary, usage
```

`status` on `task.result` is one of `succeeded`, `failed`, `cancelled`.

### Approval

```
action.propose   device -> hub       verb, arguments, rationale
action.approved  hub    -> device
action.denied    hub    -> device    reason
```

The hub evaluates policy first and only escalates to a human when policy says
to ask. A control plane that pages the operator for every action is a control
plane the operator turns off.

### Intervention

```
run.cancel       hub    -> device    stop now, release lease         (v1)
run.pause        hub    -> device    freeze, keep workspace          (later)
run.resume       hub    -> device                                    (later)
run.steer        hub    -> device    inject instruction mid-run      (later)
```

`run.cancel` is required in the first version that executes anything. A
supervision tool without a stop button is not a supervision tool.

Cancel semantics:

- Idempotent, and always succeeds from the operator's view. The hub records the
  intent immediately; the device converges to it.
- The device kills the **process group**, not the PID. Agents spawn children.
- The worktree and branch are **preserved**, never deleted on cancel.
- Partial work is reported via `task.result` with `status: cancelled`.
- If the device never acknowledges, the lease expires and the hub marks the run
  cancelled anyway. The hub never blocks on a machine that is gone.
- Valid from every state, including mid tool call and while blocked awaiting an
  approval.

A budget breach is an internally triggered cancel, sharing the same path so it
is exercised continuously rather than only in emergencies.

There is deliberately no `run.reset`: it composes as cancel, discard branch,
open a fresh converge run.

See `docs/execution-model.md` for how these fit together.

## 5. Lease discipline

Task execution uses leases (`claimed_by`, `lease_expires_at`) so that a dead
executor releases its work automatically rather than stranding it. The device
heartbeats the lease for the life of the run; the hub reclaims on expiry.
