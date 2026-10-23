from orchestrator.execution.v1 import execution_pb2 as _execution_pb2
from google.protobuf.internal import containers as _containers
from google.protobuf.internal import enum_type_wrapper as _enum_type_wrapper
from google.protobuf import descriptor as _descriptor
from google.protobuf import message as _message
from collections.abc import Iterable as _Iterable, Mapping as _Mapping
from typing import ClassVar as _ClassVar, Optional as _Optional, Union as _Union

DESCRIPTOR: _descriptor.FileDescriptor

class WorkerMessage(_message.Message):
    __slots__ = ()
    HELLO_FIELD_NUMBER: _ClassVar[int]
    HEARTBEAT_FIELD_NUMBER: _ClassVar[int]
    SESSION_OUTPUT_FIELD_NUMBER: _ClassVar[int]
    SESSION_SNAPSHOT_FIELD_NUMBER: _ClassVar[int]
    SESSION_STATUS_FIELD_NUMBER: _ClassVar[int]
    SESSION_ANNOUNCE_FIELD_NUMBER: _ClassVar[int]
    EXECUTION_ACCEPTED_FIELD_NUMBER: _ClassVar[int]
    EXECUTION_REFUSED_FIELD_NUMBER: _ClassVar[int]
    EXECUTION_EVENT_FIELD_NUMBER: _ClassVar[int]
    APPROVAL_ASKED_FIELD_NUMBER: _ClassVar[int]
    EXECUTION_ENDED_FIELD_NUMBER: _ClassVar[int]
    HELD_EXECUTIONS_FIELD_NUMBER: _ClassVar[int]
    SESSION_COMMAND_REFUSED_FIELD_NUMBER: _ClassVar[int]
    PROJECTS_REPORT_FIELD_NUMBER: _ClassVar[int]
    hello: WorkerHello
    heartbeat: WorkerHeartbeat
    session_output: SessionOutput
    session_snapshot: SessionSnapshot
    session_status: SessionStatus
    session_announce: SessionAnnounce
    execution_accepted: _execution_pb2.ExecutionAccepted
    execution_refused: _execution_pb2.ExecutionRefused
    execution_event: _execution_pb2.ExecutionEvent
    approval_asked: _execution_pb2.ApprovalAsked
    execution_ended: _execution_pb2.ExecutionEnded
    held_executions: _execution_pb2.HeldExecutions
    session_command_refused: SessionCommandRefused
    projects_report: ProjectsReport
    def __init__(self, hello: _Optional[_Union[WorkerHello, _Mapping]] = ..., heartbeat: _Optional[_Union[WorkerHeartbeat, _Mapping]] = ..., session_output: _Optional[_Union[SessionOutput, _Mapping]] = ..., session_snapshot: _Optional[_Union[SessionSnapshot, _Mapping]] = ..., session_status: _Optional[_Union[SessionStatus, _Mapping]] = ..., session_announce: _Optional[_Union[SessionAnnounce, _Mapping]] = ..., execution_accepted: _Optional[_Union[_execution_pb2.ExecutionAccepted, _Mapping]] = ..., execution_refused: _Optional[_Union[_execution_pb2.ExecutionRefused, _Mapping]] = ..., execution_event: _Optional[_Union[_execution_pb2.ExecutionEvent, _Mapping]] = ..., approval_asked: _Optional[_Union[_execution_pb2.ApprovalAsked, _Mapping]] = ..., execution_ended: _Optional[_Union[_execution_pb2.ExecutionEnded, _Mapping]] = ..., held_executions: _Optional[_Union[_execution_pb2.HeldExecutions, _Mapping]] = ..., session_command_refused: _Optional[_Union[SessionCommandRefused, _Mapping]] = ..., projects_report: _Optional[_Union[ProjectsReport, _Mapping]] = ...) -> None: ...

class ControlPlaneMessage(_message.Message):
    __slots__ = ()
    WELCOME_FIELD_NUMBER: _ClassVar[int]
    REJECTED_FIELD_NUMBER: _ClassVar[int]
    HEARTBEAT_ACK_FIELD_NUMBER: _ClassVar[int]
    SESSION_ATTACH_FIELD_NUMBER: _ClassVar[int]
    SESSION_INPUT_FIELD_NUMBER: _ClassVar[int]
    SESSION_RESIZE_FIELD_NUMBER: _ClassVar[int]
    SESSION_ASSIGNED_FIELD_NUMBER: _ClassVar[int]
    EXECUTION_DISPATCH_FIELD_NUMBER: _ClassVar[int]
    EXECUTION_EVENTS_ACK_FIELD_NUMBER: _ClassVar[int]
    APPROVAL_DECISION_FIELD_NUMBER: _ClassVar[int]
    EXECUTION_CANCEL_FIELD_NUMBER: _ClassVar[int]
    HELD_EXECUTIONS_REPLY_FIELD_NUMBER: _ClassVar[int]
    SESSION_START_FIELD_NUMBER: _ClassVar[int]
    SESSION_END_FIELD_NUMBER: _ClassVar[int]
    welcome: WorkerWelcome
    rejected: WorkerRejected
    heartbeat_ack: WorkerHeartbeatAck
    session_attach: SessionAttach
    session_input: SessionInput
    session_resize: SessionResize
    session_assigned: SessionAssigned
    execution_dispatch: _execution_pb2.ExecutionDispatch
    execution_events_ack: _execution_pb2.ExecutionEventsAck
    approval_decision: _execution_pb2.ApprovalDecision
    execution_cancel: _execution_pb2.ExecutionCancel
    held_executions_reply: _execution_pb2.HeldExecutionsReply
    session_start: SessionStart
    session_end: SessionEnd
    def __init__(self, welcome: _Optional[_Union[WorkerWelcome, _Mapping]] = ..., rejected: _Optional[_Union[WorkerRejected, _Mapping]] = ..., heartbeat_ack: _Optional[_Union[WorkerHeartbeatAck, _Mapping]] = ..., session_attach: _Optional[_Union[SessionAttach, _Mapping]] = ..., session_input: _Optional[_Union[SessionInput, _Mapping]] = ..., session_resize: _Optional[_Union[SessionResize, _Mapping]] = ..., session_assigned: _Optional[_Union[SessionAssigned, _Mapping]] = ..., execution_dispatch: _Optional[_Union[_execution_pb2.ExecutionDispatch, _Mapping]] = ..., execution_events_ack: _Optional[_Union[_execution_pb2.ExecutionEventsAck, _Mapping]] = ..., approval_decision: _Optional[_Union[_execution_pb2.ApprovalDecision, _Mapping]] = ..., execution_cancel: _Optional[_Union[_execution_pb2.ExecutionCancel, _Mapping]] = ..., held_executions_reply: _Optional[_Union[_execution_pb2.HeldExecutionsReply, _Mapping]] = ..., session_start: _Optional[_Union[SessionStart, _Mapping]] = ..., session_end: _Optional[_Union[SessionEnd, _Mapping]] = ...) -> None: ...

class WorkerHello(_message.Message):
    __slots__ = ()
    WORKER_ID_FIELD_NUMBER: _ClassVar[int]
    WORKER_VERSION_FIELD_NUMBER: _ClassVar[int]
    SUPPORTED_PROTOCOL_VERSIONS_FIELD_NUMBER: _ClassVar[int]
    OS_FIELD_NUMBER: _ClassVar[int]
    ARCHITECTURE_FIELD_NUMBER: _ClassVar[int]
    CAPABILITIES_FIELD_NUMBER: _ClassVar[int]
    DISPLAY_NAME_FIELD_NUMBER: _ClassVar[int]
    INSTANCE_ID_FIELD_NUMBER: _ClassVar[int]
    worker_id: str
    worker_version: str
    supported_protocol_versions: _containers.RepeatedScalarFieldContainer[str]
    os: str
    architecture: str
    capabilities: WorkerCapabilities
    display_name: str
    instance_id: str
    def __init__(self, worker_id: _Optional[str] = ..., worker_version: _Optional[str] = ..., supported_protocol_versions: _Optional[_Iterable[str]] = ..., os: _Optional[str] = ..., architecture: _Optional[str] = ..., capabilities: _Optional[_Union[WorkerCapabilities, _Mapping]] = ..., display_name: _Optional[str] = ..., instance_id: _Optional[str] = ...) -> None: ...

class WorkerCapabilities(_message.Message):
    __slots__ = ()
    AGENTS_FIELD_NUMBER: _ClassVar[int]
    FEATURES_FIELD_NUMBER: _ClassVar[int]
    RESOURCES_FIELD_NUMBER: _ClassVar[int]
    MAX_TERMINAL_SESSIONS_FIELD_NUMBER: _ClassVar[int]
    agents: _containers.RepeatedScalarFieldContainer[str]
    features: _containers.RepeatedScalarFieldContainer[str]
    resources: WorkerResources
    max_terminal_sessions: int
    def __init__(self, agents: _Optional[_Iterable[str]] = ..., features: _Optional[_Iterable[str]] = ..., resources: _Optional[_Union[WorkerResources, _Mapping]] = ..., max_terminal_sessions: _Optional[int] = ...) -> None: ...

class WorkerResources(_message.Message):
    __slots__ = ()
    CPU_COUNT_FIELD_NUMBER: _ClassVar[int]
    MEMORY_BYTES_FIELD_NUMBER: _ClassVar[int]
    cpu_count: int
    memory_bytes: int
    def __init__(self, cpu_count: _Optional[int] = ..., memory_bytes: _Optional[int] = ...) -> None: ...

class WorkerWelcome(_message.Message):
    __slots__ = ()
    WORKER_SESSION_ID_FIELD_NUMBER: _ClassVar[int]
    SERVER_VERSION_FIELD_NUMBER: _ClassVar[int]
    SELECTED_PROTOCOL_VERSION_FIELD_NUMBER: _ClassVar[int]
    HEARTBEAT_INTERVAL_SECONDS_FIELD_NUMBER: _ClassVar[int]
    FEATURES_FIELD_NUMBER: _ClassVar[int]
    WORKER_RELEASE_FIELD_NUMBER: _ClassVar[int]
    worker_session_id: str
    server_version: str
    selected_protocol_version: str
    heartbeat_interval_seconds: int
    features: _containers.RepeatedScalarFieldContainer[str]
    worker_release: str
    def __init__(self, worker_session_id: _Optional[str] = ..., server_version: _Optional[str] = ..., selected_protocol_version: _Optional[str] = ..., heartbeat_interval_seconds: _Optional[int] = ..., features: _Optional[_Iterable[str]] = ..., worker_release: _Optional[str] = ...) -> None: ...

class WorkerRejected(_message.Message):
    __slots__ = ()
    class Reason(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
        __slots__ = ()
        REASON_UNSPECIFIED: _ClassVar[WorkerRejected.Reason]
        REASON_UNSUPPORTED_PROTOCOL_VERSION: _ClassVar[WorkerRejected.Reason]
        REASON_INVALID_HELLO: _ClassVar[WorkerRejected.Reason]
        REASON_UNAUTHORIZED: _ClassVar[WorkerRejected.Reason]
        REASON_ANOTHER_INSTANCE_CONNECTED: _ClassVar[WorkerRejected.Reason]
    REASON_UNSPECIFIED: WorkerRejected.Reason
    REASON_UNSUPPORTED_PROTOCOL_VERSION: WorkerRejected.Reason
    REASON_INVALID_HELLO: WorkerRejected.Reason
    REASON_UNAUTHORIZED: WorkerRejected.Reason
    REASON_ANOTHER_INSTANCE_CONNECTED: WorkerRejected.Reason
    REASON_FIELD_NUMBER: _ClassVar[int]
    DETAIL_FIELD_NUMBER: _ClassVar[int]
    reason: WorkerRejected.Reason
    detail: str
    def __init__(self, reason: _Optional[_Union[WorkerRejected.Reason, str]] = ..., detail: _Optional[str] = ...) -> None: ...

class WorkerHeartbeat(_message.Message):
    __slots__ = ()
    WORKER_SESSION_ID_FIELD_NUMBER: _ClassVar[int]
    SEQUENCE_FIELD_NUMBER: _ClassVar[int]
    worker_session_id: str
    sequence: int
    def __init__(self, worker_session_id: _Optional[str] = ..., sequence: _Optional[int] = ...) -> None: ...

class WorkerHeartbeatAck(_message.Message):
    __slots__ = ()
    SEQUENCE_FIELD_NUMBER: _ClassVar[int]
    sequence: int
    def __init__(self, sequence: _Optional[int] = ...) -> None: ...

class SessionAnnounce(_message.Message):
    __slots__ = ()
    TMUX_NAME_FIELD_NUMBER: _ClassVar[int]
    WORKSPACE_DIR_FIELD_NUMBER: _ClassVar[int]
    AGENT_TYPE_FIELD_NUMBER: _ClassVar[int]
    REPLACES_SESSION_ID_FIELD_NUMBER: _ClassVar[int]
    START_REQUEST_ID_FIELD_NUMBER: _ClassVar[int]
    tmux_name: str
    workspace_dir: str
    agent_type: str
    replaces_session_id: str
    start_request_id: str
    def __init__(self, tmux_name: _Optional[str] = ..., workspace_dir: _Optional[str] = ..., agent_type: _Optional[str] = ..., replaces_session_id: _Optional[str] = ..., start_request_id: _Optional[str] = ...) -> None: ...

class SessionAssigned(_message.Message):
    __slots__ = ()
    class Refusal(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
        __slots__ = ()
        REFUSAL_UNSPECIFIED: _ClassVar[SessionAssigned.Refusal]
        REFUSAL_AGENT_MISMATCH: _ClassVar[SessionAssigned.Refusal]
        REFUSAL_INVALID: _ClassVar[SessionAssigned.Refusal]
    REFUSAL_UNSPECIFIED: SessionAssigned.Refusal
    REFUSAL_AGENT_MISMATCH: SessionAssigned.Refusal
    REFUSAL_INVALID: SessionAssigned.Refusal
    SESSION_ID_FIELD_NUMBER: _ClassVar[int]
    REFUSAL_FIELD_NUMBER: _ClassVar[int]
    DETAIL_FIELD_NUMBER: _ClassVar[int]
    TMUX_NAME_FIELD_NUMBER: _ClassVar[int]
    session_id: str
    refusal: SessionAssigned.Refusal
    detail: str
    tmux_name: str
    def __init__(self, session_id: _Optional[str] = ..., refusal: _Optional[_Union[SessionAssigned.Refusal, str]] = ..., detail: _Optional[str] = ..., tmux_name: _Optional[str] = ...) -> None: ...

class SessionOutput(_message.Message):
    __slots__ = ()
    SESSION_ID_FIELD_NUMBER: _ClassVar[int]
    SEQ_FIELD_NUMBER: _ClassVar[int]
    DATA_FIELD_NUMBER: _ClassVar[int]
    session_id: str
    seq: int
    data: bytes
    def __init__(self, session_id: _Optional[str] = ..., seq: _Optional[int] = ..., data: _Optional[bytes] = ...) -> None: ...

class SessionSnapshot(_message.Message):
    __slots__ = ()
    SESSION_ID_FIELD_NUMBER: _ClassVar[int]
    VIEWER_ID_FIELD_NUMBER: _ClassVar[int]
    SEQ_FIELD_NUMBER: _ClassVar[int]
    DATA_FIELD_NUMBER: _ClassVar[int]
    FINAL_FIELD_NUMBER: _ClassVar[int]
    session_id: str
    viewer_id: str
    seq: int
    data: bytes
    final: bool
    def __init__(self, session_id: _Optional[str] = ..., viewer_id: _Optional[str] = ..., seq: _Optional[int] = ..., data: _Optional[bytes] = ..., final: _Optional[bool] = ...) -> None: ...

class SessionStatus(_message.Message):
    __slots__ = ()
    class State(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
        __slots__ = ()
        STATE_UNSPECIFIED: _ClassVar[SessionStatus.State]
        STATE_STARTING: _ClassVar[SessionStatus.State]
        STATE_RUNNING: _ClassVar[SessionStatus.State]
        STATE_EXITED: _ClassVar[SessionStatus.State]
    STATE_UNSPECIFIED: SessionStatus.State
    STATE_STARTING: SessionStatus.State
    STATE_RUNNING: SessionStatus.State
    STATE_EXITED: SessionStatus.State
    SESSION_ID_FIELD_NUMBER: _ClassVar[int]
    STATE_FIELD_NUMBER: _ClassVar[int]
    LAST_OUTPUT_UNIX_MS_FIELD_NUMBER: _ClassVar[int]
    session_id: str
    state: SessionStatus.State
    last_output_unix_ms: int
    def __init__(self, session_id: _Optional[str] = ..., state: _Optional[_Union[SessionStatus.State, str]] = ..., last_output_unix_ms: _Optional[int] = ...) -> None: ...

class SessionAttach(_message.Message):
    __slots__ = ()
    SESSION_ID_FIELD_NUMBER: _ClassVar[int]
    VIEWER_ID_FIELD_NUMBER: _ClassVar[int]
    COLS_FIELD_NUMBER: _ClassVar[int]
    ROWS_FIELD_NUMBER: _ClassVar[int]
    session_id: str
    viewer_id: str
    cols: int
    rows: int
    def __init__(self, session_id: _Optional[str] = ..., viewer_id: _Optional[str] = ..., cols: _Optional[int] = ..., rows: _Optional[int] = ...) -> None: ...

class SessionInput(_message.Message):
    __slots__ = ()
    SESSION_ID_FIELD_NUMBER: _ClassVar[int]
    DATA_FIELD_NUMBER: _ClassVar[int]
    session_id: str
    data: bytes
    def __init__(self, session_id: _Optional[str] = ..., data: _Optional[bytes] = ...) -> None: ...

class SessionResize(_message.Message):
    __slots__ = ()
    SESSION_ID_FIELD_NUMBER: _ClassVar[int]
    COLS_FIELD_NUMBER: _ClassVar[int]
    ROWS_FIELD_NUMBER: _ClassVar[int]
    session_id: str
    cols: int
    rows: int
    def __init__(self, session_id: _Optional[str] = ..., cols: _Optional[int] = ..., rows: _Optional[int] = ...) -> None: ...

class SessionStart(_message.Message):
    __slots__ = ()
    REQUEST_ID_FIELD_NUMBER: _ClassVar[int]
    AGENT_TYPE_FIELD_NUMBER: _ClassVar[int]
    TMUX_NAME_FIELD_NUMBER: _ClassVar[int]
    REPLACES_SESSION_ID_FIELD_NUMBER: _ClassVar[int]
    DIRECTORY_FIELD_NUMBER: _ClassVar[int]
    request_id: str
    agent_type: str
    tmux_name: str
    replaces_session_id: str
    directory: str
    def __init__(self, request_id: _Optional[str] = ..., agent_type: _Optional[str] = ..., tmux_name: _Optional[str] = ..., replaces_session_id: _Optional[str] = ..., directory: _Optional[str] = ...) -> None: ...

class SessionEnd(_message.Message):
    __slots__ = ()
    REQUEST_ID_FIELD_NUMBER: _ClassVar[int]
    SESSION_ID_FIELD_NUMBER: _ClassVar[int]
    request_id: str
    session_id: str
    def __init__(self, request_id: _Optional[str] = ..., session_id: _Optional[str] = ...) -> None: ...

class SessionCommandRefused(_message.Message):
    __slots__ = ()
    class Reason(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
        __slots__ = ()
        REASON_UNSPECIFIED: _ClassVar[SessionCommandRefused.Reason]
        REASON_UNKNOWN_AGENT: _ClassVar[SessionCommandRefused.Reason]
        REASON_NOT_INSTALLED: _ClassVar[SessionCommandRefused.Reason]
        REASON_STALE: _ClassVar[SessionCommandRefused.Reason]
        REASON_BUSY: _ClassVar[SessionCommandRefused.Reason]
        REASON_LIMIT: _ClassVar[SessionCommandRefused.Reason]
        REASON_BAD_DIRECTORY: _ClassVar[SessionCommandRefused.Reason]
        REASON_FOLDER_IN_USE: _ClassVar[SessionCommandRefused.Reason]
        REASON_FAILED: _ClassVar[SessionCommandRefused.Reason]
    REASON_UNSPECIFIED: SessionCommandRefused.Reason
    REASON_UNKNOWN_AGENT: SessionCommandRefused.Reason
    REASON_NOT_INSTALLED: SessionCommandRefused.Reason
    REASON_STALE: SessionCommandRefused.Reason
    REASON_BUSY: SessionCommandRefused.Reason
    REASON_LIMIT: SessionCommandRefused.Reason
    REASON_BAD_DIRECTORY: SessionCommandRefused.Reason
    REASON_FOLDER_IN_USE: SessionCommandRefused.Reason
    REASON_FAILED: SessionCommandRefused.Reason
    REQUEST_ID_FIELD_NUMBER: _ClassVar[int]
    REASON_FIELD_NUMBER: _ClassVar[int]
    DETAIL_FIELD_NUMBER: _ClassVar[int]
    request_id: str
    reason: SessionCommandRefused.Reason
    detail: str
    def __init__(self, request_id: _Optional[str] = ..., reason: _Optional[_Union[SessionCommandRefused.Reason, str]] = ..., detail: _Optional[str] = ...) -> None: ...

class ProjectsReport(_message.Message):
    __slots__ = ()
    class Project(_message.Message):
        __slots__ = ()
        PATH_FIELD_NUMBER: _ClassVar[int]
        GIT_FIELD_NUMBER: _ClassVar[int]
        path: str
        git: bool
        def __init__(self, path: _Optional[str] = ..., git: _Optional[bool] = ...) -> None: ...
    ROOT_FIELD_NUMBER: _ClassVar[int]
    PROJECTS_FIELD_NUMBER: _ClassVar[int]
    TRUNCATED_FIELD_NUMBER: _ClassVar[int]
    root: str
    projects: _containers.RepeatedCompositeFieldContainer[ProjectsReport.Project]
    truncated: bool
    def __init__(self, root: _Optional[str] = ..., projects: _Optional[_Iterable[_Union[ProjectsReport.Project, _Mapping]]] = ..., truncated: _Optional[bool] = ...) -> None: ...
