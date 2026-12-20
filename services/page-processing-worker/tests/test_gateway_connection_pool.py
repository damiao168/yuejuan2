from __future__ import annotations

import threading
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from urllib import error, request

import pytest
from edugrade_worker_runtime import read_file_response
from edugrade_worker_runtime.gateway import open_gateway_request

BODY = b"synthetic-response"


class GatewayFixture(BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"

    def handle(self):
        try:
            super().handle()
        except ConnectionResetError:
            # Windows 关闭未读完的响应时，服务端会收到连接重置。
            pass

    def log_message(self, _format, *_args):
        pass

    def do_GET(self):
        with self.server.lock:
            self.server.requests.append((self.path, self.client_address[1]))
        if self.path == "/control-error":
            self.send_response(503)
            self.send_header("Retry-After", "2")
        else:
            self.send_response(200)
        self.send_header("Content-Length", str(len(BODY) + (1 if self.path == "/short" else 0)))
        self.end_headers()
        self.wfile.write(BODY)
        if self.path == "/short":
            self.close_connection = True

    def do_POST(self):
        self.rfile.read(int(self.headers["Content-Length"]))
        self.do_GET()


@pytest.fixture
def gateway(monkeypatch):
    monkeypatch.setenv("NO_PROXY", "127.0.0.1")
    server = ThreadingHTTPServer(("127.0.0.1", 0), GatewayFixture)
    server.lock = threading.Lock()
    server.requests = []
    thread = threading.Thread(target=server.serve_forever, kwargs={"poll_interval": 0.01}, daemon=True)
    thread.start()
    try:
        yield server, f"http://127.0.0.1:{server.server_port}"
    finally:
        server.shutdown()
        server.server_close()
        thread.join(5)


def test_full_responses_reuse_the_same_connection(gateway):
    server, base = gateway
    for _ in range(3):
        with open_gateway_request(request.Request(base + "/ordinary"), timeout=2) as response:
            assert response.read(len(BODY) + 1) == BODY
    assert len(server.requests) == 3
    assert len({port for _, port in server.requests}) == 1


def test_bounded_pool_releases_connections_after_unread_bodies(gateway):
    server, base = gateway
    call = request.Request(base + "/ordinary")
    # 八份响应在调用方尚未读取时仍占用名额。第九次先等待，提前关闭任意一份后即可继续。
    held = [open_gateway_request(call, timeout=2) for _ in range(8)]
    try:
        assert len({port for _, port in server.requests}) == 8
        with pytest.raises(error.URLError, match="gateway request failed"):
            open_gateway_request(call, timeout=0.2)
        assert len(server.requests) == 8
        held.pop().close()
        with open_gateway_request(call, timeout=2) as response:
            assert response.read() == BODY
        assert len(server.requests) == 9
    finally:
        for response in held:
            response.close()


def test_error_and_truncated_responses_release_pool_slots_without_retry(gateway):
    server, base = gateway
    command = request.Request(base + "/control-error", method="POST", data=b"{}")
    for _ in range(9):
        with pytest.raises(error.HTTPError) as caught:
            open_gateway_request(command, timeout=2)
        with caught.value as response:
            assert response.code == 503
            assert response.headers["Retry-After"] == "2"
    with (
        open_gateway_request(request.Request(base + "/short"), timeout=2) as response,
        pytest.raises(ConnectionError, match="ended before Content-Length"),
    ):
        read_file_response(response, 256)
    with open_gateway_request(request.Request(base + "/ordinary"), timeout=2) as response:
        assert response.read() == BODY
    assert [path for path, _ in server.requests] == ["/control-error"] * 9 + ["/short", "/ordinary"]
