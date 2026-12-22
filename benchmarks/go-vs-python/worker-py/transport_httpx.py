"""The same interface over httpx."""

from __future__ import annotations

import ssl
from collections.abc import AsyncIterator
from contextlib import asynccontextmanager

import httpx


class HttpError(Exception):
    pass


class Response:
    __slots__ = ("_r", "status")

    def __init__(self, r: httpx.Response):
        self._r = r
        self.status = r.status_code

    def header(self, name: str) -> str:
        return str(self._r.headers.get(name, ""))

    async def chunks(self) -> AsyncIterator[bytes]:
        async for c in self._r.aiter_raw():
            yield c

    async def body(self, limit: int) -> bytes:
        parts = []
        size = 0
        async for c in self.chunks():
            size += len(c)
            if size > limit:
                raise HttpError("response too large")
            parts.append(c)
        return b"".join(parts)


class Client:
    """One httpx client per agent.

    httpx scans its whole connection pool on every request, so one client shared by hundreds of
    agents, each holding a long poll, spends almost all its time in that scan.
    """

    def __init__(self, base: str, ssl_context: ssl.SSLContext | None = None):
        self._base = base
        self._ssl = ssl_context or httpx.create_ssl_context()  # slow to build, so shared
        self._children: list[Client] = []
        self._c = httpx.AsyncClient(
            base_url=base,
            follow_redirects=False,
            trust_env=False,
            verify=self._ssl,
            timeout=None,
            limits=httpx.Limits(max_connections=None, max_keepalive_connections=8),
        )

    def for_agent(self) -> Client:
        c = Client(self._base, self._ssl)
        self._children.append(c)
        return c

    @asynccontextmanager
    async def request(
        self, method: str, path: str, token: str | None = None, body: bytes | None = None
    ) -> AsyncIterator[Response]:
        headers = {} if token is None else {"Authorization": f"Bearer {token}"}
        if body is not None:
            headers["Content-Type"] = "application/json"
        try:
            async with self._c.stream(method, path, headers=headers, content=body) as r:
                yield Response(r)
        except httpx.HTTPError as e:
            raise HttpError(type(e).__name__) from e

    async def close(self) -> None:
        for c in (self, *self._children):
            await c._c.aclose()
