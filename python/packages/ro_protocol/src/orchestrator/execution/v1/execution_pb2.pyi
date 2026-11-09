from google.protobuf.internal import containers as _containers
from google.protobuf.internal import enum_type_wrapper as _enum_type_wrapper
from google.protobuf import descriptor as _descriptor
from google.protobuf import message as _message
from collections.abc import Iterable as _Iterable, Mapping as _Mapping
from typing import ClassVar as _ClassVar, Optional as _Optional, Union as _Union

DESCRIPTOR: _descriptor.FileDescriptor

class Policy(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
    __slots__ = ()
    POLICY_UNSPECIFIED: _ClassVar[Policy]
    POLICY_READ_ONLY: _ClassVar[Policy]
    POLICY_ASK: _ClassVar[Policy]
    POLICY_TRUSTED: _ClassVar[Policy]

class Isolation(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
    __slots__ = ()
    ISOLATION_UNSPECIFIED: _ClassVar[Isolation]
    ISOLATION_HOST: _ClassVar[Isolation]
    ISOLATION_CONTAINER: _ClassVar[Isolation]
    ISOLATION_RUN_USER: _ClassVar[Isolation]

class Decision(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
    __slots__ = ()
    DECISION_UNSPECIFIED: _ClassVar[Decision]
    DECISION_ALLOW_ONCE: _ClassVar[Decision]
    DECISION_DENY: _ClassVar[Decision]

class ToolCallStatus(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
    __slots__ = ()
    TOOL_CALL_STATUS_UNSPECIFIED: _ClassVar[ToolCallStatus]
    TOOL_CALL_STATUS_PENDING: _ClassVar[ToolCallStatus]
    TOOL_CALL_STATUS_IN_PROGRESS: _ClassVar[ToolCallStatus]
    TOOL_CALL_STATUS_COMPLETED: _ClassVar[ToolCallStatus]
    TOOL_CALL_STATUS_FAILED: _ClassVar[ToolCallStatus]

class ApprovalOutcome(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
    __slots__ = ()
    APPROVAL_OUTCOME_UNSPECIFIED: _ClassVar[ApprovalOutcome]
    APPROVAL_OUTCOME_ALLOWED: _ClassVar[ApprovalOutcome]
    APPROVAL_OUTCOME_DENIED: _ClassVar[ApprovalOutcome]
    APPROVAL_OUTCOME_EXPIRED: _ClassVar[ApprovalOutcome]
    APPROVAL_OUTCOME_CANCELLED: _ClassVar[ApprovalOutcome]
    APPROVAL_OUTCOME_TOO_LATE: _ClassVar[ApprovalOutcome]

class Outcome(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
    __slots__ = ()
    OUTCOME_UNSPECIFIED: _ClassVar[Outcome]
    OUTCOME_SUCCEEDED: _ClassVar[Outcome]
    OUTCOME_FAILED: _ClassVar[Outcome]
    OUTCOME_CANCELLED: _ClassVar[Outcome]
    OUTCOME_LIMIT_REACHED: _ClassVar[Outcome]

class StopReason(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
    __slots__ = ()
    STOP_REASON_UNSPECIFIED: _ClassVar[StopReason]
    STOP_REASON_END_TURN: _ClassVar[StopReason]
    STOP_REASON_CANCEL_REQUESTED: _ClassVar[StopReason]
    STOP_REASON_WALL_CLOCK: _ClassVar[StopReason]
    STOP_REASON_TOKENS: _ClassVar[StopReason]
    STOP_REASON_AGENT_ERROR: _ClassVar[StopReason]
    STOP_REASON_WORKER_SHUTDOWN: _ClassVar[StopReason]
    STOP_REASON_WORKER_RESTARTED: _ClassVar[StopReason]
    STOP_REASON_CREDENTIAL_REVOKED: _ClassVar[StopReason]
    STOP_REASON_UNKNOWN_EXECUTION: _ClassVar[StopReason]

class Termination(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
    __slots__ = ()
    TERMINATION_UNSPECIFIED: _ClassVar[Termination]
    TERMINATION_VERIFIED: _ClassVar[Termination]
    TERMINATION_UNVERIFIED: _ClassVar[Termination]
POLICY_UNSPECIFIED: Policy
POLICY_READ_ONLY: Policy
POLICY_ASK: Policy
POLICY_TRUSTED: Policy
ISOLATION_UNSPECIFIED: Isolation
ISOLATION_HOST: Isolation
ISOLATION_CONTAINER: Isolation
ISOLATION_RUN_USER: Isolation
DECISION_UNSPECIFIED: Decision
DECISION_ALLOW_ONCE: Decision
DECISION_DENY: Decision
TOOL_CALL_STATUS_UNSPECIFIED: ToolCallStatus
TOOL_CALL_STATUS_PENDING: ToolCallStatus
TOOL_CALL_STATUS_IN_PROGRESS: ToolCallStatus
TOOL_CALL_STATUS_COMPLETED: ToolCallStatus
TOOL_CALL_STATUS_FAILED: ToolCallStatus
APPROVAL_OUTCOME_UNSPECIFIED: ApprovalOutcome
APPROVAL_OUTCOME_ALLOWED: ApprovalOutcome
APPROVAL_OUTCOME_DENIED: ApprovalOutcome
APPROVAL_OUTCOME_EXPIRED: ApprovalOutcome
APPROVAL_OUTCOME_CANCELLED: ApprovalOutcome
APPROVAL_OUTCOME_TOO_LATE: ApprovalOutcome
OUTCOME_UNSPECIFIED: Outcome
OUTCOME_SUCCEEDED: Outcome
OUTCOME_FAILED: Outcome
OUTCOME_CANCELLED: Outcome
OUTCOME_LIMIT_REACHED: Outcome
STOP_REASON_UNSPECIFIED: StopReason
STOP_REASON_END_TURN: StopReason
STOP_REASON_CANCEL_REQUESTED: StopReason
STOP_REASON_WALL_CLOCK: StopReason
STOP_REASON_TOKENS: StopReason
STOP_REASON_AGENT_ERROR: StopReason
STOP_REASON_WORKER_SHUTDOWN: StopReason
STOP_REASON_WORKER_RESTARTED: StopReason
STOP_REASON_CREDENTIAL_REVOKED: StopReason
STOP_REASON_UNKNOWN_EXECUTION: StopReason
TERMINATION_UNSPECIFIED: Termination
TERMINATION_VERIFIED: Termination
TERMINATION_UNVERIFIED: Termination

class ExecutionDispatch(_message.Message):
    __slots__ = ()
    EXECUTION_ID_FIELD_NUMBER: _ClassVar[int]
    RUN_ID_FIELD_NUMBER: _ClassVar[int]
    ATTEMPT_FIELD_NUMBER: _ClassVar[int]
    AGENT_TYPE_FIELD_NUMBER: _ClassVar[int]
    WORKSPACE_FIELD_NUMBER: _ClassVar[int]
    TASK_FIELD_NUMBER: _ClassVar[int]
    LIMITS_FIELD_NUMBER: _ClassVar[int]
    POLICY_FIELD_NUMBER: _ClassVar[int]
    ISOLATION_FIELD_NUMBER: _ClassVar[int]
    execution_id: str
    run_id: str
    attempt: int
    agent_type: str
    workspace: Workspace
    task: str
    limits: Limits
    policy: Policy
    isolation: Isolation
    def __init__(self, execution_id: _Optional[str] = ..., run_id: _Optional[str] = ..., attempt: _Optional[int] = ..., agent_type: _Optional[str] = ..., workspace: _Optional[_Union[Workspace, _Mapping]] = ..., task: _Optional[str] = ..., limits: _Optional[_Union[Limits, _Mapping]] = ..., policy: _Optional[_Union[Policy, str]] = ..., isolation: _Optional[_Union[Isolation, str]] = ...) -> None: ...

class Workspace(_message.Message):
    __slots__ = ()
    REPO_PATH_FIELD_NUMBER: _ClassVar[int]
    BASE_REF_FIELD_NUMBER: _ClassVar[int]
    repo_path: str
    base_ref: str
    def __init__(self, repo_path: _Optional[str] = ..., base_ref: _Optional[str] = ...) -> None: ...

class Limits(_message.Message):
    __slots__ = ()
    WALL_CLOCK_MS_FIELD_NUMBER: _ClassVar[int]
    TOKEN_LIMIT_FIELD_NUMBER: _ClassVar[int]
    wall_clock_ms: int
    token_limit: int
    def __init__(self, wall_clock_ms: _Optional[int] = ..., token_limit: _Optional[int] = ...) -> None: ...

class ExecutionEventsAck(_message.Message):
    __slots__ = ()
    EXECUTION_ID_FIELD_NUMBER: _ClassVar[int]
    LAST_CONTIGUOUS_SEQ_FIELD_NUMBER: _ClassVar[int]
    END_RECORDED_FIELD_NUMBER: _ClassVar[int]
    execution_id: str
    last_contiguous_seq: int
    end_recorded: bool
    def __init__(self, execution_id: _Optional[str] = ..., last_contiguous_seq: _Optional[int] = ..., end_recorded: _Optional[bool] = ...) -> None: ...

class ApprovalDecision(_message.Message):
    __slots__ = ()
    APPROVAL_ID_FIELD_NUMBER: _ClassVar[int]
    EXECUTION_ID_FIELD_NUMBER: _ClassVar[int]
    DECISION_FIELD_NUMBER: _ClassVar[int]
    DECIDED_BY_FIELD_NUMBER: _ClassVar[int]
    approval_id: str
    execution_id: str
    decision: Decision
    decided_by: str
    def __init__(self, approval_id: _Optional[str] = ..., execution_id: _Optional[str] = ..., decision: _Optional[_Union[Decision, str]] = ..., decided_by: _Optional[str] = ...) -> None: ...

class ExecutionCancel(_message.Message):
    __slots__ = ()
    EXECUTION_ID_FIELD_NUMBER: _ClassVar[int]
    execution_id: str
    def __init__(self, execution_id: _Optional[str] = ...) -> None: ...

class HeldExecutionsReply(_message.Message):
    __slots__ = ()
    class Action(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
        __slots__ = ()
        ACTION_UNSPECIFIED: _ClassVar[HeldExecutionsReply.Action]
        ACTION_CONTINUE: _ClassVar[HeldExecutionsReply.Action]
        ACTION_CANCEL: _ClassVar[HeldExecutionsReply.Action]
        ACTION_UNKNOWN: _ClassVar[HeldExecutionsReply.Action]
    ACTION_UNSPECIFIED: HeldExecutionsReply.Action
    ACTION_CONTINUE: HeldExecutionsReply.Action
    ACTION_CANCEL: HeldExecutionsReply.Action
    ACTION_UNKNOWN: HeldExecutionsReply.Action
    class Answer(_message.Message):
        __slots__ = ()
        EXECUTION_ID_FIELD_NUMBER: _ClassVar[int]
        ACTION_FIELD_NUMBER: _ClassVar[int]
        LAST_CONTIGUOUS_SEQ_FIELD_NUMBER: _ClassVar[int]
        execution_id: str
        action: HeldExecutionsReply.Action
        last_contiguous_seq: int
        def __init__(self, execution_id: _Optional[str] = ..., action: _Optional[_Union[HeldExecutionsReply.Action, str]] = ..., last_contiguous_seq: _Optional[int] = ...) -> None: ...
    ANSWERS_FIELD_NUMBER: _ClassVar[int]
    answers: _containers.RepeatedCompositeFieldContainer[HeldExecutionsReply.Answer]
    def __init__(self, answers: _Optional[_Iterable[_Union[HeldExecutionsReply.Answer, _Mapping]]] = ...) -> None: ...

class ExecutionAccepted(_message.Message):
    __slots__ = ()
    class State(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
        __slots__ = ()
        STATE_UNSPECIFIED: _ClassVar[ExecutionAccepted.State]
        STATE_ACCEPTED: _ClassVar[ExecutionAccepted.State]
        STATE_RUNNING: _ClassVar[ExecutionAccepted.State]
        STATE_ENDED: _ClassVar[ExecutionAccepted.State]
    STATE_UNSPECIFIED: ExecutionAccepted.State
    STATE_ACCEPTED: ExecutionAccepted.State
    STATE_RUNNING: ExecutionAccepted.State
    STATE_ENDED: ExecutionAccepted.State
    EXECUTION_ID_FIELD_NUMBER: _ClassVar[int]
    STATE_FIELD_NUMBER: _ClassVar[int]
    ENDED_FIELD_NUMBER: _ClassVar[int]
    INSTANCE_ID_FIELD_NUMBER: _ClassVar[int]
    execution_id: str
    state: ExecutionAccepted.State
    ended: ExecutionEnded
    instance_id: str
    def __init__(self, execution_id: _Optional[str] = ..., state: _Optional[_Union[ExecutionAccepted.State, str]] = ..., ended: _Optional[_Union[ExecutionEnded, _Mapping]] = ..., instance_id: _Optional[str] = ...) -> None: ...

class ExecutionRefused(_message.Message):
    __slots__ = ()
    class Reason(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
        __slots__ = ()
        REASON_UNSPECIFIED: _ClassVar[ExecutionRefused.Reason]
        REASON_INVALID: _ClassVar[ExecutionRefused.Reason]
        REASON_UNKNOWN_AGENT: _ClassVar[ExecutionRefused.Reason]
        REASON_NO_SUCH_REPO: _ClassVar[ExecutionRefused.Reason]
        REASON_ISOLATION_UNAVAILABLE: _ClassVar[ExecutionRefused.Reason]
        REASON_LINGERING_UNAVAILABLE: _ClassVar[ExecutionRefused.Reason]
        REASON_AGENT_SETTINGS: _ClassVar[ExecutionRefused.Reason]
        REASON_SIGN_IN_UNAVAILABLE: _ClassVar[ExecutionRefused.Reason]
    REASON_UNSPECIFIED: ExecutionRefused.Reason
    REASON_INVALID: ExecutionRefused.Reason
    REASON_UNKNOWN_AGENT: ExecutionRefused.Reason
    REASON_NO_SUCH_REPO: ExecutionRefused.Reason
    REASON_ISOLATION_UNAVAILABLE: ExecutionRefused.Reason
    REASON_LINGERING_UNAVAILABLE: ExecutionRefused.Reason
    REASON_AGENT_SETTINGS: ExecutionRefused.Reason
    REASON_SIGN_IN_UNAVAILABLE: ExecutionRefused.Reason
    EXECUTION_ID_FIELD_NUMBER: _ClassVar[int]
    REASON_FIELD_NUMBER: _ClassVar[int]
    DETAIL_FIELD_NUMBER: _ClassVar[int]
    execution_id: str
    reason: ExecutionRefused.Reason
    detail: str
    def __init__(self, execution_id: _Optional[str] = ..., reason: _Optional[_Union[ExecutionRefused.Reason, str]] = ..., detail: _Optional[str] = ...) -> None: ...

class ExecutionEvent(_message.Message):
    __slots__ = ()
    EXECUTION_ID_FIELD_NUMBER: _ClassVar[int]
    SEQ_FIELD_NUMBER: _ClassVar[int]
    TIME_UNIX_MS_FIELD_NUMBER: _ClassVar[int]
    STARTED_FIELD_NUMBER: _ClassVar[int]
    TOOL_CALL_FIELD_NUMBER: _ClassVar[int]
    MESSAGE_SUMMARY_FIELD_NUMBER: _ClassVar[int]
    USAGE_FIELD_NUMBER: _ClassVar[int]
    APPROVAL_ASKED_FIELD_NUMBER: _ClassVar[int]
    APPROVAL_ANSWERED_FIELD_NUMBER: _ClassVar[int]
    LIMIT_REACHED_FIELD_NUMBER: _ClassVar[int]
    GAP_FIELD_NUMBER: _ClassVar[int]
    execution_id: str
    seq: int
    time_unix_ms: int
    started: Started
    tool_call: ToolCall
    message_summary: MessageSummary
    usage: Usage
    approval_asked: ApprovalAsked
    approval_answered: ApprovalAnswered
    limit_reached: LimitReached
    gap: Gap
    def __init__(self, execution_id: _Optional[str] = ..., seq: _Optional[int] = ..., time_unix_ms: _Optional[int] = ..., started: _Optional[_Union[Started, _Mapping]] = ..., tool_call: _Optional[_Union[ToolCall, _Mapping]] = ..., message_summary: _Optional[_Union[MessageSummary, _Mapping]] = ..., usage: _Optional[_Union[Usage, _Mapping]] = ..., approval_asked: _Optional[_Union[ApprovalAsked, _Mapping]] = ..., approval_answered: _Optional[_Union[ApprovalAnswered, _Mapping]] = ..., limit_reached: _Optional[_Union[LimitReached, _Mapping]] = ..., gap: _Optional[_Union[Gap, _Mapping]] = ...) -> None: ...

class Started(_message.Message):
    __slots__ = ()
    WORKTREE_PATH_FIELD_NUMBER: _ClassVar[int]
    BRANCH_FIELD_NUMBER: _ClassVar[int]
    BASE_COMMIT_FIELD_NUMBER: _ClassVar[int]
    ISOLATION_FIELD_NUMBER: _ClassVar[int]
    worktree_path: str
    branch: str
    base_commit: str
    isolation: Isolation
    def __init__(self, worktree_path: _Optional[str] = ..., branch: _Optional[str] = ..., base_commit: _Optional[str] = ..., isolation: _Optional[_Union[Isolation, str]] = ...) -> None: ...

class ToolCall(_message.Message):
    __slots__ = ()
    TOOL_CALL_ID_FIELD_NUMBER: _ClassVar[int]
    TITLE_FIELD_NUMBER: _ClassVar[int]
    KIND_FIELD_NUMBER: _ClassVar[int]
    STATUS_FIELD_NUMBER: _ClassVar[int]
    PATHS_FIELD_NUMBER: _ClassVar[int]
    tool_call_id: str
    title: str
    kind: str
    status: ToolCallStatus
    paths: _containers.RepeatedScalarFieldContainer[str]
    def __init__(self, tool_call_id: _Optional[str] = ..., title: _Optional[str] = ..., kind: _Optional[str] = ..., status: _Optional[_Union[ToolCallStatus, str]] = ..., paths: _Optional[_Iterable[str]] = ...) -> None: ...

class MessageSummary(_message.Message):
    __slots__ = ()
    TEXT_FIELD_NUMBER: _ClassVar[int]
    FINAL_FIELD_NUMBER: _ClassVar[int]
    text: str
    final: bool
    def __init__(self, text: _Optional[str] = ..., final: _Optional[bool] = ...) -> None: ...

class Usage(_message.Message):
    __slots__ = ()
    INPUT_TOKENS_FIELD_NUMBER: _ClassVar[int]
    OUTPUT_TOKENS_FIELD_NUMBER: _ClassVar[int]
    TOTAL_TOKENS_FIELD_NUMBER: _ClassVar[int]
    COST_MICROS_FIELD_NUMBER: _ClassVar[int]
    CURRENCY_FIELD_NUMBER: _ClassVar[int]
    input_tokens: int
    output_tokens: int
    total_tokens: int
    cost_micros: int
    currency: str
    def __init__(self, input_tokens: _Optional[int] = ..., output_tokens: _Optional[int] = ..., total_tokens: _Optional[int] = ..., cost_micros: _Optional[int] = ..., currency: _Optional[str] = ...) -> None: ...

class ApprovalAsked(_message.Message):
    __slots__ = ()
    APPROVAL_ID_FIELD_NUMBER: _ClassVar[int]
    EXECUTION_ID_FIELD_NUMBER: _ClassVar[int]
    TOOL_CALL_FIELD_NUMBER: _ClassVar[int]
    OPTIONS_FIELD_NUMBER: _ClassVar[int]
    ASKED_UNIX_MS_FIELD_NUMBER: _ClassVar[int]
    EXPIRES_AFTER_MS_FIELD_NUMBER: _ClassVar[int]
    approval_id: str
    execution_id: str
    tool_call: ToolCall
    options: _containers.RepeatedScalarFieldContainer[Decision]
    asked_unix_ms: int
    expires_after_ms: int
    def __init__(self, approval_id: _Optional[str] = ..., execution_id: _Optional[str] = ..., tool_call: _Optional[_Union[ToolCall, _Mapping]] = ..., options: _Optional[_Iterable[_Union[Decision, str]]] = ..., asked_unix_ms: _Optional[int] = ..., expires_after_ms: _Optional[int] = ...) -> None: ...

class ApprovalAnswered(_message.Message):
    __slots__ = ()
    APPROVAL_ID_FIELD_NUMBER: _ClassVar[int]
    OUTCOME_FIELD_NUMBER: _ClassVar[int]
    DECIDED_BY_FIELD_NUMBER: _ClassVar[int]
    approval_id: str
    outcome: ApprovalOutcome
    decided_by: str
    def __init__(self, approval_id: _Optional[str] = ..., outcome: _Optional[_Union[ApprovalOutcome, str]] = ..., decided_by: _Optional[str] = ...) -> None: ...

class LimitReached(_message.Message):
    __slots__ = ()
    REASON_FIELD_NUMBER: _ClassVar[int]
    reason: StopReason
    def __init__(self, reason: _Optional[_Union[StopReason, str]] = ...) -> None: ...

class Gap(_message.Message):
    __slots__ = ()
    COVERS_FROM_FIELD_NUMBER: _ClassVar[int]
    COVERS_TO_FIELD_NUMBER: _ClassVar[int]
    covers_from: int
    covers_to: int
    def __init__(self, covers_from: _Optional[int] = ..., covers_to: _Optional[int] = ...) -> None: ...

class ExecutionEnded(_message.Message):
    __slots__ = ()
    EXECUTION_ID_FIELD_NUMBER: _ClassVar[int]
    OUTCOME_FIELD_NUMBER: _ClassVar[int]
    STOP_REASON_FIELD_NUMBER: _ClassVar[int]
    TERMINATION_FIELD_NUMBER: _ClassVar[int]
    LEFTOVER_PIDS_FIELD_NUMBER: _ClassVar[int]
    USAGE_FIELD_NUMBER: _ClassVar[int]
    DIFF_FIELD_NUMBER: _ClassVar[int]
    ENDED_UNIX_MS_FIELD_NUMBER: _ClassVar[int]
    LAST_SEQ_FIELD_NUMBER: _ClassVar[int]
    DETAIL_FIELD_NUMBER: _ClassVar[int]
    RECOVERY_FIELD_NUMBER: _ClassVar[int]
    execution_id: str
    outcome: Outcome
    stop_reason: StopReason
    termination: Termination
    leftover_pids: _containers.RepeatedScalarFieldContainer[int]
    usage: Usage
    diff: DiffSummary
    ended_unix_ms: int
    last_seq: int
    detail: str
    recovery: bool
    def __init__(self, execution_id: _Optional[str] = ..., outcome: _Optional[_Union[Outcome, str]] = ..., stop_reason: _Optional[_Union[StopReason, str]] = ..., termination: _Optional[_Union[Termination, str]] = ..., leftover_pids: _Optional[_Iterable[int]] = ..., usage: _Optional[_Union[Usage, _Mapping]] = ..., diff: _Optional[_Union[DiffSummary, _Mapping]] = ..., ended_unix_ms: _Optional[int] = ..., last_seq: _Optional[int] = ..., detail: _Optional[str] = ..., recovery: _Optional[bool] = ...) -> None: ...

class DiffSummary(_message.Message):
    __slots__ = ()
    BASE_COMMIT_FIELD_NUMBER: _ClassVar[int]
    HEAD_COMMIT_FIELD_NUMBER: _ClassVar[int]
    BRANCH_FIELD_NUMBER: _ClassVar[int]
    FILES_CHANGED_FIELD_NUMBER: _ClassVar[int]
    LINES_ADDED_FIELD_NUMBER: _ClassVar[int]
    LINES_DELETED_FIELD_NUMBER: _ClassVar[int]
    BYTES_FIELD_NUMBER: _ClassVar[int]
    SHA256_FIELD_NUMBER: _ClassVar[int]
    OMITTED_FIELD_NUMBER: _ClassVar[int]
    OMITTED_INCOMPLETE_FIELD_NUMBER: _ClassVar[int]
    base_commit: str
    head_commit: str
    branch: str
    files_changed: int
    lines_added: int
    lines_deleted: int
    bytes: int
    sha256: str
    omitted: _containers.RepeatedCompositeFieldContainer[OmittedFile]
    omitted_incomplete: bool
    def __init__(self, base_commit: _Optional[str] = ..., head_commit: _Optional[str] = ..., branch: _Optional[str] = ..., files_changed: _Optional[int] = ..., lines_added: _Optional[int] = ..., lines_deleted: _Optional[int] = ..., bytes: _Optional[int] = ..., sha256: _Optional[str] = ..., omitted: _Optional[_Iterable[_Union[OmittedFile, _Mapping]]] = ..., omitted_incomplete: _Optional[bool] = ...) -> None: ...

class OmittedFile(_message.Message):
    __slots__ = ()
    PATH_FIELD_NUMBER: _ClassVar[int]
    BYTES_FIELD_NUMBER: _ClassVar[int]
    ADDED_FIELD_NUMBER: _ClassVar[int]
    MODIFIED_FIELD_NUMBER: _ClassVar[int]
    path: str
    bytes: int
    added: bool
    modified: bool
    def __init__(self, path: _Optional[str] = ..., bytes: _Optional[int] = ..., added: _Optional[bool] = ..., modified: _Optional[bool] = ...) -> None: ...

class HeldExecutions(_message.Message):
    __slots__ = ()
    class Held(_message.Message):
        __slots__ = ()
        EXECUTION_ID_FIELD_NUMBER: _ClassVar[int]
        LAST_SEQ_FIELD_NUMBER: _ClassVar[int]
        STATE_FIELD_NUMBER: _ClassVar[int]
        execution_id: str
        last_seq: int
        state: ExecutionAccepted.State
        def __init__(self, execution_id: _Optional[str] = ..., last_seq: _Optional[int] = ..., state: _Optional[_Union[ExecutionAccepted.State, str]] = ...) -> None: ...
    EXECUTIONS_FIELD_NUMBER: _ClassVar[int]
    executions: _containers.RepeatedCompositeFieldContainer[HeldExecutions.Held]
    def __init__(self, executions: _Optional[_Iterable[_Union[HeldExecutions.Held, _Mapping]]] = ...) -> None: ...
