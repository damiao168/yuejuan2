"""评分和文档进程分别缓存本进程的模型探测结果。"""

import threading


class ModelRuntime:
    def __init__(self, settings, model):
        self.settings = settings
        self.model = model
        self._readiness_lock = threading.Lock()
        self._readiness_ready = False

    def readiness(self):
        with self._readiness_lock:
            return self._readiness_ready

    def _dependencies_ready(self):
        return True

    def refresh_readiness(self):
        try:
            # 学校模型随请求下发。无全局连接时只检查本进程依赖，不能探测或承诺各校供应商可用。
            ready = not self.settings.model_base_url or bool(self.model.ready())
            ready = ready and self._dependencies_ready()
        except Exception:  # noqa: BLE001 - 依赖探测失败时拒绝放行。
            ready = False
        with self._readiness_lock:
            # 探测都在锁外完成，避免读者阻塞或读到尚未核对完依赖的中间状态。
            self._readiness_ready = ready
        return ready
