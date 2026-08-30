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

These message types are named now so SDK authors can plan for them, and are
**not** implemented in v0.1:

```
task.assign      hub  -> device
task.accept      device -> hub
task.progress    device -> hub
task.result      device -> hub
action.propose   device -> hub
action.approved  hub  -> device
```

Task execution will use leases (`claimed_by`, `lease_expires_at`) so that a
dead executor releases its work automatically rather than stranding it.
