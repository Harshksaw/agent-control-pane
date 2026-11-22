from orchestrator.execution.v1 import execution_pb2 as _execution_pb2
from google.protobuf.internal import containers as _containers
from google.protobuf.internal import enum_type_wrapper as _enum_type_wrapper
from google.protobuf import descriptor as _descriptor
from google.protobuf import message as _message
from collections.abc import Iterable as _Iterable, Mapping as _Mapping
from typing import ClassVar as _ClassVar, Optional as _Optional, Union as _Union

DESCRIPTOR: _descriptor.FileDescriptor

class SessionRole(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
    __slots__ = ()
    SESSION_ROLE_UNSPECIFIED: _ClassVar[SessionRole]
    SESSION_ROLE_HOME: _ClassVar[SessionRole]
SESSION_ROLE_UNSPECIFIED: SessionRole
SESSION_ROLE_HOME: SessionRole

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
    FILES_REPLY_FIELD_NUMBER: _ClassVar[int]
    UPDATE_STATUS_FIELD_NUMBER: _ClassVar[int]
    USAGE_REPORT_FIELD_NUMBER: _ClassVar[int]
    WORKER_RESTART_REPLY_FIELD_NUMBER: _ClassVar[int]
    HOME_COMMAND_FIELD_NUMBER: _ClassVar[int]
    DIFF_REPLY_FIELD_NUMBER: _ClassVar[int]
    CONTEXT_REPLY_FIELD_NUMBER: _ClassVar[int]
    USAGE_READER_STATUS_FIELD_NUMBER: _ClassVar[int]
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
    files_reply: FilesReply
    update_status: UpdateStatus
    usage_report: UsageReport
    worker_restart_reply: WorkerRestartReply
    home_command: HomeCommand
    diff_reply: DiffReply
    context_reply: ContextReply
    usage_reader_status: UsageReaderStatus
    def __init__(self, hello: _Optional[_Union[WorkerHello, _Mapping]] = ..., heartbeat: _Optional[_Union[WorkerHeartbeat, _Mapping]] = ..., session_output: _Optional[_Union[SessionOutput, _Mapping]] = ..., session_snapshot: _Optional[_Union[SessionSnapshot, _Mapping]] = ..., session_status: _Optional[_Union[SessionStatus, _Mapping]] = ..., session_announce: _Optional[_Union[SessionAnnounce, _Mapping]] = ..., execution_accepted: _Optional[_Union[_execution_pb2.ExecutionAccepted, _Mapping]] = ..., execution_refused: _Optional[_Union[_execution_pb2.ExecutionRefused, _Mapping]] = ..., execution_event: _Optional[_Union[_execution_pb2.ExecutionEvent, _Mapping]] = ..., approval_asked: _Optional[_Union[_execution_pb2.ApprovalAsked, _Mapping]] = ..., execution_ended: _Optional[_Union[_execution_pb2.ExecutionEnded, _Mapping]] = ..., held_executions: _Optional[_Union[_execution_pb2.HeldExecutions, _Mapping]] = ..., session_command_refused: _Optional[_Union[SessionCommandRefused, _Mapping]] = ..., projects_report: _Optional[_Union[ProjectsReport, _Mapping]] = ..., files_reply: _Optional[_Union[FilesReply, _Mapping]] = ..., update_status: _Optional[_Union[UpdateStatus, _Mapping]] = ..., usage_report: _Optional[_Union[UsageReport, _Mapping]] = ..., worker_restart_reply: _Optional[_Union[WorkerRestartReply, _Mapping]] = ..., home_command: _Optional[_Union[HomeCommand, _Mapping]] = ..., diff_reply: _Optional[_Union[DiffReply, _Mapping]] = ..., context_reply: _Optional[_Union[ContextReply, _Mapping]] = ..., usage_reader_status: _Optional[_Union[UsageReaderStatus, _Mapping]] = ...) -> None: ...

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
    FILES_REQUEST_FIELD_NUMBER: _ClassVar[int]
    UPDATE_COMMAND_FIELD_NUMBER: _ClassVar[int]
    WORKER_RESTART_FIELD_NUMBER: _ClassVar[int]
    HOME_COMMAND_RESULT_FIELD_NUMBER: _ClassVar[int]
    DIFF_REQUEST_FIELD_NUMBER: _ClassVar[int]
    CONTEXT_REQUEST_FIELD_NUMBER: _ClassVar[int]
    USAGE_READER_INSTALL_FIELD_NUMBER: _ClassVar[int]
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
    files_request: FilesRequest
    update_command: UpdateCommand
    worker_restart: WorkerRestart
    home_command_result: HomeCommandResult
    diff_request: DiffRequest
    context_request: ContextRequest
    usage_reader_install: UsageReaderInstall
    def __init__(self, welcome: _Optional[_Union[WorkerWelcome, _Mapping]] = ..., rejected: _Optional[_Union[WorkerRejected, _Mapping]] = ..., heartbeat_ack: _Optional[_Union[WorkerHeartbeatAck, _Mapping]] = ..., session_attach: _Optional[_Union[SessionAttach, _Mapping]] = ..., session_input: _Optional[_Union[SessionInput, _Mapping]] = ..., session_resize: _Optional[_Union[SessionResize, _Mapping]] = ..., session_assigned: _Optional[_Union[SessionAssigned, _Mapping]] = ..., execution_dispatch: _Optional[_Union[_execution_pb2.ExecutionDispatch, _Mapping]] = ..., execution_events_ack: _Optional[_Union[_execution_pb2.ExecutionEventsAck, _Mapping]] = ..., approval_decision: _Optional[_Union[_execution_pb2.ApprovalDecision, _Mapping]] = ..., execution_cancel: _Optional[_Union[_execution_pb2.ExecutionCancel, _Mapping]] = ..., held_executions_reply: _Optional[_Union[_execution_pb2.HeldExecutionsReply, _Mapping]] = ..., session_start: _Optional[_Union[SessionStart, _Mapping]] = ..., session_end: _Optional[_Union[SessionEnd, _Mapping]] = ..., files_request: _Optional[_Union[FilesRequest, _Mapping]] = ..., update_command: _Optional[_Union[UpdateCommand, _Mapping]] = ..., worker_restart: _Optional[_Union[WorkerRestart, _Mapping]] = ..., home_command_result: _Optional[_Union[HomeCommandResult, _Mapping]] = ..., diff_request: _Optional[_Union[DiffRequest, _Mapping]] = ..., context_request: _Optional[_Union[ContextRequest, _Mapping]] = ..., usage_reader_install: _Optional[_Union[UsageReaderInstall, _Mapping]] = ...) -> None: ...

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
    ROLE_FIELD_NUMBER: _ClassVar[int]
    tmux_name: str
    workspace_dir: str
    agent_type: str
    replaces_session_id: str
    start_request_id: str
    role: SessionRole
    def __init__(self, tmux_name: _Optional[str] = ..., workspace_dir: _Optional[str] = ..., agent_type: _Optional[str] = ..., replaces_session_id: _Optional[str] = ..., start_request_id: _Optional[str] = ..., role: _Optional[_Union[SessionRole, str]] = ...) -> None: ...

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
    ROLE_FIELD_NUMBER: _ClassVar[int]
    request_id: str
    agent_type: str
    tmux_name: str
    replaces_session_id: str
    directory: str
    role: SessionRole
    def __init__(self, request_id: _Optional[str] = ..., agent_type: _Optional[str] = ..., tmux_name: _Optional[str] = ..., replaces_session_id: _Optional[str] = ..., directory: _Optional[str] = ..., role: _Optional[_Union[SessionRole, str]] = ...) -> None: ...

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

class FilesRequest(_message.Message):
    __slots__ = ()
    REQUEST_ID_FIELD_NUMBER: _ClassVar[int]
    LIST_FIELD_NUMBER: _ClassVar[int]
    READ_FIELD_NUMBER: _ClassVar[int]
    request_id: str
    list: ListDirectory
    read: ReadFile
    def __init__(self, request_id: _Optional[str] = ..., list: _Optional[_Union[ListDirectory, _Mapping]] = ..., read: _Optional[_Union[ReadFile, _Mapping]] = ...) -> None: ...

class ListDirectory(_message.Message):
    __slots__ = ()
    PATH_FIELD_NUMBER: _ClassVar[int]
    path: str
    def __init__(self, path: _Optional[str] = ...) -> None: ...

class ReadFile(_message.Message):
    __slots__ = ()
    PATH_FIELD_NUMBER: _ClassVar[int]
    ALLOW_SENSITIVE_FIELD_NUMBER: _ClassVar[int]
    path: str
    allow_sensitive: bool
    def __init__(self, path: _Optional[str] = ..., allow_sensitive: _Optional[bool] = ...) -> None: ...

class FilesReply(_message.Message):
    __slots__ = ()
    REQUEST_ID_FIELD_NUMBER: _ClassVar[int]
    LAST_FIELD_NUMBER: _ClassVar[int]
    LISTING_FIELD_NUMBER: _ClassVar[int]
    CONTENT_FIELD_NUMBER: _ClassVar[int]
    ERROR_FIELD_NUMBER: _ClassVar[int]
    PART_FIELD_NUMBER: _ClassVar[int]
    request_id: str
    last: bool
    listing: DirectoryListing
    content: FileContent
    error: FilesError
    part: int
    def __init__(self, request_id: _Optional[str] = ..., last: _Optional[bool] = ..., listing: _Optional[_Union[DirectoryListing, _Mapping]] = ..., content: _Optional[_Union[FileContent, _Mapping]] = ..., error: _Optional[_Union[FilesError, _Mapping]] = ..., part: _Optional[int] = ...) -> None: ...

class DirectoryListing(_message.Message):
    __slots__ = ()
    class Kind(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
        __slots__ = ()
        KIND_UNSPECIFIED: _ClassVar[DirectoryListing.Kind]
        KIND_DIRECTORY: _ClassVar[DirectoryListing.Kind]
        KIND_FILE: _ClassVar[DirectoryListing.Kind]
        KIND_SYMLINK: _ClassVar[DirectoryListing.Kind]
        KIND_OTHER: _ClassVar[DirectoryListing.Kind]
    KIND_UNSPECIFIED: DirectoryListing.Kind
    KIND_DIRECTORY: DirectoryListing.Kind
    KIND_FILE: DirectoryListing.Kind
    KIND_SYMLINK: DirectoryListing.Kind
    KIND_OTHER: DirectoryListing.Kind
    class GitState(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
        __slots__ = ()
        GIT_STATE_UNSPECIFIED: _ClassVar[DirectoryListing.GitState]
        GIT_STATE_MODIFIED: _ClassVar[DirectoryListing.GitState]
        GIT_STATE_ADDED: _ClassVar[DirectoryListing.GitState]
        GIT_STATE_UNTRACKED: _ClassVar[DirectoryListing.GitState]
        GIT_STATE_RENAMED: _ClassVar[DirectoryListing.GitState]
        GIT_STATE_CONFLICTED: _ClassVar[DirectoryListing.GitState]
    GIT_STATE_UNSPECIFIED: DirectoryListing.GitState
    GIT_STATE_MODIFIED: DirectoryListing.GitState
    GIT_STATE_ADDED: DirectoryListing.GitState
    GIT_STATE_UNTRACKED: DirectoryListing.GitState
    GIT_STATE_RENAMED: DirectoryListing.GitState
    GIT_STATE_CONFLICTED: DirectoryListing.GitState
    class Entry(_message.Message):
        __slots__ = ()
        NAME_FIELD_NUMBER: _ClassVar[int]
        KIND_FIELD_NUMBER: _ClassVar[int]
        SIZE_FIELD_NUMBER: _ClassVar[int]
        MODIFIED_UNIX_MS_FIELD_NUMBER: _ClassVar[int]
        GIT_FIELD_NUMBER: _ClassVar[int]
        IGNORED_FIELD_NUMBER: _ClassVar[int]
        SENSITIVE_FIELD_NUMBER: _ClassVar[int]
        OUTSIDE_ROOT_FIELD_NUMBER: _ClassVar[int]
        CHANGED_INSIDE_FIELD_NUMBER: _ClassVar[int]
        INVALID_NAME_FIELD_NUMBER: _ClassVar[int]
        name: str
        kind: DirectoryListing.Kind
        size: int
        modified_unix_ms: int
        git: DirectoryListing.GitState
        ignored: bool
        sensitive: bool
        outside_root: bool
        changed_inside: bool
        invalid_name: bool
        def __init__(self, name: _Optional[str] = ..., kind: _Optional[_Union[DirectoryListing.Kind, str]] = ..., size: _Optional[int] = ..., modified_unix_ms: _Optional[int] = ..., git: _Optional[_Union[DirectoryListing.GitState, str]] = ..., ignored: _Optional[bool] = ..., sensitive: _Optional[bool] = ..., outside_root: _Optional[bool] = ..., changed_inside: _Optional[bool] = ..., invalid_name: _Optional[bool] = ...) -> None: ...
    PATH_FIELD_NUMBER: _ClassVar[int]
    ENTRIES_FIELD_NUMBER: _ClassVar[int]
    TRUNCATED_FIELD_NUMBER: _ClassVar[int]
    GIT_FIELD_NUMBER: _ClassVar[int]
    ROOT_FIELD_NUMBER: _ClassVar[int]
    PARENT_FIELD_NUMBER: _ClassVar[int]
    path: str
    entries: _containers.RepeatedCompositeFieldContainer[DirectoryListing.Entry]
    truncated: bool
    git: GitInfo
    root: str
    parent: str
    def __init__(self, path: _Optional[str] = ..., entries: _Optional[_Iterable[_Union[DirectoryListing.Entry, _Mapping]]] = ..., truncated: _Optional[bool] = ..., git: _Optional[_Union[GitInfo, _Mapping]] = ..., root: _Optional[str] = ..., parent: _Optional[str] = ...) -> None: ...

class GitInfo(_message.Message):
    __slots__ = ()
    REPO_ROOT_FIELD_NUMBER: _ClassVar[int]
    BRANCH_FIELD_NUMBER: _ClassVar[int]
    HEAD_FIELD_NUMBER: _ClassVar[int]
    AHEAD_FIELD_NUMBER: _ClassVar[int]
    BEHIND_FIELD_NUMBER: _ClassVar[int]
    UNAVAILABLE_FIELD_NUMBER: _ClassVar[int]
    HAS_UPSTREAM_FIELD_NUMBER: _ClassVar[int]
    repo_root: str
    branch: str
    head: str
    ahead: int
    behind: int
    unavailable: bool
    has_upstream: bool
    def __init__(self, repo_root: _Optional[str] = ..., branch: _Optional[str] = ..., head: _Optional[str] = ..., ahead: _Optional[int] = ..., behind: _Optional[int] = ..., unavailable: _Optional[bool] = ..., has_upstream: _Optional[bool] = ...) -> None: ...

class FileContent(_message.Message):
    __slots__ = ()
    PATH_FIELD_NUMBER: _ClassVar[int]
    SIZE_FIELD_NUMBER: _ClassVar[int]
    DATA_FIELD_NUMBER: _ClassVar[int]
    BINARY_FIELD_NUMBER: _ClassVar[int]
    TRUNCATED_FIELD_NUMBER: _ClassVar[int]
    SHA256_FIELD_NUMBER: _ClassVar[int]
    path: str
    size: int
    data: bytes
    binary: bool
    truncated: bool
    sha256: str
    def __init__(self, path: _Optional[str] = ..., size: _Optional[int] = ..., data: _Optional[bytes] = ..., binary: _Optional[bool] = ..., truncated: _Optional[bool] = ..., sha256: _Optional[str] = ...) -> None: ...

class FilesError(_message.Message):
    __slots__ = ()
    class Code(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
        __slots__ = ()
        CODE_UNSPECIFIED: _ClassVar[FilesError.Code]
        CODE_NOT_FOUND: _ClassVar[FilesError.Code]
        CODE_OUTSIDE_ROOT: _ClassVar[FilesError.Code]
        CODE_NOT_A_DIRECTORY: _ClassVar[FilesError.Code]
        CODE_NOT_A_FILE: _ClassVar[FilesError.Code]
        CODE_PERMISSION_DENIED: _ClassVar[FilesError.Code]
        CODE_SENSITIVE: _ClassVar[FilesError.Code]
        CODE_BUSY: _ClassVar[FilesError.Code]
        CODE_FAILED: _ClassVar[FilesError.Code]
        CODE_INVALID_NAME: _ClassVar[FilesError.Code]
        CODE_STUCK: _ClassVar[FilesError.Code]
    CODE_UNSPECIFIED: FilesError.Code
    CODE_NOT_FOUND: FilesError.Code
    CODE_OUTSIDE_ROOT: FilesError.Code
    CODE_NOT_A_DIRECTORY: FilesError.Code
    CODE_NOT_A_FILE: FilesError.Code
    CODE_PERMISSION_DENIED: FilesError.Code
    CODE_SENSITIVE: FilesError.Code
    CODE_BUSY: FilesError.Code
    CODE_FAILED: FilesError.Code
    CODE_INVALID_NAME: FilesError.Code
    CODE_STUCK: FilesError.Code
    CODE_FIELD_NUMBER: _ClassVar[int]
    DETAIL_FIELD_NUMBER: _ClassVar[int]
    code: FilesError.Code
    detail: str
    def __init__(self, code: _Optional[_Union[FilesError.Code, str]] = ..., detail: _Optional[str] = ...) -> None: ...

class UpdateCommand(_message.Message):
    __slots__ = ()
    class Mode(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
        __slots__ = ()
        MODE_UNSPECIFIED: _ClassVar[UpdateCommand.Mode]
        MODE_CHECK: _ClassVar[UpdateCommand.Mode]
        MODE_INSTALL: _ClassVar[UpdateCommand.Mode]
        MODE_AUTO_UPDATE_ON: _ClassVar[UpdateCommand.Mode]
        MODE_AUTO_UPDATE_OFF: _ClassVar[UpdateCommand.Mode]
    MODE_UNSPECIFIED: UpdateCommand.Mode
    MODE_CHECK: UpdateCommand.Mode
    MODE_INSTALL: UpdateCommand.Mode
    MODE_AUTO_UPDATE_ON: UpdateCommand.Mode
    MODE_AUTO_UPDATE_OFF: UpdateCommand.Mode
    REQUEST_ID_FIELD_NUMBER: _ClassVar[int]
    MODE_FIELD_NUMBER: _ClassVar[int]
    request_id: str
    mode: UpdateCommand.Mode
    def __init__(self, request_id: _Optional[str] = ..., mode: _Optional[_Union[UpdateCommand.Mode, str]] = ...) -> None: ...

class UpdateStatus(_message.Message):
    __slots__ = ()
    class State(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
        __slots__ = ()
        STATE_UNSPECIFIED: _ClassVar[UpdateStatus.State]
        STATE_UP_TO_DATE: _ClassVar[UpdateStatus.State]
        STATE_PENDING: _ClassVar[UpdateStatus.State]
        STATE_WAITING_FOR_RUN: _ClassVar[UpdateStatus.State]
        STATE_AUTO_UPDATE_OFF: _ClassVar[UpdateStatus.State]
        STATE_NOT_WRITABLE: _ClassVar[UpdateStatus.State]
        STATE_FAILED_HERE: _ClassVar[UpdateStatus.State]
        STATE_DOWNLOADING: _ClassVar[UpdateStatus.State]
        STATE_RESTARTING: _ClassVar[UpdateStatus.State]
        STATE_DEV_BUILD: _ClassVar[UpdateStatus.State]
        STATE_NO_RELEASE_KEY: _ClassVar[UpdateStatus.State]
        STATE_ERROR: _ClassVar[UpdateStatus.State]
    STATE_UNSPECIFIED: UpdateStatus.State
    STATE_UP_TO_DATE: UpdateStatus.State
    STATE_PENDING: UpdateStatus.State
    STATE_WAITING_FOR_RUN: UpdateStatus.State
    STATE_AUTO_UPDATE_OFF: UpdateStatus.State
    STATE_NOT_WRITABLE: UpdateStatus.State
    STATE_FAILED_HERE: UpdateStatus.State
    STATE_DOWNLOADING: UpdateStatus.State
    STATE_RESTARTING: UpdateStatus.State
    STATE_DEV_BUILD: UpdateStatus.State
    STATE_NO_RELEASE_KEY: UpdateStatus.State
    STATE_ERROR: UpdateStatus.State
    REQUEST_ID_FIELD_NUMBER: _ClassVar[int]
    STATE_FIELD_NUMBER: _ClassVar[int]
    CURRENT_VERSION_FIELD_NUMBER: _ClassVar[int]
    OFFERED_VERSION_FIELD_NUMBER: _ClassVar[int]
    REASON_FIELD_NUMBER: _ClassVar[int]
    AUTO_UPDATE_FIELD_NUMBER: _ClassVar[int]
    AUTO_UPDATE_LOCKED_FIELD_NUMBER: _ClassVar[int]
    request_id: str
    state: UpdateStatus.State
    current_version: str
    offered_version: str
    reason: str
    auto_update: bool
    auto_update_locked: bool
    def __init__(self, request_id: _Optional[str] = ..., state: _Optional[_Union[UpdateStatus.State, str]] = ..., current_version: _Optional[str] = ..., offered_version: _Optional[str] = ..., reason: _Optional[str] = ..., auto_update: _Optional[bool] = ..., auto_update_locked: _Optional[bool] = ...) -> None: ...

class WorkerRestart(_message.Message):
    __slots__ = ()
    REQUEST_ID_FIELD_NUMBER: _ClassVar[int]
    request_id: str
    def __init__(self, request_id: _Optional[str] = ...) -> None: ...

class WorkerRestartReply(_message.Message):
    __slots__ = ()
    REQUEST_ID_FIELD_NUMBER: _ClassVar[int]
    ACCEPTED_FIELD_NUMBER: _ClassVar[int]
    REASON_FIELD_NUMBER: _ClassVar[int]
    request_id: str
    accepted: bool
    reason: str
    def __init__(self, request_id: _Optional[str] = ..., accepted: _Optional[bool] = ..., reason: _Optional[str] = ...) -> None: ...

class UsageReport(_message.Message):
    __slots__ = ()
    class Status(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
        __slots__ = ()
        STATUS_UNSPECIFIED: _ClassVar[UsageReport.Status]
        STATUS_OK: _ClassVar[UsageReport.Status]
        STATUS_NOT_INSTALLED: _ClassVar[UsageReport.Status]
        STATUS_FAILED: _ClassVar[UsageReport.Status]
        STATUS_UNSUPPORTED: _ClassVar[UsageReport.Status]
        STATUS_OFF: _ClassVar[UsageReport.Status]
    STATUS_UNSPECIFIED: UsageReport.Status
    STATUS_OK: UsageReport.Status
    STATUS_NOT_INSTALLED: UsageReport.Status
    STATUS_FAILED: UsageReport.Status
    STATUS_UNSUPPORTED: UsageReport.Status
    STATUS_OFF: UsageReport.Status
    class AgentUsage(_message.Message):
        __slots__ = ()
        AGENT_TYPE_FIELD_NUMBER: _ClassVar[int]
        TODAY_FIELD_NUMBER: _ClassVar[int]
        PLAN_FIELD_NUMBER: _ClassVar[int]
        QUOTA_FIELD_NUMBER: _ClassVar[int]
        QUOTA_UNAVAILABLE_FIELD_NUMBER: _ClassVar[int]
        QUOTA_AS_OF_UNIX_MS_FIELD_NUMBER: _ClassVar[int]
        agent_type: str
        today: UsageReport.Today
        plan: str
        quota: _containers.RepeatedCompositeFieldContainer[UsageReport.QuotaWindow]
        quota_unavailable: bool
        quota_as_of_unix_ms: int
        def __init__(self, agent_type: _Optional[str] = ..., today: _Optional[_Union[UsageReport.Today, _Mapping]] = ..., plan: _Optional[str] = ..., quota: _Optional[_Iterable[_Union[UsageReport.QuotaWindow, _Mapping]]] = ..., quota_unavailable: _Optional[bool] = ..., quota_as_of_unix_ms: _Optional[int] = ...) -> None: ...
    class Today(_message.Message):
        __slots__ = ()
        COST_USD_FIELD_NUMBER: _ClassVar[int]
        CALLS_FIELD_NUMBER: _ClassVar[int]
        SESSIONS_FIELD_NUMBER: _ClassVar[int]
        INPUT_TOKENS_FIELD_NUMBER: _ClassVar[int]
        OUTPUT_TOKENS_FIELD_NUMBER: _ClassVar[int]
        CACHE_READ_TOKENS_FIELD_NUMBER: _ClassVar[int]
        CACHE_WRITE_TOKENS_FIELD_NUMBER: _ClassVar[int]
        CACHE_HIT_PCT_FIELD_NUMBER: _ClassVar[int]
        COST_INCOMPLETE_FIELD_NUMBER: _ClassVar[int]
        cost_usd: float
        calls: int
        sessions: int
        input_tokens: int
        output_tokens: int
        cache_read_tokens: int
        cache_write_tokens: int
        cache_hit_pct: float
        cost_incomplete: bool
        def __init__(self, cost_usd: _Optional[float] = ..., calls: _Optional[int] = ..., sessions: _Optional[int] = ..., input_tokens: _Optional[int] = ..., output_tokens: _Optional[int] = ..., cache_read_tokens: _Optional[int] = ..., cache_write_tokens: _Optional[int] = ..., cache_hit_pct: _Optional[float] = ..., cost_incomplete: _Optional[bool] = ...) -> None: ...
    class QuotaWindow(_message.Message):
        __slots__ = ()
        LABEL_FIELD_NUMBER: _ClassVar[int]
        USED_PCT_FIELD_NUMBER: _ClassVar[int]
        RESETS_AT_UNIX_MS_FIELD_NUMBER: _ClassVar[int]
        label: str
        used_pct: float
        resets_at_unix_ms: int
        def __init__(self, label: _Optional[str] = ..., used_pct: _Optional[float] = ..., resets_at_unix_ms: _Optional[int] = ...) -> None: ...
    STATUS_FIELD_NUMBER: _ClassVar[int]
    READER_FIELD_NUMBER: _ClassVar[int]
    READER_VERSION_FIELD_NUMBER: _ClassVar[int]
    COLLECTED_UNIX_MS_FIELD_NUMBER: _ClassVar[int]
    DAY_FIELD_NUMBER: _ClassVar[int]
    AGENTS_FIELD_NUMBER: _ClassVar[int]
    DETAIL_FIELD_NUMBER: _ClassVar[int]
    status: UsageReport.Status
    reader: str
    reader_version: str
    collected_unix_ms: int
    day: str
    agents: _containers.RepeatedCompositeFieldContainer[UsageReport.AgentUsage]
    detail: str
    def __init__(self, status: _Optional[_Union[UsageReport.Status, str]] = ..., reader: _Optional[str] = ..., reader_version: _Optional[str] = ..., collected_unix_ms: _Optional[int] = ..., day: _Optional[str] = ..., agents: _Optional[_Iterable[_Union[UsageReport.AgentUsage, _Mapping]]] = ..., detail: _Optional[str] = ...) -> None: ...

class HomeCommand(_message.Message):
    __slots__ = ()
    REQUEST_ID_FIELD_NUMBER: _ClassVar[int]
    HOME_SESSION_ID_FIELD_NUMBER: _ClassVar[int]
    OPEN_FIELD_NUMBER: _ClassVar[int]
    END_FIELD_NUMBER: _ClassVar[int]
    STATUS_OF_FIELD_NUMBER: _ClassVar[int]
    request_id: str
    home_session_id: str
    open: OpenAgent
    end: EndAgent
    status_of: str
    def __init__(self, request_id: _Optional[str] = ..., home_session_id: _Optional[str] = ..., open: _Optional[_Union[OpenAgent, _Mapping]] = ..., end: _Optional[_Union[EndAgent, _Mapping]] = ..., status_of: _Optional[str] = ...) -> None: ...

class OpenAgent(_message.Message):
    __slots__ = ()
    AGENT_TYPE_FIELD_NUMBER: _ClassVar[int]
    DIRECTORY_FIELD_NUMBER: _ClassVar[int]
    agent_type: str
    directory: str
    def __init__(self, agent_type: _Optional[str] = ..., directory: _Optional[str] = ...) -> None: ...

class EndAgent(_message.Message):
    __slots__ = ()
    SESSION_ID_FIELD_NUMBER: _ClassVar[int]
    REASON_FIELD_NUMBER: _ClassVar[int]
    session_id: str
    reason: str
    def __init__(self, session_id: _Optional[str] = ..., reason: _Optional[str] = ...) -> None: ...

class HomeCommandResult(_message.Message):
    __slots__ = ()
    class State(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
        __slots__ = ()
        STATE_UNSPECIFIED: _ClassVar[HomeCommandResult.State]
        STATE_PENDING: _ClassVar[HomeCommandResult.State]
        STATE_AWAITING_OWNER: _ClassVar[HomeCommandResult.State]
        STATE_DONE: _ClassVar[HomeCommandResult.State]
        STATE_REFUSED: _ClassVar[HomeCommandResult.State]
        STATE_DENIED: _ClassVar[HomeCommandResult.State]
        STATE_EXPIRED: _ClassVar[HomeCommandResult.State]
    STATE_UNSPECIFIED: HomeCommandResult.State
    STATE_PENDING: HomeCommandResult.State
    STATE_AWAITING_OWNER: HomeCommandResult.State
    STATE_DONE: HomeCommandResult.State
    STATE_REFUSED: HomeCommandResult.State
    STATE_DENIED: HomeCommandResult.State
    STATE_EXPIRED: HomeCommandResult.State
    REQUEST_ID_FIELD_NUMBER: _ClassVar[int]
    STATE_FIELD_NUMBER: _ClassVar[int]
    REASON_FIELD_NUMBER: _ClassVar[int]
    DETAIL_FIELD_NUMBER: _ClassVar[int]
    SESSION_ID_FIELD_NUMBER: _ClassVar[int]
    request_id: str
    state: HomeCommandResult.State
    reason: str
    detail: str
    session_id: str
    def __init__(self, request_id: _Optional[str] = ..., state: _Optional[_Union[HomeCommandResult.State, str]] = ..., reason: _Optional[str] = ..., detail: _Optional[str] = ..., session_id: _Optional[str] = ...) -> None: ...

class DiffRequest(_message.Message):
    __slots__ = ()
    REQUEST_ID_FIELD_NUMBER: _ClassVar[int]
    EXECUTION_ID_FIELD_NUMBER: _ClassVar[int]
    MAX_BYTES_FIELD_NUMBER: _ClassVar[int]
    CANCEL_FIELD_NUMBER: _ClassVar[int]
    request_id: str
    execution_id: str
    max_bytes: int
    cancel: bool
    def __init__(self, request_id: _Optional[str] = ..., execution_id: _Optional[str] = ..., max_bytes: _Optional[int] = ..., cancel: _Optional[bool] = ...) -> None: ...

class DiffReply(_message.Message):
    __slots__ = ()
    REQUEST_ID_FIELD_NUMBER: _ClassVar[int]
    PART_FIELD_NUMBER: _ClassVar[int]
    LAST_FIELD_NUMBER: _ClassVar[int]
    DATA_FIELD_NUMBER: _ClassVar[int]
    SUMMARY_FIELD_NUMBER: _ClassVar[int]
    TRUNCATED_FIELD_NUMBER: _ClassVar[int]
    ERROR_FIELD_NUMBER: _ClassVar[int]
    request_id: str
    part: int
    last: bool
    data: bytes
    summary: _execution_pb2.DiffSummary
    truncated: bool
    error: DiffError
    def __init__(self, request_id: _Optional[str] = ..., part: _Optional[int] = ..., last: _Optional[bool] = ..., data: _Optional[bytes] = ..., summary: _Optional[_Union[_execution_pb2.DiffSummary, _Mapping]] = ..., truncated: _Optional[bool] = ..., error: _Optional[_Union[DiffError, _Mapping]] = ...) -> None: ...

class DiffError(_message.Message):
    __slots__ = ()
    class Code(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
        __slots__ = ()
        CODE_UNSPECIFIED: _ClassVar[DiffError.Code]
        CODE_UNKNOWN_EXECUTION: _ClassVar[DiffError.Code]
        CODE_NOT_ENDED: _ClassVar[DiffError.Code]
        CODE_NO_BRANCH: _ClassVar[DiffError.Code]
        CODE_BUSY: _ClassVar[DiffError.Code]
        CODE_FAILED: _ClassVar[DiffError.Code]
    CODE_UNSPECIFIED: DiffError.Code
    CODE_UNKNOWN_EXECUTION: DiffError.Code
    CODE_NOT_ENDED: DiffError.Code
    CODE_NO_BRANCH: DiffError.Code
    CODE_BUSY: DiffError.Code
    CODE_FAILED: DiffError.Code
    CODE_FIELD_NUMBER: _ClassVar[int]
    DETAIL_FIELD_NUMBER: _ClassVar[int]
    code: DiffError.Code
    detail: str
    def __init__(self, code: _Optional[_Union[DiffError.Code, str]] = ..., detail: _Optional[str] = ...) -> None: ...

class ContextRequest(_message.Message):
    __slots__ = ()
    REQUEST_ID_FIELD_NUMBER: _ClassVar[int]
    BEGIN_FIELD_NUMBER: _ClassVar[int]
    CHUNK_FIELD_NUMBER: _ClassVar[int]
    COMMIT_FIELD_NUMBER: _ClassVar[int]
    ABORT_FIELD_NUMBER: _ClassVar[int]
    REMOVE_FIELD_NUMBER: _ClassVar[int]
    request_id: str
    begin: ContextBegin
    chunk: ContextChunk
    commit: ContextCommit
    abort: ContextAbort
    remove: ContextRemove
    def __init__(self, request_id: _Optional[str] = ..., begin: _Optional[_Union[ContextBegin, _Mapping]] = ..., chunk: _Optional[_Union[ContextChunk, _Mapping]] = ..., commit: _Optional[_Union[ContextCommit, _Mapping]] = ..., abort: _Optional[_Union[ContextAbort, _Mapping]] = ..., remove: _Optional[_Union[ContextRemove, _Mapping]] = ...) -> None: ...

class ContextBegin(_message.Message):
    __slots__ = ()
    DIRECTORY_FIELD_NUMBER: _ClassVar[int]
    NAME_FIELD_NUMBER: _ClassVar[int]
    SIZE_FIELD_NUMBER: _ClassVar[int]
    ALLOW_SENSITIVE_FIELD_NUMBER: _ClassVar[int]
    directory: str
    name: str
    size: int
    allow_sensitive: bool
    def __init__(self, directory: _Optional[str] = ..., name: _Optional[str] = ..., size: _Optional[int] = ..., allow_sensitive: _Optional[bool] = ...) -> None: ...

class ContextChunk(_message.Message):
    __slots__ = ()
    INDEX_FIELD_NUMBER: _ClassVar[int]
    DATA_FIELD_NUMBER: _ClassVar[int]
    index: int
    data: bytes
    def __init__(self, index: _Optional[int] = ..., data: _Optional[bytes] = ...) -> None: ...

class ContextCommit(_message.Message):
    __slots__ = ()
    SHA256_FIELD_NUMBER: _ClassVar[int]
    sha256: str
    def __init__(self, sha256: _Optional[str] = ...) -> None: ...

class ContextAbort(_message.Message):
    __slots__ = ()
    def __init__(self) -> None: ...

class ContextRemove(_message.Message):
    __slots__ = ()
    DIRECTORY_FIELD_NUMBER: _ClassVar[int]
    NAME_FIELD_NUMBER: _ClassVar[int]
    directory: str
    name: str
    def __init__(self, directory: _Optional[str] = ..., name: _Optional[str] = ...) -> None: ...

class ContextReply(_message.Message):
    __slots__ = ()
    REQUEST_ID_FIELD_NUMBER: _ClassVar[int]
    READY_FIELD_NUMBER: _ClassVar[int]
    ACK_FIELD_NUMBER: _ClassVar[int]
    STORED_FIELD_NUMBER: _ClassVar[int]
    REMOVED_FIELD_NUMBER: _ClassVar[int]
    ERROR_FIELD_NUMBER: _ClassVar[int]
    request_id: str
    ready: ContextReady
    ack: ContextAck
    stored: ContextStored
    removed: ContextRemoved
    error: ContextError
    def __init__(self, request_id: _Optional[str] = ..., ready: _Optional[_Union[ContextReady, _Mapping]] = ..., ack: _Optional[_Union[ContextAck, _Mapping]] = ..., stored: _Optional[_Union[ContextStored, _Mapping]] = ..., removed: _Optional[_Union[ContextRemoved, _Mapping]] = ..., error: _Optional[_Union[ContextError, _Mapping]] = ...) -> None: ...

class ContextReady(_message.Message):
    __slots__ = ()
    def __init__(self) -> None: ...

class ContextAck(_message.Message):
    __slots__ = ()
    NEXT_INDEX_FIELD_NUMBER: _ClassVar[int]
    next_index: int
    def __init__(self, next_index: _Optional[int] = ...) -> None: ...

class ContextStored(_message.Message):
    __slots__ = ()
    PATH_FIELD_NUMBER: _ClassVar[int]
    NAME_FIELD_NUMBER: _ClassVar[int]
    SIZE_FIELD_NUMBER: _ClassVar[int]
    SHA256_FIELD_NUMBER: _ClassVar[int]
    path: str
    name: str
    size: int
    sha256: str
    def __init__(self, path: _Optional[str] = ..., name: _Optional[str] = ..., size: _Optional[int] = ..., sha256: _Optional[str] = ...) -> None: ...

class ContextRemoved(_message.Message):
    __slots__ = ()
    def __init__(self) -> None: ...

class ContextError(_message.Message):
    __slots__ = ()
    class Code(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
        __slots__ = ()
        CODE_UNSPECIFIED: _ClassVar[ContextError.Code]
        CODE_NOT_FOUND: _ClassVar[ContextError.Code]
        CODE_OUTSIDE_ROOT: _ClassVar[ContextError.Code]
        CODE_NOT_A_DIRECTORY: _ClassVar[ContextError.Code]
        CODE_PERMISSION_DENIED: _ClassVar[ContextError.Code]
        CODE_SENSITIVE: _ClassVar[ContextError.Code]
        CODE_INVALID_NAME: _ClassVar[ContextError.Code]
        CODE_TOO_LARGE: _ClassVar[ContextError.Code]
        CODE_SLOT_FULL: _ClassVar[ContextError.Code]
        CODE_NO_SPACE: _ClassVar[ContextError.Code]
        CODE_BUSY: _ClassVar[ContextError.Code]
        CODE_HASH_MISMATCH: _ClassVar[ContextError.Code]
        CODE_FAILED: _ClassVar[ContextError.Code]
    CODE_UNSPECIFIED: ContextError.Code
    CODE_NOT_FOUND: ContextError.Code
    CODE_OUTSIDE_ROOT: ContextError.Code
    CODE_NOT_A_DIRECTORY: ContextError.Code
    CODE_PERMISSION_DENIED: ContextError.Code
    CODE_SENSITIVE: ContextError.Code
    CODE_INVALID_NAME: ContextError.Code
    CODE_TOO_LARGE: ContextError.Code
    CODE_SLOT_FULL: ContextError.Code
    CODE_NO_SPACE: ContextError.Code
    CODE_BUSY: ContextError.Code
    CODE_HASH_MISMATCH: ContextError.Code
    CODE_FAILED: ContextError.Code
    CODE_FIELD_NUMBER: _ClassVar[int]
    DETAIL_FIELD_NUMBER: _ClassVar[int]
    code: ContextError.Code
    detail: str
    def __init__(self, code: _Optional[_Union[ContextError.Code, str]] = ..., detail: _Optional[str] = ...) -> None: ...

class UsageReaderInstall(_message.Message):
    __slots__ = ()
    REQUEST_ID_FIELD_NUMBER: _ClassVar[int]
    request_id: str
    def __init__(self, request_id: _Optional[str] = ...) -> None: ...

class UsageReaderStatus(_message.Message):
    __slots__ = ()
    class State(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
        __slots__ = ()
        STATE_UNSPECIFIED: _ClassVar[UsageReaderStatus.State]
        STATE_IDLE: _ClassVar[UsageReaderStatus.State]
        STATE_INSTALLING: _ClassVar[UsageReaderStatus.State]
        STATE_INSTALLED: _ClassVar[UsageReaderStatus.State]
        STATE_FAILED: _ClassVar[UsageReaderStatus.State]
    STATE_UNSPECIFIED: UsageReaderStatus.State
    STATE_IDLE: UsageReaderStatus.State
    STATE_INSTALLING: UsageReaderStatus.State
    STATE_INSTALLED: UsageReaderStatus.State
    STATE_FAILED: UsageReaderStatus.State
    REQUEST_ID_FIELD_NUMBER: _ClassVar[int]
    STATE_FIELD_NUMBER: _ClassVar[int]
    INSTALLED_VERSION_FIELD_NUMBER: _ClassVar[int]
    OFFERED_VERSION_FIELD_NUMBER: _ClassVar[int]
    NPM_AVAILABLE_FIELD_NUMBER: _ClassVar[int]
    ACCEPTED_FIELD_NUMBER: _ClassVar[int]
    REASON_FIELD_NUMBER: _ClassVar[int]
    request_id: str
    state: UsageReaderStatus.State
    installed_version: str
    offered_version: str
    npm_available: bool
    accepted: bool
    reason: str
    def __init__(self, request_id: _Optional[str] = ..., state: _Optional[_Union[UsageReaderStatus.State, str]] = ..., installed_version: _Optional[str] = ..., offered_version: _Optional[str] = ..., npm_available: _Optional[bool] = ..., accepted: _Optional[bool] = ..., reason: _Optional[str] = ...) -> None: ...
