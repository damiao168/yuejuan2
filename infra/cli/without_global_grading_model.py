"""以空的全局模型设置运行部署命令，保留部署文件。"""

import os
import subprocess
import sys

GLOBAL_MODEL_FIELDS = (
    "EDUGRADE_GRADING_MODEL_BASE_URL",
    "EDUGRADE_GRADING_MODEL_API_KEY",
    "EDUGRADE_GRADING_MODEL_NAME",
    "EDUGRADE_AI_MODEL_VERSION",
)


if __name__ == "__main__":
    # Windows PowerShell 5.1 会删除值为空的环境变量，导致 Compose 重新读取 .env 中的旧连接。
    # 显式传递空值，预检和 Compose 子进程都能识别宿主覆盖。
    environment = {**os.environ, **dict.fromkeys(GLOBAL_MODEL_FIELDS, "")}
    sys.exit(subprocess.call([sys.executable, "-B", *sys.argv[1:]], env=environment))
