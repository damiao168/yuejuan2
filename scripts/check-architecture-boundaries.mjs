import { closeSync, existsSync, lstatSync, openSync, readFileSync, readSync, readdirSync, readlinkSync, realpathSync } from "node:fs";
import { execFileSync } from "node:child_process";
import { basename, dirname, join, relative, resolve, sep } from "node:path";
import { fileURLToPath } from "node:url";
import ts from "typescript";
import { checkUUIDPredicateDebt, readColumnTypes, uuidPredicateMatches } from "./ci/uuid-predicates.mjs";

const root = join(dirname(fileURLToPath(import.meta.url)), "..");
const testOnlyDirectories = new Set([
  "apps/student-portal/src/test",
  "apps/web-admin/src/features/answer-sheet-template/testing",
  "apps/web-admin/src/test-utils",
]);

function walk(directory, includeFile, includeDirectory = () => true) {
  return readdirSync(directory, { withFileTypes: true }).flatMap((entry) => {
    const path = join(directory, entry.name);
    if (entry.isDirectory() && includeDirectory(path)) return walk(path, includeFile, includeDirectory);
    return entry.isFile() && includeFile(entry.name) ? [path] : [];
  });
}

// 这些门禁依赖仓库约定的源码写法与正则，不是完整的 Go 语法或依赖图分析。
export function checkModuleBoundaries(source) {
  const failures = [];
  const moduleTypes = [...source.matchAll(/^type\s+(\w+Module)\s+struct\s*\{/gm)].map((match) => match[1]);
  for (const match of source.matchAll(/^func\s+(New\w+Module)\(([^)]*)\)/gm)) {
    for (const moduleType of moduleTypes) {
      if (match[2].includes(`*${moduleType}`)) {
        failures.push(`${match[1]} accepts *${moduleType}; pass a narrow capability instead`);
      }
    }
  }
  for (const match of source.matchAll(/^type\s+(\w*Dependencies)\s+struct\s*\{([\s\S]*?)^\}/gm)) {
    if (/\bhttp\.HandlerFunc\b/.test(match[2])) {
      failures.push(`${match[1]} contains http.HandlerFunc; use an application port`);
    }
  }
  return failures;
}

export function findLargeInterfaces(source, filename, threshold = 20) {
  const warnings = [];
  for (const match of source.matchAll(/^type\s+(\w+)\s+interface\s*\{([\s\S]*?)^\}/gm)) {
    const methods = match[2].split("\n").filter((line) => /^\s*\w+\s*\(/.test(line)).length;
    if (methods > threshold) warnings.push(`${filename}: ${match[1]} has ${methods} methods`);
  }
  return warnings;
}

function countLines(source) {
  return source.trimEnd().split("\n").length;
}

// 按文件顶层的 React 导入名识别调用，语法树会区分调用表达式和注释、字符串及类型声明。
function countUseStateCalls(source, path) {
  const file = ts.createSourceFile(path, source, ts.ScriptTarget.Latest);
  const namedImports = new Set();
  const reactObjects = new Set();
  for (const statement of file.statements) {
    if (!ts.isImportDeclaration(statement) || statement.moduleSpecifier.text !== "react") continue;
    const imports = statement.importClause;
    if (!imports || imports.isTypeOnly) continue;
    if (imports.name) reactObjects.add(imports.name.text);
    const bindings = imports.namedBindings;
    if (!bindings) continue;
    if (ts.isNamespaceImport(bindings)) {
      reactObjects.add(bindings.name.text);
      continue;
    }
    for (const binding of bindings.elements) {
      if (binding.isTypeOnly) continue;
      const imported = (binding.propertyName ?? binding.name).text;
      if (imported === "useState") namedImports.add(binding.name.text);
      if (imported === "default") reactObjects.add(binding.name.text);
    }
  }
  if (namedImports.size === 0 && reactObjects.size === 0) return 0;

  let count = 0;
  function visit(node) {
    if (ts.isCallExpression(node)) {
      const callee = node.expression;
      if (
        (ts.isIdentifier(callee) && namedImports.has(callee.text)) ||
        (ts.isPropertyAccessExpression(callee) && callee.name.text === "useState" &&
          ts.isIdentifier(callee.expression) && reactObjects.has(callee.expression.text)) ||
        (ts.isElementAccessExpression(callee) && ts.isStringLiteral(callee.argumentExpression) &&
          callee.argumentExpression.text === "useState" &&
          ts.isIdentifier(callee.expression) && reactObjects.has(callee.expression.text))
      ) count++;
    }
    ts.forEachChild(node, visit);
  }
  visit(file);
  return count;
}

function checkFrontendBudget(failures, path, value, metric, maximum, budget) {
  if (budget === undefined) {
    if (value > maximum) failures.push(`${path}: ${value} ${metric}; maximum is ${maximum}`);
    return;
  }
  if (value > budget) failures.push(`${path}: grew to ${value} ${metric}; debt budget is ${budget}`);
  // 原有样式入口保持更严的行数上限。超过通用上限的存量例外在达标后应移除。
  if (budget > maximum && value <= maximum) {
    failures.push(`${path}: now has ${value} ${metric}; remove its obsolete frontend debt entry`);
  }
}

function validateFrontendDebt(debt) {
  const failures = [];
  for (const metric of ["source_max_lines", "css_max_lines", "use_state_max_calls"]) {
    if (!Number.isSafeInteger(debt[metric]) || debt[metric] < 1) {
      failures.push(`frontend debt: ${metric} must be a positive integer`);
    }
    const entries = debt[`legacy_${metric}`];
    if (!entries || typeof entries !== "object" || Array.isArray(entries)) {
      failures.push(`frontend debt: legacy_${metric} must map file paths to budgets`);
      continue;
    }
    for (const [path, budget] of Object.entries(entries)) {
      if (!Number.isSafeInteger(budget) || budget < 1) {
        failures.push(`${path}: legacy_${metric} budget must be a positive integer`);
      }
    }
  }
  return failures;
}

// 沿用原行数口径，去掉文件末尾空白后计数。文件内的注释和空行也占用预算。
export function checkFrontendDebt(sources, debt) {
  const failures = validateFrontendDebt(debt);
  if (failures.length > 0) return failures;
  const seenCss = new Set();
  const seenTs = new Set();
  for (const { path, source } of sources) {
    const lines = countLines(source);
    if (path.endsWith(".css")) {
      seenCss.add(path);
      checkFrontendBudget(failures, path, lines, "stylesheet lines", debt.css_max_lines, debt.legacy_css_max_lines[path]);
      continue;
    }
    seenTs.add(path);
    checkFrontendBudget(failures, path, lines, "source lines", debt.source_max_lines, debt.legacy_source_max_lines[path]);
    // 状态数按生产文件冻结，组件和 Hook 都计入，目录和文件名不能替代检查。
    checkFrontendBudget(failures, path, countUseStateCalls(source, path), "useState calls", debt.use_state_max_calls, debt.legacy_use_state_max_calls[path]);
  }
  for (const [entries, seen] of [
    [debt.legacy_source_max_lines, seenTs],
    [debt.legacy_css_max_lines, seenCss],
    [debt.legacy_use_state_max_calls, seenTs],
  ]) {
    for (const path of Object.keys(entries)) {
      if (!seen.has(path)) failures.push(`${path}: frontend debt entry has no matching production file`);
    }
  }
  return failures;
}

export const MAX_BROAD_AUTH_STORE_CONSUMERS = 11;

export function countBroadAuthStoreConsumers(sources) {
  // 按结构体字段的类型计数，字段改名不能绕过预算；参数和注释不构成持有依赖。
  // 这仍是约定源码写法的检查，不替代 Go 的完整类型与 import 别名分析。
  return sources.reduce((count, source) => {
    const code = source.replace(/\/\*[\s\S]*?\*\/|\/\/[^\r\n]*|"(?:\\.|[^"\\])*"|`[^`]*`/g, "");
    let fields = 0;
    for (const match of code.matchAll(/\bstruct\s*\{/g)) {
      let depth = 1;
      let fieldStart = match.index + match[0].length;
      for (let index = fieldStart; index < code.length && depth > 0; index++) {
        const char = code[index];
        if (depth === 1 && (char === "\n" || char === ";" || char === "}")) {
          const field = code.slice(fieldStart, index).trim();
          const typed = field.match(/^(?:(\w+(?:\s*,\s*\w+)*)\s+)?\*?auth\.Store$/);
          if (typed) fields += typed[1] ? typed[1].split(",").length : 1;
          fieldStart = index + 1;
        }
        if (char === "{") depth++;
        if (char === "}") depth--;
      }
    }
    return count + fields;
  }, 0);
}

export function frontendSources(projectRoot = root) {
  const appsDirectory = join(projectRoot, "apps");
  const relativePath = (path) => relative(projectRoot, path).split(sep).join("/");
  const frontendPaths = readdirSync(appsDirectory, { withFileTypes: true }).flatMap((entry) => {
    const sourceDirectory = join(appsDirectory, entry.name, "src");
    if (!entry.isDirectory() || !existsSync(sourceDirectory)) return [];
    // 仅排除文件名明确标记的测试和已知的测试支撑目录，避免按组件名字扩大豁免范围。
    return walk(
      sourceDirectory,
      (name) => /\.(?:ts|tsx|css)$/u.test(name) && !/\.(?:test|spec)\./u.test(name),
      (path) => !testOnlyDirectories.has(relativePath(path)),
    );
  });
  return frontendPaths.sort().map((path) => ({
    path: relativePath(path),
    source: readFileSync(path, "utf8"),
  }));
}

// 只记录构成静态加载关系的导入和转导出。类型声明和按需加载不参与环路判定。
function staticValueImport(statement) {
  if (ts.isImportDeclaration(statement)) {
    const clause = statement.importClause;
    const bindings = clause?.namedBindings;
    if (clause?.isTypeOnly || (!clause?.name && bindings && ts.isNamedImports(bindings) &&
      bindings.elements.length > 0 && bindings.elements.every((element) => element.isTypeOnly))) return undefined;
    return statement.moduleSpecifier.text;
  }
  if (ts.isExportDeclaration(statement) && !statement.isTypeOnly) {
    const bindings = statement.exportClause;
    if (bindings && ts.isNamedExports(bindings) && bindings.elements.length > 0 &&
      bindings.elements.every((element) => element.isTypeOnly)) return undefined;
    return statement.moduleSpecifier?.text;
  }
  return undefined;
}

const webAdminRemediatedFeaturePairs = [
  ["paper-rubric", "paper-import"],
  ["grading", "paper-rubric"],
  ["grading", "calibration"],
  ["onboarding", "platform"],
  ["paper-rubric", "question-bank"],
];

const webAdminSource = "apps/web-admin/src/";
const webAdminPages = `${webAdminSource}pages/`;
const webAdminFeatures = `${webAdminSource}features/`;
const webAdminCommon = `${webAdminSource}components/common/`;

// 这四个入口仍负责路由装配：身份跳转、未开放模块、助手上下文和阅卷懒加载。
const webAdminRouteAssembly = new Set([
  "GradingWorkbenchPage.tsx",
  "IdentityLandingPage.tsx",
  "ModulePage.tsx",
  "SchoolAIChatPage.tsx",
]);

function checkWebAdminFileOwnership(sources) {
  const failures = [];
  for (const { path, source } of sources) {
    if (path.startsWith(`${webAdminSource}components/`) && !path.startsWith(webAdminCommon)) {
      failures.push(`${path}: Web Admin components belong in components/common or their owning feature`);
    }
    if (!path.startsWith(webAdminPages) || webAdminRouteAssembly.has(path.slice(webAdminPages.length))) continue;
    const file = ts.createSourceFile(path, source, ts.ScriptTarget.Latest);
    // 路由壳只转导出功能入口；局部样式、数据读取和子视图与功能实现放在一起。
    if (!/\.tsx?$/u.test(path) || file.statements.length === 0 || !file.statements.every((statement) =>
      ts.isExportDeclaration(statement) && statement.moduleSpecifier?.text?.startsWith("../features/"))) {
      failures.push(`${path}: Web Admin pages must only re-export their owning feature`);
    }
  }
  return failures;
}

function webAdminFeature(path) {
  return /^apps\/web-admin\/src\/features\/([^/]+)\//u.exec(path)?.[1];
}

function checkWebAdminFeaturePairs(importsByFile) {
  // 文件图无环也可能掩盖两个领域通过不同入口互相依赖。
  const featureEdges = new Map();
  for (const [file, imports] of importsByFile) {
    const source = webAdminFeature(file);
    if (!source) continue;
    for (const targetFile of imports) {
      const target = webAdminFeature(targetFile);
      if (target && target !== source) {
        featureEdges.set(`${source}:${target}`, `${file} -> ${targetFile}`);
      }
    }
  }
  const failures = [];
  for (const [left, right] of webAdminRemediatedFeaturePairs) {
    const forward = featureEdges.get(`${left}:${right}`);
    const backward = featureEdges.get(`${right}:${left}`);
    if (forward && backward) {
      failures.push(`Web Admin reciprocal feature imports: ${forward}; ${backward}`);
    }
  }
  return failures;
}

export function checkWebAdminImportBoundaries(sources, projectRoot = root) {
  const failures = checkWebAdminFileOwnership(sources);
  const files = sources.filter(({ path }) => path.startsWith(webAdminSource) &&
    /\.tsx?$/u.test(path) && !path.endsWith(".d.ts"));
  if (files.length === 0) return failures;

  const appDirectory = join(projectRoot, "apps", "web-admin");
  const configPath = join(appDirectory, "tsconfig.json");
  const { options } = ts.getParsedCommandLineOfConfigFile(configPath, {}, {
    ...ts.sys,
    onUnRecoverableConfigFileDiagnostic(diagnostic) {
      throw new Error(ts.flattenDiagnosticMessageText(diagnostic.messageText, "\n"));
    },
  });
  const canonicalName = ts.sys.useCaseSensitiveFileNames ? (file) => file : (file) => file.toLowerCase();
  const cache = ts.createModuleResolutionCache(appDirectory, canonicalName, options);
  // 用实际应用的解析规则处理扩展名、目录入口和 paths 别名，图中只保留生产目录内的文件。
  const localPaths = new Map(files.map(({ path }) => [canonicalName(resolve(projectRoot, path)), path]));
  const importsByFile = new Map(files.map(({ path, source }) => {
    const absolute = resolve(projectRoot, path);
    const dependencies = new Set();
    const file = ts.createSourceFile(absolute, source, ts.ScriptTarget.Latest);
    function localImport(specifier) {
      const result = ts.resolveModuleName(specifier, absolute, options, ts.sys, cache).resolvedModule;
      return result && localPaths.get(canonicalName(resolve(result.resolvedFileName)));
    }
    for (const statement of file.statements) {
      const specifier = staticValueImport(statement);
      if (!specifier) continue;
      const imported = localImport(specifier);
      if (imported) dependencies.add(imported);
    }
    if (path.startsWith(webAdminFeatures) || path.startsWith(webAdminCommon)) {
      const isCommon = path.startsWith(webAdminCommon);
      const forbidden = new Set();
      // 按需加载及类型导入不构成运行时环路，但依然要遵守功能层与路由层的依赖方向。
      function visit(node) {
        let specifier;
        if (ts.isImportDeclaration(node) || ts.isExportDeclaration(node)) specifier = node.moduleSpecifier;
        if (ts.isCallExpression(node) && node.expression.kind === ts.SyntaxKind.ImportKeyword) specifier = node.arguments[0];
        if (ts.isImportTypeNode(node) && ts.isLiteralTypeNode(node.argument)) specifier = node.argument.literal;
        if (specifier && ts.isStringLiteralLike(specifier)) {
          const imported = localImport(specifier.text);
          if (imported?.startsWith(webAdminPages) || (isCommon && imported?.startsWith(webAdminFeatures))) forbidden.add(imported);
        }
        ts.forEachChild(node, visit);
      }
      visit(file);
      for (const imported of forbidden) failures.push(`Web Admin directory import: ${path} -> ${imported}`);
    }
    return [path, dependencies];
  }));

  const visited = new Set();
  const visiting = new Set();
  const chain = [];
  failures.push(...checkWebAdminFeaturePairs(importsByFile));
  function visit(path) {
    if (visiting.has(path)) {
      failures.push(`Web Admin static import cycle: ${[...chain.slice(chain.indexOf(path)), path].join(" -> ")}`);
      return;
    }
    if (visited.has(path)) return;
    visiting.add(path);
    chain.push(path);
    for (const imported of importsByFile.get(path)) visit(imported);
    chain.pop();
    visiting.delete(path);
    visited.add(path);
  }
  for (const path of importsByFile.keys()) visit(path);
  return failures;
}

function collectHookWarnings(sources) {
  const warnings = [];
  for (const { path, source } of sources) {
    if (!/^use[A-Z].*\.tsx?$/u.test(basename(path))) continue;
    const lines = countLines(source);
    if (lines > 350) warnings.push(`${path}: ${lines} hook lines`);
  }
  return warnings;
}

function goSourceSignals() {
  const warnings = [];
  const goDirectory = join(root, "services", "api-gateway", "internal");
  const migrationsDirectory = join(root, "services", "api-gateway", "migrations");
  const columns = readColumnTypes(walk(migrationsDirectory, (name) => name.endsWith(".sql")).sort()
    .map((path) => readFileSync(path, "utf8")));
  const uuidPredicates = new Map();
  const goSources = [];
  for (const path of walk(goDirectory, (name) => name.endsWith(".go"))) {
    if (!path.endsWith("_test.go")) {
      const source = readFileSync(path, "utf8");
      const casts = uuidPredicateMatches(source, columns);
      if (casts.size) uuidPredicates.set(relative(goDirectory, path).split(sep).join("/"), casts);
      // server 是组合根，负责把身份能力传给各模块；预算约束业务模块持有的宽依赖。
      if (!relative(goDirectory, path).startsWith(`server${sep}`)) goSources.push(source);
      warnings.push(...findLargeInterfaces(source, relative(root, path)));
    }
  }
  return { goSources, warnings, uuidPredicates };
}

// 仅豁免已知的离线检查、合成数据和生成入口，新增脚本仍需检查。
const labToolPaths = new Set([
  "scripts/check-architecture-boundaries.mjs",
  "scripts/check-lab-integration.mjs",
  "scripts/ci/check-repository-artifacts.mjs",
  "scripts/ci/repository-artifact-limits.json",
  "scripts/generate-fujian-2024-math-simulation.py",
  "scripts/sync-prompt-injection-rules.mjs",
  "scripts/sync-grading-contracts.mjs",
  "services/api-gateway/tools/import-fujian-2024-math-simulation/main.go",
]);

const labPathPatterns = [
  /(?:^|[^\w-])lab[\\/](?=[.\w*\\/-])/im,
  /[\\/]lab(?=$|[\s'"`,;:\])}])/im,
  /\bJoin-Path\b[^\r\n;]*?(['"]?)lab\1(?=\s|[;)]|$)/im,
  /\b(?:join|resolve|joinpath|Path|Pure(?:Posix|Windows)?Path)\s*\((?:[^()]|\([^()]*\))*?(['"\x60])lab\1(?=\s*[, )])/i,
  /\/\s*(['"])lab\1(?=\s*(?:\/|[,);\r\n]|$))/i,
  /^[ \t]*(?:cd|pushd|Set-Location|Push-Location|WORKDIR)[ \t]+(?:-(?:Literal)?Path[ \t]+)?['"]?lab['"]?(?=\s|;|$)/im,
  /^[ \t]*(?:COPY|ADD)\b(?:[^\r\n]*?\\\r?\n)*[^\r\n]*?[ \t,\[]['"]?lab['"]?(?=[\s,]|$)/im,
];

const runtimeSourceName = /(?:^(?:Dockerfile|Containerfile)(?:[.\w-]+)?$|^(?:GNUmakefile|Makefile)(?:\.[\w.-]+)?$|^\.env(?:\.[\w.-]+)?$|^go\.mod$|^requirements[^/]*\.(?:in|txt)$|\.(?:dockerfile|go|py|ps1|psm1|psd1|sh|bash|cmd|bat|mk|mjs|cjs|js|ts|ya?ml|json|toml|conf|service)$)/i;
const runtimeTestPath = /(?:^|\/)(?:test|tests|testdata)\/|(?:_test\.go|\.test\.\w+|test_[^/]+\.py)$/;
const documentationName = /(?:^(?:README|CHANGELOG|LICENSE|NOTICE)$|\.(?:md|mdx|rst|adoc)$)/i;

function referencesLabLink(projectRoot, path) {
  const isInLab = (target) => /^lab(?:\/|$)/i.test(relative(projectRoot, target).split(sep).join("/"));
  // 先核对链接声明以发现尚未生成的目标。目标存在时再解析间接链接。
  const declaredTarget = resolve(dirname(path), readlinkSync(path));
  return isInLab(declaredTarget) || (existsSync(path) && isInLab(realpathSync(path)));
}

function hasShebang(path) {
  const file = openSync(path, "r");
  try {
    const marker = Buffer.alloc(2);
    return readSync(file, marker, 0, marker.length, 0) === marker.length && marker.toString() === "#!";
  } finally {
    closeSync(file);
  }
}

export function labRuntimeViolation(path, source) {
  if (labToolPaths.has(path)) return null;
  // 路径可能按段拼接。静态检查覆盖常见写法，无法解析运行时变量。
  if (labPathPatterns.some((pattern) => pattern.test(source))) {
    return `${path} references the lab/ runtime from production sources`;
  }
  return null;
}

export function checkRuntimeDependencyPaths(projectRoot = root) {
  const selected = execFileSync("git", ["ls-files", "-z", "--cached", "--others", "--exclude-standard", "--", "scripts", "infra", "services"], { cwd: projectRoot, encoding: "utf8" });
  const violations = [];
  for (const path of new Set(selected.split("\0"))) {
    if (!path || runtimeTestPath.test(path)) continue;
    const name = basename(path);
    if (documentationName.test(name)) continue;
    const absolute = join(projectRoot, path);
    const stats = lstatSync(absolute, { throwIfNoEntry: false });
    if (stats?.isSymbolicLink()) {
      if (referencesLabLink(projectRoot, absolute)) violations.push(`${path} references the lab/ runtime through a symbolic link`);
      continue;
    }
    if (!stats?.isFile()) continue;
    if (!runtimeSourceName.test(name) && !hasShebang(absolute)) continue;
    const failure = labRuntimeViolation(path, readFileSync(absolute, "utf8"));
    if (failure) violations.push(failure);
  }
  return violations;
}

function main() {
  const serverDirectory = join(root, "services", "api-gateway", "internal", "server");
  const serverSources = walk(serverDirectory, (name) => name.endsWith(".go") && !name.endsWith("_test.go"));
  const moduleSource = serverSources.map((path) => readFileSync(path, "utf8")).join("\n");
  const failures = checkModuleBoundaries(moduleSource);
  failures.push(...checkRuntimeDependencyPaths());
  for (const path of serverSources) {
    if (/\bConnectOperations\s*\(/.test(readFileSync(path, "utf8"))) {
      failures.push(`${relative(root, path)} reintroduces ConnectOperations`);
    }
  }
  const frontendDebt = JSON.parse(readFileSync(join(root, "contracts", "architecture", "frontend-debt.json"), "utf8"));
  const sources = frontendSources();
  failures.push(...checkFrontendDebt(sources, frontendDebt));
  failures.push(...checkWebAdminImportBoundaries(sources));
  const { goSources, warnings, uuidPredicates } = goSourceSignals();
  const uuidDebt = JSON.parse(readFileSync(join(root, "scripts", "ci", "uuid-predicate-baseline.json"), "utf8"));
  failures.push(...checkUUIDPredicateDebt(uuidPredicates, uuidDebt));
  warnings.unshift(...collectHookWarnings(sources));
  const broadAuthConsumers = countBroadAuthStoreConsumers(goSources);
  if (broadAuthConsumers > MAX_BROAD_AUTH_STORE_CONSUMERS) {
    failures.push(`broad audit auth.Store consumers grew to ${broadAuthConsumers}; budget is ${MAX_BROAD_AUTH_STORE_CONSUMERS}`);
  }

  for (const warning of warnings) console.warn(`architecture warning: ${warning}`);
  if (failures.length > 0) {
    for (const failure of failures) console.error(`architecture violation: ${failure}`);
    process.exitCode = 1;
    return;
  }
  console.log("Architecture boundaries passed");
}

if (process.argv[1] && fileURLToPath(import.meta.url) === process.argv[1]) main();
