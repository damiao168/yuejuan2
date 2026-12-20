"""按部署目录加载评分契约。只使用随服务发布的文件，不向网络解析引用。"""

import json
import math
import os
from fractions import Fraction
from functools import lru_cache
from pathlib import Path
from types import MappingProxyType

from jsonschema import Draft202012Validator, ValidationError, validators
from referencing import Registry, Resource
from referencing.exceptions import Unresolvable

_DOCUMENTS = (
    "v3/probe.request", "v3/probe.response", "v3/observe.request", "v3/observe.response",
    "v3/request", "v3/response", "v2/request", "v2/response", "v1/request", "v1/response",
)


def _multiple_of(validator, divisor, value, _schema):
    # v2 媒体框按十进制百万分之一绑定。二进制浮点直接相除会误拒 0.1 等合法坐标。
    if validator.is_type(value, "number") and Fraction(str(value)) % Fraction(str(divisor)):
        yield ValidationError("invalid decimal precision")


_Validator = validators.extend(
    Draft202012Validator,
    validators={"multipleOf": _multiple_of},
    type_checker=Draft202012Validator.TYPE_CHECKER.redefine_many({
        # 和 Go 的 JSON 字段保持一致。整数不能由 true 或 1.0 代替，非有限浮点数不能成为评分证据。
        "integer": lambda _checker, value: type(value) is int,
        "number": lambda _checker, value: type(value) is int or (type(value) is float and math.isfinite(value)),
    }),
)


def bundled_schemas():
    # 独立契约校验也可直接调用。源码将包放在 ai-services 下，容器把包和 contracts 放在同一层。
    home = Path(__file__).resolve().parents[1]
    root = home.parent if home.name == "ai-services" else home
    return load_schemas(os.getenv("EDUGRADE_GRADING_CONTRACT_ROOT", str(root / "contracts" / "grading-agent" / "v1")))


def _references(node):
    if isinstance(node, dict):
        if "$ref" in node:
            yield node["$ref"]
        for value in node.values():
            yield from _references(value)
    elif isinstance(node, list):
        for value in node:
            yield from _references(value)


@lru_cache(maxsize=4)
def load_schemas(contract_root):
    """一个发布目录对应一套校验器。换版时随服务重启，不在每次评分时读盘。"""
    v1 = Path(contract_root)
    documents = {}
    registry = Registry()
    for name in _DOCUMENTS:
        version, document = name.split("/")
        directory = v1 if version == "v1" else v1.parent / version
        schema = json.loads((directory / f"{document}.schema.json").read_text(encoding="utf-8"))
        if schema.get("$id") != f"https://edugrade.local/contracts/grading-agent/{name}.schema.json":
            raise ValueError(f"unexpected grading schema identity: {name}")
        Draft202012Validator.check_schema(schema)
        documents[name] = schema
        registry = registry.with_resource(schema["$id"], Resource.from_contents(schema))

    # check_schema 只检查声明格式。挂载缺项或引用断裂必须在接单前发现，不能等模型已计费才报错。
    for name, schema in documents.items():
        resolver = registry.resolver(schema["$id"])
        for reference in _references(schema):
            try:
                resolver.lookup(reference)
            except Unresolvable:
                raise ValueError(f"unresolved grading schema reference: {name}") from None
    return MappingProxyType({
        name: _Validator(schema, registry=registry) for name, schema in documents.items()
    })
