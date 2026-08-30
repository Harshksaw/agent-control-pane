import secrets

PREFIXES = {
    "principal": "prn",
    "device": "dev",
    "enrollment_token": "ent",
    "event": "evt",
    "audit": "aud",
}


def new_id(kind: str) -> str:
    prefix = PREFIXES[kind]
    return f"{prefix}_{secrets.token_hex(12)}"
