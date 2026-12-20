import assert from "node:assert/strict";
import { createHash } from "node:crypto";
import { readFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";

const root = join(dirname(fileURLToPath(import.meta.url)), "..");
const contractRoot = join(root, "contracts", "grading-agent", "v1");
const load = (path) => JSON.parse(readFileSync(join(contractRoot, path), "utf8"));
const contractV2Root = join(root, "contracts", "grading-agent", "v2");
const loadV2 = (path) => JSON.parse(readFileSync(join(contractV2Root, path), "utf8"));

const contract = load("contract.json");
const matrix = load("capability-matrix.json");
const request = load("fixtures/valid-request.json");
const response = load("fixtures/valid-response.json");
const invalid = load("fixtures/invalid-response-evidence-mismatch.json");

assert.equal(contract.deployment_mode, "shadow");
assert.equal(contract.final_grade_publication_allowed, false);
assert.equal(contract.student_visible, false);
assert.equal(contract.human_review_required, true);
assert.equal(matrix.final_grade_publication_allowed, false);
assert.ok(matrix.capabilities.every((item) => item.review_policy === "always"));
assert.ok(matrix.capabilities.filter((item) => ["essay", "discussion"].includes(item.question_type)).every((item) => item.delivery === "shadow_only"));

for (const field of contract.forbidden_request_fields) {
  assert.equal(Object.hasOwn(request, field), false, `request leaks forbidden field ${field}`);
}
assert.equal(request.schema_version, "grading-agent-v1");
assert.equal(request.grade_level, "junior");
assert.deepEqual(contract.allowed_grade_levels, ["junior", "senior"]);
const taxonomy = load("../taxonomy.json");
assert.deepEqual([...contract.allowed_subjects].sort(), [...taxonomy.subject_codes].sort());
assert.deepEqual(matrix.grade_levels, ["junior", "senior"]);
assert.deepEqual(contract.allowed_agent_roles, ["single", "primary", "arbiter"]);
assert.equal(request.agent_role, "single");
assert.equal(request.model_policy.mode, "shadow");
assert.equal(request.prompt_guard.student_answer_is_untrusted, true);
assert.equal(request.rubric_version, request.rubric.rubric_version);
assert.equal(request.max_score, request.rubric.max_score);
assert.equal(request.rubric.points.reduce((sum, point) => sum + point.score, 0), request.max_score);

assert.equal(response.request_id, request.request_id);
assert.equal(response.status, "suggestion");
assert.equal(response.needs_human_review, true);
assert.equal(response.mock, false);
assert.equal(response.suggested_score, response.matched_points.reduce((sum, point) => sum + point.score, 0));
assert.equal(response.rubric_version, request.rubric_version);
assert.equal(response.prompt_version, request.prompt_version);
assert.ok(response.risk_flags.every((flag) => contract.risk_flags.includes(flag)));

const evidence = new Map(response.evidence.map((item) => [item.evidence_id, item]));
for (const point of response.matched_points) {
  for (const id of point.evidence_ids) {
    assert.equal(evidence.get(id)?.rubric_point_id, point.rubric_point_id);
  }
}
assert.ok(invalid.matched_points.some((point) => point.evidence_ids.some((id) => !invalid.evidence.some((item) => item.evidence_id === id))));

const contractV2 = loadV2("contract.json");
const requestSchemaV2 = loadV2("request.schema.json");
const responseSchemaV2 = loadV2("response.schema.json");
const errorSchemaV2 = loadV2("error.schema.json");
const requestV2 = loadV2("fixtures/valid-request.json");
const responseV2 = loadV2("fixtures/valid-response.json");
const invalidURLV2 = loadV2("fixtures/invalid-request-remote-url.json");
const invalidWholePageV2 = loadV2("fixtures/invalid-request-whole-page.json");
const invalidResponseV2 = loadV2("fixtures/invalid-response-unknown-evidence-id.json");
const errorV2 = loadV2("fixtures/valid-error.json");

// 服务路由已注册。网关选路和供应商启用各有独立的部署条件。
assert.equal(contractV2.deployment_mode, "governed_math_teacher_suggestion");
assert.equal(contractV2.http_route_enabled, true);
assert.deepEqual(contractV2.http_route, {
  method: "POST",
  path: "/grading/grade-v2",
  authentication: "service_bearer_token",
  idempotency_header: "Idempotency-Key",
});
assert.deepEqual(contractV2.gateway_activation, {
  feature_flag: "EDUGRADE_MATH_GRADING_V2_ENABLED",
  enabled_by_default: false,
  allowed_subjects: ["mathematics"],
  verified_effective_math_evidence_required: true,
  matching_active_crop_required: true,
  ai_eligibility_required: true,
});
assert.equal(contractV2.external_provider_enabled, true);
assert.deepEqual(contractV2.provider_policy, {
  selection: "deployment_configuration",
  default_adapter: "openai_compatible",
  external_provider_enabled_by_default: false,
  external_adapters: {
    openai_compatible: {
      base_url_env: "EDUGRADE_GRADING_MODEL_BASE_URL",
      required_scheme: "https",
      api_key_env: "EDUGRADE_GRADING_MODEL_API_KEY",
      allowed_media_count: 1,
    },
    dashscope_native: {
      base_url: "https://dashscope.aliyuncs.com/api/v1",
      api_key_env: "EDUGRADE_GRADING_MODEL_API_KEY",
      allowed_media_count: 1,
    },
  },
});
const materialV2 = contractV2.optional_extensions["material-input-v1"];
assert.deepEqual(materialV2.allowed_adapters, []);
assert.equal(materialV2.gateway_callback_required, true);
assert.equal(materialV2.external_provider_enabled, false);
assert.equal(materialV2.persistent_execution_permit_required, true);
assert.equal(materialV2.maximum_provider_requests_per_permit, 1);
assert.equal(materialV2.automatic_repair_allowed, false);
assert.equal(materialV2.production_enablement_verified, false);
for (const code of ["reference_material_capability_unavailable", "material_permit_unavailable", "material_dispatch_unknown"]) {
  assert.ok(errorSchemaV2.properties.error.properties.code.enum.includes(code), `v2 schema missing material error ${code}`);
}
assert.equal(contractV2.final_grade_publication_allowed, false);
assert.equal(contractV2.student_visible, false);
assert.equal(contractV2.human_review_required, true);
assert.deepEqual(requestSchemaV2.properties.subject.enum, contractV2.allowed_subjects);
assert.ok(contractV2.gateway_activation.allowed_subjects.includes(requestV2.subject));
assert.equal(responseV2.capability_profile, contractV2.capability_profile);
assert.equal(requestSchemaV2.properties.schema_version.const, "grading-agent-v2");
assert.equal(responseSchemaV2.properties.schema_version.const, "grading-agent-v2");
assert.equal(errorSchemaV2.properties.schema_version.const, "grading-agent-v2");
assert.equal(request.schema_version, "grading-agent-v1", "v1 fixture must remain unchanged");

for (const field of contractV2.forbidden_request_fields) {
  assert.equal(Object.hasOwn(requestV2, field), false, `v2 request leaks forbidden field ${field}`);
}
assert.equal(requestV2.media_evidence.kind, "answer_segment_crop");
assert.equal(requestV2.subject, "mathematics");
assert.equal(requestV2.grade_level, "senior");
assert.equal(requestV2.agent_role, "primary");
assert.deepEqual(contractV2.allowed_agent_roles, ["single", "primary", "arbiter"]);
assert.equal(requestV2.media_evidence.encoding, "base64");
assert.equal(requestV2.media_evidence.media_type, "image/png");
const decodedCrop = Buffer.from(requestV2.media_evidence.data_base64, "base64");
assert.equal(decodedCrop.byteLength, requestV2.media_evidence.byte_size);
assert.equal(decodedCrop.subarray(0, 8).toString("hex"), "89504e470d0a1a0a");
assert.equal(decodedCrop.readUInt32BE(16), requestV2.media_evidence.width_pixels);
assert.equal(decodedCrop.readUInt32BE(20), requestV2.media_evidence.height_pixels);
assert.equal(createHash("sha256").update(decodedCrop).digest("hex"), requestV2.media_evidence.sha256);

const bbox = requestV2.media_evidence.normalized_bbox;
const bindingParts = [
  requestV2.schema_version,
  requestV2.request_id,
  requestV2.question_id,
  requestV2.answer_segment_id,
  requestV2.media_evidence.sha256,
  ...[bbox.x, bbox.y, bbox.width, bbox.height].map((value) => String(Math.round(value * 1_000_000))),
];
// 按 UTF-8 字节长度前缀拼接，坐标先取百万分之一整数；需与各语言绑定哈希实现一致。
const bindingMaterial = bindingParts.map((part) => `${Buffer.byteLength(part, "utf8")}:${part}`).join("");
assert.equal(createHash("sha256").update(bindingMaterial).digest("hex"), requestV2.media_evidence.binding_hash);
assert.ok(bbox.width * bbox.height < contractV2.maximum_source_bbox_area);
assert.notEqual(invalidURLV2.media_evidence.encoding, "base64");
assert.match(invalidURLV2.media_evidence.data_base64, /^https:/);
assert.ok(
  invalidWholePageV2.media_evidence.normalized_bbox.width *
    invalidWholePageV2.media_evidence.normalized_bbox.height >=
    contractV2.maximum_source_bbox_area,
);

assert.equal(responseV2.request_id, requestV2.request_id);
assert.equal(responseV2.needs_human_review, true);
assert.equal(responseV2.mock, false);
const knownEvidenceIds = new Set([
  ...requestV2.math_evidence.steps.map((item) => item.id),
  ...requestV2.math_evidence.formulas.map((item) => item.id),
]);
const rubricPointIds = new Set(requestV2.rubric.points.map((item) => item.id));
for (const candidate of responseV2.criterion_candidates) {
  assert.ok(rubricPointIds.has(candidate.rubric_point_id), `unknown rubric point: ${candidate.rubric_point_id}`);
  assert.ok(
    candidate.evidence_ids.every((id) => knownEvidenceIds.has(id)),
    `candidate references unknown math evidence: ${candidate.evidence_ids.join(", ")}`,
  );
}
assert.ok(
  invalidResponseV2.criterion_candidates.some((candidate) =>
    candidate.evidence_ids.some((id) => !knownEvidenceIds.has(id)),
  ),
  "invalid fixture must reference unknown math evidence",
);
assert.equal(errorV2.schema_version, "grading-agent-v2");
assert.equal(errorV2.error.retryable, false);

const contractV3Root = join(root, "contracts", "grading-agent", "v3");
const loadV3 = (path) => JSON.parse(readFileSync(join(contractV3Root, path), "utf8"));
const contractV3 = loadV3("contract.json");
const gradingV3 = contractV3.operations.grade;
const gradeRequestV3 = loadV3(gradingV3.request_fixture);
const gradeResponseV3 = loadV3(gradingV3.response_fixture);
assert.equal(gradingV3.path, "/grading/grade-image-v3");
assert.equal(gradingV3.final_grade_publication_allowed, false);
assert.equal(gradingV3.score_calculation, "gateway_frozen_rubric");
assert.equal(gradeRequestV3.schema_version, contractV3.schema_version);
assert.equal(gradeResponseV3.schema_version, contractV3.schema_version);
assert.equal(gradeResponseV3.request_id, gradeRequestV3.request_id);
assert.equal(gradeResponseV3.needs_human_review, true);
assert.deepEqual(gradeResponseV3.observation, gradeRequestV3.observation);
assert.equal(Object.hasOwn(gradeResponseV3, "suggested_score"), false);

const probeV3 = contractV3.operations.probe;
const probeRequestV3 = loadV3(probeV3.request_fixture);
const probeResponseV3 = loadV3(probeV3.response_fixture);
const probeStatusV3 = loadV3(probeV3.status_response_fixture);
assert.equal(probeV3.path, "/grading/probe-image-v3");
assert.equal(probeV3.active_probe_input, "synthetic_color_grid");
assert.equal(probeV3.status_only_dispatch_allowed, false);
assert.equal(probeV3.student_material_allowed, false);
assert.equal(probeResponseV3.request_id, probeRequestV3.request_id);
assert.equal(probeStatusV3.request_id, probeRequestV3.request_id);
assert.equal(probeResponseV3.capability.model_binding, probeStatusV3.capability.model_binding);
assert.equal(probeResponseV3.capability.visual_supported, true);
assert.equal(probeStatusV3.capability.visual_supported, false);
assert.equal(probeStatusV3.vision_probe_status, "not_checked");

// 图像提示词独立于文本版本的文件清单，但由同一部署目录和门禁核验。
const promptRoot = join(root, "ai-services", "prompts");
const { image_v3_files: imagePrompts } = JSON.parse(readFileSync(join(promptRoot, "manifest.json"), "utf8"));
const prefixManifest = JSON.parse(readFileSync(join(promptRoot, "manifest.prefix-v7.json"), "utf8"));
assert.deepEqual(prefixManifest.image_v3_files, imagePrompts, "image prompts differ between v6 and v7");
const probeVersion = loadV3(probeV3.response_schema).properties.capability.properties.prompt_version.const;
assert.ok(Object.hasOwn(imagePrompts, `image-v3/${probeVersion}/system.md`), "missing visual probe prompt");
const observationVersion = loadV3(contractV3.response_schema).properties.observation.properties.prompt_version.const;
const gradingVersions = loadV3(gradingV3.response_schema).properties.prompt_version.enum;
for (const version of [observationVersion, ...gradingVersions]) {
  assert.ok(Object.keys(imagePrompts).some((file) => file.startsWith(`image-v3/${version}/`)), `no v3 prompt in manifest for ${version}`);
}
for (const [filename, checksum] of Object.entries(imagePrompts)) {
  const actual = createHash("sha256").update(readFileSync(join(promptRoot, filename))).digest("hex");
  assert.equal(actual, checksum, `image v3 prompt checksum mismatch: ${filename}`);
}

console.log("Grading agent v1/v2/v3 contracts, fixtures and prompt checksums passed.");
