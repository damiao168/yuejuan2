"""用回环合成上游验证 Nginx 的转发及请求大小边界。"""

from __future__ import annotations

import argparse
import http.client
import json
import os
import re
import socket
import subprocess
import tempfile
import threading
import time
from concurrent.futures import ThreadPoolExecutor
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path

CONFIG_DIR = Path(__file__).resolve().parents[1]
REDIRECT_LOCATIONS = {
    "edugrade_web": "http://edugrade_web/front-landing",
    "story056_web": "http://story056_web/front-landing",
    "story060_web": "http://story060_web/front-landing",
}


class EchoUpstream(BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"
    disable_nagle_algorithm = True
    finish_stream = threading.Event()
    held_request_started = threading.Event()
    release_held_request = threading.Event()

    def handle(self) -> None:
        try:
            super().handle()
        except (ConnectionAbortedError, ConnectionResetError):
            # 代理超时或退出时，可能在合成上游等待下一次请求时关闭连接。
            pass

    def do_GET(self) -> None:
        if self.headers.get("X-Proxy-Test-Hold") == "yes":
            self.held_request_started.set()
            if not self.release_held_request.wait(4):
                self.send_error(504)
                return
        if self.headers.get("X-Proxy-Test-Rate-Limit") == "upstream":
            payload = b'{"error":{"code":"application_limit"}}'
            self.send_response(429)
            self.send_header("Content-Type", "application/json")
            self.send_header("Content-Length", str(len(payload)))
            self.send_header("Retry-After", "7")
            self.end_headers()
            self.wfile.write(payload)
            return
        if stream_mode := self.headers.get("X-Proxy-Test-Stream"):
            self.write_test_stream(stream_mode)
            return
        if delay := self.headers.get("X-Proxy-Test-Delay"):
            time.sleep(float(delay))
        if self.path == "/front-redirect":
            # 合成上游只接受三份配置的固定内部 authority；不能把请求 Host 原样拼入 Location。
            location = REDIRECT_LOCATIONS.get(self.headers.get("Host", ""))
            if location is None:
                self.send_response(400)
                self.send_header("Content-Length", "0")
                self.end_headers()
                return
            self.send_response(302)
            self.send_header("Location", location)
            self.send_header("Content-Length", "0")
            self.end_headers()
            return
        payload = json.dumps({"method": self.command, "path": self.path, "headers": dict(self.headers),
                              "http_version": self.request_version}).encode()
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(payload)))
        self.end_headers()
        try:
            self.wfile.write(payload)
        except OSError:
            # 短超时用例会在合成上游答复前关闭连接。
            pass

    def write_test_stream(self, stream_mode: str) -> None:
        self.send_response(200)
        self.send_header("Content-Type", "text/event-stream")
        # 合成 SSE 用连接关闭标记正文结束，普通响应使用 Content-Length 才能复用连接。
        self.send_header("Connection", "close")
        self.end_headers()
        try:
            self.wfile.write(b"data: first\n\n")
            self.wfile.flush()
            self.finish_stream.wait(3)
            if stream_mode == "query-timeout":
                # 按 60 秒映射为 300 毫秒的同一比例模拟网关 30 秒后返回超时事件。
                time.sleep(0.15)
                self.wfile.write(b'event: error\ndata: {"code":"query_timeout"}\n\n')
            else:
                self.wfile.write(b"data: second\n\n")
        except OSError:
            pass

    def do_POST(self) -> None:
        remaining = int(self.headers["Content-Length"])
        while remaining:
            chunk = self.rfile.read(min(remaining, 64 * 1024))
            if not chunk:
                self.send_error(400)
                return
            remaining -= len(chunk)
        self.do_GET()

    do_PUT = do_POST
    do_PATCH = do_POST

    def log_message(self, *_: object) -> None:
        pass


class EchoServer(ThreadingHTTPServer):
    accepted_connections = 0

    def get_request(self) -> tuple[socket.socket, tuple[str, int]]:
        connection, address = super().get_request()
        self.accepted_connections += 1
        return connection, address


def request(port: int, path: str, host: str, extra_headers: dict[str, str] | None = None,
            *, method: str = "GET") -> tuple[int, dict[str, str], bytes]:
    connection = http.client.HTTPConnection("127.0.0.1", port, timeout=5)
    try:
        connection.request(method, path, headers={
            "Host": host,
            "X-Forwarded-Host": "forged.example",
            "Forwarded": 'host="forged.example";proto=https',
            **(extra_headers or {}),
        })
        response = connection.getresponse()
        return response.status, dict(response.getheaders()), response.read()
    finally:
        connection.close()


def check_keepalive(port: int, upstream: EchoServer) -> list[dict[str, object]]:
    cases = []
    for path, upstream_host in (("/api/echo", "edugrade_api"), ("/ui-test", "edugrade_web")):
        requests = 1000
        start = upstream.accepted_connections
        # 每次主动关闭客户端连接，只统计合成上游的 accept，直接验证代理上游复用。
        for _ in range(requests):
            status, _, body = request(port, path, "localhost", {"Connection": "close"})
            assert status == 200, (path, status)
            captured = json.loads(body)
            forwarded = {key.lower(): value for key, value in captured["headers"].items()}
            assert captured["http_version"] == "HTTP/1.1", captured
            assert forwarded["host"] == upstream_host and "connection" not in forwarded, captured
            if path.startswith("/api/"):
                # 按低于生产额度的频率发送，避免把突发限流误算成连接复用失败。
                time.sleep(0.01)
        accepts = upstream.accepted_connections - start
        assert 1 <= accepts <= 64, (path, requests, accepts)
        cases.append({"path": path, "requests": requests, "upstream_tcp_accepts": accepts})
    return cases


def check_request_sizes(port: int) -> list[dict[str, object]]:
    mib = 1024 * 1024
    routes = [
        ("POST", "/api/v1/files?purpose=paper", 110, 5),
        ("POST", "/api/v1/files/id", 4, 0),
        ("PUT", "/api/v1/capture/uploads/test/chunks", 5, 5),
        ("PUT", "/api/v1/capture/uploads/test/chunks/extra", 4, 0),
        ("POST", "/api/v1/ai-chat/completions", 14, 14),
        ("POST", "/api/v1/ai-chat/completions/stream", 14, 5),
        ("POST", "/api/v1/school-assistant/conversations/stream", 14, 5),
        ("POST", "/api/v1/school-assistant/conversations/stream/extra", 4, 0),
        ("POST", "/api/v1/exams/test/answer-sheet-page-order", 20, 20),
        ("POST", "/api/v1/exams/test/answer-sheet-page-order/extra", 4, 0),
        ("POST", "/api/echo", 4, 4),
    ]
    cases = []
    path = "/api/v1/capture/uploads/test/chunks"
    connection = http.client.HTTPConnection("127.0.0.1", port, timeout=10)
    try:
        connection.request("POST", path, body=b"invalid method")
        response = connection.getresponse()
        response.read()
        assert response.status == 405, (path, response.status)
        cases.append({"path": path, "method": "POST", "status": 405})
    finally:
        connection.close()
    for method, path, limit, accepted in routes:
        sizes = [(limit * mib + 1, 413)]
        if accepted:
            sizes.append((accepted * mib, 200))
        for size, expected in sizes:
            with_request_body = expected == 200
            connection = http.client.HTTPConnection("127.0.0.1", port, timeout=10)
            try:
                connection.putrequest(method, path)
                connection.putheader("Content-Length", str(size))
                connection.putheader("X-Forwarded-Host", "forged.example")
                connection.putheader("Forwarded", "host=forged.example")
                # 拒绝路径只发声明长度，确认 Nginx 413 无需等待或缓冲请求体。
                connection.endheaders(b"\0" * size if with_request_body else None)
                response = connection.getresponse()
                body = response.read()
                assert response.status == expected, (path, size, response.status, expected)
                assert response.getheader("X-Frame-Options") == "DENY"
                if with_request_body:
                    captured = json.loads(body)
                    headers = {key.lower(): value for key, value in captured["headers"].items()}
                    assert captured["path"] == path and headers["host"] == "edugrade_api", captured
                    assert headers["content-length"] == str(size), captured
                    assert "x-forwarded-host" not in headers and "forwarded" not in headers, captured
                cases.append({"path": path, "method": method, "size": size, "status": expected})
            finally:
                connection.close()
    return cases


def check_timeout_profiles(port: int) -> list[dict[str, object]]:
    managed_config = "/api/v1/platform/model-api-configs/12345678-abcd-1234-abcd-1234567890ab"
    routes = [
        ("GET", "/api/echo", 0.65, 504),
        # 退役路由不能再延长代理期限。回执和材料许可仍使用普通超时。
        ("POST", "/api/v1/internal/subjective-grading/runs/test/execute", 0.65, 504),
        ("POST", "/api/v1/internal/subjective-grading/runs/test/result", 0.65, 504),
        ("POST", "/api/v1/internal/subjective-grading/runs/test/material-permits/permit/record", 0.65, 504),
        ("POST", "/api/v1/internal/subjective-grading/runs/test/execute/extra", 0.65, 504),
        ("POST", "/api/v1/answer-segments/test/subjective-ai-grade", 0.65, 200),
        ("POST", "/api/v1/paper-imports/test/rubric-draft", 0.65, 200),
        ("POST", "/api/v1/exams/test/questions/test/rubric-draft", 0.65, 200),
        ("POST", "/api/v1/exams/test/questions/test/rubric-draft-jobs", 0.65, 504),
        ("POST", "/api/v1/exams/test/grading-ai-plan/probe", 0.65, 200),
        ("POST", "/api/v1/platform/grading-model-selection/probe", 0.65, 200),
        ("POST", "/api/v1/platform/model-api-configs/test/probe", 0.65, 200),
        ("PATCH", managed_config + "?tenant_id=test", 0.65, 200),
        ("PATCH", managed_config, 1.45, 504),
        ("POST", "/api/v1/platform/model-api-configs/validate", 0.65, 504),
        ("POST", "/api/v1/exams/test/answer-sheet-template-library/resolve", 0.65, 200),
        ("POST", "/api/v1/answer-sheet-templates/test/analyze-page", 0.65, 200),
        ("POST", "/api/v1/answer-sheet-templates/test/analyze-page", 1.45, 504),
        ("POST", "/api/v1/school-assistant/conversations/stream", 1.9, 200),
        ("POST", "/api/v1/school-assistant/conversations/stream", 2.25, 504),
        ("POST", "/api/v1/school-assistant/conversations/stream/extra", 0.65, 504),
        ("POST", "/api/v1/school-assistant/queries/stream", 0.65, 504),
        ("POST", "/api/v1/ai-chat/completions", 1.45, 200),
        ("POST", "/api/v1/ai-chat/completions/stream", 2.9, 200),
        ("POST", "/api/v1/exams/test/answer-sheet-page-order", 2.1, 200),
        ("POST", "/api/v1/exams/test/answer-sheet-page-order", 2.9, 504),
        ("POST", "/api/v1/exams/test/answer-sheet-page-order/extra", 0.65, 504),
        ("POST", "/api/v1/files", 0.65, 200),
        ("GET", "/api/v1/files/test/download", 0.65, 200),
        ("POST", "/api/v1/capture/uploads/test/complete", 1.45, 200),
        ("POST", "/api/v1/capture/uploads/test/complete", 1.9, 504),
        ("GET", "/api/v1/answer-sheet-templates/test/print-source", 0.65, 200),
        ("POST", "/api/v1/answer-sheet-templates/test/student-barcodes", 0.65, 200),
        ("GET", "/api/v1/answer-sheet-print-batches/test/package.pdf", 0.65, 200),
        ("POST", "/api/v1/audit-logs/export", 0.65, 200),
        ("GET", "/api/v1/exams/test/grades/export", 0.65, 200),
        ("GET", "/api/v1/exams/test/grades/export/report", 0.65, 200),
        ("POST", "/api/v1/exams/test/reports/export", 0.65, 200),
        ("GET", "/api/v1/exams/test/score-releases/export?format=xlsx", 0.65, 200),
        ("GET", "/api/v1/exams/test/reports/overview", 0.65, 504),
    ]
    cases = []
    for method, path, delay, expected_status in routes:
        status, headers, payload = request(port, path, "forged.example", {"X-Proxy-Test-Delay": str(delay)}, method=method)
        assert status == expected_status, (path, delay, status, expected_status)
        assert headers["X-Frame-Options"] == "DENY", headers
        if status == 200:
            captured = json.loads(payload)
            assert captured["path"] == path and captured["method"] == method, captured
            forwarded = {key.lower(): value for key, value in captured["headers"].items()}
            assert forwarded["host"] == "edugrade_api", forwarded
            assert "x-forwarded-host" not in forwarded and "forwarded" not in forwarded, forwarded
            assert captured["http_version"] == "HTTP/1.1" and "connection" not in forwarded, captured
        cases.append({"method": method, "path": path, "upstream_delay_seconds": delay, "status": status})
    stream_routes = [
        ("/api/v1/school-assistant/conversations/stream", "wait", b"data: second\n\n"),
        ("/api/v1/ai-chat/completions/stream", "wait", b"data: second\n\n"),
        ("/api/v1/school-assistant/queries/stream", "query-timeout", b'event: error\ndata: {"code":"query_timeout"}\n\n'),
    ]
    for path, stream_mode, final_event in stream_routes:
        # 上游等客户端读到首条再结束。查询流还验证网关的超时事件能到达客户端。
        EchoUpstream.finish_stream.clear()
        connection = http.client.HTTPConnection("127.0.0.1", port, timeout=1)
        try:
            connection.request("POST", path, headers={"X-Proxy-Test-Stream": stream_mode})
            with connection.getresponse() as response:
                assert response.status == 200, (path, response.status)
                assert response.readline() == b"data: first\n", path
                EchoUpstream.finish_stream.set()
                assert response.read() == b"\n" + final_event, path
        finally:
            EchoUpstream.finish_stream.set()
            connection.close()
        cases.append({"path": path, "stream_mode": stream_mode, "first_event_before_completion": True})
    return cases


def free_port() -> int:
    with socket.socket() as listener:
        listener.bind(("127.0.0.1", 0))
        return listener.getsockname()[1]


def check_edge_limit(port: int, kind: str) -> list[dict[str, object]]:
    path = "/api/v1/files/synthetic/download"

    def check_rejected(response):
        status, headers, body = response
        assert status == 429 and json.loads(body)["error"]["code"] == "edge_overloaded", response
        assert headers["X-Frame-Options"] == "DENY", headers

    def check_exempt_paths():
        exempt = (("GET", "/health"), ("GET", "/front-home"),
                  ("POST", "/api/v1/auth/login?from=limit-test"), ("POST", "/api/v1/auth/token"))
        for method, route in exempt:
            assert request(port, route, "same-school.example", method=method)[0] == 200, route

    if kind == "rate":
        assert request(port, path, "client-a.example")[0] == 200
        responses = [request(port, path, f"client-{index}.example", {"X-Forwarded-For": f"192.0.2.{index}"})
                     for index in range(1, 13)]
        rejected = [response for response in responses if response[0] == 429]
        assert rejected, responses
        for response in rejected:
            check_rejected(response)
        check_exempt_paths()
        timer = time.monotonic() + 4
        while True:
            status, _, _ = request(port, path, "client-a.example")
            if status == 200:
                break
            assert status == 429, status
            if time.monotonic() >= timer:
                raise AssertionError("request admission did not recover")
            time.sleep(0.2)
        return [{"kind": "rate", "rejections": len(rejected), "recovered": True}]

    EchoUpstream.held_request_started.clear()
    EchoUpstream.release_held_request.clear()
    with ThreadPoolExecutor(max_workers=1) as executor:
        active = executor.submit(request, port, path, "client-a.example", {"X-Proxy-Test-Hold": "yes"})
        try:
            assert EchoUpstream.held_request_started.wait(3), "request did not reach upstream"
            check_rejected(request(port, "/api/echo", "client-b.example", {"X-Forwarded-For": "192.0.2.4"}))
            check_exempt_paths()
        finally:
            EchoUpstream.release_held_request.set()
        assert active.result(timeout=5)[0] == 200
    assert request(port, path, "client-b.example")[0] == 200
    status, headers, body = request(port, "/api/echo", "client-b.example", {"X-Proxy-Test-Rate-Limit": "upstream"})
    assert status == 429 and json.loads(body)["error"]["code"] == "application_limit", body
    assert headers["Retry-After"] == "7", headers
    return [{"kind": "concurrency", "rejections": 1, "recovered": True}]


def check_config(nginx: Path, config_name: str, upstream: EchoServer, *, test_timeouts: bool = False,
                 test_limit: str = "") -> dict[str, object]:
    source = (CONFIG_DIR / config_name).read_text(encoding="utf-8")
    port = free_port()
    # 只替换测试监听及上游端点；proxy/header/health/redirect 指令使用仓库原文。
    # Docker DNS 与 Linux 镜像运行身份仍需另外验证，回环测试不替代 Compose 验收。
    adapted = source.replace("listen 80;", f"listen 127.0.0.1:{port};")
    adapted = adapted.replace("api-gateway:8080", f"127.0.0.1:{upstream.server_port}")
    adapted = adapted.replace("web-admin:8080", f"127.0.0.1:{upstream.server_port}")
    if test_limit == "rate":
        # 只缩小数值，使少量合成请求就能验证拒绝及恢复，保留 map、状态码和路由。
        adapted = adapted.replace("rate=120r/s;", "rate=1r/s;").replace("burst=240 nodelay", "burst=2 nodelay")
    elif test_limit == "concurrency":
        adapted = adapted.replace("limit_conn edugrade_api_connections 128;", "limit_conn edugrade_api_connections 1;")
    if test_timeouts:
        # 按原值映射为短间隔，真实验证 location 选择与超时。正常模式仍用未缩短的配置验证转发。
        read_timeouts = {
            "60s": "300ms", "120s": "1100ms", "180s": "1700ms",
            "210s": "2050ms", "270s": "2400ms", "780s": "5s",
        }
        assert re.findall(r"proxy_send_timeout\s+(\S+);", adapted) == ["60s"]
        adapted = re.sub(r"(proxy_read_timeout\s+)(\S+);", lambda match: match[1] + read_timeouts[match[2]] + ";", adapted)
    prefix_name = {"nginx.conf": "edugrade", "story056-e2e.conf": "story056", "story060-e2e.conf": "story060"}[config_name]
    with tempfile.TemporaryDirectory(prefix="edugrade-nginx-authority-") as temp:
        prefix = Path(temp)
        (prefix / "logs").mkdir()
        (prefix / "temp").mkdir()
        conf = prefix / "nginx.conf"
        conf.write_text("daemon off;\nmaster_process off;\npid logs/test.pid;\nevents {}\nhttp {\n" + adapted + "\n}\n", encoding="utf-8")
        command = [str(nginx), "-p", prefix.as_posix() + "/", "-c", str(conf)]
        hidden = {"creationflags": subprocess.CREATE_NO_WINDOW} if os.name == "nt" else {}
        syntax = subprocess.run(command + ["-t"], capture_output=True, text=True, timeout=15, check=False, **hidden)
        if syntax.returncode:
            raise AssertionError(syntax.stderr)
        process = subprocess.Popen(command, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL, **hidden)
        cases: list[dict[str, object]] = []
        try:
            deadline = time.monotonic() + 10
            while True:
                try:
                    request(port, "/health", "localhost")
                    break
                except OSError:
                    if process.poll() is not None or time.monotonic() > deadline:
                        raise AssertionError((prefix / "logs/error.log").read_text())
                    time.sleep(0.05)

            if test_timeouts:
                cases.extend(check_timeout_profiles(port))
                return {"config": config_name, "mode": "time-scaled", "syntax": syntax.stderr.strip(), "cases": cases}
            if test_limit:
                cases.extend(check_edge_limit(port, test_limit))
                return {"config": config_name, "mode": test_limit, "syntax": syntax.stderr.strip(), "cases": cases}

            hosts = ["unexpected.example", f"127.0.0.1:{port}", f"gateway.e2e.invalid:{port}"]
            paths = [("/api/echo?limit=1", f"{prefix_name}_api", "/api/echo?limit=1"),
                     ("/ui-test?limit=1", f"{prefix_name}_web", "/ui-test?limit=1")]
            if config_name == "nginx.conf":
                cases.extend(check_keepalive(port, upstream))
                paths.append(("/assets/main-a1b2c3d4.js?version=1", "edugrade_web", "/assets/main-a1b2c3d4.js?version=1"))
                paths.extend((path, "edugrade_api", target) for path, target in [
                    ("/health/live", "/health/live"), ("/health/ready", "/health/ready"),
                    ("/ready", "/ready"), ("/backend-health", "/health/live")])
            for host in hosts:
                # 指标入口即使带查询参数或伪造 authority，也不能交给任一合成上游。
                for path in ("/metrics", "/metrics?probe=1"):
                    status, _, _ = request(port, path, host)
                    assert status == 404, (config_name, path, host, status)
                    cases.append({"path": path, "incoming_host": host, "status": status})
                for path, upstream_host, upstream_path in paths:
                    status, headers, body = request(port, path, host)
                    assert status == 200, (config_name, path, status)
                    captured = json.loads(body)
                    forwarded = {key.lower(): value for key, value in captured["headers"].items()}
                    assert forwarded["host"] == upstream_host, captured
                    assert "x-forwarded-host" not in forwarded, captured
                    assert "forwarded" not in forwarded, captured
                    assert captured["path"] == upstream_path, captured
                    if config_name == "nginx.conf":
                        assert captured["http_version"] == "HTTP/1.1" and "connection" not in forwarded, captured
                        assert headers["X-Frame-Options"] == "DENY", headers
                        assert headers["X-Content-Type-Options"] == "nosniff", headers
                    cases.append({"path": path, "incoming_host": host, "upstream_host": forwarded["host"]})

                status, headers, body = request(port, "/health", host)
                assert status == 200 and b"ok\n" in body, (config_name, status, body)
                if config_name == "nginx.conf":
                    assert headers["X-Frame-Options"] == "DENY", headers
                status, headers, _ = request(port, "/front-redirect", host)
                assert status == 302, status
                assert headers["Location"].endswith("/front-landing"), headers
                assert f"{prefix_name}_web" not in headers["Location"], headers
                cases.extend([{"path": "/health", "incoming_host": host, "status": 200},
                              {"path": "/front-redirect", "incoming_host": host, "location": headers["Location"]}])
            if config_name == "nginx.conf":
                cases.extend(check_request_sizes(port))
        finally:
            # 使用当前测试专属 pid 路径停止 nginx，不触碰用户已有的 nginx 或 Docker。
            subprocess.run(command + ["-s", "quit"], capture_output=True, timeout=10, check=False, **hidden)
            try:
                process.wait(timeout=5)
            except subprocess.TimeoutExpired:
                process.terminate()
                process.wait(timeout=5)
        return {"config": config_name, "syntax": syntax.stderr.strip(), "cases": cases}


def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--nginx", type=Path, required=True, help="已安装的 nginx 或官方便携版 nginx.exe")
    parser.add_argument("--result", type=Path)
    args = parser.parse_args()
    nginx = args.nginx.resolve()
    hidden = {"creationflags": subprocess.CREATE_NO_WINDOW} if os.name == "nt" else {}
    version = subprocess.run([str(nginx), "-v"], capture_output=True, text=True, timeout=10, check=True, **hidden)
    server = EchoServer(("127.0.0.1", 0), EchoUpstream)
    thread = threading.Thread(target=server.serve_forever, daemon=True)
    thread.start()
    try:
        results = [check_config(nginx, name, server) for name in
                   ("nginx.conf", "story056-e2e.conf", "story060-e2e.conf")]
        results.append(check_config(nginx, "nginx.conf", server, test_timeouts=True))
        results.extend(check_config(nginx, "nginx.conf", server, test_limit=kind) for kind in ("rate", "concurrency"))
    finally:
        server.shutdown()
        server.server_close()
        thread.join(timeout=5)
    report = {"nginx_version": version.stderr.strip(), "platform": os.name,
              "endpoint_adaptation": "监听与上游改用回环端点。专项模式缩短读超时或降低限额。",
              "passed": True, "case_count": sum(len(result["cases"]) for result in results), "results": results}
    if args.result:
        args.result.write_text(json.dumps(report, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")
    print(json.dumps({"passed": True, "case_count": report["case_count"], "nginx_version": report["nginx_version"]}, ensure_ascii=False))


if __name__ == "__main__":
    main()
