"""A small HTTP/1.1 client over asyncio streams: keep-alive, chunked bodies, size limits."""

from __future__ import annotations

import asyncio
from collections.abc import AsyncIterator
from contextlib import asynccontextmanager
from urllib.parse import urlsplit


class HttpError(Exception):
    pass


class Response:
    __slots__ = ("_chunked", "_left", "_reader", "complete", "headers", "status")

    def __init__(self, reader: asyncio.StreamReader, status: int, headers: dict[bytes, bytes]):
        self._reader = reader
        self.status = status
        self.headers = headers
        self._chunked = headers.get(b"transfer-encoding", b"").lower() == b"chunked"
        self._left = int(headers.get(b"content-length", b"0"))
        self.complete = False

    def header(self, name: str) -> str:
        return self.headers.get(name.lower().encode(), b"").decode("latin-1")

    async def chunks(self) -> AsyncIterator[bytes]:
        r = self._reader
        if self._chunked:
            while True:
                size = int((await r.readuntil(b"\r\n")).split(b";")[0], 16)
                data = await r.readexactly(size + 2)
                if size == 0:
                    self.complete = True
                    return
                yield data[:-2]
        while self._left > 0:
            data = await r.read(min(self._left, 65536))
            if not data:
                raise HttpError("connection closed early")
            self._left -= len(data)
            yield data
        self.complete = True

    async def body(self, limit: int) -> bytes:
        parts = []
        size = 0
        async for c in self.chunks():
            size += len(c)
            if size > limit:
                raise HttpError("response too large")
            parts.append(c)
        return b"".join(parts)


type Conn = tuple[asyncio.StreamReader, asyncio.StreamWriter]


class Client:
    def __init__(self, base: str):
        u = urlsplit(base)
        self._host = u.hostname or ""
        self._port = u.port or 80
        self._host_header = f"{self._host}:{self._port}"
        self._idle: list[Conn] = []

    def for_agent(self) -> Client:
        return self  # taking an idle connection is constant time, so one pool serves everyone

    @asynccontextmanager
    async def request(
        self, method: str, path: str, token: str | None = None, body: bytes | None = None
    ) -> AsyncIterator[Response]:
        head = f"{method} {path} HTTP/1.1\r\nHost: {self._host_header}\r\n"
        if token is not None:
            head += f"Authorization: Bearer {token}\r\n"
        if body is not None:
            head += f"Content-Type: application/json\r\nContent-Length: {len(body)}\r\n"
        conn = None
        while self._idle and conn is None:
            conn = self._idle.pop()
            if conn[0].at_eof() or conn[1].is_closing():
                conn[1].close()
                conn = None
        keep = False
        try:
            if conn is None:
                conn = await asyncio.open_connection(self._host, self._port)
            reader, writer = conn
            writer.write(head.encode() + b"\r\n" + (body or b""))
            await writer.drain()
            lines = (await reader.readuntil(b"\r\n\r\n")).split(b"\r\n")
            headers = {}
            for line in lines[1:-2]:
                k, _, v = line.partition(b":")
                headers[k.lower()] = v.strip()
            resp = Response(reader, int(lines[0].split(b" ", 2)[1]), headers)
            yield resp
            keep = resp.complete and headers.get(b"connection", b"").lower() != b"close"
        except (OSError, EOFError, ValueError, asyncio.LimitOverrunError) as e:
            raise HttpError(type(e).__name__) from e
        finally:
            if conn is not None:
                if keep:
                    self._idle.append(conn)
                else:
                    conn[1].close()

    async def close(self) -> None:
        for _, w in self._idle:
            w.close()
