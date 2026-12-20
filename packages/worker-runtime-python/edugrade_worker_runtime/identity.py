import os
import socket


def replica_worker_id(configured_id: str) -> str:
    """Compose 副本共享账号和配置，用容器主机名及进程号区分租约所有者。"""
    if not configured_id.strip() or os.getenv("EDUGRADE_WORKER_REPLICA_IDENTITY") != "true":
        return configured_id
    return f"{configured_id}-{socket.gethostname()}-{os.getpid()}"
