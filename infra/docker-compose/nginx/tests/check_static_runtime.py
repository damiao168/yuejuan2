"""用真实 Nginx 验证双层代理的静态资源、缓存和安全响应头。"""

from __future__ import annotations

import argparse
import gzip
import http.client
import json
import os
from pathlib import Path
import socket
import subprocess
import tempfile
import time


ROOT = Path(__file__).resolve().parents[4]
ADMIN_ASSET_PATH = "/assets/main-a1b2c3d4.js"
STUDENT_ASSET_PATH = "/student/assets/main-e5f6g7h8.js"
IMMUTABLE_CACHE = "public, max-age=31536000, immutable"
SECURITY_HEADERS = {
    "x-frame-options": "DENY",
    "x-content-type-options": "nosniff",
    "referrer-policy": "strict-origin-when-cross-origin",
    "permissions-policy": "camera=(), microphone=(), geolocation=(), payment=(), usb=()",
}


def free_port() -> int:
    with socket.socket() as listener:
        listener.bind(("127.0.0.1", 0))
        return listener.getsockname()[1]


def request(port: int, path: str, headers: dict[str, str] | None = None) -> tuple[int, list[tuple[str, str]], bytes]:
    connection = http.client.HTTPConnection("127.0.0.1", port, timeout=5)
    try:
        connection.request("GET", path, headers=headers or {})
        response = connection.getresponse()
        return response.status, response.getheaders(), response.read()
    finally:
        connection.close()


def values(headers: list[tuple[str, str]], name: str) -> list[str]:
    return [value for key, value in headers if key.lower() == name]


def check_policy(headers: list[tuple[str, str]]) -> None:
    policies = values(headers, "content-security-policy")
    assert len(policies) == 1, policies
    for policy in policies:
        directives = {parts[0]: parts[1:] for item in policy.split(";") if (parts := item.split())}
        assert directives["script-src"] == ["'self'"], policy
        assert directives["connect-src"] == ["'self'"], policy
        assert directives["object-src"] == ["'none'"], policy
    for name, expected in SECURITY_HEADERS.items():
        assert values(headers, name) == [expected], (name, headers)


def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--nginx", type=Path, required=True)
    parser.add_argument("--result", type=Path)
    args = parser.parse_args()
    nginx = args.nginx.resolve()
    hidden = {"creationflags": subprocess.CREATE_NO_WINDOW} if os.name == "nt" else {}
    version = subprocess.run([str(nginx), "-v"], capture_output=True, text=True, timeout=10, **hidden)
    cases: list[dict[str, object]] = []
    with tempfile.TemporaryDirectory(prefix="edugrade-static-nginx-") as temp:
        prefix = Path(temp)
        web_root = prefix / "html"
        (web_root / "assets").mkdir(parents=True)
        (web_root / "student/assets").mkdir(parents=True)
        (prefix / "logs").mkdir()
        (prefix / "temp").mkdir()
        entry = b"<html>synthetic SPA entry</html>"
        (web_root / "index.html").write_bytes(entry)
        (web_root / "student/index.html").write_bytes(entry)
        (web_root / "assets/main-test.js").write_bytes(b"console.log('synthetic main');")
        asset = b"console.log('synthetic bundled code');\n" * 100
        for path in (ADMIN_ASSET_PATH, STUDENT_ASSET_PATH):
            (web_root / path.removeprefix("/")).write_bytes(asset)
        app_port, edge_port = free_port(), free_port()
        app = (ROOT / "apps/web-admin/nginx.conf").read_text(encoding="utf-8")
        app = app.replace("listen 8080;", f"listen 127.0.0.1:{app_port};")
        app = app.replace("root /usr/share/nginx/html;", f'root "{web_root.as_posix()}";')
        edge = (ROOT / "infra/docker-compose/nginx/nginx.conf").read_text(encoding="utf-8")
        edge = edge.replace("listen 80;", f"listen 127.0.0.1:{edge_port};")
        edge = edge.replace("web-admin:8080", f"127.0.0.1:{app_port}")
        edge = edge.replace("api-gateway:8080", f"127.0.0.1:{app_port}")
        # 只改监听、静态根和上游地址；双层 CSP、MIME、缓存与 try_files 均执行仓库配置。
        conf = prefix / "nginx.conf"
        mime = nginx.parent / "conf/mime.types"
        assert mime.is_file(), f"Missing Nginx MIME table: {mime}"
        conf.write_text('daemon off;\nmaster_process off;\npid logs/test.pid;\nevents {}\nhttp {\n'
                        + f'include "{mime.as_posix()}";\ndefault_type application/octet-stream;\n'
                        + app + "\n" + edge + "\n}\n", encoding="utf-8")
        command = [str(nginx), "-p", prefix.as_posix() + "/", "-c", str(conf)]
        syntax = subprocess.run(command + ["-t"], capture_output=True, text=True, timeout=15, **hidden)
        assert syntax.returncode == 0, syntax.stderr
        process = subprocess.Popen(command, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL, **hidden)
        try:
            deadline = time.monotonic() + 10
            while True:
                try:
                    request(edge_port, "/health")
                    break
                except OSError:
                    if process.poll() is not None or time.monotonic() > deadline:
                        raise AssertionError((prefix / "logs/error.log").read_text())
                    time.sleep(.05)
            for label, port in [("static", app_port), ("proxy", edge_port)]:
                for path in ["/index.html", "/student/index.html", "/assets/main-test.js", "/admin/exams/test"]:
                    status, headers, _ = request(port, path)
                    assert status == 200, (label, path, status)
                    check_policy(headers)
                    expected_cache = [] if path.startswith("/assets/") else ["no-cache"]
                    assert values(headers, "cache-control") == expected_cache, (path, headers)
                    cases.append({"layer": label, "path": path, "status": status})
                for path in (ADMIN_ASSET_PATH, STUDENT_ASSET_PATH):
                    status, headers, body = request(port, path, {"Accept-Encoding": "gzip"})
                    assert status == 200 and values(headers, "cache-control") == [IMMUTABLE_CACHE], (path, status, headers)
                    check_policy(headers)
                    if label == "proxy":
                        assert values(headers, "content-encoding") == ["gzip"], headers
                        assert "Accept-Encoding" in values(headers, "vary"), headers
                        body = gzip.decompress(body)
                    assert body == asset
                    cases.append({"layer": label, "path": path, "status": status, "immutable": True, "gzip": label == "proxy"})
                # 旧 Worker 的 URL 沿用普通静态资源规则，资源缺失时返回 404 和默认策略。
                missing_worker = "/assets/worker.min-missing.js"
                status, headers, body = request(port, missing_worker)
                assert status == 404 and body != entry, (label, status, body)
                check_policy(headers)
                assert not values(headers, "cache-control"), headers
                cases.append({"layer": label, "path": missing_worker, "status": status})
            for path in ("/api/v1/system/info", "/health", "/metrics"):
                status, headers, _ = request(edge_port, path, {"Accept-Encoding": "gzip"})
                assert status == (404 if path == "/metrics" else 200), (path, status)
                assert values(headers, "content-security-policy") == ["default-src 'none'; frame-ancestors 'none'"], headers
                assert not values(headers, "content-encoding"), headers
                for name, expected in SECURITY_HEADERS.items():
                    assert values(headers, name) == [expected], (name, headers)
                cases.append({"layer": "proxy", "path": path, "status": status, "strict_policy": True})
        finally:
            # 只停止本测试独有 pid 路径的 Nginx；不操作本机其他 Nginx 或 Docker 服务。
            subprocess.run(command + ["-s", "quit"], capture_output=True, timeout=10, **hidden)
            try:
                process.wait(timeout=5)
            except subprocess.TimeoutExpired:
                process.terminate()
                process.wait(timeout=5)
    report = {"passed": True, "case_count": len(cases), "nginx_version": version.stderr.strip(),
              "scope": "真实 Nginx 双层回环 HTTP，使用合成静态文件，Docker DNS 需在部署环境验证", "cases": cases}
    if args.result:
        args.result.write_text(json.dumps(report, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")
    print(json.dumps({key: report[key] for key in ["passed", "case_count", "nginx_version"]}, ensure_ascii=False))


if __name__ == "__main__":
    main()
