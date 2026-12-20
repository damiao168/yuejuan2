"""通过真实 Compose 渲染核对可选向量服务，不启动部署容器或读取实际密钥。"""

import json
import os
from pathlib import Path
import subprocess
import tempfile
import unittest


ROOT = Path(__file__).resolve().parent.parent


class QdrantProfileTest(unittest.TestCase):
    def render(self, profiles=(), key="", url=""):
        environment = {
            name: value for name, value in os.environ.items()
            if not name.upper().startswith(("EDUGRADE_", "COMPOSE_"))
        }
        # 主动省略 Qdrant 变量，保护默认部署不依赖可选服务插值；启用场景再显式设置。
        lines = [line for line in (ROOT / ".env.example").read_text(encoding="utf-8").splitlines()
                 if not line.startswith(("EDUGRADE_QDRANT_", "COMPOSE_PROFILES="))]
        if key:
            lines.append("EDUGRADE_QDRANT_API_KEY=" + key)
        if url:
            lines.append("EDUGRADE_QDRANT_URL=" + url)
        with tempfile.TemporaryDirectory(prefix="edugrade-vector-compose-") as temporary:
            env_file = Path(temporary) / ".env"
            env_file.write_text("\n".join(lines) + "\n", encoding="utf-8")
            command = ["docker", "compose", "--env-file", str(env_file), "--file", str(ROOT / "docker-compose.yml")]
            for profile in profiles:
                command.extend(["--profile", profile])
            command.extend(["config", "--format", "json"])
            hidden = {"creationflags": subprocess.CREATE_NO_WINDOW} if os.name == "nt" else {}
            result = subprocess.run(command, cwd=ROOT, env=environment, capture_output=True, text=True, timeout=30, **hidden)
        self.assertEqual(result.returncode, 0, result.stderr)
        return json.loads(result.stdout)

    def test_default_deployment_has_no_vector_container_or_probe(self):
        document = self.render()
        self.assertNotIn("qdrant", document["services"])
        gateway = document["services"]["api-gateway"]
        self.assertEqual(gateway["environment"]["EDUGRADE_QDRANT_URL"], "")
        self.assertEqual(gateway["environment"]["EDUGRADE_QDRANT_API_KEY"], "")
        self.assertNotIn("qdrant", gateway.get("depends_on", {}))
        self.assertIn("/health/ready", " ".join(gateway["healthcheck"]["test"]))

    def test_vector_profile_retains_storage_authentication_and_loopback_ports(self):
        key = "synthetic-vector-key-444444444444444444444444"
        document = self.render(["vector-search"], key, "http://qdrant:6333")
        qdrant = document["services"]["qdrant"]
        self.assertEqual(qdrant["profiles"], ["vector-search"])
        self.assertEqual(qdrant["environment"]["QDRANT__SERVICE__API_KEY"], key)
        self.assertEqual(qdrant["command"][:2], ["/bin/sh", "-ec"])
        self.assertIn("${#QDRANT__SERVICE__API_KEY}", qdrant["command"][2])
        self.assertIn("exec ./entrypoint.sh", qdrant["command"][2])
        self.assertEqual({port["host_ip"] for port in qdrant["ports"]}, {"127.0.0.1"})
        self.assertEqual([(volume["source"], volume["target"]) for volume in qdrant["volumes"]], [("qdrant_data", "/qdrant/storage")])
        self.assertIn("qdrant_data", document["volumes"])
        gateway = document["services"]["api-gateway"]
        self.assertEqual(gateway["environment"]["EDUGRADE_QDRANT_URL"], "http://qdrant:6333")
        self.assertNotIn("qdrant", gateway.get("depends_on", {}))


if __name__ == "__main__":
    unittest.main()
