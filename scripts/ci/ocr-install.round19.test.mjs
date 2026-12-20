import assert from "node:assert/strict";
import { existsSync, readFileSync } from "node:fs";
import { spawnSync } from "node:child_process";
import test from "node:test";

const dockerfile = readFileSync(new URL("../../services/ocr-worker/Dockerfile", import.meta.url), "utf8");
const run = dockerfile.match(/RUN --mount=type=cache,target=\/root\/\.cache\/pip,sharing=locked ([\s\S]*?)(?:\r?\n){2}/)?.[1].replace(/\\\r?\n/g, " ");
assert.ok(run, "actual dependency RUN must be tested");
const shell = process.platform === "win32" ? "C:/Program Files/Git/usr/bin/sh.exe" : "/bin/sh";
assert.ok(existsSync(shell), "install a POSIX shell to test the real Docker RUN");
const stub = `
python() {
  printf '%s\\n' "$@"
  return "$INSTALL_STATUS"
}
`;
const execute = (exitCode) => spawnSync(shell, ["-c", stub + run], {
  encoding: "utf8",
  env: { ...process.env, INSTALL_STATUS: String(exitCode), PIP_INDEX_URL: "https://synthetic.invalid" },
});

test("actual OCR dependency RUN propagates installation failure", () => {
  const result = execute(37);
  assert.equal(result.status, 37, result.stderr);
});

test("OCR image retains crop and formula validation dependencies", () => {
  const result = execute(0);
  assert.equal(result.status, 0, result.stderr);
  assert.match(result.stdout, /^Pillow==/m);
  assert.match(result.stdout, /^matplotlib>=/m);
  assert.doesNotMatch(dockerfile, /paddleocr|paddlepaddle|paddlex|install_paddle|modelscope/i);
});
