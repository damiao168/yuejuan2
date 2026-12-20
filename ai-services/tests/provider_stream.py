"""替换 DNS 和 TCP，保留真实的 HTTP/1.1 收发、分块处理和连接关闭逻辑。"""

import socket
from contextlib import contextmanager
from unittest.mock import AsyncMock, patch

import httpcore


@contextmanager
def provider_stream(status=200, body=b"{}", *, headers=b"Content-Type: application/json\r\n", read_error=None):
    addresses = [(socket.AF_INET, socket.SOCK_STREAM, 6, "", ("8.8.8.8", 443))]
    stream = AsyncMock(spec=httpcore.AsyncNetworkStream)
    stream.start_tls.return_value = stream
    head = f"HTTP/1.1 {status} Synthetic\r\n".encode() + headers + b"\r\n"
    stream.read.side_effect = [head, read_error or body, b""]
    with (
        patch("anyio.getaddrinfo", return_value=addresses) as resolve,
        patch("grading_agent.managed_model._validated_tls_context", return_value=object()),
        patch("httpcore.AnyIOBackend.connect_tcp", return_value=stream) as connect,
    ):
        yield stream
    resolve.assert_awaited_once()
    connect.assert_awaited_once_with(host="8.8.8.8", port=443)
    stream.aclose.assert_awaited_once()


def request_body(stream):
    raw = b"".join(call.args[0] for call in stream.write.await_args_list)
    head, body = raw.split(b"\r\n\r\n", 1)
    assert head.startswith(b"POST ") and raw.count(b" HTTP/1.1\r\n") == 1
    return body
