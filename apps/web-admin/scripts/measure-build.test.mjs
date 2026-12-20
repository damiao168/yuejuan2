import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { mkdtempSync, mkdirSync, rmdirSync, unlinkSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { fileURLToPath } from "node:url";
import test from "node:test";
import { checkBuildBudget, measureBuild } from "./measure-build.mjs";

function fixture(t, files) {
  const directory = mkdtempSync(join(tmpdir(), "edugrade-build-measure-"));
  mkdirSync(join(directory, "assets"));
  for (const [file, content] of Object.entries(files)) writeFileSync(join(directory, file), content);
  // 只清理本测试明确创建的文件和空目录，不递归删除根据外部输入计算的路径。
  t.after(() => { for (const file of Object.keys(files)) unlinkSync(join(directory, file)); rmdirSync(join(directory, "assets")); rmdirSync(directory); });
  return directory;
}

test("measures static imports, re-exports and preload once, excluding dynamic pages", (t) => {
  const directory = fixture(t, {
    "index.html": '<script type="module" src="/assets/index.js"></script><link rel="modulepreload" href="/assets/vendor.js"><link rel="stylesheet" href="/assets/index.css">',
    "assets/index.js": 'import "./vendor.js"; export { value } from "./shared.js"; const page = () => import("./page.js");',
    "assets/vendor.js": 'import "./shared.js";', "assets/shared.js": 'import "./vendor.js"; export const value = 1;',
    "assets/page.js": 'export const page = true;', "assets/index.css": 'body { color: black; }'
  });
  const report = measureBuild(directory);
  assert.deepEqual(report.initialJavaScript.map((asset) => asset.file), ["assets/index.js", "assets/shared.js", "assets/vendor.js"]);
  assert.deepEqual(report.dynamicImportsFromInitial, ["assets/page.js"]);
  assert.equal(report.initialJavaScriptTotal.bytes, report.initialJavaScript.reduce((sum, asset) => sum + asset.bytes, 0));
  assert.equal(report.initialCSS.length, 1);
});

test("keeps asset report paths in fixed UTF-16 order across case, digits and accents", (t) => {
  const staticNames = ["a", "Z", "_part", "chunk-2", "chunk-10", "\u00e4"];
  const dynamicNames = ["page-a", "page-Z", "page-_part", "page-2", "page-10", "page-\u00e4"];
  const styleNames = ["a", "Z", "_theme", "theme-2", "theme-10", "\u00e4"];
  const directory = fixture(t, {
    "index.html": '<script type="module" src="/assets/index.js"></script><link rel="modulepreload" href="/assets/Z.js">'
      + [...styleNames, "a"].map((name) => `<link rel="stylesheet" href="/assets/${name}.css">`).join(""),
    "assets/index.js": staticNames.map((name) => `import "./${name}.js";`).join("\n")
      + dynamicNames.map((name) => `\nimport("./${name}.js");`).join(""),
    ...Object.fromEntries([...staticNames, ...dynamicNames].map((name) => [`assets/${name}.js`, "export const ready = true;"])),
    ...Object.fromEntries(styleNames.map((name) => [`assets/${name}.css`, "body { color: black; }"]))
  });
  const report = measureBuild(directory);
  assert.deepEqual(report.initialJavaScript.map((asset) => asset.file), [
    "assets/Z.js", "assets/_part.js", "assets/a.js", "assets/chunk-10.js", "assets/chunk-2.js", "assets/index.js", "assets/\u00e4.js"
  ]);
  assert.deepEqual(report.initialCSS.map((asset) => asset.file), [
    "assets/Z.css", "assets/_theme.css", "assets/a.css", "assets/theme-10.css", "assets/theme-2.css", "assets/\u00e4.css"
  ]);
  assert.deepEqual(report.dynamicImportsFromInitial, [
    "assets/page-10.js", "assets/page-2.js", "assets/page-Z.js", "assets/page-_part.js", "assets/page-a.js", "assets/page-\u00e4.js"
  ]);
});

test("rejects a missing static asset instead of reporting an artificially small entry", (t) => {
  const directory = fixture(t, { "index.html": '<script src="/assets/index.js"></script>', "assets/index.js": 'import "./missing.js";' });
  assert.throws(() => measureBuild(directory), /ENOENT/);
});

test("rejects imported assets outside the measured build", (t) => {
  const directory = fixture(t, { "index.html": '<script src="/assets/index.js"></script>', "assets/index.js": 'import "../../outside.js";' });
  assert.throws(() => measureBuild(directory), /escapes build directory/);
});

test("budget rejects both oversized entry and a deferred feature made static", () => {
  const budget = { maxInitialJavaScriptGzipBytes: 100, maxInitialChunkGzipBytes: 95, maxJavaScriptChunkGzipBytes: 150, blockedInitialChunkPatterns: ["conversationPdf"] };
  const deferred = { file: "assets/conversationPdf.js", gzipBytes: 90 };
  const index = { file: "assets/index.js", gzipBytes: 90 };
  const report = { initialJavaScriptTotal: { gzipBytes: 180 }, initialJavaScript: [index, deferred], javascriptAssets: [index, deferred] };
  assert.equal(checkBuildBudget(report, budget).length, 2);
  assert.deepEqual(checkBuildBudget({ ...report, initialJavaScriptTotal: { gzipBytes: 90 }, initialJavaScript: [index] }, budget), []);
});

test("caps individual chunks and only grants the allowed asset its deferred budget", () => {
  const budget = {
    maxInitialJavaScriptGzipBytes: 400,
    maxInitialChunkGzipBytes: 100,
    maxJavaScriptChunkGzipBytes: 150,
    deferredChunkLimits: [{ pattern: "^assets/extra-worker\\.wasm-xyz\\.js$", maxGzipBytes: 300 }]
  };
  const index = { file: "assets/index.js", gzipBytes: 101 };
  const route = { file: "assets/route.js", gzipBytes: 151 };
  const worker = { file: "assets/extra-worker.wasm-xyz.js", gzipBytes: 300 };
  const report = { initialJavaScriptTotal: { gzipBytes: 101 }, initialJavaScript: [index], javascriptAssets: [index, route, worker] };
  assert.deepEqual(checkBuildBudget(report, budget), [
    "JavaScript chunk exceeds gzip budget: assets/index.js (101 > 100).",
    "JavaScript chunk exceeds gzip budget: assets/route.js (151 > 150)."
  ]);
  const [first] = checkBuildBudget({ ...report, initialJavaScript: [worker], javascriptAssets: [worker] }, budget);
  assert.match(first, /extra-worker\.wasm-xyz\.js \(300 > 100\)/);
  assert.match(checkBuildBudget({ ...report, javascriptAssets: [{ ...worker, gzipBytes: 301 }] }, budget)[0], /301 > 300/);
  assert.throws(() => checkBuildBudget(report, { ...budget, deferredChunkLimits: [{ pattern: "xyz", maxGzipBytes: 999 }] }), /Invalid deferred chunk budget/);
});

test("rejects a missing budget limit instead of silently disabling the gate", () => {
  assert.throws(() => checkBuildBudget({ initialJavaScriptTotal: { gzipBytes: 200 } }, {}), /positive integer/);
});

test("CLI rejects an omitted budget path instead of passing without a budget", (t) => {
  const directory = fixture(t, { "index.html": '<script src="/assets/index.js"></script>', "assets/index.js": "export const ready = true;" });
  const result = spawnSync(process.execPath, [fileURLToPath(new URL("./measure-build.mjs", import.meta.url)), "--dist", directory, "--budget"], { encoding: "utf8" });
  assert.notEqual(result.status, 0);
  assert.match(result.stderr, /Missing value for --budget/);
});
