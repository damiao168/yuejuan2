"""检查部署探针、公开入口和可选的浏览器会话链路。"""

import json
import os
from http.client import HTTPException
from http.cookiejar import CookieJar
from http.cookies import CookieError, SimpleCookie
from ipaddress import ip_address
from urllib import error, request
from urllib.parse import urlsplit


class SmokeError(ValueError):
    """仅携带可公开的探针名称和失败结果。"""


class RejectRedirects(request.HTTPRedirectHandler):
    def redirect_request(self, req, fp, code, msg, headers, newurl):
        # 登录请求含密码。遇到重定向，由操作人员修正入口后重新检查。
        return None


def is_loopback(host):
    if host == "localhost":
        return True
    try:
        return ip_address(host).is_loopback
    except ValueError:
        return False


def checked_base_url(value, setting, authenticated=False):
    value = value.strip().rstrip("/")
    try:
        target = urlsplit(value)
        if (target.scheme not in ("http", "https") or not target.hostname or target.port == 0
                or target.username is not None or target.password is not None or any(char in value for char in "?#\\")
                or any(character.isspace() or ord(character) < 32 for character in value)):
            raise ValueError
    except ValueError:
        raise SmokeError(f"{setting} requires an HTTP(S) base URL without credentials, query, or fragment.") from None
    if authenticated and target.scheme == "http" and not is_loopback(target.hostname):
        raise SmokeError("Authenticated smoke requires HTTPS outside loopback.")
    return value


def probe_opener(base_url, *handlers):
    # 明文认证只允许访问本机。必须直连回环地址，避免系统代理把登录请求转出本机。
    if is_loopback(urlsplit(base_url).hostname):
        handlers = (request.ProxyHandler({}), *handlers)
    return request.build_opener(RejectRedirects(), *handlers)


def query(opener, name, call, expected=None):
    try:
        with opener.open(call, timeout=15) as response:
            status, headers = response.status, response.headers
    except error.HTTPError as exc:
        exc.close()
        raise SmokeError(f"{name} returned HTTP {exc.code}.") from None
    except (HTTPException, OSError, ValueError):
        raise SmokeError(f"{name} could not be reached.") from None
    if (expected is not None and status != expected) or not 200 <= status < 300:
        raise SmokeError(f"{name} returned HTTP {status}.")
    return status, headers


def assert_ok(opener, name, url):
    status, _ = query(opener, name, url)
    print(f"{name} ok ({status})")


def has_http_only_cookie(headers, name):
    for value in headers.get_all("Set-Cookie", []):
        parsed = SimpleCookie()
        try:
            parsed.load(value)
        except CookieError:
            continue
        if name in parsed and parsed[name].value and parsed[name]["httponly"]:
            return True
    return False


def run_smoke(api_url, public_url, skip_public, environment):
    credentials = {
        key: environment.get(setting, "")
        for key, setting in (
            ("tenant_code", "EDUGRADE_SMOKE_TENANT_CODE"),
            ("username", "EDUGRADE_SMOKE_USERNAME"),
            ("password", "EDUGRADE_SMOKE_PASSWORD"),
        )
    }
    authenticated = all(value.strip() for value in credentials.values())
    # 先检查凭据完整性，避免把只运行公开探针误当成认证冒烟通过。
    if any(credentials.values()) and not authenticated:
        raise SmokeError("Authenticated smoke test requires tenant, username, and password together.")
    api = checked_base_url(api_url, "API URL", authenticated=authenticated)
    public = None if skip_public else checked_base_url(public_url, "Public URL")
    anonymous = probe_opener(api)
    assert_ok(anonymous, "API liveness", api + "/health/live")
    assert_ok(anonymous, "API readiness", api + "/health/ready")
    if public is not None:
        public_probes = probe_opener(public)
        assert_ok(public_probes, "Nginx health", public + "/health")
        assert_ok(public_probes, "Backend health through Nginx", public + "/backend-health")
        assert_ok(public_probes, "Web entry", public + "/")
    if authenticated:
        # Cookie 只交给访问网关的会话。探针验证实际复用，避免把匿名健康检查误当成已登录。
        session = probe_opener(api, request.HTTPCookieProcessor(CookieJar()))
        login = request.Request(api + "/api/v1/auth/login", method="POST",
                                data=json.dumps(credentials).encode("utf-8"),
                                headers={"Content-Type": "application/json"})
        _, headers = query(session, "Authenticated smoke login", login, expected=200)
        cookie_name = environment.get("EDUGRADE_SESSION_COOKIE_NAME", "").strip() or "edugrade_session"
        if not has_http_only_cookie(headers, cookie_name):
            raise SmokeError("Login did not return the expected HttpOnly session cookie.")
        assert_ok(session, "Authenticated /auth/me", api + "/api/v1/auth/me")
        assert_ok(session, "Authenticated system status", api + "/api/v1/system/status")
    else:
        print("Authenticated smoke test skipped because EDUGRADE_SMOKE_* credentials were not provided.")
    print("EduGrade smoke test passed.")


def add_cli_arguments(parser):
    parser.add_argument("--api-url", default="http://127.0.0.1:8080")
    parser.add_argument("--public-url", default="http://127.0.0.1:8088")
    parser.add_argument("--skip-public", action="store_true")


def run_cli(parser, arguments):
    try:
        run_smoke(arguments.api_url, arguments.public_url, arguments.skip_public, os.environ)
    except SmokeError as exc:
        parser.exit(1, f"{exc}\n")
