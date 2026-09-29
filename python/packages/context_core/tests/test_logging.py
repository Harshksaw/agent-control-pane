import json
import logging

import pytest

from context_core.logging import JSONFormatter, configure
from context_core.settings import CommonSettings


def test_json_shape_matches_go_services() -> None:
    record = logging.LogRecord("x", logging.INFO, __file__, 1, "heartbeat sent", None, None)
    record.worker_id = "worker_abc"
    out = json.loads(JSONFormatter("context-engine").format(record))
    assert out["level"] == "info"
    assert out["service"] == "context-engine"
    assert out["message"] == "heartbeat sent"
    assert out["worker_id"] == "worker_abc"


def test_configure_is_idempotent() -> None:
    configure("svc")
    configure("svc")
    assert len(logging.getLogger().handlers) == 1


def test_settings_from_env(monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.setenv("RO_ENV", "staging")
    monkeypatch.setenv("RO_LOG_LEVEL", "debug")
    s = CommonSettings()
    assert (s.env, s.log_level) == ("staging", "debug")
