"""本地开发证书轮换：新目录预检、原子切换、健康核验与失败恢复；不删除旧密钥。"""
import argparse
import hashlib
import importlib.util
import json
import os
import re
import subprocess
import tempfile
import uuid
from collections import Counter
from contextlib import contextmanager
from pathlib import Path

KEYS = ("EDUGRADE_INTERNAL_CA_DIR", "EDUGRADE_GRADING_AGENT_TLS_CERTS_DIR", "EDUGRADE_MATH_VERIFY_TLS_CERTS_DIR")
DOCUMENT_KEY = "EDUGRADE_DOCUMENT_AI_TLS_CERTS_DIR"
CONSUMERS = {"api-gateway", "student-api-gateway", "edugrade-worker", "grading-agent", "document-ai-service", "math-verification-worker", "ocr-worker", "math-recognition-worker", "paper-formula-worker", "image-quality-worker", "page-processing-worker", "nginx", "prometheus"}
REQUIRED_SERVICES = {"api-gateway", "grading-agent"}
GATEWAYS = {"api-gateway", "student-api-gateway"}
DOCUMENT_CLIENTS = GATEWAYS | {"edugrade-worker"}
CA_TARGET = "/run/secrets/internal-ca"
CERTIFICATE_MOUNTS = {
    "grading-agent": (KEYS[1], "/run/secrets/grading-agent-tls"),
    "math-verification-worker": (KEYS[2], "/run/secrets/math-verifier-tls"),
    "document-ai-service": (DOCUMENT_KEY, "/run/secrets/document-ai-tls"),
}
LOCAL_ENVIRONMENTS = {"local", "development", "dev", "test"}
PROJECT_NAME = re.compile(r"[a-z0-9][a-z0-9_-]*")
SHA256 = re.compile(r"[a-f0-9]{64}")
INSPECT_LABELS = ("service", "project", "project.working_dir", "project.config_files", "config-hash", "oneoff")
INSPECT_FORMAT = "[" + ",".join(
    '{{json (index .Config.Labels "com.docker.compose.' + label + '")}}' for label in INSPECT_LABELS
) + ",{{json .State.Running}}]"


def load_module(filename):
    spec = importlib.util.spec_from_file_location(filename.replace("-", "_"), Path(__file__).with_name(filename + ".py"))
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


def digest(value):
    return hashlib.sha256(value).hexdigest()


def patch_settings(content, values):
    lines = content.decode("utf-8-sig").splitlines(keepends=True)
    found = set()
    result = []
    newline = "\r\n" if b"\r\n" in content else "\n"
    for line in lines:
        key = line.partition("=")[0].strip()
        if key not in values:
            result.append(line)
        elif key not in found:
            found.add(key)
            if values[key] is not None:
                result.append(f"{key}={values[key]}{newline}")
    for key, value in values.items():
        if key not in found and value is not None:
            if result and not result[-1].endswith(("\n", "\r")):
                result[-1] += newline
            result.append(f"{key}={value}{newline}")
    return "".join(result).encode("utf-8")


def atomic_write(path, content):
    descriptor, temporary = tempfile.mkstemp(prefix=".env.rotation-", dir=path.parent)
    try:
        with os.fdopen(descriptor, "wb") as stream:
            stream.write(content)
            stream.flush()
            os.fsync(stream.fileno())
        os.replace(temporary, path)
    finally:
        if os.path.exists(temporary):
            os.unlink(temporary)


@contextmanager
def rotation_lock(path):
    # 由操作系统持有锁；进程终止后会释放，残留空锁文件不会阻止恢复。
    with path.open("a+b") as stream:
        stream.seek(0)
        if os.name == "nt":
            import msvcrt
            if not path.stat().st_size:
                stream.write(b"0"); stream.flush(); stream.seek(0)
            msvcrt.locking(stream.fileno(), msvcrt.LK_NBLCK, 1)
        else:
            import fcntl
            fcntl.flock(stream.fileno(), fcntl.LOCK_EX | fcntl.LOCK_NB)
        try:
            yield
        finally:
            if os.name == "nt":
                stream.seek(0); msvcrt.locking(stream.fileno(), msvcrt.LK_UNLCK, 1)


def run_docker(directory, arguments):
    # Compose 的原始输出可能包含配置值；错误只报告阶段，不回显捕获输出。
    error = "Docker Compose stage failed; inspect service logs locally"
    try:
        result = subprocess.run(["docker", *arguments], cwd=directory, stdin=subprocess.DEVNULL,
                                stdout=subprocess.PIPE, stderr=subprocess.DEVNULL, encoding="utf-8", check=False)
    except (OSError, UnicodeError):
        raise RuntimeError(error) from None
    if result.returncode:
        raise RuntimeError(error)
    return result.stdout


class RotationCompose:
    def __init__(self, directory, overlays, project, runner, document_url):
        self.directory = directory
        self.files = (directory / "docker-compose.yml", *overlays)
        if any("," in str(path) for path in self.files):
            raise ValueError("Compose file paths containing commas cannot be verified against container labels")
        self.project = project
        self.runner = runner
        self.document_url = document_url

    def run(self, env_file, *arguments):
        prefix = ["compose", "--env-file", str(env_file)]
        for path in self.files:
            prefix.extend(("-f", str(path)))
        if self.project:
            prefix.extend(("--project-name", self.project))
        # 核对包含可选服务的配置，重建时只显式列出轮换前运行的消费者。
        return self.runner(self.directory, [*prefix, "--profile", "*", *arguments])

    def configuration(self, env_file, *, candidate_dirs=None, replicas=()):
        output = self.run(env_file, "config", "--format", "json")
        try:
            model = json.loads(output)
            project = model["name"]
            services = model["services"]
            if not PROJECT_NAME.fullmatch(project) or not isinstance(services, dict):
                raise ValueError
            environments = [services[service]["environment"]["EDUGRADE_ENV"] for service in REQUIRED_SERVICES]
        except (KeyError, TypeError, ValueError):
            raise ValueError("Cannot verify local deployment settings from Docker Compose") from None
        if any(not isinstance(environment, str) or environment not in LOCAL_ENVIRONMENTS for environment in environments):
            raise ValueError("Automatic certificate generation is limited to local development")
        # 覆盖文件可以改写监听和调用端点，单看 .env 无法判断哪些服务的证书由本次轮换签发。
        for service in CONSUMERS & services.keys():
            environment = services[service].get("environment", {})
            if (service in GATEWAYS and environment.get("EDUGRADE_INTERNAL_TLS_PORT", "0") not in ("", "0", 0)
                    or (environment.get("EDUGRADE_API_BASE_URL") or "").lower().startswith("https://")):
                raise ValueError("API HTTPS requires coordinated PKI rotation; the local generator cannot replace its CA")
            if service in DOCUMENT_CLIENTS and (environment.get("EDUGRADE_DOCUMENT_AI_SERVICE_URL") or "").rstrip("/") != self.document_url:
                raise ValueError("Compose document service endpoints must match the effective env-file for local certificate rotation")
        if candidate_dirs is not None:
            self.verify_candidate_mounts(services, candidate_dirs, replicas)
        # 保留渲染摘要可发现镜像、服务配置和顶层密钥挂载变化，无需写出配置正文。
        return project, digest(json.dumps(model, sort_keys=True).encode())

    def verify_candidate_mounts(self, services, directories, replicas):
        # 只验证将重建的服务；覆盖文件若固定旧来源，预检新目录成功也不能证明容器会使用它。
        for service in replicas:
            if service == "nginx":
                continue
            ca = Path(directories[KEYS[0]])
            expected = {CA_TARGET + "/ca.crt": ca / "ca.crt"} if service == "prometheus" else {CA_TARGET: ca}
            if service in CERTIFICATE_MOUNTS:
                key, target = CERTIFICATE_MOUNTS[service]
                if key not in directories:
                    raise ValueError("Running certificate services must be configured in the effective env-file")
                expected[target] = Path(directories[key])
            mounts = {mount["target"]: mount for mount in services[service].get("volumes", [])}
            for target, source in expected.items():
                mount = mounts.get(target, {})
                if (mount.get("type") != "bind" or not mount.get("read_only")
                        or Path(mount.get("source", "")).resolve() != source.resolve()):
                    raise ValueError(f"Compose TLS mount for {service} at {target} does not use the prepared directory")

    def service_hashes(self, env_file, services):
        output = self.run(env_file, "config", "--hash", ",".join(sorted(services)))
        try:
            hashes = dict(line.split() for line in output.splitlines())
            if set(hashes) != set(services) or any(not SHA256.fullmatch(value) for value in hashes.values()):
                raise ValueError
        except ValueError:
            raise ValueError("Cannot verify service configuration hashes from Docker Compose") from None
        return hashes

    def consumers(self, env_file, services):
        ids = self.run(env_file, "ps", "--all", "--quiet").split()
        if not ids:
            return []
        if any(not SHA256.fullmatch(value) for value in ids):
            raise ValueError("Cannot verify container IDs from Docker Compose")
        output = self.runner(self.directory, ["inspect", "--type", "container", "--format", INSPECT_FORMAT, *ids])
        consumers = []
        try:
            lines = output.splitlines()
            if len(lines) != len(ids):
                raise ValueError
            for container, line in zip(ids, lines, strict=True):
                service, project, directory, files, config_hash, oneoff, running = json.loads(line)
                if service not in services or oneoff.lower() == "true":
                    continue
                # Compose 找到同名项目的容器时，并不会核对它们是用哪些 -f 文件启动的。
                config_files = tuple(Path(path) for path in files.split(","))
                if (project != self.project or not Path(directory).is_absolute() or Path(directory).resolve() != self.directory
                        or any(not path.is_absolute() for path in config_files)
                        or tuple(path.resolve() for path in config_files) != self.files
                        or not SHA256.fullmatch(config_hash) or oneoff.lower() != "false" or type(running) is not bool):
                    raise ValueError
                consumers.append((service, config_hash, running, container))
        except (AttributeError, OSError, TypeError, ValueError):
            raise ValueError("Running consumers use different Compose inputs; supply the original project and ordered --compose-overlay files") from None
        return consumers

    def restart(self, env_file, replicas):
        # Compose 配置的默认副本数可能不同于部署时的 --scale。
        scale = [option for service, count in replicas.items() for option in ("--scale", f"{service}={count}")]
        self.run(env_file, "up", "-d", "--no-deps", "--no-build", "--pull", "never", "--force-recreate", "--wait", "--wait-timeout", "120", *scale, *replicas)


def restore_configuration(compose, env_file, journal_file, journal, original):
    restored = patch_settings(original, journal["old_values"])
    staging = env_file.with_name(".env.rotation-validation-" + uuid.uuid4().hex)
    try:
        atomic_write(staging, restored)
        if compose.configuration(staging) != (compose.project, journal["config_hash"]):
            raise ValueError("Compose configuration changed since rotation; original inputs are required for recovery")
    finally:
        staging.unlink(missing_ok=True)
    if env_file.read_bytes() != original:
        raise ValueError("Configuration changed during recovery; automatic recovery will not overwrite it")
    journal["restored_hash"] = digest(restored)
    atomic_write(journal_file, json.dumps(journal).encode())
    atomic_write(env_file, restored)


def recover_rotation(compose, env_file, journal_file, keys):
    original = env_file.read_bytes()
    try:
        journal = json.loads(journal_file.read_text(encoding="utf-8"))
        replicas = journal["replicas"]
        old_hashes, new_hashes = journal["old_service_hashes"], journal["new_service_hashes"]
        if (set(journal["old_values"]) != set(keys) or not REQUIRED_SERVICES <= replicas.keys() <= CONSUMERS
                or any(type(count) is not int or count < 1 for count in replicas.values())
                or set(replicas) != old_hashes.keys() or set(replicas) != new_hashes.keys()
                or any(not SHA256.fullmatch(value) for value in (*old_hashes.values(), *new_hashes.values()))):
            raise ValueError
        if any(value is not None and (not isinstance(value, str) or "\n" in value or "\r" in value) for value in journal["old_values"].values()):
            raise ValueError
        project = journal["project"]
        if not PROJECT_NAME.fullmatch(project) or not SHA256.fullmatch(journal["config_hash"]):
            raise ValueError
        env_hashes = [journal["candidate_hash"], journal["original_hash"]]
        if "restored_hash" in journal:
            env_hashes.append(journal["restored_hash"])
        if any(not SHA256.fullmatch(value) for value in env_hashes):
            raise ValueError
    except (AttributeError, KeyError, TypeError, ValueError):
        raise ValueError("Recovery journal lacks verifiable Compose settings; no configuration changed") from None
    if journal.get("compose_files") != [str(path) for path in compose.files] or project != compose.configuration(env_file)[0]:
        raise ValueError("Recovery requires the original Compose project and ordered --compose-overlay files")
    if digest(original) not in env_hashes:
        raise ValueError("Configuration changed since rotation; automatic recovery will not overwrite it")
    compose.project = project
    # 构建新容器或回退中断时，旧配置和候选配置的容器可能同时存在。
    if any(value not in {old_hashes[service], new_hashes[service]}
           for service, value, _, _ in compose.consumers(env_file, replicas)):
        raise ValueError("Consumer configuration changed since rotation; automatic recovery stopped")
    restore_configuration(compose, env_file, journal_file, journal, original)
    compose.restart(env_file, replicas)
    journal_file.unlink()
    return "Previous TLS configuration restored and services healthy"


def rotate(env_file, directory, executable, days=None, recover=False, runner=run_docker, validator=None, generator=None, *, overlays=(), project=None):
    tls = load_module("ensure-internal-tls")
    validator = validator or (lambda path: tls.prepare_tls(path, directory, executable))
    certificate_generator = load_module("generate-internal-test-certificates")
    if days is None:
        days = certificate_generator.DEFAULT_VALID_DAYS
    if any(key in os.environ for key in (*KEYS, DOCUMENT_KEY)):
        raise ValueError("Remove TLS directory process overrides before rotation; env-file must be authoritative")
    settings = tls.read_settings(env_file)
    if settings.get("EDUGRADE_ENV", "local") not in LOCAL_ENVIRONMENTS:
        raise ValueError("Automatic certificate generation is limited to local development")
    journal_file = env_file.with_name(env_file.name + ".tls-rotation.json")
    with rotation_lock(env_file.with_name(env_file.name + ".tls-rotation.lock")):
        original = env_file.read_bytes()
        settings = tls.read_settings(env_file)
        if env_file.read_bytes() != original:
            raise ValueError("Configuration changed while being read; automatic rotation stopped")
        if settings.get("EDUGRADE_ENV", "local") not in LOCAL_ENVIRONMENTS:
            raise ValueError("Automatic certificate generation is limited to local development")
        # 轮换 CA 时，不能让生成器未签发的 API 或外置文档服务证书失去信任。
        if settings.get("EDUGRADE_INTERNAL_TLS_PORT", "0") not in {"", "0"} or settings.get("EDUGRADE_INTERNAL_API_BASE_URL", "").lower().startswith("https://"):
            raise ValueError("API HTTPS requires coordinated PKI rotation; the local generator cannot replace its CA")
        document_url = settings.get("EDUGRADE_DOCUMENT_AI_SERVICE_URL", "").rstrip("/")
        if document_url and document_url != "https://document-ai-service:8100":
            raise ValueError("External document service requires coordinated PKI rotation")
        compose = RotationCompose(directory, overlays, project, runner, document_url)
        keys = (*KEYS, DOCUMENT_KEY) if document_url else KEYS
        if recover:
            return recover_rotation(compose, env_file, journal_file, keys)
        if journal_file.exists():
            raise ValueError("An unfinished rotation exists; use --recover before another rotation")
        certificate_generator.validate_valid_days(days)
        compose.project, config_hash = compose.configuration(env_file)
        consumers = compose.consumers(env_file, CONSUMERS)
        replicas = dict(sorted(Counter(service for service, _, running, _ in consumers if running).items()))
        if not REQUIRED_SERVICES <= replicas.keys():
            raise ValueError("Start the existing local API and grading services before a controlled rotation")
        if any(not running for service, _, running, _ in consumers if service in replicas):
            raise ValueError("Selected consumers have a mix of running and stopped replicas; reconcile the local deployment before rotation")
        old_hashes = compose.service_hashes(env_file, replicas)
        if any(old_hashes[service] != value for service, value, running, _ in consumers if running):
            raise ValueError("Running consumer configuration differs from Compose inputs; use the settings of the running deployment")
        old_values = {key: settings.get(key) for key in keys}
        root = directory / "certs" / "rotations" / uuid.uuid4().hex
        if generator is not None:
            generator(root, executable, days)
        else:
            certificate_generator.generate_certificates(root, executable, days, document_ai=bool(document_url))
        values = dict(zip(KEYS, [str(root / "internal-ca"), str(root / "grading-agent"), str(root / "math-verifier")]))
        if document_url:
            values[DOCUMENT_KEY] = str(root / "document-ai-service")
        candidate = patch_settings(original, values)
        staging = env_file.with_name(".env.rotation-validation-" + uuid.uuid4().hex)
        try:
            atomic_write(staging, candidate)
            validator(staging)
            candidate_config = compose.configuration(staging, candidate_dirs=values, replicas=replicas)
            new_hashes = compose.service_hashes(staging, replicas)
        finally:
            staging.unlink(missing_ok=True)
        # 生成或预检期间的外部配置修改不能被覆盖；日志只留非秘密路径和内容摘要。
        if env_file.read_bytes() != original:
            raise ValueError("Configuration changed during preparation; generated certificates were preserved")
        if compose.configuration(env_file) != (compose.project, config_hash):
            raise ValueError("Compose configuration changed during preparation; generated certificates were preserved")
        if sorted(compose.consumers(env_file, CONSUMERS)) != sorted(consumers):
            raise ValueError("Running consumers changed during preparation; generated certificates were preserved")
        journal = {"original_hash": digest(original), "candidate_hash": digest(candidate), "old_values": old_values,
                   "certificate_directory": str(root), "replicas": replicas, "project": compose.project,
                   "compose_files": [str(path) for path in compose.files], "config_hash": config_hash,
                   "old_service_hashes": old_hashes, "new_service_hashes": new_hashes}
        atomic_write(journal_file, json.dumps(journal).encode())
        try:
            atomic_write(env_file, candidate)
            if compose.configuration(env_file) != candidate_config:
                raise ValueError("Compose configuration changed after preparation")
            compose.restart(env_file, replicas)
        except Exception as cause:
            if env_file.read_bytes() != candidate:
                raise RuntimeError("Rotation interrupted and configuration changed; recovery journal retained") from cause
            try:
                restore_configuration(compose, env_file, journal_file, journal, candidate)
            except (OSError, ValueError, RuntimeError) as rollback_error:
                raise RuntimeError("Cannot restore previous configuration; recovery journal retained for --recover") from rollback_error
            try:
                compose.restart(env_file, replicas)
            except Exception as rollback_error:
                raise RuntimeError("Previous configuration restored; service recovery failed, journal retained for --recover") from rollback_error
            journal_file.unlink()
            raise RuntimeError("New TLS health check failed; previous configuration and services restored") from cause
        journal_file.unlink()
        return "New TLS certificates active; services healthy; old certificate directories preserved"


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--env-file", type=Path, required=True)
    parser.add_argument("--compose-directory", type=Path, required=True)
    parser.add_argument("--compose-overlay", type=Path, action="append", default=[], help="Repeat for each overlay in the same order used to start the project")
    parser.add_argument("--project-name", help="Same project name as the original Compose -p option, when specified")
    parser.add_argument("--days", type=int)
    parser.add_argument("--openssl", default="")
    parser.add_argument("--apply", action="store_true")
    parser.add_argument("--recover", action="store_true")
    args = parser.parse_args()
    if not args.apply:
        print("Plan: validate a new local certificate directory, switch TLS directories, recreate running consumers, check health, restore on failure. Use --apply to execute; --recover --apply resumes a failed rollback.")
        return
    try:
        tls = load_module("ensure-internal-tls")
        overlays = tuple(path.resolve(strict=True) for path in args.compose_overlay)
        if any(not path.is_file() for path in overlays):
            raise ValueError("Compose overlays must be accessible files")
        print(rotate(args.env_file.resolve(strict=True), args.compose_directory.resolve(strict=True),
                     tls.openssl_executable(args.openssl), args.days, args.recover, overlays=overlays, project=args.project_name))
    except (OSError, ValueError, RuntimeError) as error:
        parser.exit(1, str(error) + "\n")


if __name__ == "__main__":
    main()
