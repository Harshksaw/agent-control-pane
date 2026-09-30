# orchestrator.execution.v1

Reserved. No messages yet.

Planned (not designed): `ExecutionRequest`, `ExecutionAccepted`,
`ExecutionStarted`, `ExecutionEvent`, `ExecutionCompleted`, `ExecutionFailed`,
`LeaseGranted`, `LeaseRenewed`, `LeaseRevoked`, `CheckpointPublished`.

Every message that asks a worker to act, or reports a worker's action, will
carry a lease id and lease generation so the control plane can reject a stale
worker (see `docs/architecture/failure-model.md`). The *meaning* of a checkpoint
lives in `specs/checkpoint/v1`; this package only defines how one is carried.
