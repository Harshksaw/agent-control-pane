import json
import os
import stat
from pathlib import Path


def default_path() -> Path:
    override = os.environ.get("ACP_AGENT_IDENTITY")
    if override:
        return Path(override)
    return Path.home() / ".config" / "acp-agent" / "identity.json"


def load(path: Path | None = None) -> dict | None:
    target = path or default_path()
    if not target.exists():
        return None
    return json.loads(target.read_text())


def save(identity: dict, path: Path | None = None) -> Path:
    target = path or default_path()
    target.parent.mkdir(parents=True, exist_ok=True)
    target.write_text(json.dumps(identity, indent=2))
    target.chmod(stat.S_IRUSR | stat.S_IWUSR)
    return target
