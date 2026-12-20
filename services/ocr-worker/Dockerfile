ARG OCR_PYTHON_IMAGE=python:3.11.15-slim-trixie
FROM ${OCR_PYTHON_IMAGE}

# 可复用非 root 基础镜像，安装依赖时需要构建权限。
USER root

ARG PIP_INDEX_URL=https://pypi.org/simple

ENV PYTHONDONTWRITEBYTECODE=1
ENV PYTHONUNBUFFERED=1

WORKDIR /app

# Pillow 负责输入裁剪，MathText 负责校验公式候选；识别由租户配置的多模态 API 执行。
RUN --mount=type=cache,target=/root/.cache/pip,sharing=locked \
    python -m pip install --index-url "$PIP_INDEX_URL" \
      "pip==26.2.2" "setuptools==84.1.0" "Pillow==13.0.0" "matplotlib>=3.9,<4"

COPY packages/worker-runtime-python /tmp/worker-runtime-python
COPY services/ocr-worker/pyproject.toml ./pyproject.toml
COPY services/ocr-worker/ocr_worker ./ocr_worker
# 上方已固定 setuptools 版本，避免每次源码重建时创建两个
# 隔离构建环境，并重复下载 setuptools。
RUN python -m pip install --no-cache-dir --no-build-isolation --index-url "$PIP_INDEX_URL" /tmp/worker-runtime-python . \
    && install -d -o nobody -g nogroup /home/ocr-worker/.config/matplotlib \
    && install -d -m 0700 -o nobody -g nogroup /app/state

ENV HOME=/home/ocr-worker
ENV MPLCONFIGDIR=/home/ocr-worker/.config/matplotlib

USER nobody

# 在镜像中一次性生成字体索引。运行时渲染验证启动时
# 就不会出现权限警告，也无需每个容器重复扫描。
RUN python -c "from matplotlib import font_manager; font_manager._load_fontmanager()"

ENV EDUGRADE_WORKER_HEALTH_FILE=/app/state/worker-healthy
HEALTHCHECK --interval=30s --timeout=5s --start-period=5m --retries=3 \
    CMD ["python", "-m", "edugrade_worker_runtime.healthcheck"]
CMD ["python", "-m", "ocr_worker"]
