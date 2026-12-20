import os
from pathlib import Path


def secret_from_env(name: str, default: str | None = None) -> str:
    """读取内联凭据或 UTF-8 文件。未指定默认值时，缺少两种来源会抛出 KeyError。"""
    file_variable = f"{name}_FILE"
    path = os.getenv(file_variable, "").strip()
    if not path:
        return os.environ[name] if default is None else os.getenv(name, default)
    # 同时配置时拒绝启动，避免轮换文件后仍使用旧环境变量。错误不包含文件路径或凭据。
    if os.getenv(name):
        raise ValueError(f"set only one of {name} and {file_variable}")
    try:
        with Path(path).open("rb") as secret:
            raw = secret.read(8193)
        credential = raw.decode("utf-8").rstrip("\r\n")
    except (OSError, UnicodeError):
        raise ValueError(f"could not read a UTF-8 secret from {file_variable}") from None
    if len(raw) > 8192 or not credential or any(character.isspace() or ord(character) < 32 for character in credential):
        raise ValueError(f"{file_variable} must contain one non-empty credential of at most 8192 bytes")
    return credential
