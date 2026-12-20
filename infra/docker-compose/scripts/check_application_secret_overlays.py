"""离线检查 YAML 中的服务范围和预检解析。使用合成凭据，不访问 Docker。"""

import copy
import re
import sys
from pathlib import Path
from tempfile import TemporaryDirectory

import yaml

workspace = Path(__file__).resolve().parents[3]
sys.path.insert(0, str(workspace / "infra/cli"))
from compose_secrets import ComposeSecretError, effective_secret_settings  # noqa: E402

root = workspace / "infra/docker-compose"
base = yaml.safe_load((root / "docker-compose.yml").read_text(encoding="utf-8-sig"))
example_env = (root / ".env.example").read_text(encoding="utf-8-sig")
go_services = ("api-gateway", "edugrade-worker", "student-api-gateway")
# 两个 Python 入口共享服务令牌和模型凭据，Go 调用方只接收服务令牌。
grading_services = ("grading-agent", "document-ai-service")
deployment = {"EDUGRADE_ENV": "local"}
ocr_services = ("ocr-worker", "math-recognition-worker", "paper-formula-worker")
redis_services = ("redis", "api-gateway", "student-api-gateway")
expected = {
    "app": (
        ("POSTGRES_DSN", "POSTGRES_DSN", "postgres-app-dsn", go_services),
        ("POSTGRES_ADMIN_DSN", "POSTGRES_ADMIN_DSN", "postgres-admin-dsn", ("db-migrate",)),
        ("POSTGRES_APP_PASSWORD", "POSTGRES_APP_PASSWORD", "postgres-app-password", ("db-migrate",)),
        ("REVIEW_EVIDENCE_HMAC_KEY", "REVIEW_EVIDENCE_HMAC_KEY", "review-evidence-key", go_services),
        ("BARCODE_HMAC_KEYS", "BARCODE_HMAC_KEYS", "barcode-hmac-keys", go_services),
    ),
    "grading": (("GRADING_AGENT_TOKEN", "GRADING_SERVICE_TOKEN", "grading-service-token", (*go_services, *grading_services)),),
    "grading-model": (("GRADING_MODEL_API_KEY", "GRADING_MODEL_API_KEY", "grading-model-api-key", grading_services),),
    "math": (("MATH_VERIFY_TOKEN", "MATH_VERIFY_TOKEN", "math-verification-token",
              ("math-verification-worker", *ocr_services[:2])),),
    "ocr": (("OCR_WORKER_PASSWORD", "OCR_WORKER_PASSWORD", "ocr-worker-password", ocr_services),),
    "quality": (("IMAGE_QUALITY_PASSWORD", "IMAGE_QUALITY_PASSWORD", "image-quality-password", ("image-quality-worker",)),),
    "processing": (("PAGE_PROCESSING_PASSWORD", "PAGE_PROCESSING_PASSWORD", "page-processing-password", ("page-processing-worker",)),),
    "redis": (("REDIS_PASSWORD", "REDIS_PASSWORD", "redis-app-password", redis_services),),
}


def require_failure(services, secrets, expected_error):
    try:
        effective_secret_settings(deployment, services, secrets, root)
    except ComposeSecretError as error:
        assert expected_error in str(error), str(error)
        assert "synthetic-" not in str(error) and "fixture-" not in str(error)
    else:
        raise AssertionError(f"Expected failure containing {expected_error}")
    print(f"negative: {expected_error}")


def base_services_with_unset_file_variables():
    services = copy.deepcopy(base["services"])
    # 离线夹具只还原空默认值。固定挂载和带非空默认值的引用仍交给预检验证。
    for definition in services.values():
        environment = definition.get("environment", {})
        for name, value in environment.items():
            if name.endswith("_FILE") and isinstance(value, str) and re.fullmatch(r"\$\{[A-Z0-9_]+:-\}", value):
                environment[name] = ""
    # 文件模式的预检核对渲染后的 ACL 用户名。离线夹具从主编排提取两端实际声明的默认值。
    for service in redis_services:
        environment = services[service]["environment"]
        name = "EDUGRADE_REDIS_USERNAME"
        default = re.fullmatch(r"\$\{EDUGRADE_REDIS_USERNAME:-([A-Za-z0-9._-]+)\}", environment[name])
        assert default, (service, name)
        environment[name] = default[1]
    # 预检接收 Compose 已渲染的环境。先核对两个入口引用同一变量，再代入测试环境。
    for service in grading_services:
        environment = services[service]["environment"]
        assert environment["EDUGRADE_ENV"] == "${EDUGRADE_ENV}", service
        environment.update(deployment)
    return services


with TemporaryDirectory(prefix="compose-yaml-secrets-") as directory:
    scratch = Path(directory)
    services = base_services_with_unset_file_variables()
    definitions = {}
    all_grants = {}
    for group, declarations in expected.items():
        path = root / f"compose.{group}-secrets.yml"
        overlay = yaml.safe_load(path.read_text(encoding="utf-8-sig"))
        expected_services = {}
        assert set(overlay["secrets"]) == {name for _, _, name, _ in declarations}, path.name
        for variable, host_variable, name, consumers in declarations:
            inline = f"EDUGRADE_{variable}"
            setting = f"{inline}_FILE"
            host_setting = f"EDUGRADE_{host_variable}_HOST_FILE"
            expression = overlay["secrets"][name]["file"]
            assert re.fullmatch(re.escape(chr(36) + "{" + host_setting + ":?") + "[^}]+}", expression), path.name
            assert f"\n{host_setting}=\n" in example_env, host_setting
            file = scratch / f"fixture-{name}"
            file.write_bytes(f"synthetic-{name}-123456789012345678901234567890\r\n".encode())
            definitions[name] = {"file": str(file)}
            for service in consumers:
                assert inline in base["services"][service]["environment"], (service, inline)
                assert ":?" not in base["services"][service]["environment"][inline], (service, inline)
                expected_services.setdefault(service, {}).setdefault("secrets", []).append(name)
                environment = expected_services[service].setdefault("environment", {})
                environment[setting] = f"/run/secrets/{name}"
                if group == "grading":
                    # 原阅卷覆盖文件已兼容直接切换旧部署，保留它清空容器内联值的行为。
                    environment[inline] = ""
                services[service]["environment"][inline] = ""
                all_grants.setdefault(service, set()).add(name)
        assert overlay["services"] == expected_services, path.name
        for service, definition in overlay["services"].items():
            services[service]["environment"].update(definition["environment"])
            services[service].setdefault("secrets", []).extend(definition["secrets"])
        print(f"{path.name}: {len(declarations)} host sources, "
              f"{sum(len(consumers) for *_, consumers in declarations)} service grants")

    all_variables = {f"EDUGRADE_{variable}" for entries in expected.values() for variable, *_ in entries}
    assert {setting for setting in effective_secret_settings(deployment, services, definitions, root)
            if setting in all_variables} == all_variables
    for service, definition in services.items():
        assert set(definition.get("secrets", ())) == all_grants.get(service, set()), service
        assert definition.get("profiles") == base["services"][service].get("profiles"), service

    inline_settings = dict.fromkeys(all_variables, "synthetic-inline-credential")
    inline_services = base_services_with_unset_file_variables()
    for definition in inline_services.values():
        env = definition.get("environment", {})
        for key in all_variables:
            if key in env:
                env[key] = inline_settings[key]
            if f"{key}_FILE" in env:
                env[f"{key}_FILE"] = ""
    effective = effective_secret_settings(deployment | inline_settings, inline_services, {}, root)
    assert {key: effective[key] for key in all_variables} == inline_settings
    for service, grants in all_grants.items():
        assert set(base["services"][service].get("secrets", ())).isdisjoint(grants), service
    print("positive: default inline configuration preserves all checked settings and adds zero file grants")

    wrong_env = copy.deepcopy(services)
    wrong_env["grading-agent"]["environment"]["EDUGRADE_ENV"] = "production"
    require_failure(wrong_env, definitions, "must match the deployment environment")
    missing_model = copy.deepcopy(services)
    missing_model["document-ai-service"]["secrets"].remove("grading-model-api-key")
    require_failure(missing_model, definitions, "must point to a file-backed secret")
    invalid = copy.deepcopy(services)
    invalid["image-quality-worker"]["environment"]["EDUGRADE_IMAGE_QUALITY_PASSWORD"] = "synthetic-private-inline"
    require_failure(invalid, definitions, "cannot both be set")
    unmounted = copy.deepcopy(services)
    unmounted["db-migrate"]["secrets"].remove("postgres-admin-dsn")
    require_failure(unmounted, definitions, "must point to a file-backed secret")
    mixed = copy.deepcopy(services)
    mixed["ocr-worker"]["environment"].pop("EDUGRADE_MATH_VERIFY_TOKEN_FILE")
    require_failure(mixed, definitions, "must read the credential from a mounted file")
    mismatched = copy.deepcopy(services)
    mismatched["math-recognition-worker"]["secrets"].remove("math-verification-token")
    mismatched["math-recognition-worker"]["secrets"].append(
        {"source": "grading-service-token", "target": "math-verification-token"})
    require_failure(mismatched, definitions, "must receive the same credential")
    altered_definitions = copy.deepcopy(definitions)
    altered_definitions["postgres-app-dsn"]["file"] = str(scratch / "fixture-private-missing")
    require_failure(services, altered_definitions, "Cannot read the UTF-8 Compose secret")
    Path(definitions["image-quality-password"]["file"]).write_bytes(b"synthetic-\xff")
    require_failure(services, definitions, "Cannot read the UTF-8 Compose secret")

    print(f"{len(expected)} overlays, {len(definitions)} sources, {sum(map(len, all_grants.values()))} exact grants verified")
