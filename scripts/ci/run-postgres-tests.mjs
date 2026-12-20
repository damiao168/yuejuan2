import path from "node:path";
import { spawn, spawnSync } from "node:child_process";
import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";

import { coverageFailures, parseCoverage } from "./check-go-coverage.mjs";
import { assertRequiredPostgresTests, createPostgresTestGate, discoverPostgresTests, focusedTemplateTests, moduleName, normalizePostgresTestDsn, postgresFixtureDsn, postgresTemplatePlan, postgresTestScope } from "./postgres-test-gate.mjs";

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "../..");
const cwd = path.join(root, "services/api-gateway");
// 在创建数据库前限制为 URL，且移除 pgx 会用来覆盖 pathname 的数据库别名。
const sourceDsn = normalizePostgresTestDsn(process.env.EDUGRADE_E2E_DATABASE_URL);
const env = { ...process.env, EDUGRADE_REQUIRE_PG_TESTS: "1", GOMAXPROCS: "2" };
env.EDUGRADE_E2E_DATABASE_URL = sourceDsn;
delete env.EDUGRADE_E2E_FROZEN_TEMPLATE;
delete env.EDUGRADE_E2E_FROZEN_TESTS;
const { aliases, expected, declared } = discoverPostgresTests(cwd);
if (!expected.size) throw new Error("No PostgreSQL tests discovered; refusing an empty gate");
// CI 使用全树入口时先核对关键用例存在；本地定向复验仍只执行明确选定的子集。
if (!process.argv.slice(2).length) assertRequiredPostgresTests(expected);
const scope = postgresTestScope(process.argv.slice(2), expected, declared);
console.log(`PostgreSQL verification scope: ${scope.label}`);
const { postgres_packages: postgresFloors } = JSON.parse(readFileSync(path.join(root, "contracts/testing/coverage-floor.json"), "utf8"));
const fullPackageFloors = Object.fromEntries(Object.entries(postgresFloors).filter(([name]) =>
  !scope.filterArgs.length && (scope.packages.includes("./...") || scope.packages.includes(`./internal/${name}`))));
const instrumentedPackages = Object.keys(fullPackageFloors).map(name => `./internal/${name}`);
const instrumentedImportPaths = new Set(instrumentedPackages.map(name => `${moduleName}/${name.slice(2)}`));
// 只为需要数据库覆盖率门槛的包插桩。定向复跑单个用例仍由零跳过门禁检查。
const coverageFlags = instrumentedPackages.length ? [`-coverpkg=${instrumentedPackages.join(",")}`] : [];
let coverageOutput = "";
const setup = spawnSync("go", ["run", "-p=1", "./cmd/prepare-postgres-tests"], { cwd, env, encoding: "utf8", maxBuffer: 1024 * 1024 });
if (setup.status !== 0) throw new Error(`Prepare PostgreSQL test database failed: ${setup.stderr}`);
const gate = createPostgresTestGate(scope.expected);
let pending = "";
let testFailure;
const fixtureDsns = [];
try {
  const { database } = JSON.parse(setup.stdout);
  const fixtureDsn = postgresFixtureDsn(sourceDsn, database);
  fixtureDsns.push(fixtureDsn);
  for (const alias of aliases) env[alias] = fixtureDsn;
  env.EDUGRADE_E2E_DATABASE_URL = fixtureDsn;
  // 配置测试显式使用合成密钥，不依赖产品默认值或继承部署凭据。
  env.EDUGRADE_MODEL_CREDENTIAL_MASTER_KEY = "ci-synthetic-model-key-32-characters-only";
  env.EDUGRADE_REVIEW_EVIDENCE_HMAC_KEY = "ci-synthetic-review-key-32-characters-only";
  const templatePlan = postgresTemplatePlan(scope);
  if (templatePlan.freeze) {
    const freeze = spawnSync("go", ["run", "-p=1", "./cmd/prepare-postgres-tests", "freeze-template"], { cwd, env, encoding: "utf8" });
    if (freeze.status !== 0) throw new Error(`Prepare frozen PostgreSQL test template failed: ${freeze.stderr}`);
    const { database: template } = JSON.parse(freeze.stdout);
    fixtureDsns.push(postgresFixtureDsn(sourceDsn, template, { frozen: true }));
    env.EDUGRADE_E2E_FROZEN_TEMPLATE = template;
    if (scope.tests.length) env.EDUGRADE_E2E_FROZEN_TESTS = focusedTemplateTests(scope.tests).join(",");
    console.log("Eligible PostgreSQL tests will clone the frozen migrated template.");
  }
  const child = spawn("go", ["test", "-p=1", ...templatePlan.parallelArgs, ...scope.packages, ...scope.filterArgs, ...coverageFlags, "-count=1", "-timeout=45m", "-json"], { cwd, env, stdio: ["ignore", "pipe", "inherit"] });
  child.stdout.setEncoding("utf8");
  child.stdout.on("data", chunk => {
    pending += chunk.toString();
    let index;
    while ((index = pending.indexOf("\n")) >= 0) {
      const line = pending.slice(0, index);
      pending = pending.slice(index + 1);
      if (!line.trim()) continue;
      let event;
      try { event = JSON.parse(line); } catch { process.stdout.write(`${line}\n`); continue; }
      if (event.Output) {
        process.stdout.write(event.Output);
        // 只认受约束包自身的汇总。其他包即使执行了相同的被插桩代码，也不计入此处的覆盖率。
        if (event.Action === "output" && !event.Test && instrumentedImportPaths.has(event.Package)) {
          coverageOutput += event.Output;
        }
      }
      gate.observe(event);
    }
  });
  const status = await new Promise((resolve, reject) => { child.on("error", reject); child.on("close", resolve); });
  console.log(`PostgreSQL gate ran ${gate.finish(status)} required tests without skips.`);
  if (instrumentedPackages.length) {
    const coverage = parseCoverage(coverageOutput, { scoped: true });
    const failures = coverageFailures(coverage, fullPackageFloors);
    if (failures.length) throw new Error(`PostgreSQL coverage floors failed:\n${failures.join("\n")}`);
    for (const [name, floor] of Object.entries(fullPackageFloors)) {
      console.log(`PostgreSQL coverage floor passed: ${name} ${coverage.get(name).toFixed(1)}% >= ${floor.toFixed(1)}%`);
    }
  }
} catch (error) {
  testFailure = error;
} finally {
  // 先清理冻结模板，再清理共享库。只使用本次运行取得的随机库地址。
  const cleanupFailures = [];
  for (const fixtureDsn of fixtureDsns.reverse()) {
    const cleanupEnv = { ...env, EDUGRADE_E2E_DATABASE_URL: fixtureDsn };
    const cleanup = spawnSync("go", ["run", "-p=1", "./cmd/prepare-postgres-tests", "cleanup"], { cwd, env: cleanupEnv, encoding: "utf8" });
    if (cleanup.status !== 0) cleanupFailures.push(new Error(`Test database cleanup failed: ${cleanup.stderr}`));
  }
  if (cleanupFailures.length) {
    throw new AggregateError(testFailure ? [testFailure, ...cleanupFailures] : cleanupFailures, "PostgreSQL fixture cleanup failed");
  }
}
if (testFailure) throw testFailure;
