from datetime import datetime

from pydantic import BaseModel, Field


class HealthResponse(BaseModel):
    status: str
    version: str
    database: str


class EnrollmentTokenCreate(BaseModel):
    labels: dict = Field(default_factory=dict)
    ttl_minutes: int | None = None


class EnrollmentTokenResponse(BaseModel):
    id: str
    token: str
    expires_at: datetime
    enroll_url: str


class DeviceEnrollRequest(BaseModel):
    enrollment_token: str
    name: str
    hostname: str
    os: str
    arch: str
    agent_version: str


class DeviceEnrollResponse(BaseModel):
    device_id: str
    device_secret: str
    heartbeat_interval_seconds: int


class DeviceResponse(BaseModel):
    id: str
    name: str
    hostname: str
    os: str
    arch: str
    agent_version: str
    status: str
    labels: dict
    desired_state: dict
    observed_state: dict
    last_seen_at: datetime | None
    created_at: datetime


class AuditChainResponse(BaseModel):
    valid: bool
    broken_at_seq: int | None
