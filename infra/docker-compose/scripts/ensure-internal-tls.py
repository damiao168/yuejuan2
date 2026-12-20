"""首次按指定有效期准备本地开发 TLS；启动前校验实际挂载文件，已有密钥不覆盖。"""

import argparse
import importlib.util
import os
import shutil
import ssl
import subprocess
import time
from pathlib import Path, PurePosixPath
from urllib.parse import urlsplit

SERVICE_SETTINGS = (
    ("grading-agent", "GRADING_AGENT", "grading-agent-tls", "grading-agent", "EDUGRADE_AI_SERVICE_URL", "https://grading-agent:8100"),
    ("math-verification-worker", "MATH_VERIFY", "math-verifier-tls", "math-verifier", "EDUGRADE_INTERNAL_MATH_VERIFY_BASE_URL", "https://math-verification-worker:8092"),
)
LOCAL_ENVIRONMENTS = {"local", "development", "dev", "test"}


def read_settings(env_file):
    settings = {}
    for line in env_file.read_text(encoding="utf-8-sig").splitlines():
        line = line.strip()
        if not line or line.startswith("#"):
            continue
        key, separator, value = line.partition("=")
        if not separator:
            raise ValueError("Invalid deployment env line")
        settings[key.strip()] = value.strip().strip('"').strip("'")
    # Compose 的宿主机环境变量优先于 --env-file；证书预检使用同一有效值。
    settings.update({key: value for key, value in os.environ.items() if key.startswith("EDUGRADE_")})
    return settings


def host_directory(compose_directory, value):
    return (compose_directory / value).resolve()


def mounted_file(host_directory, container_file, mount):
    path = PurePosixPath(container_file)
    mount_path = PurePosixPath(mount)
    if not path.is_absolute() or ".." in path.parts or not path.is_relative_to(mount_path):
        raise ValueError(f"TLS file must be inside its Compose mount: {container_file!r}")
    relative = path.relative_to(mount_path)
    if not relative.parts:
        raise ValueError("TLS file must name a file within the mount")
    return host_directory.joinpath(*relative.parts)


def openssl_command(executable, *arguments):
    result = subprocess.run([str(executable), *map(str, arguments)], capture_output=True, text=True, check=False)
    if result.returncode:
        raise ValueError(f"TLS validation failed: {result.stderr.strip() or result.stdout.strip()}")
    return result.stdout


def openssl_executable(configured=""):
    executable = configured or os.environ.get("EDUGRADE_TEST_OPENSSL") or shutil.which("openssl")
    if not executable or not Path(executable).is_absolute() or not Path(executable).is_file():
        raise ValueError("Install OpenSSL and set EDUGRADE_TEST_OPENSSL to its absolute executable path")
    return Path(executable).resolve(strict=True)


def endpoint_url(value, schemes=("https",)):
    url = urlsplit(value)
    if url.scheme not in schemes or not url.hostname or url.username is not None:
        raise ValueError(f"Internal service and health URLs require {' or '.join(schemes).upper()} without embedded credentials")
    return url


def api_tls_settings(settings, compose_directory):
    port = settings.get("EDUGRADE_INTERNAL_TLS_PORT") or "0"
    certificate_setting = settings.get("EDUGRADE_INTERNAL_TLS_CERT_FILE", "")
    key_setting = settings.get("EDUGRADE_INTERNAL_TLS_KEY_FILE", "")
    local = settings.get("EDUGRADE_ENV", "local").lower() in LOCAL_ENVIRONMENTS
    api_url = endpoint_url(settings.get("EDUGRADE_INTERNAL_API_BASE_URL") or "http://api-gateway:8080",
                           ("http", "https") if local else ("https",))
    if port == "0" and not certificate_setting and not key_setting and api_url.scheme == "http":
        return None
    if not port.isdecimal() or not 1 <= int(port) <= 65535 or not certificate_setting or not key_setting:
        raise ValueError("EDUGRADE_INTERNAL_TLS_PORT, EDUGRADE_INTERNAL_TLS_CERT_FILE and EDUGRADE_INTERNAL_TLS_KEY_FILE must be configured together")
    mount = "/run/secrets/api-tls"
    directory = host_directory(compose_directory, settings.get("EDUGRADE_API_TLS_CERTS_DIR") or "./certs/api-gateway")
    certificate = mounted_file(directory, certificate_setting, mount)
    key = mounted_file(directory, key_setting, mount)
    # 本地 Worker 可继续使用 HTTP；此时仍核对启用的 API 监听证书能用于 Compose 服务名。
    hostname = "api-gateway" if api_url.scheme == "http" else api_url.hostname
    return "api-gateway", certificate, key, {hostname}


def verify_peer(server_context, client_context, hostname):
    # 在内存中握手，让 TLS 库按实际 DNS/IP 类型验证 SAN 和服务端发出的证书链。
    client_input, client_output = ssl.MemoryBIO(), ssl.MemoryBIO()
    server_input, server_output = ssl.MemoryBIO(), ssl.MemoryBIO()
    pending = [
        (client_context.wrap_bio(client_input, client_output, server_hostname=hostname), client_output, server_input),
        (server_context.wrap_bio(server_input, server_output, server_side=True), server_output, client_input),
    ]
    while pending:
        waiting = []
        progressed = False
        for connection, output, peer_input in pending:
            try:
                connection.do_handshake()
                progressed = True
            except ssl.SSLWantReadError:
                waiting.append((connection, output, peer_input))
            data = output.read()
            if data:
                peer_input.write(data)
                progressed = True
        if not progressed:
            raise ssl.SSLError("TLS handshake stopped before peer verification completed")
        pending = waiting


def reject_encrypted_key():
    raise ValueError("TLS private key must be unencrypted")


def prepare_tls(env_file, compose_directory, executable, generate_local=False, valid_days=None):
    settings = read_settings(env_file)
    root = compose_directory / "certs"
    ca_directory = host_directory(compose_directory, settings.get("EDUGRADE_INTERNAL_CA_DIR") or "./certs/internal-ca")
    ca_file = mounted_file(ca_directory, settings.get("EDUGRADE_INTERNAL_CA_FILE", ""), "/run/secrets/internal-ca")
    services = []
    endpoints = SERVICE_SETTINGS
    document_url = settings.get("EDUGRADE_DOCUMENT_AI_SERVICE_URL", "")
    # 旧合并部署不需要第三套证书。外置文档服务的证书由远端维护。
    local_documents = bool(document_url and endpoint_url(document_url).hostname == "document-ai-service")
    if local_documents:
        endpoints += (("document-ai-service", "DOCUMENT_AI", "document-ai-tls", "document-ai-service",
                       "EDUGRADE_DOCUMENT_AI_SERVICE_URL", "https://document-ai-service:8100"),)
    for service, prefix, mount, directory, url_key, default_url in endpoints:
        base = host_directory(compose_directory, settings.get(f"EDUGRADE_{prefix}_TLS_CERTS_DIR") or f"./certs/{directory}")
        certificate = mounted_file(base, settings.get(f"EDUGRADE_{prefix}_TLS_CERT_FILE") or f"/run/secrets/{mount}/server.crt", f"/run/secrets/{mount}")
        key = mounted_file(base, settings.get(f"EDUGRADE_{prefix}_TLS_KEY_FILE") or f"/run/secrets/{mount}/server.key", f"/run/secrets/{mount}")
        hostnames = {
            endpoint_url(settings.get(url_key, default_url)).hostname,
            endpoint_url(settings.get(f"EDUGRADE_{prefix}_HEALTH_URL") or default_url).hostname,
        }
        services.append((service, certificate, key, hostnames))

    api = api_tls_settings(settings, compose_directory)
    if api is not None:
        services.append(api)
    files = [ca_file, *[path for _, cert, key, _ in services for path in (cert, key)]]
    defaults = [root / "internal-ca/ca.crt", *[path for _, _, _, directory, _, _ in endpoints for path in (root / directory / "server.crt", root / directory / "server.key")]]
    # 仅在本地默认目录完全不存在时生成；局部失败、过期或自定义PKI均保留原密钥并停止。
    if not all(path.is_file() for path in files):
        if generate_local and settings.get("EDUGRADE_ENV", "local").lower() in LOCAL_ENVIRONMENTS and not root.exists() and files == [path.resolve() for path in defaults]:
            source = Path(__file__).with_name("generate-internal-test-certificates.py")
            spec = importlib.util.spec_from_file_location("disposable_internal_tls", source)
            generator = importlib.util.module_from_spec(spec)
            spec.loader.exec_module(generator)
            if valid_days is None:
                valid_days = generator.DEFAULT_VALID_DAYS
            generator.generate_certificates(root, executable, valid_days, document_ai=local_documents)
            print(f"Created local development certificates ({valid_days} days): {root}")
        else:
            missing = ", ".join(str(path) for path in files if not path.is_file())
            raise ValueError(f"TLS files missing: {missing}. Existing/custom certificate directories are preserved; prepare a new directory and update the corresponding *_DIR values in .env")

    client_context = ssl.create_default_context(cafile=str(ca_file))
    client_context.hostname_checks_common_name = False
    for service, certificate, key, hostnames in services:
        # 网关和内部服务从文件加载未加密私钥。预检不应在后台启动时等待输密码。
        server_context = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
        try:
            server_context.load_cert_chain(str(certificate), str(key), password=reject_encrypted_key)
        except (ssl.SSLError, ValueError) as error:
            raise ValueError(f"TLS validation failed for {service} certificate and key: {error}") from error
        # 使用 OpenSSL 的公开输出读取到期时间，避免依赖 CPython 的测试接口。
        name, separator, expiry_text = openssl_command(executable, "x509", "-in", certificate, "-enddate", "-noout").strip().partition("=")
        if name != "notAfter" or not separator:
            raise ValueError(f"Missing certificate expiry for {service}")
        expiry = ssl.cert_time_to_seconds(expiry_text)
        days_left = max(0, int((expiry - time.time()) / 86400))
        print(f"{service}: certificate expires {time.strftime('%Y-%m-%d', time.gmtime(expiry))} UTC ({days_left} full days remaining).")
        if days_left < 7:
            print("Certificate expires soon. Prepare a new certificate directory and update the corresponding *_DIR settings; existing keys are preserved. See infra/docker-compose/README.md#本地内部-tls")
        openssl_command(executable, "x509", "-in", certificate, "-checkend", "0", "-noout")
        for hostname in sorted(hostnames):
            try:
                verify_peer(server_context, client_context, hostname)
            except ssl.SSLError as error:
                raise ValueError(f"TLS validation failed for {service} ({hostname}): {error}") from error
    print("Internal TLS certificate files, keys, trust chains, expiry and hostnames verified.")


def add_cli_arguments(parser):
    parser.add_argument("--env-file", type=Path, required=True)
    parser.add_argument("--compose-directory", type=Path, required=True)
    parser.add_argument("--openssl", default="")
    parser.add_argument("--generate-local-if-missing", action="store_true")
    parser.add_argument("--local-valid-days", type=int, choices=range(1, 3651), metavar="1..3650")


def run_cli(parser, arguments):
    try:
        prepare_tls(arguments.env_file.resolve(strict=True), arguments.compose_directory.resolve(strict=True), openssl_executable(arguments.openssl), arguments.generate_local_if_missing, arguments.local_valid_days)
    except (ValueError, OSError, ssl.SSLError, subprocess.CalledProcessError) as error:
        parser.exit(1, f"Internal TLS preparation failed: {error}\n")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    add_cli_arguments(parser)
    run_cli(parser, parser.parse_args())


if __name__ == "__main__":
    main()
