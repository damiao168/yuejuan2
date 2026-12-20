import { readFileSync } from "node:fs";
import { join } from "node:path";
import { fileURLToPath } from "node:url";
import ts from "typescript";
import { frontendSources } from "./check-architecture-boundaries.mjs";

const root = fileURLToPath(new URL("../", import.meta.url));
const baselineName = "contracts/architecture/sdk-bypass-baseline.json";
const streamPathsName = "contracts/architecture/sdk-stream-paths.json";
const methods = ["get", "post", "put", "patch", "delete"];
const encodedSegment = "\0";

function parse(path, text) {
  return ts.createSourceFile(path, text, ts.ScriptTarget.Latest, true);
}

function referenced(spec, value) {
  if (!value?.$ref) return value;
  return value.$ref.slice(2).split("/").reduce((owner, key) => owner?.[key], spec);
}

function isClientPath(path) {
  // 登录前的网关地址检查也有 SDK 契约。其余运维探针不属于三端应用接口。
  return path.startsWith("/api/v1/") || path.split(/[?#]/u, 1)[0] === "/health";
}

function supportsSdkRequest(spec, operation) {
  const body = referenced(spec, operation.requestBody);
  // CSV 名单由 SDK 原样发送，仍按 JSON 回执处理。多段表单、下载和事件流走专用传输。
  if (body && !body.content?.["application/json"] && !body.content?.["text/csv"]) return false;
  return Object.entries(operation.responses ?? {}).some(([status, response]) =>
    status === "204" || /^2\d\d$/u.test(status) && referenced(spec, response)?.content?.["application/json"],
  );
}

export function sdkRoutes(spec, generatedClient) {
  const generated = parse("client.ts", generatedClient);
  const api = generated.statements.find((node) => ts.isClassDeclaration(node) && node.name?.text === "EduGradeApi");
  if (!api) throw new Error("Generated SDK is missing EduGradeApi");
  const sdkMethods = new Set(api.members.filter(ts.isMethodDeclaration).map((node) => node.name.getText(generated)));
  const routes = new Map();
  for (const [path, item] of Object.entries(spec.paths)) {
    if (!isClientPath(path)) continue;
    const segments = path.split("/").map((segment) => /^\{[^{}]+\}$/u.test(segment) ? null : segment);
    for (const method of methods) {
      const operation = item[method];
      if (!operation) continue;
      const key = `${method.toUpperCase()} ${segments.length}`;
      if (!routes.has(key)) routes.set(key, []);
      routes.get(key).push({
        segments,
        operationId: operation.operationId,
        covered: sdkMethods.has(operation.operationId) && supportsSdkRequest(spec, operation),
      });
    }
  }
  return routes;
}

function matchRoute(routes, method, path) {
  const segments = path.split(/[?#]/u, 1)[0].split("/");
  const matchesPart = (part, index) => part === null ? segments[index] !== "" : segments[index] === part;
  const candidates = (routes.get(`${method} ${segments.length}`) ?? []).filter((route) =>
    route.segments.every((part, index) => matchesPart(part, index) || segments[index] === encodedSegment),
  );
  // 动态段可能落到同级的静态路由。只在最具体的匹配可以确定时报告，不把流式路由误认成 JSON。
  const exact = candidates.filter((route) => route.segments.every(matchesPart));
  const specificity = (route) => route.segments.filter((part) => part !== null).length;
  exact.sort((a, b) => specificity(b) - specificity(a));
  const route = exact[0];
  if (!route?.covered || candidates.some((other) => other !== route && specificity(other) >= specificity(route))) return undefined;
  return route.operationId;
}

function constValue(node, checker) {
  if (!ts.isIdentifier(node)) return undefined;
  const declaration = checker.getSymbolAtLocation(node)?.valueDeclaration;
  if (declaration && ts.isVariableDeclaration(declaration) && declaration.parent.flags & ts.NodeFlags.Const) {
    return declaration.initializer;
  }
  return undefined;
}

function querySuffix(node, checker, depth) {
  if (!node || depth > 6) return false;
  if (ts.isStringLiteralLike(node)) return node.text === "" || node.text.startsWith("?");
  if (ts.isTemplateExpression(node)) return node.head.text.startsWith("?");
  if (ts.isConditionalExpression(node)) {
    return querySuffix(node.whenTrue, checker, depth + 1) && querySuffix(node.whenFalse, checker, depth + 1);
  }
  if (ts.isCallExpression(node) && ts.isIdentifier(node.expression)) {
    // 这两个现有查询构造器只产出空串或以问号开头的查询。
    return ["buildQueryString", "studentReleaseQuery"].includes(node.expression.text);
  }
  return querySuffix(constValue(node, checker), checker, depth + 1);
}

function pathValue(node, checker, depth = 0) {
  if (!node || depth > 6) return undefined;
  if (ts.isStringLiteralLike(node)) return node.text;
  if (ts.isParenthesizedExpression(node)) return pathValue(node.expression, checker, depth + 1);
  if (ts.isTemplateExpression(node)) {
    let value = node.head.text;
    for (const [index, { expression, literal }] of node.templateSpans.entries()) {
      if (/[?#]/u.test(value)) break;
      if (!value && index === 0 && ts.isIdentifier(expression) && expression.text === "baseUrl" &&
          isClientPath(literal.text)) {
        value = literal.text;
        continue;
      }
      if (index === node.templateSpans.length - 1 && literal.text === "" && querySuffix(expression, checker, 0)) break;
      if (value.endsWith("/") && (literal.text === "" || /^[/?#]/u.test(literal.text)) &&
          ts.isCallExpression(expression) && ts.isIdentifier(expression.expression) &&
          expression.expression.text === "encodeURIComponent") {
        value += encodedSegment + literal.text;
        continue;
      }
      const part = pathValue(expression, checker, depth + 1);
      if (part === undefined) return undefined;
      value += part + literal.text;
    }
    return value;
  }
  if (ts.isBinaryExpression(node) && node.operatorToken.kind === ts.SyntaxKind.PlusToken) {
    const left = pathValue(node.left, checker, depth + 1);
    if (left === undefined) return undefined;
    if (/[?#]/u.test(left) || querySuffix(node.right, checker, 0)) return left;
    const right = pathValue(node.right, checker, depth + 1);
    return right === undefined ? undefined : left + right;
  }
  return pathValue(constValue(node, checker), checker, depth + 1);
}

function apiMember(node, name) {
  return ts.isPropertyAccessExpression(node) && node.name.text === name &&
    (node.expression.kind === ts.SyntaxKind.ThisKeyword ||
      ts.isIdentifier(node.expression) && ["apiClient", "client"].includes(node.expression.text));
}

function requestPath(node) {
  const { expression, arguments: [path] } = node;
  if (apiMember(expression, "request") || ts.isIdentifier(expression) && expression.text === "request") return path;
  if (!ts.isIdentifier(expression) || expression.text !== "fetch") return undefined;
  if (path && ts.isCallExpression(path) && apiMember(path.expression, "url")) return path.arguments[0];
  return path;
}

function requestMethod(init, checker) {
  if (!init) return "GET";
  const options = ts.isObjectLiteralExpression(init) ? init : constValue(init, checker);
  if (!options || !ts.isObjectLiteralExpression(options)) return undefined;
  // 后出现的属性覆盖前面的属性；spread 和计算键可能覆盖 method，保留为未知。
  for (const item of [...options.properties].reverse()) {
    if (ts.isSpreadAssignment(item) || item.name && ts.isComputedPropertyName(item.name)) return undefined;
    if (!item.name || !("text" in item.name) || item.name.text !== "method") continue;
    return (ts.isPropertyAssignment(item) ? pathValue(item.initializer, checker) : undefined)?.toUpperCase();
  }
  return "GET";
}

function pathUsage(node) {
  const parent = node.parent;
  if (ts.isCallExpression(parent) && parent.arguments[0] === node) {
    const caller = parent.expression.getText();
    const init = parent.arguments[1];
    if (caller === "apiClient.request" && init && ts.isObjectLiteralExpression(init)) {
      // 上传原件和普通 JSON 共用 request。展开属性可能重写请求方法或正文，不能套用表单例外。
      const fields = init.properties.filter(item => ts.isPropertyAssignment(item) && !ts.isComputedPropertyName(item.name));
      const bodies = fields.filter(item => item.name.text === "body");
      const methods = fields.filter(item => item.name.text === "method");
      const body = bodies[0]?.initializer;
      if (fields.length === init.properties.length && methods.length === 1 &&
          ts.isStringLiteral(methods[0].initializer) && methods[0].initializer.text === "POST" &&
          bodies.length === 1 && ts.isCallExpression(body) && body.expression.getText() === "fileForm") {
        return "apiClient.request:fileForm";
      }
    }
    return caller;
  }
  if (ts.isVariableDeclaration(parent)) return parent.name.getText();
  if (ts.isArrowFunction(parent) && ts.isVariableDeclaration(parent.parent)) return parent.parent.name.getText();
  if (ts.isReturnStatement(parent) && ts.isBlock(parent.parent) && ts.isFunctionDeclaration(parent.parent.parent)) {
    return parent.parent.parent.name?.text;
  }
  if (ts.isBinaryExpression(parent) && parent.operatorToken.kind === ts.SyntaxKind.ExclamationEqualsEqualsToken) return "comparison";
  return "unregistered";
}

// 生成器尚未收录的路径也要拦截。按文件、使用位置与路径逐个消耗例外，复制调用或删除后遗留例外都会失败。
export function checkClientPaths(sources, allowed) {
  const unused = new Set();
  const failures = [];
  for (const [file, usages] of Object.entries(allowed)) {
    for (const [usage, paths] of Object.entries(usages)) {
      for (const path of paths) unused.add(`${file} ${usage} ${path}`);
    }
  }
  for (const { path: file, source } of sources) {
    if (!/\.tsx?$/u.test(file)) continue;
    const ast = parse(file, source);
    function visit(node) {
      let text;
      if (ts.isStringLiteralLike(node)) text = node.text;
      else if (ts.isTemplateExpression(node)) text = node.head.text + node.templateSpans.map(span => "{}" + span.literal.text).join("");
      else if (ts.isBinaryExpression(node) && node.operatorToken.kind === ts.SyntaxKind.PlusToken &&
               ts.isStringLiteralLike(node.left) && ts.isStringLiteralLike(node.right) && !isClientPath(node.left.text)) {
        text = node.left.text + node.right.text;
      }
      if (text && (isClientPath(text) || text.startsWith("{}/api/v1/"))) {
        const key = `${file} ${pathUsage(node)} ${text}`;
        if (!unused.delete(key)) {
          const line = ast.getLineAndCharacterOfPosition(node.getStart(ast)).line + 1;
          failures.push(`${file}:${line}: unapproved hand-written API path ${text}`);
        }
      }
      ts.forEachChild(node, visit);
    }
    visit(ast);
  }
  for (const key of unused) failures.push(`remove stale stream path from ${streamPathsName}: ${key}`);
  return failures;
}

export function findSdkBypasses(sources, routes) {
  const files = new Map(sources.filter(({ path }) => /\.tsx?$/u.test(path))
    .map(({ path, source }) => [path, parse(path, source)]));
  // 只用绑定器区分同名局部常量。跨模块与运行时 URL 保持未知。
  const program = ts.createProgram([...files.keys()], { noLib: true, noResolve: true }, {
    getSourceFile: (path) => files.get(path),
    getDefaultLibFileName: () => "",
    writeFile: () => {},
    getCurrentDirectory: () => "",
    getDirectories: () => [],
    fileExists: (path) => files.has(path),
    readFile: (path) => files.get(path)?.text,
    getCanonicalFileName: (path) => path,
    useCaseSensitiveFileNames: () => true,
    getNewLine: () => "\n",
  });
  const checker = program.getTypeChecker();
  const calls = [];
  for (const [file, source] of files) {
    function visit(node) {
      if (ts.isCallExpression(node)) {
        const path = pathValue(requestPath(node), checker);
        if (path && isClientPath(path)) {
          const method = requestMethod(node.arguments[1], checker);
          const operationId = method && matchRoute(routes, method, path);
          if (operationId) {
            const line = source.getLineAndCharacterOfPosition(node.getStart(source)).line + 1;
            calls.push({ file, line, operationId });
          }
        }
      }
      ts.forEachChild(node, visit);
    }
    visit(source);
  }
  return calls;
}

// 用文件和操作名保留存量数量，重排代码不改变基线，同一操作新增调用仍会失败。
function baselineKey({ file, operationId }) {
  return `${file} ${operationId}`;
}

export function countSdkBypasses(calls) {
  const counts = new Map();
  for (const call of calls) {
    const key = baselineKey(call);
    counts.set(key, (counts.get(key) ?? 0) + 1);
  }
  return Object.fromEntries([...counts].sort(([a], [b]) => a < b ? -1 : a === b ? 0 : 1));
}

export function checkSdkBypasses(calls, baseline) {
  const seen = new Map();
  const failures = [];
  for (const call of calls) {
    const key = baselineKey(call);
    const count = (seen.get(key) ?? 0) + 1;
    seen.set(key, count);
    if (count > (baseline[key] ?? 0)) {
      failures.push(`${call.file}:${call.line}: use @edugrade/sdk EduGradeApi.${call.operationId}`);
    }
  }
  for (const [key, count] of Object.entries(baseline)) {
    if (!Number.isSafeInteger(count) || count < 1 || (seen.get(key) ?? 0) < count) {
      failures.push(`${key}: reduce the existing SDK bypass count in ${baselineName}`);
    }
  }
  return failures;
}

function main() {
  const spec = JSON.parse(readFileSync(join(root, "services/api-gateway/openapi/edugrade-api.openapi.json"), "utf8"));
  const client = readFileSync(join(root, "packages/sdk/src/generated/client.ts"), "utf8");
  const sources = frontendSources(root);
  const calls = findSdkBypasses(sources, sdkRoutes(spec, client));
  if (process.argv[2] === "--print-current") {
    console.log(JSON.stringify(countSdkBypasses(calls), null, 2));
    return;
  }
  const baseline = JSON.parse(readFileSync(join(root, baselineName), "utf8"));
  const allowed = JSON.parse(readFileSync(join(root, streamPathsName), "utf8"));
  const failures = [...checkSdkBypasses(calls, baseline), ...checkClientPaths(sources, allowed)];
  if (failures.length) {
    for (const failure of failures) console.error(`SDK bypass: ${failure}`);
    process.exitCode = 1;
    return;
  }
  console.log(`SDK bypass gate passed (${calls.length} existing calls)`);
}

if (process.argv[1] && fileURLToPath(import.meta.url) === process.argv[1]) main();
