"""渲染 Compose 验证项目、指标监听和资源约束，不启动容器。"""

import json
import os
import re
import subprocess
import sys
import tempfile
import unittest
from ipaddress import ip_network
from pathlib import Path
from unittest.mock import patch

ROOT = Path(__file__).resolve().parent.parent
BASE = "docker-compose.yml"
with patch.object(sys, "path", [str(ROOT.parent / "cli"), *sys.path]):
    from compose_preflight import (
        MAIN_COMPOSE_SERVICES,
        PreflightError,
        check_compose_resources,
    )


class MetricsIsolationTest(unittest.TestCase):
    def compose_result(self, filename, *, project=None, settings=None, overlay=None, files=()):
        # 使用示例及合成值，不读取实际 .env；宿主同名变量也不能改变固定容器指标端口。
        environment = {
            key: value for key, value in os.environ.items()
            if not key.upper().startswith(("EDUGRADE_", "COMPOSE_"))
        }
        environment.update({
            "EDUGRADE_METRICS_HOST": "127.0.0.1",
            "EDUGRADE_METRICS_PORT": "19091",
            "EDUGRADE_STORY060_POSTGRES_PASSWORD": "synthetic-metrics-postgres-password",
            "EDUGRADE_STORY060_MINIO_SECRET": "synthetic-metrics-minio-secret",
            "EDUGRADE_E2E_ADMIN_PASSWORD": "synthetic-metrics-admin-password",
            "EDUGRADE_E2E_SCHOOL_ADMIN_PASSWORD": "synthetic-metrics-school-password",
            "EDUGRADE_E2E_GRADING_TOKEN": "synthetic-metrics-grading-token",
            "EDUGRADE_E2E_MODEL_API_KEY": "synthetic-metrics-model-key",
        })
        environment.update(settings or {})
        with tempfile.TemporaryDirectory(prefix="edugrade-metrics-compose-") as directory:
            environment["EDUGRADE_E2E_TLS_DIR"] = Path(directory).as_posix()
            hidden = {"creationflags": subprocess.CREATE_NO_WINDOW} if os.name == "nt" else {}
            compose_files = ["--file", str(ROOT / filename)]
            for file in files:
                # 真实 Secret 覆盖只引用合成绝对路径，不读宿主凭据。
                for key in re.findall(r"\$\{(EDUGRADE_[A-Z0-9_]+_HOST_FILE):\?", file.read_text(encoding="utf-8-sig")):
                    credential = Path(directory) / f"{key}.txt"
                    credential.write_text(f"synthetic-{key}\n", encoding="utf-8")
                    environment[key] = credential.as_posix()
                compose_files.extend(["--file", str(file)])
            if overlay:
                override = Path(directory) / "override.yml"
                override.write_text(overlay, encoding="utf-8")
                compose_files.extend(["--file", str(override)])
            profiles = ["--profile", "*"] if filename == BASE else []
            project_args = ["--project-name", project] if project else []
            return subprocess.run(
                ["docker", "compose", "--env-file", str(ROOT / ".env.example"),
                 *project_args, *compose_files, *profiles, "config", "--format", "json"],
                cwd=ROOT, env=environment, text=True, capture_output=True, timeout=30, check=False, **hidden,
            )

    def render_configuration(self, filename=BASE, **kwargs):
        result = self.compose_result(filename, **kwargs)
        self.assertEqual(result.returncode, 0, result.stderr)
        return json.loads(result.stdout)

    def assert_internal_metrics(self, gateway):
        self.assertEqual(gateway["environment"]["EDUGRADE_METRICS_HOST"], "0.0.0.0")
        self.assertEqual(gateway["environment"]["EDUGRADE_METRICS_PORT"], "9091")
        self.assertNotIn(9091, {port["target"] for port in gateway.get("ports", [])})
        self.assertIn("8080/health/ready", " ".join(gateway["healthcheck"]["test"]))

    def test_document_split_keeps_grading_receipts_and_worker_counts_separate(self):
        combined = self.render_configuration()["services"]["grading-agent"]
        self.assertEqual(combined["command"], ["python", "-m", "grading_agent"])
        endpoint = "https://document-ai-service:8100"
        model = self.render_configuration(files=[ROOT / "compose.grading-receipts.yml", ROOT / "compose.grading-secrets.yml",
                                                 ROOT / "compose.grading-model-secrets.yml"],
                                          settings={"EDUGRADE_DOCUMENT_AI_SERVICE_URL": endpoint,
                                                    "EDUGRADE_REDIS_TLS_ENABLED": "true",
                                                    "EDUGRADE_GRADING_AGENT_WORKERS": "3",
                                                    "EDUGRADE_DOCUMENT_AI_WORKERS": "2"})
        services = model["services"]
        for caller in ("api-gateway", "student-api-gateway", "edugrade-worker"):
            self.assertEqual(services[caller]["environment"]["EDUGRADE_DOCUMENT_AI_SERVICE_URL"], endpoint)
        for name, module, workers in (("grading-agent", "grading_service", "3"), ("document-ai-service", "document_ai_service", "2")):
            service = services[name]
            self.assertEqual(service["command"], ["python", "-m", f"grading_agent.{module}"])
            self.assertEqual(service["environment"]["EDUGRADE_GRADING_AGENT_WORKERS"], workers)
            self.assertIn("/ready", service["healthcheck"]["test"][-1])
            self.assertFalse(service.get("ports"))
            secrets = {grant["source"] for grant in service["secrets"]}
            self.assertTrue({"grading-service-token", "grading-model-api-key"} <= secrets)
            self.assertEqual("grading-receipt-key" in secrets, name == "grading-agent")
            self.assertEqual("grading-receipt-redis-password" in secrets, name == "grading-agent")
        documents = services["document-ai-service"]
        self.assertEqual(documents["environment"]["EDUGRADE_GRADING_AGENT_HEALTH_URL"], endpoint + "/ready")
        self.assertFalse(any("RECEIPT" in key for key in documents["environment"]))
        self.assertNotIn("/run/secrets/grading-agent-tls", {volume["target"] for volume in documents["volumes"]})

    def test_main_compose_keeps_metrics_off_host_ports(self):
        services = self.render_configuration()["services"]
        self.assert_internal_metrics(services["api-gateway"])
        worker = services["edugrade-worker"]
        self.assertEqual(worker["environment"]["EDUGRADE_METRICS_HOST"], "0.0.0.0")
        self.assertEqual(worker["environment"]["EDUGRADE_METRICS_PORT"], "9091")
        self.assertEqual(worker.get("ports", []), [])
        self.assertIn("9091/health/live", " ".join(worker["healthcheck"]["test"]))
        self.assertEqual(worker.get("scale", 1), 1)

    def test_main_compose_scales_go_workers_without_publishing_ports(self):
        services = self.render_configuration(overlay="services:\n  edugrade-worker:\n    scale: 2\n")["services"]
        worker = services["edugrade-worker"]
        self.assertEqual(worker["scale"], 2)
        self.assertNotIn("container_name", worker)
        self.assertEqual(worker.get("ports", []), [])
        self.assertEqual(services["api-gateway"]["depends_on"]["edugrade-worker"]["condition"], "service_healthy")

    def test_main_compose_scopes_legacy_dns_and_resources_to_each_project(self):
        legacy = {"postgres", "redis", "minio", "qdrant", "minio-init", "api-gateway", "web-admin",
                  "grading-agent", "math-verification-worker", "nginx", "prometheus", "grafana"}
        port_settings = ("POSTGRES_PORT", "REDIS_PORT", "MINIO_API_PORT", "MINIO_CONSOLE_PORT", "API_PORT",
                         "NGINX_HTTP_PORT", "STUDENT_EDGE_PORT", "QDRANT_HTTP_PORT", "QDRANT_GRPC_PORT", "PROMETHEUS_PORT", "GRAFANA_PORT")
        published, volumes, subnets = set(), set(), []
        for index, project in enumerate(("phase421-alpha", "phase421-beta")):
            with self.subTest(project=project):
                subnet = f"172.30.{25 + index}.0/24"
                proxy = f"172.30.{25 + index}.10"
                host_ports = {f"EDUGRADE_{key}": str(18000 + index * 100 + position)
                              for position, key in enumerate(port_settings)}
                settings = {**host_ports, "EDUGRADE_COMPOSE_SUBNET": subnet, "EDUGRADE_PROXY_IP": proxy,
                            "EDUGRADE_TRUSTED_PROXY_CIDRS": f"{proxy}/32"}
                model = self.render_configuration(project=project, settings=settings)
                services = model["services"]
                self.assertEqual(set(services), MAIN_COMPOSE_SERVICES)
                check_compose_resources(services)
                self.assertEqual(model["name"], project)
                default = model["networks"]["default"]
                self.assertEqual(default["name"], f"{project}_default")
                self.assertFalse(default.get("external", False))
                self.assertEqual(default["ipam"]["config"][0]["subnet"], subnet)
                self.assertTrue(all(not ip_network(subnet).overlaps(previous) for previous in subnets))
                subnets.append(ip_network(subnet))
                self.assertEqual(services["nginx"]["networks"]["default"]["ipv4_address"], proxy)
                self.assertEqual(services["api-gateway"]["environment"]["EDUGRADE_TRUSTED_PROXY_CIDRS"], f"{proxy}/32")
                for service in legacy:
                    self.assertEqual(set(services[service]["networks"]), {"default"})
                    self.assertEqual(services[service]["networks"]["default"]["aliases"], [f"edugrade-{service}"])
                ports = {port["published"] for service in services.values() for port in service.get("ports", ())}
                self.assertEqual(ports, set(host_ports.values()))
                self.assertTrue(published.isdisjoint(ports))
                published.update(ports)
                owned_volumes = {definition["name"] for definition in model["volumes"].values()}
                self.assertTrue(all(name.startswith(f"{project}_") for name in owned_volumes))
                self.assertTrue(volumes.isdisjoint(owned_volumes))
                volumes.update(owned_volumes)

    def test_secret_overlays_retain_limits_and_allow_explicit_cpu_and_memory_tuning(self):
        files = sorted(ROOT.glob("compose.*-secrets.yml"))
        settings = {"EDUGRADE_API_CPU_LIMIT": "0.75", "EDUGRADE_GO_WORKER_MEM_LIMIT": "768m"}
        model = self.render_configuration(files=files, settings=settings)
        services = model["services"]
        check_compose_resources(services)
        self.assertEqual(services["api-gateway"]["cpus"], 0.75)
        self.assertEqual(int(services["edugrade-worker"]["mem_limit"]), 768 * 1024 ** 2)
        self.assertTrue(model["secrets"])
        self.assertTrue(services["edugrade-worker"]["secrets"])
        self.assertEqual(services["searxng"]["healthcheck"]["test"][0], "CMD")
        self.assertIn("/healthz", services["searxng"]["healthcheck"]["test"][-1])
        for job in ("db-migrate", "minio-init"):
            self.assertNotIn("healthcheck", services[job])

    def test_scaled_worker_rejects_fixed_container_name_and_preflight_rejects_zero_caps(self):
        # Compose 拒绝固定名的多副本。零值会被渲染成缺失字段，需要由主部署预检拒绝。
        result = self.compose_result(BASE, overlay=("services:\n  edugrade-worker:\n    scale: 2\n"
                                                    "    container_name: phase421-fixed-worker\n"))
        self.assertNotEqual(result.returncode, 0)
        self.assertRegex(result.stderr, r"(?i)container.?name|replica")
        fixed = self.render_configuration(overlay="services:\n  postgres:\n    container_name: phase421-fixed-db\n")["services"]
        with self.assertRaisesRegex(PreflightError, "postgres.*project-scoped container names"):
            check_compose_resources(fixed)
        unlimited = self.render_configuration(overlay="services:\n  edugrade-worker:\n    mem_limit: 0\n")["services"]
        with self.assertRaisesRegex(PreflightError, "edugrade-worker.*positive memory limit"):
            check_compose_resources(unlimited)
        for key, value, label in (("EDUGRADE_API_CPU_LIMIT", "0", "CPU"), ("EDUGRADE_API_CPU_LIMIT", "-1", "CPU"),
                                  ("EDUGRADE_API_MEM_LIMIT", "0", "memory")):
            with self.subTest(key=key, value=value):
                services = self.render_configuration(settings={key: value})["services"]
                with self.assertRaisesRegex(PreflightError, f"api-gateway.*positive {label} limit"):
                    check_compose_resources(services)

    def test_prometheus_discovers_go_workers_with_original_job_name(self):
        scrape = (ROOT / "prometheus/prometheus.yml").read_text(encoding="utf-8")
        background_worker = scrape.split("  - job_name: edugrade-background-worker\n", 1)[1].split("\n  - job_name: ", 1)[0]
        self.assertIn("dns_sd_configs:", background_worker)
        self.assertIn('names: ["edugrade-worker"]', background_worker)
        self.assertIn("type: A", background_worker)
        self.assertIn("port: 9091", background_worker)
        self.assertNotIn("static_configs:", background_worker)

    def test_story060_measurement_can_scrape_separate_listener(self):
        self.assert_internal_metrics(self.render_configuration("docker-compose.story060-e2e.yml")["services"]["api-gateway"])


if __name__ == "__main__":
    unittest.main()
