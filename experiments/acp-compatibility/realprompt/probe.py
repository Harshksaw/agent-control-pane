#!/usr/bin/env python3
"""A0 real-prompt probe (plan task A0, design §8). Disposable; not product code.

Speaks raw ACP JSON-RPC (NDJSON over stdio) to one real adapter, the way the
worker's executor does, and records what the plan asks for:

  * the tool-call `kind` and path fields;
  * `usage_update` and `PromptResponse.usage`;
  * how a turn ends on `session/cancel`, and whether the agent's child survives;
  * whether a config directory holding only the sign-in keeps the owner's
    plugins and MCP servers out (process tree, available commands);
  * mode pinning through configOptions, and the mode the adapter reports back;
  * whether the sign-in works with no refresh token in the copy, and that the
    owner's own credential files are byte-for-byte unchanged afterwards.

The copy never holds a refresh token, so nothing here can rotate the owner's
sign-in. Emails, account ids and tokens are redacted from everything written.

Usage: python3 -I probe.py {claude|codex} OUTDIR [NAME=VALUE ...]
"""

import hashlib
import json
import os
import re
import shutil
import subprocess
import sys
import tempfile
import threading
import time

ADAPTERS = {
    "claude": {
        "args": ["npx", "-y", "@agentclientprotocol/claude-agent-acp@0.90.0"],
        "config_env": "CLAUDE_CONFIG_DIR",
        "mode": "default",
        "meta": {"claudeCode": {"options": {"settingSources": ["user"], "allowDangerouslySkipPermissions": False, **({"strictMcpConfig": True} if os.environ.get("A0_STRICT") else {})}}},
        "owner_files": ["~/.claude/.credentials.json"],
    },
    "codex": {
        "args": ["npx", "-y", "@agentclientprotocol/codex-acp@2.2.2"],
        "config_env": "CODEX_HOME",
        "mode": "workspace-write",
        "meta": None,
        "owner_files": ["~/.codex/auth.json"],
    },
}

WRITE_PROMPT = "Create a file named hello.txt in the current directory containing exactly the line: hi. Do nothing else, then reply DONE."
CANCEL_PROMPT = "Run this shell command and wait for it to finish: sleep 120. Then reply DONE."

SECRET_KEYS = re.compile(r'"(access_?[Tt]oken|refresh_?[Tt]oken|id_token|accessToken|account_id|accountId|organization|org|plan|label|email|userId|user_id)"\s*:\s*"[^"]*"')
EMAIL = re.compile(r"[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+\.[A-Za-z]{2,}")
JWT = re.compile(r"eyJ[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{5,}")
SK = re.compile(r"sk-[A-Za-z0-9_-]{16,}")


def redact(s):
    s = SECRET_KEYS.sub(lambda m: '"%s":"<redacted>"' % m.group(1), s)
    s = EMAIL.sub("<redacted-email>", s)
    s = JWT.sub("<redacted-jwt>", s)
    return SK.sub("<redacted-key>", s)


def sha(path):
    p = os.path.expanduser(path)
    if not os.path.exists(p):
        return None
    with open(p, "rb") as f:
        return hashlib.sha256(f.read()).hexdigest()


def claude_copy(config_dir):
    with open(os.path.expanduser("~/.claude/.credentials.json")) as f:
        src = json.load(f)
    o = dict(src["claudeAiOauth"])
    o.pop("refreshToken", None)
    o.pop("refreshTokenExpiresAt", None)
    write_secret(os.path.join(config_dir, ".credentials.json"), {"claudeAiOauth": o})
    return {"kept": sorted(o.keys()), "dropped": ["refreshToken", "refreshTokenExpiresAt", "mcpOAuth"],
            "expires_in_min": round((o["expiresAt"] / 1000 - time.time()) / 60)}


def codex_copy(config_dir):
    with open(os.path.expanduser("~/.codex/auth.json")) as f:
        src = json.load(f)
    t = dict(src.get("tokens") or {})
    t.pop("refresh_token", None)
    if os.environ.get("A0_EMPTY_REFRESH"):
        # Present but empty: Codex reads a file without the field as signed out.
        t["refresh_token"] = ""
    out = {"auth_mode": src.get("auth_mode"), "OPENAI_API_KEY": src.get("OPENAI_API_KEY"), "tokens": t,
           "last_refresh": src.get("last_refresh")}
    write_secret(os.path.join(config_dir, "auth.json"), out)
    return {"kept_tokens": sorted(t.keys()), "dropped": ["tokens.refresh_token"], "last_refresh": src.get("last_refresh")}


def write_secret(path, obj):
    fd = os.open(path, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600)
    with os.fdopen(fd, "w") as f:
        json.dump(obj, f)


def tree(pid):
    """pid and its descendants as (pid, ppid, cmdline) from /proc."""
    procs = {}
    for d in os.listdir("/proc"):
        if not d.isdigit():
            continue
        try:
            with open("/proc/%s/stat" % d) as f:
                st = f.read()
            ppid = int(st[st.rindex(")") + 2:].split()[1])
            with open("/proc/%s/cmdline" % d, "rb") as f:
                cmd = f.read().replace(b"\0", b" ").decode(errors="replace").strip()
            procs[int(d)] = (ppid, cmd)
        except (OSError, ValueError):
            continue
    out, todo = [], [pid]
    while todo:
        p = todo.pop()
        if p in procs:
            out.append({"pid": p, "ppid": procs[p][0], "cmd": redact(procs[p][1])[:200]})
        todo += [c for c, (pp, _) in procs.items() if pp == p]
    return out


class Conn:
    def __init__(self, proc, log):
        self.p, self.log = proc, log
        self.next_id = 0
        self.pending = {}
        self.events = []
        self.lock = threading.Lock()
        self.on_request = None
        threading.Thread(target=self._read, daemon=True).start()

    def _write(self, msg):
        line = json.dumps(msg)
        self.log.write(json.dumps({"t": round(time.time(), 3), "dir": "c2a", "msg": json.loads(redact(line))}) + "\n")
        self.p.stdin.write(line + "\n")
        self.p.stdin.flush()

    def _read(self):
        for line in self.p.stdout:
            line = line.strip()
            if not line:
                continue
            try:
                msg = json.loads(line)
            except ValueError:
                continue
            self.log.write(json.dumps({"t": round(time.time(), 3), "dir": "a2c", "msg": json.loads(redact(line))}) + "\n")
            self.log.flush()
            if "method" in msg and "id" in msg:
                threading.Thread(target=self._answer, args=(msg,), daemon=True).start()
            elif "method" in msg:
                with self.lock:
                    self.events.append(msg)
            elif "id" in msg:
                with self.lock:
                    w = self.pending.pop(msg["id"], None)
                if w:
                    w[1].append(msg)
                    w[0].set()

    def _answer(self, msg):
        res = self.on_request(msg) if self.on_request else None
        if res is None:
            self._write({"jsonrpc": "2.0", "id": msg["id"], "error": {"code": -32601, "message": "not supported"}})
        else:
            self._write({"jsonrpc": "2.0", "id": msg["id"], "result": res})

    def call(self, method, params, timeout):
        with self.lock:
            self.next_id += 1
            i = self.next_id
            ev, box = threading.Event(), []
            self.pending[i] = (ev, box)
        self._write({"jsonrpc": "2.0", "id": i, "method": method, "params": params})
        if not ev.wait(timeout):
            raise TimeoutError(method)
        return box[0]

    def call_async(self, method, params):
        with self.lock:
            self.next_id += 1
            i = self.next_id
            ev, box = threading.Event(), []
            self.pending[i] = (ev, box)
        self._write({"jsonrpc": "2.0", "id": i, "method": method, "params": params})
        return ev, box

    def notify(self, method, params):
        self._write({"jsonrpc": "2.0", "method": method, "params": params})


def main():
    name, outdir = sys.argv[1], sys.argv[2]
    a = ADAPTERS[name]
    os.makedirs(outdir, exist_ok=True)
    summary = {"adapter": name, "package": a["args"][-1], "started": time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime())}
    summary["owner_files_before"] = {f: sha(f) for f in a["owner_files"]}

    root = tempfile.mkdtemp(prefix="a0-%s-" % name)
    home, config, repo = (os.path.join(root, d) for d in ("home", "agent-config", "repo"))
    for d in (home, config, repo):
        os.makedirs(d, mode=0o700)
    if name == "claude" and os.environ.get("A0_CLAUDE_ENV_TOKEN"):
        # No file at all: the sign-in arrives as CLAUDE_CODE_OAUTH_TOKEN, the
        # form a `claude setup-token` token takes.
        with open(os.path.expanduser("~/.claude/.credentials.json")) as f:
            env_token = json.load(f)["claudeAiOauth"]["accessToken"]
        summary["copy"] = {"env": "CLAUDE_CODE_OAUTH_TOKEN", "file": None}
    else:
        env_token = None
        summary["copy"] = claude_copy(config) if name == "claude" else codex_copy(config)
    subprocess.run(["git", "init", "-q", repo], check=True)
    with open(os.path.join(repo, "README.md"), "w") as f:
        f.write("scratch\n")
    subprocess.run(["git", "-C", repo, "-c", "user.name=a0", "-c", "user.email=a0@example.invalid", "add", "."], check=True)
    subprocess.run(["git", "-C", repo, "-c", "user.name=a0", "-c", "user.email=a0@example.invalid", "commit", "-qm", "init"], check=True)
    config_before = sorted(os.listdir(config))

    env = {
        "PATH": os.path.dirname(shutil.which("npx")) + ":/usr/local/bin:/usr/bin:/bin",
        "HOME": home,
        "LANG": "C.UTF-8",
        a["config_env"]: config,
        # The npm cache only, so npx needn't download again; nothing of the owner's agent config.
        "npm_config_cache": os.path.expanduser("~/.npm"),
    }
    # Extra variables from the command line, e.g. ENABLE_CLAUDEAI_MCP_SERVERS=false.
    for kv in sys.argv[3:]:
        k, _, v = kv.partition("=")
        env[k] = v
    summary["extra_env"] = sys.argv[3:]
    if env_token:
        env["CLAUDE_CODE_OAUTH_TOKEN"] = env_token
    log = open(os.path.join(outdir, "%s-wire.jsonl" % name), "w")
    stderr = open(os.path.join(root, "stderr"), "w+")
    proc = subprocess.Popen(a["args"], cwd=repo, env=env, stdin=subprocess.PIPE, stdout=subprocess.PIPE,
                            stderr=stderr, text=True, bufsize=1, start_new_session=True)
    c = Conn(proc, log)
    perms = []
    perm_policy = {"answer": "allow"}

    def on_request(msg):
        if msg["method"] != "session/request_permission":
            return None
        opts = msg["params"].get("options", [])
        tc = msg["params"].get("toolCall", {})
        perms.append({"kind": tc.get("kind"), "title": redact(str(tc.get("title")))[:120],
                      "locations": tc.get("locations"), "rawInput_keys": sorted((tc.get("rawInput") or {}).keys()),
                      "options": [(o.get("optionId"), o.get("kind")) for o in opts]})
        if perm_policy["answer"] == "hold":
            time.sleep(600)
        want = "allow_once"
        for o in opts:
            if o.get("kind") == want:
                return {"outcome": {"outcome": "selected", "optionId": o["optionId"]}}
        return {"outcome": {"outcome": "cancelled"}}

    c.on_request = on_request
    try:
        r = c.call("initialize", {"protocolVersion": 1, "clientCapabilities": {"fs": {"readTextFile": False, "writeTextFile": False}, "terminal": False}}, 300)
        summary["initialize"] = {"ok": "result" in r, "authMethods": (r.get("result") or {}).get("authMethods"),
                                 "agentInfo": (r.get("result") or {}).get("agentInfo"), "error": r.get("error")}
        params = {"cwd": repo, "mcpServers": []}
        if a["meta"]:
            params["_meta"] = a["meta"]
        r = c.call("session/new", params, 180)
        if "result" not in r:
            summary["session_new_error"] = json.loads(redact(json.dumps(r.get("error"))))
            raise RuntimeError("session/new failed")
        sid = r["result"]["sessionId"]
        opts = r["result"].get("configOptions") or []
        mode_opt = next((o for o in opts if o.get("category") == "mode" or o.get("id") == "mode"), None)
        summary["config_options"] = [{"id": o.get("id"), "category": o.get("category"), "current": o.get("currentValue"),
                                      "values": [v.get("value") for v in o.get("options", []) if isinstance(v, dict)]} for o in opts]
        if mode_opt:
            r = c.call("session/set_config_option", {"sessionId": sid, "configId": mode_opt["id"], "value": a["mode"]}, 60)
            after = next((o for o in (r.get("result") or {}).get("configOptions", []) if o.get("id") == mode_opt["id"]), {})
            summary["mode_pin"] = {"asked": a["mode"], "reported": after.get("currentValue"), "error": r.get("error")}
        time.sleep(2)
        summary["tree_after_session_new"] = tree(proc.pid)

        # 1. A small write: tool call kind/paths, permission, usage.
        t0 = time.time()
        r = c.call("session/prompt", {"sessionId": sid, "prompt": [{"type": "text", "text": WRITE_PROMPT}]}, 300)
        summary["write_turn"] = {"seconds": round(time.time() - t0, 1), "result": json.loads(redact(json.dumps(r.get("result")))),
                                 "error": json.loads(redact(json.dumps(r.get("error")))),
                                 "hello_txt": open(os.path.join(repo, "hello.txt")).read() if os.path.exists(os.path.join(repo, "hello.txt")) else None}
        summary["tree_during_session"] = tree(proc.pid)

        # 2. Cancel mid-command: allow the sleep, then session/cancel.
        ev, box = c.call_async("session/prompt", {"sessionId": sid, "prompt": [{"type": "text", "text": CANCEL_PROMPT}]})
        deadline = time.time() + 120
        sleeper = []
        while time.time() < deadline and not sleeper:
            time.sleep(1)
            sleeper = [p for p in tree(proc.pid) if re.search(r"(^|[ /])sleep 120", p["cmd"])]
        summary["cancel_turn"] = {"sleep_seen": sleeper}
        tc0 = time.time()
        c.notify("session/cancel", {"sessionId": sid})
        ok = ev.wait(60)
        summary["cancel_turn"].update({"ended": ok, "seconds_to_end": round(time.time() - tc0, 1),
                                       "result": json.loads(redact(json.dumps(box[0].get("result")))) if box else None,
                                       "error": json.loads(redact(json.dumps(box[0].get("error")))) if box else None})
        time.sleep(3)
        alive = [p["pid"] for p in sleeper if os.path.exists("/proc/%d" % p["pid"])]
        summary["cancel_turn"]["sleep_alive_3s_after_end"] = alive
    except Exception as e:  # noqa: BLE001 - a probe records, it doesn't recover
        summary["failure"] = "%s: %s" % (type(e).__name__, redact(str(e)))
    finally:
        summary["permissions"] = perms
        with c.lock:
            evs = list(c.events)
        kinds = {}
        for m in evs:
            u = (m.get("params") or {}).get("update") or {}
            k = u.get("sessionUpdate", m.get("method"))
            kinds[k] = kinds.get(k, 0) + 1
        summary["update_kinds"] = kinds
        summary["tool_calls"] = [{"kind": u.get("kind"), "status": u.get("status"), "locations": u.get("locations"),
                                  "title": redact(str(u.get("title")))[:120]}
                                 for u in (((m.get("params") or {}).get("update") or {}) for m in evs)
                                 if u.get("sessionUpdate") in ("tool_call", "tool_call_update") and (u.get("kind") or u.get("locations"))]
        summary["usage_updates"] = [json.loads(redact(json.dumps(u))) for u in (((m.get("params") or {}).get("update") or {}) for m in evs)
                                    if u.get("sessionUpdate") == "usage_update"][:5]
        summary["other_notifications"] = sorted({m.get("method") for m in evs if m.get("method") != "session/update"})
        tr = tree(proc.pid)
        try:
            proc.stdin.close()
        except OSError:
            pass
        try:
            proc.wait(10)
        except subprocess.TimeoutExpired:
            pass
        try:
            os.killpg(proc.pid, 9)
        except OSError:
            pass
        time.sleep(1)
        summary["left_after_stop"] = [p for p in tr if os.path.exists("/proc/%d" % p["pid"])]
        for p in summary["left_after_stop"]:
            try:
                os.kill(p["pid"], 9)
            except OSError:
                pass
        stderr.seek(0)
        summary["stderr_tail"] = redact(stderr.read()[-3000:])
        summary["config_dir_before"] = config_before
        summary["config_dir_after"] = sorted(os.path.relpath(os.path.join(dp, f), config) for dp, _, fs in os.walk(config) for f in fs)[:80]
        cred = None if env_token else os.path.join(config, ".credentials.json" if name == "claude" else "auth.json")
        if cred and os.path.exists(cred):
            with open(cred) as f:
                after = json.load(f)
            rt = (after.get("tokens") or {}).get("refresh_token") if name == "codex" else (after.get("claudeAiOauth") or {}).get("refreshToken")
            summary["copy_after_has_refresh_token"] = bool(rt)
        summary["home_after"] = sorted(os.path.relpath(os.path.join(dp, f), home) for dp, _, fs in os.walk(home) for f in fs)[:60]
        summary["owner_files_after"] = {f: sha(f) for f in a["owner_files"]}
        summary["owner_files_unchanged"] = summary["owner_files_before"] == summary["owner_files_after"]
        log.close()
        shutil.rmtree(root, ignore_errors=True)
        with open(os.path.join(outdir, "%s-summary.json" % name), "w") as f:
            json.dump(summary, f, indent=2)
        print(json.dumps({k: summary.get(k) for k in ("adapter", "failure", "mode_pin", "write_turn", "cancel_turn", "owner_files_unchanged")}, indent=1)[:3000])


if __name__ == "__main__":
    main()
