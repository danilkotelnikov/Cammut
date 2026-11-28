#!/usr/bin/env python3
"""agy-llm-bridge.py: OpenAI-compatible local bridge backed by the documented Antigravity CLI (`agy`).

Allows Hindsight (or Cammut's LLM gateway) to call models from your Antigravity subscription
quota (for example `gemini-3.8-flash-medium`, `gemini-3.8-flash-low`, `gemini-4-hydrogen-medium`)
through standard `POST /v1/chat/completions` and `GET /v1/models` endpoints.

Standard library only. Binds strictly to loopback (default 127.0.0.1:18889) and requires
a Bearer token from --token-file or AGY_BRIDGE_TOKEN (never logged or printed).
"""
from __future__ import annotations

import argparse
import hmac
import http.server
import json
import os
import re
import shlex
import shutil
import socketserver
import subprocess
import sys
import tempfile
import threading
import time
import uuid
from typing import Any

MODEL_RE = re.compile(r"^[A-Za-z0-9][A-Za-z0-9._:/@+-]{0,127}$")
MAX_BODY_BYTES = 4 * 1024 * 1024
DIRECT_PROMPT_LIMIT = 20000


def _flatten_content(content: Any) -> str:
    if isinstance(content, str):
        return content
    if isinstance(content, list):
        parts = []
        for item in content:
            if isinstance(item, str):
                parts.append(item)
            elif isinstance(item, dict) and item.get("type") == "text":
                parts.append(str(item.get("text", "")))
        return "\n".join(p for p in parts if p)
    return str(content or "")


def format_messages(messages: list[dict[str, Any]], json_object: bool = False) -> str:
    blocks = []
    for msg in messages:
        role = str(msg.get("role", "user")).upper()
        text = _flatten_content(msg.get("content", "")).strip()
        if text:
            blocks.append(f"[{role}]\n{text}")
    prompt = "\n\n".join(blocks).strip()
    if json_object:
        prompt += "\n\nRespond with a single valid JSON object only, without markdown fences or extra prose."
    return prompt


def strip_json_fence(text: str) -> str:
    s = text.strip()
    m = re.match(r"^```(?:json)?\s*\n(.*?)\n```$", s, flags=re.S | re.I)
    if m:
        return m.group(1).strip()
    # Fallback: if model printed fenced json followed by raw json or prose, extract first valid JSON object
    if not s.startswith("{"):
        start = s.find("{")
        end = s.rfind("}")
        if start != -1 and end > start:
            cand = s[start : end + 1]
            try:
                json.loads(cand)
                return cand
            except ValueError:
                pass
    return s


class AgyRunner:
    def __init__(self, agy_bin: str, default_model: str, timeout: int, max_concurrent: int):
        self.agy_cmd = [
            t[1:-1] if len(t) >= 2 and t[0] == t[-1] and t[0] in "\"'" else t
            for t in shlex.split(agy_bin, posix=(os.name != "nt"))
        ]
        self.default_model = default_model
        self.timeout = timeout
        self.sem = threading.BoundedSemaphore(max(1, max_concurrent))
        self._models_cache: tuple[float, list[str]] = (0.0, [])
        self._models_lock = threading.Lock()

    def list_models(self) -> list[str]:
        now = time.time()
        with self._models_lock:
            if now - self._models_cache[0] < 300 and self._models_cache[1]:
                return list(self._models_cache[1])
        try:
            r = subprocess.run(
                self.agy_cmd + ["models"],
                capture_output=True,
                text=True,
                encoding="utf-8",
                errors="replace",
                timeout=20,
            )
            ids = []
            if r.returncode == 0:
                for line in r.stdout.splitlines():
                    tok = line.strip().split("\t", 1)[0].strip()
                    if tok and MODEL_RE.match(tok) and not tok.lower().startswith("fetching"):
                        ids.append(tok)
            if not ids:
                ids = [self.default_model]
        except (OSError, subprocess.TimeoutExpired):
            ids = [self.default_model]
        with self._models_lock:
            self._models_cache = (now, ids)
        return list(ids)

    def complete(self, model: str, messages: list[dict[str, Any]], response_format: dict[str, Any] | None) -> dict[str, Any]:
        chosen = (model or self.default_model).strip()
        if chosen.startswith("agy/"):
            chosen = chosen[4:]
        if not MODEL_RE.match(chosen):
            raise ValueError("invalid model identifier")

        rf_type = (response_format or {}).get("type") if isinstance(response_format, dict) else None
        schema_obj = None
        if rf_type == "json_schema":
            js_spec = (response_format or {}).get("json_schema") or {}
            schema_obj = js_spec.get("schema") if isinstance(js_spec, dict) else None

        prompt = format_messages(messages, json_object=(rf_type == "json_object"))
        if not prompt:
            raise ValueError("messages must contain non-empty text")

        schema_path = None
        prompt_path = None
        try:
            cmd = self.agy_cmd + [
                "--model",
                chosen,
                "--disable-slash-commands",
                "--output-format",
                "json",
            ]
            if schema_obj is not None:
                with tempfile.NamedTemporaryFile("w", suffix=".json", delete=False, encoding="utf-8") as sf:
                    json.dump(schema_obj, sf)
                    schema_path = sf.name
                cmd += ["--json-schema", schema_path]

            if len(prompt) <= DIRECT_PROMPT_LIMIT:
                cmd.append(f"-p={prompt}")
            else:
                with tempfile.NamedTemporaryFile("w", suffix=".txt", delete=False, encoding="utf-8") as pf:
                    pf.write(prompt)
                    prompt_path = pf.name
                cmd.append(f"-p=Read {prompt_path} and follow every instruction inside it verbatim.")

            with self.sem:
                r = subprocess.run(
                    cmd,
                    capture_output=True,
                    text=True,
                    encoding="utf-8",
                    errors="replace",
                    timeout=self.timeout,
                )
            if r.returncode != 0:
                err_tail = (r.stderr or r.stdout or "").strip()[-400:]
                raise RuntimeError(f"agy exited with code {r.returncode}: {err_tail}")

            raw = r.stdout.strip()
            data = json.loads(raw) if raw.startswith("{") else {"response": raw}
            if data.get("status") and str(data.get("status")).upper() != "SUCCESS":
                raise RuntimeError(f"agy returned status {data.get('status')}")

            if schema_obj is not None and data.get("structured_output") is not None:
                content = json.dumps(data["structured_output"], ensure_ascii=False)
            else:
                content = str(data.get("response", ""))
                if rf_type in ("json_object", "json_schema"):
                    content = strip_json_fence(content)

            usage_in = data.get("usage") if isinstance(data.get("usage"), dict) else {}
            pt = int(usage_in.get("input_tokens") or 0)
            ct = int(usage_in.get("output_tokens") or 0)
            tt = int(usage_in.get("total_tokens") or (pt + ct))
            return {
                "id": "chatcmpl-" + uuid.uuid4().hex[:24],
                "object": "chat.completion",
                "created": int(time.time()),
                "model": chosen,
                "choices": [
                    {
                        "index": 0,
                        "message": {"role": "assistant", "content": content},
                        "finish_reason": "stop",
                    }
                ],
                "usage": {"prompt_tokens": pt, "completion_tokens": ct, "total_tokens": tt},
            }
        finally:
            for p in (schema_path, prompt_path):
                if p and os.path.exists(p):
                    try:
                        os.unlink(p)
                    except OSError:
                        pass


class ThreadingHTTPServer(socketserver.ThreadingMixIn, http.server.HTTPServer):
    daemon_threads = True
    allow_reuse_address = True


def make_handler(runner: AgyRunner, token: str):
    class Handler(http.server.BaseHTTPRequestHandler):
        protocol_version = "HTTP/1.1"

        def log_message(self, fmt: str, *args: Any) -> None:
            sys.stderr.write(f"[agy-bridge] {self.address_string()} - {fmt % args}\n")

        def _send_json(self, code: int, payload: dict[str, Any]) -> None:
            body = json.dumps(payload, ensure_ascii=False).encode("utf-8")
            self.send_response(code)
            self.send_header("Content-Type", "application/json; charset=utf-8")
            self.send_header("Content-Length", str(len(body)))
            self.end_headers()
            self.wfile.write(body)

        def _authorized(self) -> bool:
            if not token:
                return True
            auth = self.headers.get("Authorization", "")
            if not auth.startswith("Bearer "):
                return False
            return hmac.compare_digest(auth[7:].strip(), token)

        def do_GET(self) -> None:
            path = self.path.split("?", 1)[0]
            if path == "/healthz":
                self._send_json(200, {"ok": True, "default_model": runner.default_model})
                return
            if not self._authorized():
                self._send_json(401, {"error": {"message": "unauthorized", "type": "authentication_error"}})
                return
            if path in ("/v1/models", "/models"):
                models = runner.list_models()
                self._send_json(
                    200,
                    {
                        "object": "list",
                        "data": [{"id": m, "object": "model", "owned_by": "antigravity"} for m in models],
                    },
                )
                return
            self._send_json(404, {"error": {"message": "not found", "type": "invalid_request_error"}})

        def do_POST(self) -> None:
            path = self.path.split("?", 1)[0]
            if not self._authorized():
                self._send_json(401, {"error": {"message": "unauthorized", "type": "authentication_error"}})
                return
            if path not in ("/v1/chat/completions", "/chat/completions"):
                self._send_json(404, {"error": {"message": "not found", "type": "invalid_request_error"}})
                return
            try:
                clen = int(self.headers.get("Content-Length", "0"))
            except ValueError:
                self._send_json(400, {"error": {"message": "invalid Content-Length", "type": "invalid_request_error"}})
                return
            if clen <= 0 or clen > MAX_BODY_BYTES:
                self._send_json(413, {"error": {"message": "request body empty or too large", "type": "invalid_request_error"}})
                return
            raw = self.rfile.read(clen)
            try:
                req = json.loads(raw.decode("utf-8"))
            except (UnicodeDecodeError, ValueError):
                self._send_json(400, {"error": {"message": "invalid JSON body", "type": "invalid_request_error"}})
                return
            if not isinstance(req, dict) or not isinstance(req.get("messages"), list):
                self._send_json(400, {"error": {"message": "messages array is required", "type": "invalid_request_error"}})
                return
            if req.get("stream"):
                self._send_json(400, {"error": {"message": "streaming is not supported by agy-llm-bridge", "type": "invalid_request_error"}})
                return
            try:
                res = runner.complete(
                    model=str(req.get("model") or runner.default_model),
                    messages=req["messages"],
                    response_format=req.get("response_format"),
                )
                self._send_json(200, res)
            except ValueError as exc:
                self._send_json(400, {"error": {"message": str(exc), "type": "invalid_request_error"}})
            except subprocess.TimeoutExpired:
                self._send_json(504, {"error": {"message": "agy CLI timed out", "type": "timeout_error"}})
            except Exception as exc:
                self._send_json(502, {"error": {"message": str(exc), "type": "upstream_error"}})

    return Handler


def read_token(token_file: str | None) -> str:
    if token_file:
        with open(token_file, encoding="utf-8") as f:
            return f.read().strip()
    return os.environ.get("AGY_BRIDGE_TOKEN", "").strip()


def main(argv: list[str] | None = None) -> int:
    p = argparse.ArgumentParser(description="OpenAI-compatible loopback bridge backed by Antigravity CLI (agy).")
    p.add_argument("--host", default="127.0.0.1", help="Bind address (default 127.0.0.1)")
    p.add_argument("--port", type=int, default=18889, help="Bind port (default 18889)")
    p.add_argument("--agy-bin", default=shutil.which("agy.exe") or shutil.which("agy") or "agy.exe", help="Path to agy executable")
    p.add_argument("--default-model", default="gemini-3.8-flash-medium", help="Default agy model when request omits model")
    p.add_argument("--timeout", type=int, default=150, help="Per-call timeout in seconds (default 150)")
    p.add_argument("--max-concurrent", type=int, default=2, help="Max parallel agy calls (default 2)")
    p.add_argument("--token-file", default=None, help="Path to file holding the Bearer token")
    args = p.parse_args(argv)

    if args.host not in ("127.0.0.1", "localhost", "::1"):
        sys.stderr.write("ERROR: agy-llm-bridge binds to loopback only (127.0.0.1 / localhost / ::1)\n")
        return 2
    token = read_token(args.token_file)
    if not token:
        sys.stderr.write("ERROR: provide a Bearer token via --token-file or AGY_BRIDGE_TOKEN\n")
        return 2

    runner = AgyRunner(args.agy_bin, args.default_model, args.timeout, args.max_concurrent)
    srv = ThreadingHTTPServer((args.host, args.port), make_handler(runner, token))
    sys.stdout.write(f"agy-llm-bridge listening on http://{args.host}:{args.port}/v1 (default_model={args.default_model})\n")
    sys.stdout.flush()
    try:
        srv.serve_forever()
    except KeyboardInterrupt:
        pass
    finally:
        srv.server_close()
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
