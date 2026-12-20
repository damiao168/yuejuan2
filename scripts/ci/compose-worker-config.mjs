import { spawnSync } from "node:child_process";
import { fileURLToPath } from "node:url";
import { resolveTrustedExecutable } from "./trusted-executable.mjs";

export function readWorkerCompose(profile, overrides = {}) {
  const root = fileURLToPath(new URL("../../", import.meta.url));
  const docker = resolveTrustedExecutable("docker");
  const profileArgs = profile ? ["--profile", profile] : [];
  const result = spawnSync(docker, [
    "compose", "--env-file", "infra/docker-compose/.env.example", "-f", "infra/docker-compose/docker-compose.yml",
    ...profileArgs, "config", "--format", "json",
  ], {
    cwd: root,
    encoding: "utf8",
    // 固定启用范围，避免本机 COMPOSE_PROFILES 改变默认服务。配置内可能有密钥，不打印解析结果。
    env: { ...process.env, COMPOSE_PROFILES: "", ...overrides },
  });
  if (result.error || result.status !== 0) throw new Error("Could not render the worker Compose configuration.", { cause: result.error });
  return JSON.parse(result.stdout);
}
