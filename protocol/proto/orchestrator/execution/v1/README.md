# orchestrator.execution.v1

Supervised runs: the messages a control plane and a worker exchange about
executions (`execution.proto`). Design:
`docs/superpowers/specs/2026-10-15-supervised-runs-design.md` §4. The design
awaits the owner's approval; these messages exist so the worker executor and
the runs service can be built against one contract.

They are not frames of their own: they ride in fields of
`orchestrator.worker.v1`'s `WorkerMessage` and `ControlPlaneMessage`, and are
used only once both sides have agreed on the `managed_runs` feature (the
worker lists it in its capabilities, the control plane in its welcome). The
gateway refuses to queue one for a connection without it.

Every message that asks a worker to act, or reports a worker's action,
carries the execution id. The v1 design has one possible writer per
execution, the worker instance that accepted it, so it needs no lease
generation. Only the worker's current connection is routed, and a second
instance of a worker is refused at the hello while the first is connected
(`WorkerHello.instance_id`). Which instance may report about which execution,
including the one recovery end report a restarted instance may send
(`ExecutionEnded.recovery`), is decided by the runs service, not the gateway.
A generation comes if executions ever move between workers (see
`docs/architecture/failure-model.md`).

The diff itself (design §10, plan task A10) is not an execution message:
`DiffRequest` and `DiffReply` are `orchestrator.worker.v1` bodies, routed
like the file browser's request and reply, and used only on a connection
where both sides listed `managed_runs` and `run_diffs`. `DiffReply`'s last
part carries this package's `DiffSummary`, which `ExecutionEnded.diff`
records at the end: the control plane compares the two.

Not here yet: `CheckpointPublished`, which waits for checkpoints.
