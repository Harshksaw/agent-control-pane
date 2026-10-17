# orchestrator.execution.v1

Reserved. No messages yet.

Proposed (design §4, not approved): `ExecutionDispatch`,
`ExecutionAccepted`, `ExecutionRefused`, `ExecutionEvent`,
`ExecutionEventsAck`, `ApprovalAsked`, `ApprovalDecision`,
`ExecutionCancel`, `ExecutionEnded`, plus the reconnect exchange. The older
placeholder names (`LeaseGranted` and the like) are dropped with the Lease
table. `CheckpointPublished` waits for checkpoints.

Every message that asks a worker to act, or reports a worker's action,
carries the execution id. The proposed v1
(`docs/superpowers/specs/2026-10-15-supervised-runs-design.md`) has one
possible writer per execution, its worker, so it needs no lease generation.
Only the worker's current connection is routed. Messages from a superseded
connection are dropped, as terminal messages are today.
A generation comes if executions ever move between workers (see
`docs/architecture/failure-model.md`). The *meaning* of a checkpoint
lives in `specs/checkpoint/v1`; this package only defines how one is carried.
