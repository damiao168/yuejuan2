"""评分进程的外部生成熔断器；内部 HTTP 和就绪探测不计入状态。"""

import hashlib
import threading
import time
from contextlib import contextmanager
from contextvars import ContextVar
from dataclasses import dataclass
from urllib.error import HTTPError
from urllib.parse import urlsplit

from .errors import CIRCUIT_OPEN, AgentError

FAILURE_THRESHOLD = 3
COOLDOWN_SECONDS = 30
STATE_RETENTION_SECONDS = 300
MAX_KEYS = 1024

_record_status = ContextVar("provider_circuit_record_status", default=None)


def provider_key(provider, base_url, model):
    """哈希只用于进程内状态关联，配置地址和模型名不保存在状态中。"""
    endpoint = urlsplit(base_url.strip().rstrip("/"))
    host = endpoint.hostname or ""
    if ":" in host:
        host = f"[{host}]"
    port = endpoint.port
    if port is not None and not (endpoint.scheme == "https" and port == 443):
        host = f"{host}:{port}"
    material = "\0".join((provider.strip().lower(), endpoint._replace(netloc=host).geturl(), model.strip()))
    return hashlib.sha256(material.encode()).digest()


def record_response_status(status):
    record = _record_status.get()
    if record is not None and isinstance(status, int) and 100 <= status <= 599:
        record(status)


@dataclass
class _State:
    failures: int = 0
    generation: int = 0
    in_flight: int = 0
    probe: bool = False
    open_until: float = 0
    updated: float = 0


class ProviderCircuit:
    def __init__(self, now=time.monotonic, limit=MAX_KEYS):
        self._now = now
        self._limit = limit
        self._lock = threading.Lock()
        self._states = {}
        self._opened = self._rejected = self._untracked = 0

    def _admit(self, key, request_id, diagnostics):
        with self._lock:
            now = self._now()
            entry = self._states.get(key)
            if entry is not None and (entry.probe or now < entry.open_until):
                self._rejected += 1
                raise AgentError(CIRCUIT_OPEN, "model provider is temporarily unavailable",
                                 status=503, request_id=request_id, execution_diagnostics=diagnostics)
            if entry is None or (not entry.open_until and self._expired(entry, now)):
                if len(self._states) >= self._limit:
                    # 同一端点仍按半开恢复，只有需要新槽位时才回收长期无调用的状态。
                    self._states = {other: value for other, value in self._states.items()
                                    if not self._expired(value, now)}
                # 表满时保留受保护端点的状态；新端点继续发送并记录未跟踪次数。
                if len(self._states) >= self._limit:
                    self._untracked += 1
                    return None, 0
                entry = self._states[key] = _State()
            entry.in_flight += 1
            entry.probe = bool(entry.open_until)
            return entry, entry.generation

    @staticmethod
    def _expired(entry, now):
        return not entry.in_flight and now - entry.updated >= STATE_RETENTION_SECONDS

    def _complete(self, key, entry, generation, status):
        with self._lock:
            entry.in_flight -= 1
            # 熔断前并发发出的请求可能迟到；其结果不能更改半开探针的判定。
            if entry.generation == generation:
                now = self._now()
                entry.updated = now
                if status == 429 or 500 <= status < 600:
                    entry.failures += 1
                    if entry.probe or entry.failures >= FAILURE_THRESHOLD:
                        entry.generation += 1
                        entry.open_until = now + COOLDOWN_SECONDS
                        self._opened += 1
                elif 200 <= status < 300:
                    entry.failures = 0
                    entry.open_until = 0
                # 凭据、业务输入和无 HTTP 状态的故障都不证明供应商恢复。
                entry.probe = False
            if not entry.in_flight and not entry.failures:
                self._states.pop(key)

    @contextmanager
    def generation(self, key, request_id, diagnostics):
        entry, generation = self._admit(key, request_id, diagnostics)
        status = 0

        def record_status(value):
            nonlocal status
            status = value

        token = _record_status.set(record_status)
        try:
            yield
        except HTTPError as exc:
            status = exc.code
            raise
        except AgentError as exc:
            status = status or exc.upstream_http_status or 0
            raise
        else:
            status = status or 200
        finally:
            _record_status.reset(token)
            if entry is not None:
                self._complete(key, entry, generation, status)

    def metrics(self):
        """Prometheus 文本只按进程汇总，不导出任何连接标识。"""
        with self._lock:
            now = self._now()
            opened, rejected, untracked = self._opened, self._rejected, self._untracked
            active = sum(entry.probe or now < entry.open_until for entry in self._states.values())
        return (
            "# HELP edugrade_model_provider_circuits_open External provider circuits cooling down or running a recovery probe.\n"
            "# TYPE edugrade_model_provider_circuits_open gauge\n"
            f"edugrade_model_provider_circuits_open {active}\n"
            "# HELP edugrade_model_provider_circuit_opened_total External provider circuit openings, including failed recovery probes.\n"
            "# TYPE edugrade_model_provider_circuit_opened_total counter\n"
            f"edugrade_model_provider_circuit_opened_total {opened}\n"
            "# HELP edugrade_model_provider_circuit_rejected_total Model generations blocked by an external provider circuit.\n"
            "# TYPE edugrade_model_provider_circuit_rejected_total counter\n"
            f"edugrade_model_provider_circuit_rejected_total {rejected}\n"
            "# HELP edugrade_model_provider_circuit_untracked_total Model generations admitted without circuit tracking because capacity was exhausted.\n"
            "# TYPE edugrade_model_provider_circuit_untracked_total counter\n"
            f"edugrade_model_provider_circuit_untracked_total {untracked}\n"
        )


generation_circuit = ProviderCircuit()
