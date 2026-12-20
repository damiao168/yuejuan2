import assert from "node:assert/strict";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import test from "node:test";
import ts from "typescript";
import { createBreakingBaseline, generateClient, generateTypes, readOpenApi, schemaToType } from "../lib/openapi-sdk.mjs";
import { findBreakingChanges } from "../check-openapi-breaking.mjs";

const spec = readOpenApi("services/api-gateway/openapi/edugrade-api.openapi.json");

test("legacy score publishing remains callable and is deprecated in the OpenAPI and SDK", () => {
  const legacy = spec.paths["/api/v1/exams/{examId}/publish"].post;
  const replacement = spec.paths["/api/v1/score-releases/{id}/publish"].post;
  assert.equal(legacy.deprecated, true);
  assert.notEqual(replacement.deprecated, true);
  const client = generateClient(spec);
  assert.match(client, /\/\*\* @deprecated \*\/\n  publishExamGrades\(args: operations\["publishExamGrades"\]\["args"\]\)/);
  assert.doesNotMatch(client, /\/\*\* @deprecated \*\/\n  publishScoreRelease\(/);
});

test("retired segmentation stays declared with its successor and never advertises a successful write", () => {
  const operation = spec.paths["/api/v1/submissions/{id}/segment-answers"]?.post;
  assert.ok(operation, "the retired operation remains documented while its route is registered");
  assert.equal(operation.deprecated, true);
  assert.equal(operation["x-sunset"], "Thu, 01 Oct 2026 00:00:00 GMT");
  assert.equal(operation.responses[410].headers.Deprecation.schema.const, "true");
  assert.match(operation.responses[410].headers.Link.description, /successor-version/);
  assert.equal(operation.responses[410].headers["Cache-Control"].schema.const, "no-store");
  assert.ok(!Object.hasOwn(operation.responses, "default"));
  assert.ok(Object.keys(operation.responses).every(status => !/^2(?:\d\d|xx)$/i.test(status)));
  assert.match(generateClient(spec), /\/\*\* @deprecated \*\/\n  legacyGenerateAnswerSegments\(/);
});

test("student print downloads use the binary SDK transport", () => {
  const client = generateClient(spec);
  for (const operation of ["downloadAnswerSheetPrintPackage", "downloadStudentAnswerSheetPrintSource"]) {
    assert.match(client, new RegExp(`"${operation}": .+ response: ApiBlobResponse;`));
    const method = client.split(`  ${operation}(`)[1]?.split("\n  }")[0];
    assert.ok(method?.includes("if (!this.transport.requestBlob)"));
    assert.ok(method?.includes("return this.transport.requestBlob(requestPath,"));
  }
});

const workbookMediaType = "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet";

test("new file exports separate the write receipt from the binary download", () => {
  const fileMedia = new Set(["text/csv", "application/pdf", "application/octet-stream", workbookMediaType]);
  // 只允许已发布的兼容入口。旧客户端迁移后移除对应例外。
  const legacyBinaryWrites = new Set([
    "POST /api/v1/audit-logs/export",
    "POST /api/v1/exams/{examId}/reports/export",
  ]);
  const bodies = (operation) => Object.values(operation.responses ?? {}).flatMap(response => {
    const component = response.$ref?.match(/^#\/components\/responses\/(.+)$/)?.[1];
    return Object.keys((component ? spec.components.responses?.[component] : response)?.content ?? {});
  });
  for (const [route, operations] of Object.entries(spec.paths)) {
    for (const method of ["post", "put", "patch", "delete"]) {
      const operation = operations[method];
      if (operation && bodies(operation).some(media => fileMedia.has(media.split(";")[0].trim().toLowerCase()))) {
        assert.ok(legacyBinaryWrites.delete(`${method.toUpperCase()} ${route}`), `File data on a write route must use a separate download: ${method} ${route}`);
      }
    }
  }
  assert.deepEqual([...legacyBinaryWrites], [], "remove stale compatibility exceptions when legacy routes are migrated");

  for (const [route, mediaType] of [
    ["/api/v1/audit-log-exports", "text/csv"],
    ["/api/v1/exams/{examId}/report-exports", "text/csv"],
    ["/api/v1/exams/{examId}/score-release-exports", workbookMediaType],
  ]) {
    const { post } = spec.paths[route];
    assert.deepEqual(Object.keys(post.responses["202"].content), ["application/json"]);
    assert.ok(post.parameters.some(parameter => parameter.in === "header" && parameter.name === "Idempotency-Key" && parameter.required));
    const download = spec.paths[`${route}/{exportId}/download`].get;
    assert.ok(bodies(download).includes(mediaType));
    assert.ok(download.responses["200"].headers["Content-Digest"]);
  }
});

test("formal score workbook exports use a bodyless submit, stable receipts and blob-only download", () => {
  const route = "/api/v1/exams/{examId}/score-release-exports";
  const { post } = spec.paths[route];
  const status = spec.paths[`${route}/{exportId}`].get;
  const download = spec.paths[`${route}/{exportId}/download`].get;
  const receipt = { $ref: "#/components/schemas/AuditExportReceipt" };

  assert.equal(post.operationId, "createExamScoreReleaseExport");
  assert.equal(status.operationId, "getExamScoreReleaseExport");
  assert.equal(download.operationId, "downloadExamScoreReleaseExport");
  assert.equal(Object.hasOwn(post, "requestBody"), false);
  assert.deepEqual(post.responses["202"].content["application/json"].schema, receipt);
  assert.deepEqual(status.responses["200"].content["application/json"].schema, receipt);
  assert.deepEqual(download.responses["200"].content, { [workbookMediaType]: { schema: { type: "string", format: "binary" } } });
  assert.equal(download.responses["200"].headers["Cache-Control"].schema.const, "private, no-store");
  assert.equal(Object.hasOwn(download.responses, "206"), false);
  assert.equal(download.parameters.some(parameter => parameter.name.toLowerCase() === "range"), false);
  assert.match(generateClient(spec), /downloadExamScoreReleaseExport"?: .+ response: ApiBlobResponse;/);
});

function compile(t, types, fixture) {
  const directory = fs.mkdtempSync(path.join(os.tmpdir(), "sdk-remediation-"));
  t.after(() => fs.rmSync(directory, { recursive: true, force: true }));
  fs.writeFileSync(path.join(directory, "types.ts"), types);
  const consumer = path.join(directory, "consumer.ts");
  fs.writeFileSync(consumer, fixture);
  // 编译实际生成类型与合法/非法消费者，不引入仓库环境类型；expect-error未命中也会导致失败。
  const program = ts.createProgram([consumer], { noEmit: true, strict: true, types: [], module: ts.ModuleKind.ESNext,
    moduleResolution: ts.ModuleResolutionKind.Bundler, target: ts.ScriptTarget.ES2022 });
  assert.deepEqual(ts.getPreEmitDiagnostics(program).map(item => ts.flattenDiagnosticMessageText(item.messageText, "\n")), []);
}

test("actual SDK retains nullable numbers, rubric evidence and both review draft branches", t => {
  compile(t, generateTypes(spec), `
import type { MathRubricDraftPoint, MathRubricDraftSuggestion, PaperImportRubricPoint, ReviewTaskContext, ReviewDraft } from './types';
declare const point: MathRubricDraftPoint;
declare const suggestion: MathRubricDraftSuggestion;
const pointScore: number | null = point.suggested_score;
const maximum: number | null = suggestion.max_score;
const missing: MathRubricDraftPoint['suggested_score'] = null;
const zero: MathRubricDraftSuggestion['max_score'] = 0;
// @ts-expect-error 可空数字不能接收字符串。
const wrongScore: MathRubricDraftPoint['suggested_score'] = '1';
// @ts-expect-error 可空数字不能接收对象。
const wrongMaximum: MathRubricDraftSuggestion['max_score'] = {};
const rubric: PaperImportRubricPoint = { id: 'p', description: '结论', score: 1, required: true,
  evidence_requirements: [{ type: 'final_result', target: 'x=1' }] };
const target: string | undefined = rubric.evidence_requirements?.[0].target;
// @ts-expect-error 合法证据要求的type枚举仍受约束。
const invalid: PaperImportRubricPoint = { id: 'p', description: '', score: 1, required: true, evidence_requirements: [{ type: 'unknown_rule' }] };
declare const saved: ReviewDraft;
const firstOpen: ReviewTaskContext['draft'] = null;
const reopened: ReviewTaskContext['draft'] = saved;
// @ts-expect-error 草稿不是任意标量。
const badDraft: ReviewTaskContext['draft'] = 'saved';
`);
});

test("type unions retain object and array constraints without applying them to null", t => {
  const schemas = {
    Item: { type: ["object", "null"], required: ["id"], properties: { id: { type: "number" } } },
    Items: { type: ["array", "null"], items: { type: ["integer", "number", "null"] } },
  };
  assert.equal(schemaToType({ type: ["number", "integer", "null"] }), "number | null");
  compile(t, generateTypes({ components: { schemas } }), `
import type { Item, Items } from './types';
const empty: Item = null;
const item: Item = { id: 1 };
const array: Items = [1, null];
const absent: Items = null;
// @ts-expect-error 对象分支仍要求id。
const missing: Item = {};
// @ts-expect-error 数组分支仍校验元素。
const invalid: Items = ['wrong'];
`);
});

test("3.1 authority no longer relies on nullable and preserves the explicit empty draft", () => {
  assert.equal(spec.openapi, "3.1.0");
  function visit(value) {
    if (!value || typeof value !== "object") return;
    assert.equal(Object.hasOwn(value, "nullable"), false);
    for (const child of Object.values(value)) visit(child);
  }
  visit(spec);
  assert.deepEqual(spec.components.schemas.ReviewTaskContext.properties.draft.anyOf,
    [{ $ref: "#/components/schemas/ReviewDraft" }, { type: "null" }]);
});

test("breaking gate rejects the first type or enum restriction on an existing field", () => {
  const before = createBreakingBaseline(spec);
  for (const mutate of [
    current => { current.components.schemas.AuthLoginRequest.properties.username.enum = ["only-one-name"]; },
    current => { current.components.schemas.PaperImportAnswerKeyInput.properties.standard_answer.type = "number"; },
  ]) {
    const after = structuredClone(spec);
    mutate(after);
    assert.ok(findBreakingChanges(before, createBreakingBaseline(after)).length > 0);
  }
  const addition = structuredClone(spec);
  addition.components.schemas.AuthLoginRequest.properties.optional_hint = { type: "string", enum: ["hint"] };
  assert.deepEqual(findBreakingChanges(before, createBreakingBaseline(addition)), []);
});

test("legacy nullable normalization permits equal declarations but rejects removed null or changed value types", () => {
  for (const [old, replacement] of [
    [{ type: "number", nullable: true }, { type: ["number", "null"] }],
    [{ type: "array", items: { type: "string" }, nullable: true }, { type: ["array", "null"], items: { type: "string" } }],
    [{ $ref: "#/components/schemas/Draft", nullable: true }, { anyOf: [{ $ref: "#/components/schemas/Draft" }, { type: "null" }] }],
  ]) {
    const baseline = { operations: {}, schemas: { Value: old } };
    assert.deepEqual(findBreakingChanges(baseline, { operations: {}, schemas: { Value: replacement } }), []);
    const withoutNull = replacement.anyOf ? { $ref: "#/components/schemas/Draft" } : { ...replacement, type: replacement.type[0] };
    assert.ok(findBreakingChanges(baseline, { operations: {}, schemas: { Value: withoutNull } }).length > 0);
    const changed = replacement.anyOf ? { anyOf: [{ $ref: "#/components/schemas/Other" }, { type: "null" }] } : { ...replacement, type: ["boolean", "null"] };
    assert.ok(findBreakingChanges(baseline, { operations: {}, schemas: { Value: changed } }).length > 0);
  }
});
