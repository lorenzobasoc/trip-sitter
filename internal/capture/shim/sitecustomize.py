"""Shim di cattura di trip-sitter. Attivo solo se TRIP_SITTER_CAPTURE=<file>.

Per ogni richiesta con header x-trip-sitter-id scrive una riga JSON
{"id", "queries", "calls"} nel file. Ogni import fallito viene ignorato.
"""

import json
import os
from contextvars import ContextVar

_PATH = os.environ.get("TRIP_SITTER_CAPTURE")
_cur = ContextVar("trip_sitter_cur", default=None)


def _record_call(method, url, status):
    cur = _cur.get()
    if cur is not None:
        cur["calls"].append({"method": method, "url": url, "status": status})


def _on_sql(conn, cursor, statement, parameters, context, executemany):
    cur = _cur.get()
    if cur is not None:
        cur["queries"].append(statement)


class _Capture:
    def __init__(self, app):
        self.app = app

    async def __call__(self, scope, receive, send):
        if scope["type"] != "http":
            return await self.app(scope, receive, send)
        rid = dict(scope["headers"]).get(b"x-trip-sitter-id", b"").decode()
        cur = {"id": rid, "queries": [], "calls": []}
        token = _cur.set(cur)
        try:
            await self.app(scope, receive, send)
        finally:
            _cur.reset(token)
            if rid:
                with open(_PATH, "a") as f:
                    f.write(json.dumps({"id": rid, "queries": cur["queries"], "calls": cur["calls"]}) + "\n")


def _patch_httpx():
    import httpx

    send, asend = httpx.Client.send, httpx.AsyncClient.send

    def _send(self, request, **kw):
        resp = send(self, request, **kw)
        _record_call(request.method, str(request.url), resp.status_code)
        return resp

    async def _asend(self, request, **kw):
        resp = await asend(self, request, **kw)
        _record_call(request.method, str(request.url), resp.status_code)
        return resp

    httpx.Client.send = _send
    httpx.AsyncClient.send = _asend


def _patch_requests():
    import requests

    send = requests.Session.send

    def _send(self, request, **kw):
        resp = send(self, request, **kw)
        _record_call(request.method, request.url, resp.status_code)
        return resp

    requests.Session.send = _send


if _PATH:
    try:
        from fastapi import FastAPI

        _init = FastAPI.__init__

        def _patched_init(self, *a, **kw):
            _init(self, *a, **kw)
            self.add_middleware(_Capture)

        FastAPI.__init__ = _patched_init
    except Exception:
        pass
    try:
        from sqlalchemy import event
        from sqlalchemy.engine import Engine

        event.listen(Engine, "before_cursor_execute", _on_sql)
    except Exception:
        pass
    for _patch in (_patch_httpx, _patch_requests):
        try:
            _patch()
        except Exception:
            pass
