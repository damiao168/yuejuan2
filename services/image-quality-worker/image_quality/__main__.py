from __future__ import annotations

import logging

from edugrade_worker_runtime import WorkerLoopRunner, configure_json_logging
from edugrade_worker_runtime.gateway import SessionRefreshError

from image_quality.api import APIError, AuthenticationError, EduGradeImageQualityClient
from image_quality.config import load_api_config, load_engine_config
from image_quality.runner import ImageQualityRunner


def main() -> None:
    api_config = load_api_config()
    engine_config = load_engine_config()
    configure_json_logging(engine_config.worker_instance_id)
    log = logging.getLogger("edugrade.image_quality_worker")
    client = EduGradeImageQualityClient(
        base_url=api_config.base_url,
        tenant_code=api_config.tenant_code,
        username=api_config.username,
        password=api_config.password,
    )
    runner = ImageQualityRunner(client, engine_config)

    with WorkerLoopRunner.handling_signals(engine_config.poll_interval) as loop:
        authenticated = False

        def before_claim() -> None:
            nonlocal authenticated
            if not authenticated:
                # 首次登录在认领前完成。任务开始后，所有重登交给客户端的会话锁。
                client.login()
                authenticated = True
                log.info("worker authenticated")

        def on_error(exc: Exception) -> float | None:
            if isinstance(exc, AuthenticationError):
                if not authenticated or (isinstance(exc.__cause__, SessionRefreshError) and client.token is None):
                    log.warning("worker authentication expired; login will be retried")
                else:
                    log.warning("worker request authentication failed; polling will continue")
            elif isinstance(exc, APIError):
                log.warning("worker API request failed; polling will continue", extra={"error_type": type(exc).__name__})
            else:
                log.exception("unexpected image-quality worker error; polling will continue")
            return getattr(exc, "retry_after", None)

        runner.run(loop, before_claim=before_claim, on_error=on_error)


if __name__ == "__main__":
    main()
