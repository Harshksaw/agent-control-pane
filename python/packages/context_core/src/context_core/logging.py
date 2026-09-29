"""Structured JSON logging with the same field names the Go services use.

Each record is one JSON object: time, level, service, message, plus any
``extra`` fields. Correlation keys (worker_id, execution_id, ...) are listed
in CORRELATION_KEYS so Python and Go logs can be joined on the same names.
"""

import json
import logging
import sys
from datetime import UTC, datetime
from typing import Any, Final

CORRELATION_KEYS: Final = (
    "project_id",
    "objective_id",
    "work_unit_id",
    "agent_run_id",
    "execution_id",
    "worker_id",
    "worker_session_id",
    "trace_id",
)

# Attributes every LogRecord has; anything else came from ``extra=``.
_STANDARD_ATTRS: Final = frozenset(
    logging.LogRecord("", 0, "", 0, "", None, None).__dict__.keys() | {"message", "asctime"}
)


class JSONFormatter(logging.Formatter):
    def __init__(self, service: str) -> None:
        super().__init__()
        self._service = service

    def format(self, record: logging.LogRecord) -> str:
        out: dict[str, Any] = {
            "time": datetime.fromtimestamp(record.created, UTC).isoformat(),
            "level": record.levelname.lower(),
            "service": self._service,
            "message": record.getMessage(),
            "logger": record.name,
        }
        for key, value in record.__dict__.items():
            if key not in _STANDARD_ATTRS and not key.startswith("_"):
                out[key] = value
        if record.exc_info:
            out["error"] = self.formatException(record.exc_info)
        return json.dumps(out, default=str)


def configure(service: str, level: str = "info", fmt: str = "json") -> None:
    """Configure the root logger for a service. Safe to call more than once."""
    handler = logging.StreamHandler(sys.stderr)
    if fmt == "json":
        handler.setFormatter(JSONFormatter(service))
    else:
        handler.setFormatter(logging.Formatter(f"%(asctime)s %(levelname)s {service} %(message)s"))
    root = logging.getLogger()
    root.handlers[:] = [handler]
    root.setLevel(level.upper())
