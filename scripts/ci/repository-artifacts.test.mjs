import assert from "node:assert/strict";
import { execFileSync, spawnSync } from "node:child_process";
import { mkdirSync, mkdtempDisposableSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { dirname, join } from "node:path";
import test from "node:test";
import { fileURLToPath } from "node:url";
import legacyLimits from "./repository-artifact-limits.json" with { type: "json" };

const limit = 1024 * 1024;
const checkScript = fileURLToPath(new URL("./check-repository-artifacts.mjs", import.meta.url));

function repository(t) {
  const temporary = mkdtempDisposableSync(join(tmpdir(), "repository-artifacts-"));
  t.after(() => temporary.remove());
  const { path: cwd } = temporary;
  execFileSync("git", ["init", "--quiet"], { cwd });
  return cwd;
}

function writeBlob(cwd, relative, bytes) {
  const path = join(cwd, relative);
  mkdirSync(dirname(path), { recursive: true });
  writeFileSync(path, Buffer.alloc(bytes));
}

function stage(cwd) {
  execFileSync("git", ["add", "--all"], { cwd });
}

function check(cwd) {
  const result = spawnSync(process.execPath, [checkScript], { cwd, encoding: "utf8" });
  if (result.error) throw result.error;
  return result;
}

test("accepts the exact limit and leaves evaluation JSON and other fixtures outside the size check", (t) => {
  const cwd = repository(t);
  writeBlob(cwd, "reports/限额 样例.json", limit);
  writeBlob(cwd, "lab/evals/reports/latest-report.json", limit + 1);
  writeBlob(cwd, "tests/fixtures/packet.pdf", limit + 1);
  stage(cwd);

  const result = check(cwd);
  assert.equal(result.status, 0, result.stderr);
  assert.match(result.stdout, /1 Git index files checked/);
});

test("rejects the staged sizes of new report, screenshot, and evaluation PDF paths", (t) => {
  const cwd = repository(t);
  const paths = ["reports/原始 结果.json", "frontend-review-report/_shots/new.jpg", "lab/evals/deep/nested/mock.PDF"];
  for (const path of paths) writeBlob(cwd, path, limit + 1);
  stage(cwd);
  // 暂存后缩小工作树文件，验证门禁仍会拦下下一次提交实际包含的超限对象。
  writeBlob(cwd, paths[0], 1);

  const result = check(cwd);
  assert.equal(result.status, 1, result.stderr);
  for (const path of paths) assert.ok(result.stderr.includes(path), result.stderr);
  assert.match(result.stderr, /1048577 bytes exceeds the 1048576-byte limit/);
});

test("retains an existing path's limit and rejects copies or growth", (t) => {
  const cwd = repository(t);
  const legacy = "frontend-review-report/_shots/前端代码审查报告_mobile.jpg";
  const size = legacyLimits[legacy];
  writeBlob(cwd, legacy, size);
  stage(cwd);
  const accepted = check(cwd);
  assert.equal(accepted.status, 0, accepted.stderr);

  const duplicate = "frontend-review-report/_shots/duplicate.jpg";
  writeBlob(cwd, duplicate, size);
  stage(cwd);
  const duplicated = check(cwd);
  assert.equal(duplicated.status, 1, duplicated.stderr);
  assert.ok(duplicated.stderr.includes(duplicate), duplicated.stderr);
  assert.ok(!duplicated.stderr.includes(legacy), duplicated.stderr);

  writeBlob(cwd, legacy, size + 1);
  stage(cwd);
  const grown = check(cwd);
  assert.equal(grown.status, 1, grown.stderr);
  assert.ok(grown.stderr.includes(`${JSON.stringify(legacy)}: ${size + 1} bytes exceeds the ${size}-byte limit.`), grown.stderr);
});
