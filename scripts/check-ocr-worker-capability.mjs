import assert from "node:assert/strict";
import { statSync } from "node:fs";
import { readWorkerCompose } from "./ci/compose-worker-config.mjs";

assert.ok(!readWorkerCompose().services["ocr-worker"], "Default Compose must omit ocr-worker");
assert.ok(readWorkerCompose("ocr").services["ocr-worker"], "The ocr profile must enable ocr-worker");

for (const document of ["ocr-sample-set.md", "ocr-metrics.md"]) {
  const file = `docs/evaluation/${document}`;
  assert.ok(statSync(new URL(`../${file}`, import.meta.url), { throwIfNoEntry: false })?.isFile(), `Required OCR evaluation document is missing: ${file}`);
}

console.log("OCR worker Compose profile and evaluation documents verified.");
