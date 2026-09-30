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
    hello: WorkerHello
    heartbeat: WorkerHeartbeat
    def __init__(self, hello: _Optional[_Union[WorkerHello, _Mapping]] = ..., heartbeat: _Optional[_Union[WorkerHeartbeat, _Mapping]] = ...) -> None: ...

class ControlPlaneMessage(_message.Message):
    __slots__ = ()
    WELCOME_FIELD_NUMBER: _ClassVar[int]
    REJECTED_FIELD_NUMBER: _ClassVar[int]
    HEARTBEAT_ACK_FIELD_NUMBER: _ClassVar[int]
    welcome: WorkerWelcome
    rejected: WorkerRejected
    heartbeat_ack: WorkerHeartbeatAck
    def __init__(self, welcome: _Optional[_Union[WorkerWelcome, _Mapping]] = ..., rejected: _Optional[_Union[WorkerRejected, _Mapping]] = ..., heartbeat_ack: _Optional[_Union[WorkerHeartbeatAck, _Mapping]] = ...) -> None: ...

class WorkerHello(_message.Message):
    __slots__ = ()
    WORKER_ID_FIELD_NUMBER: _ClassVar[int]
    WORKER_VERSION_FIELD_NUMBER: _ClassVar[int]
    SUPPORTED_PROTOCOL_VERSIONS_FIELD_NUMBER: _ClassVar[int]
    OS_FIELD_NUMBER: _ClassVar[int]
    ARCHITECTURE_FIELD_NUMBER: _ClassVar[int]
    CAPABILITIES_FIELD_NUMBER: _ClassVar[int]
    DISPLAY_NAME_FIELD_NUMBER: _ClassVar[int]
    worker_id: str
    worker_version: str
    supported_protocol_versions: _containers.RepeatedScalarFieldContainer[str]
    os: str
    architecture: str
    capabilities: WorkerCapabilities
    display_name: str
    def __init__(self, worker_id: _Optional[str] = ..., worker_version: _Optional[str] = ..., supported_protocol_versions: _Optional[_Iterable[str]] = ..., os: _Optional[str] = ..., architecture: _Optional[str] = ..., capabilities: _Optional[_Union[WorkerCapabilities, _Mapping]] = ..., display_name: _Optional[str] = ...) -> None: ...

class WorkerCapabilities(_message.Message):
    __slots__ = ()
    AGENTS_FIELD_NUMBER: _ClassVar[int]
    FEATURES_FIELD_NUMBER: _ClassVar[int]
    RESOURCES_FIELD_NUMBER: _ClassVar[int]
    agents: _containers.RepeatedScalarFieldContainer[str]
    features: _containers.RepeatedScalarFieldContainer[str]
    resources: WorkerResources
    def __init__(self, agents: _Optional[_Iterable[str]] = ..., features: _Optional[_Iterable[str]] = ..., resources: _Optional[_Union[WorkerResources, _Mapping]] = ...) -> None: ...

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
    worker_session_id: str
    server_version: str
    selected_protocol_version: str
    heartbeat_interval_seconds: int
    def __init__(self, worker_session_id: _Optional[str] = ..., server_version: _Optional[str] = ..., selected_protocol_version: _Optional[str] = ..., heartbeat_interval_seconds: _Optional[int] = ...) -> None: ...

class WorkerRejected(_message.Message):
    __slots__ = ()
    class Reason(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
        __slots__ = ()
        REASON_UNSPECIFIED: _ClassVar[WorkerRejected.Reason]
        REASON_UNSUPPORTED_PROTOCOL_VERSION: _ClassVar[WorkerRejected.Reason]
        REASON_INVALID_HELLO: _ClassVar[WorkerRejected.Reason]
    REASON_UNSPECIFIED: WorkerRejected.Reason
    REASON_UNSUPPORTED_PROTOCOL_VERSION: WorkerRejected.Reason
    REASON_INVALID_HELLO: WorkerRejected.Reason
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
