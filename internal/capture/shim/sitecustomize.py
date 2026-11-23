"""Shim di cattura di trip-sitter. Attivo solo se TRIP_SITTER_CAPTURE=<file>.

Per ogni richiesta con header x-trip-sitter-id scrive una riga JSON
{"id", "queries", "calls", "lines"} nel file. Ogni import fallito viene ignorato.
Le chiamate in uscita sono registrate anche se falliscono senza risposta
(connessione rifiutata, timeout, DNS): in quel caso status è 0 ("nessuna risposta"),
e l'eccezione viene rilanciata invariata.
"""

import json
import os
import sys
from contextvars import ContextVar

_PATH = os.environ.get("TRIP_SITTER_CAPTURE")
_LINES = os.environ.get("TRIP_SITTER_LINES")  # file JSON {"<path assoluto>": [righe]}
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
        cur = {"id": rid, "queries": [], "calls": [], "lines": {}}
        token = _cur.set(cur)
        try:
            await self.app(scope, receive, send)
        finally:
            _cur.reset(token)
            if rid:
                lines = {k: sorted(v) for k, v in cur["lines"].items()}
                with open(_PATH, "a") as f:
                    f.write(json.dumps({"id": rid, "queries": cur["queries"], "calls": cur["calls"], "lines": lines}) + "\n")


def _patch_httpx():
    import httpx

    send, asend = httpx.Client.send, httpx.AsyncClient.send

    def _send(self, request, **kw):
        try:
            resp = send(self, request, **kw)
        except Exception:
            _record_call(request.method, str(request.url), 0)  # 0 = nessuna risposta
            raise
        _record_call(request.method, str(request.url), resp.status_code)
        return resp

    async def _asend(self, request, **kw):
        try:
            resp = await asend(self, request, **kw)
        except Exception:
            _record_call(request.method, str(request.url), 0)  # 0 = nessuna risposta
            raise
        _record_call(request.method, str(request.url), resp.status_code)
        return resp

    httpx.Client.send = _send
    httpx.AsyncClient.send = _asend


def _patch_requests():
    import requests

    send = requests.Session.send

    def _send(self, request, **kw):
        try:
            resp = send(self, request, **kw)
        except Exception:
            _record_call(request.method, request.url, 0)  # 0 = nessuna risposta
            raise
        _record_call(request.method, request.url, resp.status_code)
        return resp

    requests.Session.send = _send


def _patch_lines():
    if not _LINES or not hasattr(sys, "monitoring"):
        return
    with open(_LINES) as f:
        watched = {os.path.realpath(k): (k, set(v)) for k, v in json.load(f).items()}
    mon = sys.monitoring
    # shortcut: LINE globale con DISABLE sui file non osservati; se pesa, set_local_events sui code object dei file cambiati
    try:
        mon.use_tool_id(mon.COVERAGE_ID, "trip-sitter")
    except ValueError:  # tool già occupato (es. coverage): si salta
        return
    seen = {}  # co_filename -> voce di watched, o None

    def _line(code, line):
        try:
            if code.co_filename not in seen:
                seen[code.co_filename] = watched.get(os.path.realpath(code.co_filename))
            hit = seen[code.co_filename]
            if hit is None:
                return mon.DISABLE
            cur = _cur.get()
            if cur is not None and line in hit[1]:
                cur["lines"].setdefault(hit[0], set()).add(line)
        except Exception:
            pass  # un errore qui non deve rompere il codice dell'app

    mon.register_callback(mon.COVERAGE_ID, mon.events.LINE, _line)
    mon.set_events(mon.COVERAGE_ID, mon.events.LINE)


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
    for _patch in (_patch_httpx, _patch_requests, _patch_lines):
        try:
            _patch()
        except Exception:
            pass
