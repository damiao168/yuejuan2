"""三个启动命令共用 Uvicorn 监听和 TLS 策略，业务路由在绑定端口前组装。"""

import socket
import ssl
import threading
from collections.abc import Callable
from dataclasses import dataclass, field, replace

import uvicorn
from uvicorn.supervisors import Multiprocess

from .app import GradingAgentApplication
from .asgi import create_app
from .config import Settings
from .grading_receipts import ReceiptConfig
from .model_runtime import ModelRuntime
from .provider_adapter import build_provider_adapter


def _tls_context(config, _default_factory):
    # 由事件循环逐连接握手，不能在监听 socket 上阻塞等待客户端发送证书协商数据。
    context = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
    context.minimum_version = ssl.TLSVersion.TLSv1_2
    context.load_cert_chain(config.ssl_certfile, config.ssl_keyfile)
    return context


def _config(settings, app, *, factory=False):
    return uvicorn.Config(
        app, host=settings.host, port=settings.port, workers=settings.workers, factory=factory,
        interface="asgi3", http="h11", loop="asyncio", lifespan="on", ws="none",
        # 禁止默认访问日志记录原始路径和查询串，也不信任转发头改写对端信息。
        access_log=False, log_config=None, log_level="warning", proxy_headers=False, server_header=False,
        ssl_certfile=settings.tls_cert_file or None,
        ssl_keyfile=settings.tls_key_file or None,
        ssl_context_factory=_tls_context if settings.tls_cert_file else None,
        timeout_worker_healthcheck=30,
    )


def _validate_receipts(settings, enable_grading):
    # 即使每个容器只有一个进程，重启或扩容也会丢失本地回执。只有开发测试单进程可以例外。
    if not enable_grading:
        return
    if settings.receipt_config is None:
        if settings.workers == 1 and settings.environment in {"local", "development", "dev", "test"}:
            return
        raise ValueError("production or multiple grading workers require shared Redis receipts")
    if not isinstance(settings.receipt_config, ReceiptConfig):
        raise TypeError("invalid grading Redis receipt configuration type")
    settings.receipt_config.validate()


class GradingAgentHTTPServer:
    enable_grading = True
    enable_documents = True
    service_name = "grading-agent"

    @classmethod
    def build_app(cls, application):
        return create_app(
            application,
            service_name=cls.service_name,
            enable_grading=cls.enable_grading,
            enable_documents=cls.enable_documents,
        )

    def __init__(self, address, application):
        # 直接嵌入时也以实际监听地址检查明文回环限制，不能借用配置中的回环地址。
        settings = replace(application.settings, host=address[0], port=address[1])
        settings._validate_credentials_and_listener()
        if settings.workers != 1:
            raise ValueError("multiple workers require a service entrypoint")
        _validate_receipts(settings, self.enable_grading)
        self.app = self.build_app(application)
        config = _config(settings, self.app)
        self.server = uvicorn.Server(config)
        self._stopped = threading.Event()
        self.socket = socket.create_server(address, backlog=config.backlog)
        self.server_address = self.socket.getsockname()
        self.server_port = self.server_address[1]

    def serve_forever(self):
        try:
            self.server.run(sockets=[self.socket])
        finally:
            self._stopped.set()

    def shutdown(self):
        # 嵌入方在另一线程发起停机，等 Uvicorn 结束请求并退出 lifespan 再交还监听资源。
        self.server.should_exit = True
        self._stopped.wait()

    def server_close(self):
        self.socket.close()

    def __enter__(self):
        return self

    def __exit__(self, *_exc):
        self.server_close()


class GradingHTTPServer(GradingAgentHTTPServer):
    enable_documents = False


class DocumentHTTPServer(GradingAgentHTTPServer):
    enable_grading = False
    service_name = "document-ai-service"


def serve(settings=None):
    _serve(settings, GradingAgentApplication, GradingAgentHTTPServer)


def serve_grading(settings=None):
    _serve(settings, GradingAgentApplication, GradingHTTPServer)


def serve_documents(settings=None):
    # 文档处理只需要模型连接和就绪探测，不初始化评分提示词、契约或幂等缓存。
    _serve(settings, _document_application, DocumentHTTPServer)


def _document_application(settings):
    return ModelRuntime(settings, build_provider_adapter(settings))


@dataclass(frozen=True)
class _WorkerFactory:
    # 进程监督器可能在错误日志里格式化工厂，不能让令牌和模型密钥随 Settings 一起输出。
    settings: Settings = field(repr=False)
    application_type: Callable[[Settings], ModelRuntime]
    server_type: type[GradingAgentHTTPServer]

    def __call__(self):
        return self.server_type.build_app(self.application_type(self.settings))


def _serve_workers(settings, application_type, server_type):
    # 父进程在绑定前检查证书和契约。子进程仅接收工厂与配置，各自构建连接池、锁和探测任务。
    factory = _WorkerFactory(settings, application_type, server_type)
    config = _config(settings, factory, factory=True)
    if config.ssl_context_factory is not None:
        _tls_context(config, None)
    factory()
    with socket.create_server((settings.host, settings.port), backlog=config.backlog) as listener:
        Multiprocess(config, sockets=[listener]).run()


def _serve(settings, application_type, server_type):
    settings = settings or Settings.from_env()
    # 调用方直接传入 Settings 仍须检查监听边界，拒绝发生在加载应用和绑定端口之前。
    settings._validate_credentials_and_listener()
    _validate_receipts(settings, server_type.enable_grading)
    if settings.workers > 1:
        _serve_workers(settings, application_type, server_type)
        return
    application = application_type(settings)
    server = server_type((settings.host, settings.port), application)
    try:
        server.serve_forever()
    finally:
        server.server_close()
