"""跨评分进程的短期回执。数据库任务仍负责超时、接管及最终结果核对。"""

import hashlib
import hmac
import json
import os
import re
import time
from dataclasses import dataclass, field

from edugrade_worker_runtime.secrets import secret_from_env

from .errors import AgentError
from .execution_diagnostics import terminal_execution_error


@dataclass(frozen=True)
class ReceiptConfig:
    host: str
    ca_file: str
    password: str = field(repr=False)
    key: bytes = field(repr=False)
    port: int = 6379

    @classmethod
    def from_env(cls):
        host = os.getenv("EDUGRADE_GRADING_RECEIPT_REDIS_HOST", "").strip()
        ca_file = os.getenv("EDUGRADE_GRADING_RECEIPT_REDIS_CA_FILE", "").strip()
        password = secret_from_env("EDUGRADE_GRADING_RECEIPT_REDIS_PASSWORD", "")
        key = secret_from_env("EDUGRADE_GRADING_RECEIPT_KEY", "")
        port = os.getenv("EDUGRADE_GRADING_RECEIPT_REDIS_PORT", "").strip()
        # 半套配置必须阻止启动，否则不同副本可能各自调用一次模型。
        if not any((host, ca_file, password, key, port)):
            return None
        if not re.fullmatch(r"[0-9a-fA-F]{64}", key) or not re.fullmatch(r"[0-9]{1,5}", port or "6379"):
            raise ValueError("invalid grading receipt Redis configuration")
        config = cls(host, ca_file, password, bytes.fromhex(key), int(port or 6379))
        config.validate()
        return config

    def validate(self):
        # 直接构造设置和读取环境变量的入口使用同一校验，不能让半套密钥随工作进程启动。
        if (not isinstance(self.host, str) or not re.fullmatch(r"[A-Za-z0-9_.-]+", self.host)
                or not isinstance(self.ca_file, str) or not os.path.isfile(self.ca_file)
                or type(self.port) is not int or not 1 <= self.port <= 65535
                or not isinstance(self.password, str) or not re.fullmatch(r"[0-9a-fA-F]{64}", self.password)
                or not isinstance(self.key, bytes) or len(self.key) != 32
                or hmac.compare_digest(self.key, bytes.fromhex(self.password))):
            raise ValueError("invalid grading receipt Redis configuration")


def open_receipts(settings):
    config = settings.receipt_config
    if config is None:
        return None
    config.validate()
    from redis import Redis
    from redis.backoff import NoBackoff
    from redis.retry import Retry

    client = Redis(
        host=config.host, port=config.port, username="edugrade-grading", password=config.password,
        ssl=True, ssl_ca_certs=config.ca_file, ssl_cert_reqs="required", ssl_check_hostname=True,
        socket_timeout=2, socket_connect_timeout=2, retry=Retry(NoBackoff(), 0),
        protocol=2, decode_responses=False, max_connections=32,
    )
    return SharedReceipts(client, config.key, settings.idempotency_ttl_seconds)


# 完成与释放都必须还持有最初的占位。超时进程不得覆盖接管进程的结果。
_FINISH = """
if redis.call('GET', KEYS[1]) ~= ARGV[1] then return 0 end
if ARGV[2] == '' then return redis.call('DEL', KEYS[1]) end
redis.call('SET', KEYS[1], ARGV[2], 'EX', ARGV[3])
return 1
"""

# 只测 PING 无法发现只读副本或回执账号缺少脚本权限。探针在专用键上核对实际读写能力。
_PROBE = """
if not redis.call('SET', KEYS[1], ARGV[1], 'NX', 'EX', 10) then return 0 end
if redis.call('GET', KEYS[1]) ~= ARGV[1] then return 0 end
return redis.call('DEL', KEYS[1])
"""


class SharedReceipts:
    def __init__(self, client, key, ttl):
        from cryptography.hazmat.primitives.ciphers.aead import AESGCM

        self.client = client
        self.cipher = AESGCM(key)
        self.ttl = ttl

    def ready(self):
        token = os.urandom(16).hex()
        return self.client.eval(_PROBE, 1, "edugrade:grading:receipt:probe:" + token, token) == 1

    @staticmethod
    def _unavailable(request_id):
        return AgentError("model_unavailable", "grading receipt unavailable", status=503,
                          retryable=True, request_id=request_id)

    def _encode(self, identity, result=None, error=None):
        # 回执可能含学生作答片段。只存经校验的响应或结构化错误，禁止存请求、模型凭据和异常对象。
        payload = {"result": result}
        if error is not None:
            payload = {"error": {
                "code": error.code, "message": error.message, "status": error.status,
                "retryable": error.retryable, "execution_diagnostics": error.execution_diagnostics,
                **error.upstream_diagnostics(),
            }}
        nonce = os.urandom(12)
        data = json.dumps(payload, ensure_ascii=False, allow_nan=False, separators=(",", ":")).encode()
        return nonce + self.cipher.encrypt(nonce, data, identity)

    def _replay(self, value, identity, request_id):
        from cryptography.exceptions import InvalidTag

        try:
            payload = json.loads(self.cipher.decrypt(value[:12], value[12:], identity))
            if "error" in payload:
                raise AgentError(request_id=request_id, **payload["error"])
            return payload["result"], True
        except (InvalidTag, KeyError, ValueError, TypeError):
            # 密钥不一致、损坏或调换的回执不能当成未命中再派发。
            raise self._unavailable(request_id) from None

    @staticmethod
    def _key(protocol, storage_id):
        return b"edugrade:grading:receipt:" + protocol.encode() + b":" + hashlib.sha256(storage_id.encode()).hexdigest().encode()

    def _existing(self, value, identity, fingerprint, request_id):
        if not value or len(value) < 33:
            raise self._unavailable(request_id)
        if not hmac.compare_digest(value[:32], fingerprint):
            raise AgentError("idempotency_conflict", "request identity changed", status=409, request_id=request_id)
        if value[32:33] == b"R":
            return self._replay(value[33:], identity, request_id)
        # 占位由请求指纹、状态字节和 16 字节随机数构成，残缺回执不得视为仍在执行。
        if value[32:33] != b"P" or len(value) != len(fingerprint) + 1 + 16:
            raise self._unavailable(request_id)
        return None

    def lookup(self, protocol, request_id, digest, *, storage_id):
        """只读已完成的回执。缺失和占位中都没有可用证据，损坏或读取失败则拒绝继续。"""
        from redis.exceptions import RedisError

        key = self._key(protocol, storage_id)
        fingerprint = bytes.fromhex(digest)
        try:
            value = self.client.get(key)
        except (OSError, RedisError):
            raise self._unavailable(request_id) from None
        if value is None:
            return None
        completed = self._existing(value, key + fingerprint, fingerprint, request_id)
        return completed[0] if completed else None

    def run(self, protocol, request_id, digest, timeout, infer, terminal=terminal_execution_error, *,
            storage_id=None, cache_success=True):
        from redis.exceptions import RedisError

        # 只有可以跨请求复用的模型能力才另传存储身份，错误仍归属本次请求。
        key = self._key(protocol, storage_id or request_id)
        fingerprint = bytes.fromhex(digest)
        identity = key + fingerprint
        claim = fingerprint + b"P" + os.urandom(16)
        deadline = time.monotonic() + timeout
        try:
            # Redis 7 的 SET NX GET 原子返回旧值。占位覆盖推理预算和回执窗口，进程中断后不立即重做。
            existing = self.client.set(key, claim, nx=True, get=True, ex=timeout + self.ttl)
            if existing is not None:
                while True:
                    completed = self._existing(existing, identity, fingerprint, request_id)
                    if completed:
                        return completed
                    remaining = deadline - time.monotonic()
                    if remaining <= 0:
                        raise AgentError("model_timeout", "grading request is still running", status=504,
                                         retryable=True, request_id=request_id)
                    time.sleep(min(remaining, 0.1))
                    existing = self.client.get(key)
        except (OSError, RedisError):
            raise self._unavailable(request_id) from None

        try:
            result = infer()
        except AgentError as exc:
            self._finish(key, claim, identity, request_id, error=exc if terminal(exc) else None)
            raise
        except Exception:  # noqa: BLE001 - 供应商的未知异常可能包含请求原文，仅返回固定错误。
            # 未知异常可能发生在外部请求发出后，保留占位，不能当作模型明确未接收。
            raise AgentError("internal_error", "grading operation failed", status=500, request_id=request_id) from None
        # 自动探测只需记住暂时失败。成功由持有连接占位的调用方发布，避免两份证据到期时间不同。
        self._finish(key, claim, identity, request_id, result=result if cache_success else None)
        return result, False

    def _finish(self, key, claim, identity, request_id, result=None, error=None):
        from redis.exceptions import RedisError

        try:
            # 不需要回放时也要核对占位再释放。发布失败时不降级到本地缓存。
            data = b"" if result is None and error is None else claim[:32] + b"R" + self._encode(identity, result, error)
            if self.client.eval(_FINISH, 1, key, claim, data, self.ttl) != 1:
                raise self._unavailable(request_id)
        except (OSError, RedisError, TypeError, ValueError, OverflowError):
            raise self._unavailable(request_id) from None
