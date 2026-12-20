import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { parseEnv } from "node:util";
import { readWorkerCompose } from "./ci/compose-worker-config.mjs";
import { check as checkSchemaVersion } from "./ci/schema-version.mjs";

const read = (file) => readFileSync(new URL(`../${file}`, import.meta.url), "utf8");

checkSchemaVersion();

const example = parseEnv(read("infra/docker-compose/.env.example"));
assert.equal(example.EDUGRADE_ENV, "local", "The example must select the local environment");
assert.equal(example.EDUGRADE_POSTGRES_TENANT_RLS, "true", "The example must enable tenant RLS");
for (const key of ["EDUGRADE_GO_BUILD_IMAGE", "EDUGRADE_NODE_BUILD_IMAGE", "EDUGRADE_API_GATEWAY_IMAGE", "EDUGRADE_POSTGRES_ADMIN_DSN", "EDUGRADE_POSTGRES_APP_USER"]) {
  assert.ok(example[key]?.trim(), `The deployment example must define ${key}`);
}

// 只渲染示例配置。宿主机的部署变量可能覆盖示例并掩盖配置缺失。
const overrides = Object.fromEntries(Object.keys(process.env).filter((key) => /^EDUGRADE_/i.test(key)).map((key) => [key, undefined]));
const baseline = "000020";
const { services } = readWorkerCompose("*", { ...overrides, EDUGRADE_MIGRATION_BASELINE_VERSION: baseline });
const migration = services["db-migrate"];
const gateway = services["api-gateway"];
assert.equal(migration?.build?.target, "db-migrate", "Migration must use the dedicated image target");
assert.equal(migration.environment?.EDUGRADE_MIGRATION_BASELINE_VERSION, baseline, "The migration job must receive the explicit adoption baseline");
assert.ok(migration.environment.EDUGRADE_POSTGRES_ADMIN_DSN === example.EDUGRADE_POSTGRES_ADMIN_DSN, "The migration job must receive the sample admin DSN");
assert.equal(migration.environment.EDUGRADE_POSTGRES_APP_USER, example.EDUGRADE_POSTGRES_APP_USER, "The migration job must receive the sample runtime role");
assert.ok(!Object.hasOwn(gateway.environment, "EDUGRADE_POSTGRES_ADMIN_DSN"), "The gateway must not receive the migration admin DSN");
assert.equal(gateway.environment.EDUGRADE_POSTGRES_TENANT_RLS, "true", "The gateway must receive the enabled tenant RLS setting");
assert.equal(example.EDUGRADE_IDEMPOTENCY_RESOURCE_HASH_V2, "false", "The example must preserve v1 receipt writes during upgrades");
assert.equal(gateway.environment.EDUGRADE_IDEMPOTENCY_RESOURCE_HASH_V2, "false", "The gateway must preserve v1 receipt writes by default");
assert.equal(gateway.image, example.EDUGRADE_API_GATEWAY_IMAGE, "The gateway must use the sample application image");
assert.equal(migration.build.args.GO_BUILD_IMAGE, example.EDUGRADE_GO_BUILD_IMAGE, "The migration build must use the configured Go image");
assert.equal(gateway.build.args.GO_BUILD_IMAGE, example.EDUGRADE_GO_BUILD_IMAGE, "The gateway build must use the configured Go image");
assert.equal(services["web-admin"]?.build?.args?.NODE_BUILD_IMAGE, example.EDUGRADE_NODE_BUILD_IMAGE, "Web Admin must use the configured Node.js build image");
const { services: defaultServices } = readWorkerCompose("", overrides);
for (const name of ["student-portal", "student-api-gateway", "student-edge"]) {
  assert.ok(!Object.hasOwn(defaultServices, name), `${name} must not start in the default stack`);
}
const studentPortal = services["student-portal"];
const studentGateway = services["student-api-gateway"];
const studentEdge = services["student-edge"];
assert.equal(studentPortal?.build?.target, "runtime", "The student portal must use its independent runtime target");
assert.deepEqual(studentPortal.profiles, ["student-portal"], "The student portal container is opt-in");
assert.equal(studentPortal.image, example.EDUGRADE_STUDENT_PORTAL_IMAGE, "The student portal must use the sample image");
assert.equal(studentPortal.build.args.NODE_BUILD_IMAGE, example.EDUGRADE_NODE_BUILD_IMAGE, "The student portal must use the configured Node.js image");
assert.equal(studentPortal.build.args.WEB_RUNTIME_IMAGE, example.EDUGRADE_WEB_RUNTIME_IMAGE, "The student portal must use the configured runtime image");
assert.equal(studentPortal.read_only, true, "The portal image filesystem must be read-only");
assert.ok(!studentPortal.ports, "The student portal is accessible only behind an edge proxy");
assert.deepEqual(studentGateway?.profiles, ["student-portal"], "The student gateway is opt-in");
assert.deepEqual(studentEdge?.profiles, ["student-portal"], "The student edge is opt-in");
assert.equal(studentGateway.image, gateway.image, "Student and admin gateways must use the same release image");
assert.ok(!studentGateway.ports, "The student gateway must only be accessible behind the student edge");
assert.notEqual(studentGateway.environment.EDUGRADE_SESSION_COOKIE_NAME, gateway.environment.EDUGRADE_SESSION_COOKIE_NAME);
assert.notEqual(studentGateway.environment.EDUGRADE_DEVICE_COOKIE_NAME, gateway.environment.EDUGRADE_DEVICE_COOKIE_NAME);
assert.equal(studentGateway.environment.EDUGRADE_SESSION_COOKIE_SECURE, "true");
assert.equal(studentGateway.environment.EDUGRADE_CORS_ALLOWED_ORIGINS, "");
assert.equal(studentGateway.environment.EDUGRADE_ENABLE_EMBEDDED_WORKERS, "false");
assert.equal(studentGateway.environment.EDUGRADE_BOOTSTRAP_PASSWORD, "");
assert.equal(studentEdge.networks.default.ipv4_address + "/32", studentGateway.environment.EDUGRADE_TRUSTED_PROXY_CIDRS);
assert.notEqual(studentEdge.networks.default.ipv4_address, services.nginx.networks.default.ipv4_address);
assert.deepEqual(Object.keys(studentEdge.depends_on).sort(), ["student-api-gateway", "student-portal"]);
assert.equal(studentEdge.ports[0].host_ip, "127.0.0.1");
assert.equal(studentEdge.ports[0].published, example.EDUGRADE_STUDENT_EDGE_PORT);
// Qdrant 镜像中的探针通过 /proc/net/tcp 检查 6333 端口。
assert.deepEqual(services.qdrant?.healthcheck?.test, ["CMD-SHELL", "grep -qi ':18BD' /proc/net/tcp"], "The vector-search service must retain its TCP health probe");

// 初始化与备份包装调用共用入口。停机、恢复和产物校验由各自的 Python 行为测试验证。
const remainingChecks = [
  ["infra/docker-compose/scripts/init.ps1", ["MigrationBaselineVersion", "BootstrapAdmin", "$entrypoint = @((Join-Path $PSScriptRoot '../../cli/edugrade_ops.py'), 'init')", "& $python.Source -B @entrypoint @options"]],
  ["infra/docker-compose/scripts/init.sh", ['edugrade_ops.py" init "$@"']],
  ["infra/cli/edugrade_ops.py", ['add_parser("init"', "deployment_init.run_cli(", 'add_parser("backup"', "deployment_backup.run_cli("]],
  ["infra/cli/deployment_init.py", ["def wait(", "compose.wait(", "smoke.run_smoke(", '"--migration-baseline-version"', '"--bootstrap-admin"']],
  ["scripts/test-compose-deployment.ps1", ["test_portable_init.py"]],
  ["infra/docker-compose/scripts/backup.ps1", ["edugrade_ops.py') backup"]],
  ["infra/docker-compose/scripts/backup.sh", ['edugrade_ops.py" backup "$@"']],
  ["infra/cli/deployment_backup.py", ['"pg_dump"', '"--format=custom"', '"pg_restore", "--list"', "verify_backup(directory"]],
  ["infra/docker-compose/scripts/restore.ps1", ["if (-not $ConfirmRestore)", "if ($primaryDatabaseSelected -and -not $AllowPrimaryDatabase)"]],
  ["docs/deployment/preproduction-runbook.md", ["## 4. 部署预检", "## 10. 备份", "## 11. 隔离恢复验证", "## 13. TLS 与正式环境", "EDUGRADE_POSTGRES_APP_USER", "repository@sha256:<digest>"]],
  ["docs/stories/STORY-052-production-deployment-preproduction-acceptance.md", ["## Plan Review", "## Spec Fixes", "## Implementation", "## Approval"]],
];
for (const [file, expectations] of remainingChecks) {
  const source = read(file);
  for (const expected of expectations) {
    assert.ok(source.includes(expected), `${file} must retain ${expected}`);
  }
}

console.log("Production deployment configuration verified.");
