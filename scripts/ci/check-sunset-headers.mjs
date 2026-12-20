import fs from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";

const root = fileURLToPath(new URL("../../", import.meta.url));
const goTree = "services/api-gateway/internal";
const specFile = "services/api-gateway/openapi/edugrade-api.openapi.json";
const coverageFile = "services/api-gateway/openapi/route-coverage.json";
const renewalsFile = "contracts/openapi/sunset-renewals.json";
const staticWrite = /\.Header\(\)\.(?:Set|Add)\(\s*"Sunset"\s*,\s*([^)\r\n]+)/gi;
const methods = new Set(["get", "put", "post", "delete", "patch", "options", "head", "trace"]);

function dateValue(value) {
  if (typeof value !== "string") return undefined;
  const time = Date.parse(value);
  return Number.isFinite(time) && new Date(time).toUTCString() === value ? time : undefined;
}

function sunsetHeaders(operation) {
  const dates = new Set();
  if (Object.hasOwn(operation, "x-sunset")) dates.add(operation["x-sunset"]);
  for (const response of Object.values(operation.responses ?? {})) {
    for (const [name, header] of Object.entries(response.headers ?? {})) {
      if (name.toLowerCase() !== "sunset") continue;
      dates.add(header.example ?? header.schema?.const ?? header.schema?.default);
    }
  }
  return dates;
}

function isRetired(operation) {
  return operation?.deprecated === true && Object.hasOwn(operation.responses ?? {}, "410") &&
    !Object.keys(operation.responses).some(status => /^2(?:\d{2}|XX)$/i.test(status));
}

// 续期登记必须绑定已注册的精确路径、源码和实际日期，过期后 CI 阻止继续放行。
export function sunsetViolations({ spec, routes, renewals, sources, now = Date.now() }) {
  const errors = [];
  const registered = new Set(routes.map(({ method, path }) => method + " " + path));
  for (const [endpoint, pathItem] of Object.entries(spec.paths ?? {})) {
    for (const [method, operation] of Object.entries(pathItem)) {
      if (!methods.has(method)) continue;
      const key = method.toUpperCase() + " " + endpoint;
      for (const date of sunsetHeaders(operation)) {
        const time = dateValue(date);
        if (time === undefined) errors.push(key + " has an invalid or unspecified OpenAPI Sunset date");
        else if (time <= now && !isRetired(operation)) errors.push(key + " passed Sunset without a 410-only success contract");
      }
    }
  }

  const expected = new Map();
  const checkedRoutes = new Set();
  for (const entry of renewals) {
    const previous = dateValue(entry.previous);
    const until = dateValue(entry.until);
    const identity = entry.source + "\n" + entry.until;
    if (!registered.has(entry.route) || checkedRoutes.has(entry.route) || expected.has(identity) ||
        previous === undefined || until === undefined || until <= previous || !entry.reason?.trim()) {
      errors.push("Invalid Sunset renewal for " + entry.route);
      continue;
    }
    checkedRoutes.add(entry.route);
    expected.set(identity, entry);
  }

  const seen = new Set();
  for (const [file, contents] of sources) {
    for (const match of contents.matchAll(staticWrite)) {
      const literal = match[1].trim().match(/^"([^"]+)"\s*,?$/);
      const date = literal?.[1];
      const time = dateValue(date);
      if (time === undefined) {
        errors.push(file + " must use a static HTTP date for Sunset");
        continue;
      }
      const identity = file + "\n" + date;
      const entry = expected.get(identity);
      if (entry) {
        if (seen.has(identity)) errors.push(file + " repeats the same Sunset renewal header");
        seen.add(identity);
      }
      // 旧处理器的直接响应头到期后必须退出。OpenAPI 声明 410 本身不能证明运行时已退役。
      if (time <= now) errors.push((entry?.route ?? file) + " passed Sunset at " + date);
    }
  }
  for (const [identity, entry] of expected) {
    if (!seen.has(identity)) errors.push("Go Sunset header does not match renewal for " + entry.route);
  }
  return errors;
}

function* goSources(directory = goTree) {
  for (const entry of fs.readdirSync(path.join(root, directory), { withFileTypes: true })) {
    const relative = directory + "/" + entry.name;
    if (entry.isDirectory()) yield* goSources(relative);
    else if (entry.name.endsWith(".go") && !entry.name.endsWith("_test.go")) {
      yield [relative, fs.readFileSync(path.join(root, relative), "utf8")];
    }
  }
}

function readJSON(relative) {
  return JSON.parse(fs.readFileSync(path.join(root, relative), "utf8"));
}

if (process.argv[1] && path.resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  const violations = sunsetViolations({
    spec: readJSON(specFile), routes: readJSON(coverageFile).routes,
    renewals: readJSON(renewalsFile).renewals, sources: goSources(),
  });
  for (const message of violations) console.error(message);
  if (violations.length) process.exitCode = 1;
  else console.log("Sunset header gate passed");
}
