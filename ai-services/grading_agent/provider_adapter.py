import re
from collections.abc import Callable
from functools import partial
from typing import Protocol, runtime_checkable
from urllib.parse import urlsplit

_ADAPTER_TYPE = re.compile(r"^[a-z0-9][a-z0-9._-]{0,127}$")


@runtime_checkable
class ProviderAdapter(Protocol):
    """外部模型适配器共用的执行入口。"""

    def session(self, request_id):
        ...

    def request(self, grading_request, repair_reason=None):
        ...

    def request_structured(self, request_id, messages, schema, name):
        ...

    def ready(self):
        ...


AdapterFactory = Callable[[object], ProviderAdapter]


class ProviderAdapterRegistry:
    """Explicit allowlist of adapter implementations available in this build."""

    def __init__(self):
        self._factories: dict[str, AdapterFactory] = {}

    def register(self, adapter_type, factory):
        key = str(adapter_type).strip()
        if not _ADAPTER_TYPE.fullmatch(key):
            raise ValueError("adapter type must be a bounded identifier")
        if key in self._factories:
            raise ValueError(f"adapter type is already registered: {key}")
        if not callable(factory):
            raise TypeError("adapter factory must be callable")
        self._factories[key] = factory

    def create(self, settings):
        adapter_type = str(settings.adapter_type).strip()
        factory = self._factories.get(adapter_type)
        if factory is None:
            raise ValueError(f"adapter type is not enabled in this build: {adapter_type}")
        adapter = factory(settings)
        if not isinstance(adapter, ProviderAdapter):
            raise TypeError(f"adapter does not implement ProviderAdapter: {adapter_type}")
        return adapter

    def enabled_types(self):
        return tuple(sorted(self._factories))


def default_provider_adapter_registry():
    # 保留局部导入，让协议不依赖任何供应商运行时。
    from .managed_model import public_json_transport, public_model_ready
    from .model import DashScopeNativeAdapter, OpenAICompatibleAdapter

    api_transport = partial(public_json_transport, retry_transient=True)

    def openai_compatible(settings):
        if not settings.model_base_url or settings.is_test_model_url(urlsplit(settings.model_base_url)):
            return OpenAICompatibleAdapter(settings)
        return OpenAICompatibleAdapter(
            settings,
            transport=api_transport,
            ready_transport=partial(public_model_ready, settings.model_base_url, settings.model_api_key,
                                    settings.model_ready_timeout_seconds),
        )

    registry = ProviderAdapterRegistry()
    registry.register("openai_compatible", openai_compatible)
    registry.register("dashscope_native", partial(DashScopeNativeAdapter, transport=api_transport))
    return registry


def build_provider_adapter(settings, registry=None):
    active_registry = registry or default_provider_adapter_registry()
    return active_registry.create(settings)
