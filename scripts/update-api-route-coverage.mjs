import { spawnSync } from "node:child_process";
import fs from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { writeIfChanged } from "./lib/openapi-sdk.mjs";

const gatewayModule = fileURLToPath(new URL("../services/api-gateway/", import.meta.url));

function readRegisteredRoutes(root, gatewayRoot) {
  // 在网关模块中运行共享扫描器，测试夹具只需提供待解析的源码目录。
  const result = spawnSync("go", ["run", "./cmd/route-inventory", path.resolve(root), path.resolve(gatewayRoot)], {
    cwd: gatewayModule,
    encoding: "utf8",
  });
  if (result.error) throw new Error(`Could not run Go route inventory: ${result.error.message}`, { cause: result.error });
  if (result.status !== 0) throw new Error(`Go route inventory failed: ${result.stderr.trim() || result.signal || result.status}`);
  return JSON.parse(result.stdout);
}

function validatePolicyFields(policy) {
  for (const field of ["id", "interface_category", "contract_carrier", "exception_scope", "owner", "review_after", "reason"]) {
    if (typeof policy[field] !== "string" || !policy[field].trim()) {
      throw new Error(`registered-gap policy ${policy.id ?? "<missing>"} requires ${field}`);
    }
  }
}

function validatePolicyDateAndRoutes(policy) {
  if (!/^\d{4}-\d{2}-\d{2}$/.test(policy.review_after) ||
      !Number.isFinite(Date.parse(policy.review_after)) ||
      new Date(policy.review_after).toISOString().slice(0, 10) !== policy.review_after) {
    throw new Error(`registered-gap policy ${policy.id} has invalid review_after`);
  }
  if (!Array.isArray(policy.routes) || !policy.routes.length) {
    throw new Error(`registered-gap policy ${policy.id} requires exact routes`);
  }
}

function approvedGapRoutes(ledger) {
  const approved = new Map();
  const policyIds = new Set();
  for (const policy of ledger.policies ?? []) {
    validatePolicyFields(policy);
    if (policyIds.has(policy.id)) throw new Error(`duplicate registered-gap policy ${policy.id}`);
    policyIds.add(policy.id);
    validatePolicyDateAndRoutes(policy);
    for (const key of policy.routes ?? []) {
      if (typeof key !== "string" || !/^(GET|POST|PUT|PATCH|DELETE|HEAD|OPTIONS) \/\S+$/.test(key) || key.includes("*")) {
        throw new Error(`registered-gap policy ${policy.id} requires an exact route: ${key}`);
      }
      if (approved.has(key)) throw new Error(`duplicate registered-gap approval ${key}`);
      approved.set(key, policy);
    }
  }

  return approved;
}

function routeCoverageEntry({ method, path: routePath, source }, openapi, approved, usedApprovals) {
  const operation = openapi.paths?.[routePath]?.[method.toLowerCase()];
  if (operation) {
    return { method, path: routePath, source, coverage: "openapi", ...(operation.operationId ? { operation_id: operation.operationId } : {}) };
  }
  const key = `${method} ${routePath}`;
  const policy = approved.get(key);
  if (!policy) throw new Error(`unapproved registered route without OpenAPI contract: ${key}`);
  usedApprovals.add(key);
  return {
    method, path: routePath, source, coverage: "registered-gap",
    interface_category: policy.interface_category, contract_carrier: policy.contract_carrier,
    exception_scope: policy.exception_scope, exception_policy: policy.id, owner: policy.owner,
    review_after: policy.review_after, reason: policy.reason,
  };
}

export function buildRouteCoverage({ root, gatewayRoot, openapiPath, exceptionsPath }) {
  const openapi = JSON.parse(fs.readFileSync(openapiPath, "utf8"));
  const ledger = JSON.parse(fs.readFileSync(exceptionsPath, "utf8"));
  const approved = approvedGapRoutes(ledger);
  const usedApprovals = new Set();
  const routes = readRegisteredRoutes(root, gatewayRoot).map((route) => routeCoverageEntry(route, openapi, approved, usedApprovals));
  routes.sort((left, right) => left.path.localeCompare(right.path) || left.method.localeCompare(right.method));
  // 路由移除或纳入契约后必须删掉旧例外，避免它将来被相同路径重新利用。
  const stale = [...approved.keys()].filter((key) => !usedApprovals.has(key)).sort((left, right) => left.localeCompare(right));
  if (stale.length) throw new Error(`stale registered-gap approvals (route removed or now contracted): ${stale.join(", ")}`);

  return {
    schema_version: 2,
    generated_from: "services/api-gateway/internal/**/*.go",
    exception_ledger: "contracts/openapi/registered-route-exceptions.json",
    policy: "Every registered route is covered by OpenAPI or an exact, reviewed exception-ledger entry; generation never invents approvals.",
    counts: {
      registered: routes.length,
      openapi: routes.filter((route) => route.coverage === "openapi").length,
      registered_gaps: routes.filter((route) => route.coverage === "registered-gap").length,
    },
    routes,
  };
}

export function writeRouteCoverage(root = process.cwd()) {
  const document = buildRouteCoverage({
    root,
    gatewayRoot: path.join(root, "services", "api-gateway", "internal"),
    openapiPath: path.join(root, "services", "api-gateway", "openapi", "edugrade-api.openapi.json"),
    exceptionsPath: path.join(root, "contracts", "openapi", "registered-route-exceptions.json"),
  });
  const outputPath = path.join(root, "services", "api-gateway", "openapi", "route-coverage.json");
  const content = `${JSON.stringify(document, null, 2)}\n`;
  // 与 SDK 使用同一描述符比较和更新，内容未变化时不写入，文件错误也不能被当作生成成功。
  writeIfChanged(outputPath, content);
  return document;
}

if (process.argv[1] && path.resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  const document = writeRouteCoverage();
  console.log(`Registered ${document.counts.registered} routes: ${document.counts.openapi} OpenAPI, ${document.counts.registered_gaps} reviewed gaps.`);
}
