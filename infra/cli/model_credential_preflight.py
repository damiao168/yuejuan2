"""Python 和 PowerShell 共享的 Compose 模型凭据配置校验。"""

import json
import re
import sys


MODEL_PLACEHOLDER = re.compile(r"change_me|change-before-production|replace_with", re.IGNORECASE)


class ModelCredentialError(ValueError):
    """只包含键名或条目位置，调用者可直接输出。"""


def utf16_length(value):
    # PowerShell 的 Length 按 UTF-16 码元计数，模型密钥则按 Go 的 UTF-8 字节数检查。
    return len(value.encode("utf-16-le", errors="surrogatepass")) // 2


def valid_model_secret(value):
    return len(value.strip().encode("utf-8", errors="replace")) >= 32 and not MODEL_PLACEHOLDER.search(value)


def check_model_credentials(values):
    master = values.get("EDUGRADE_MODEL_CREDENTIAL_MASTER_KEY", "")
    ring = values.get("EDUGRADE_MODEL_CREDENTIAL_KEYS", "")
    master_file = values.get("EDUGRADE_MODEL_CREDENTIAL_MASTER_KEY_FILE", "").strip()
    ring_file = values.get("EDUGRADE_MODEL_CREDENTIAL_KEYS_FILE", "").strip()
    if master_file and master.strip():
        raise ModelCredentialError("EDUGRADE_MODEL_CREDENTIAL_MASTER_KEY and EDUGRADE_MODEL_CREDENTIAL_MASTER_KEY_FILE cannot both be set.")
    if ring_file and ring.strip():
        raise ModelCredentialError("EDUGRADE_MODEL_CREDENTIAL_KEYS and EDUGRADE_MODEL_CREDENTIAL_KEYS_FILE cannot both be set.")
    if not (master or master_file or ring or ring_file):
        raise ModelCredentialError("A model credential master key or key ring is required.")

    evidence = values.get("EDUGRADE_REVIEW_EVIDENCE_HMAC_KEY", "")
    if utf16_length(evidence) < 32 or MODEL_PLACEHOLDER.search(evidence):
        raise ModelCredentialError("EDUGRADE_REVIEW_EVIDENCE_HMAC_KEY must be a unique secret of at least 32 characters.")
    ids = {"legacy-v1"} if master or master_file else set()
    secrets = set()
    # *_FILE 是容器内路径。预检只校验内联值，挂载后的内容由 API 启动时校验。
    if master and not master_file:
        if not valid_model_secret(master):
            raise ModelCredentialError("EDUGRADE_MODEL_CREDENTIAL_MASTER_KEY must be a unique secret of at least 32 characters.")
        if master == evidence:
            raise ModelCredentialError("Model credentials and review evidence must use independent secrets.")
        secrets.add(master)
    if ring and not ring_file:
        for index, entry in enumerate(ring.split(","), 1):
            # 首项空 legacy-v1 引用现存主密钥，可在轮换期间作为活动密钥。
            if index == 1 and entry == "legacy-v1:" and (master or master_file):
                continue
            key, separator, secret = entry.partition(":")
            if not separator or not re.fullmatch(r"[a-z0-9][a-z0-9_-]{0,31}", key) or not valid_model_secret(secret):
                raise ModelCredentialError(f"EDUGRADE_MODEL_CREDENTIAL_KEYS entry {index} must supply a valid key id and unique secret of at least 32 characters.")
            if key in ids or secret in secrets:
                raise ModelCredentialError(f"EDUGRADE_MODEL_CREDENTIAL_KEYS entry {index} repeats a key id or secret.")
            if secret == evidence:
                raise ModelCredentialError("Model credentials and review evidence must use independent secrets.")
            ids.add(key)
            secrets.add(secret)


def run_stdin():
    # PowerShell 传入已按原合同解析的有效配置。值只通过 stdin，避免命令行参数和临时文件暴露密钥。
    try:
        values = json.load(sys.stdin.buffer)
    except ValueError:
        print("Cannot decode model credential preflight input.")
        return 1
    if not isinstance(values, dict) or any(not isinstance(value, str) for value in values.values()):
        print("Invalid model credential preflight input.")
        return 1
    try:
        check_model_credentials(values)
    except ModelCredentialError as error:
        print(error)
        return 1
    return 0


if __name__ == "__main__":
    raise SystemExit(run_stdin())
