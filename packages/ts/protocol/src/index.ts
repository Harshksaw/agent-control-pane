// Worker protocol bindings. Generated code lives in ./gen and must not be
// edited by hand. The web app does not speak the worker protocol today; these
// bindings exist so TypeScript tooling (tests, future realtime views) shares
// the one source of truth in protocol/proto.
export * as workerV1 from "./gen/orchestrator/worker/v1/worker_pb";
// Supervised runs. Carried inside workerV1's WorkerMessage and
// ControlPlaneMessage.
export * as executionV1 from "./gen/orchestrator/execution/v1/execution_pb";
