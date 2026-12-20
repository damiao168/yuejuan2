ARG QUALITY_PYTHON_IMAGE=python:3.11.15-slim-trixie
FROM ${QUALITY_PYTHON_IMAGE}

ENV PYTHONDONTWRITEBYTECODE=1
ENV PYTHONUNBUFFERED=1

WORKDIR /app

COPY packages/worker-runtime-python /tmp/worker-runtime-python
COPY services/image-quality-worker/pyproject.toml ./pyproject.toml
RUN python -m pip install --no-cache-dir --timeout 180 --retries 10 \
      "pip==26.2.2" "setuptools==84.1.0" \
    && python -m pip install --no-cache-dir --timeout 180 --retries 10 \
      "numpy==2.4.6" "opencv-python-headless==5.0.0.93" "pillow==13.0.0"

COPY services/image-quality-worker/image_quality ./image_quality
# 复用上一层的图像依赖，并按共享运行时声明补齐其传输依赖。
RUN python -m pip install --no-cache-dir --no-build-isolation --timeout 180 --retries 10 /tmp/worker-runtime-python . \
    && install -d -m 0700 -o nobody -g nogroup /app/state

USER nobody

ENV EDUGRADE_WORKER_HEALTH_FILE=/app/state/worker-healthy
HEALTHCHECK --interval=30s --timeout=5s --start-period=45s --retries=3 \
    CMD ["python", "-m", "edugrade_worker_runtime.healthcheck"]
CMD ["python", "-m", "image_quality"]
