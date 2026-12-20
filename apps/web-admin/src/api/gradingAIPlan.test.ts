import { afterEach, expect, it, vi } from "vitest";
import { getGradingAIPlan, probeGradingAIModel, saveGradingAIPlan, type GradingAIPlanResponse, type SaveGradingAIPlan } from "./gradingAIPlan";

afterEach(() => vi.unstubAllGlobals());

const examId = "exam /?#";
const planPath = "/api/v1/exams/exam%20%2F%3F%23/grading-ai-plan";
const modelConfigId = "model-a";
const decisionConfig = {
  primary_allowed_diff_points: null,
  teacher_allowed_diff_points: null,
  aggregation_version: "dual-conditional-arbiter-v1",
  rounding: "ceil_final",
} as const;
const response: GradingAIPlanResponse = {
  plan: {
    version: 1,
    revision: "absent",
    fallback_model_config_id: modelConfigId,
    roles: {},
    decision_config: decisionConfig,
    effective_mode: "single",
    reason_codes: [],
    resolved_roles: {},
    independent_model_count: 1,
  },
  available_models: [],
};

it("读取时编码考试路径并保留旧响应省略的权限字段", async () => {
  const fetchMock = vi.fn<typeof fetch>().mockResolvedValue(Response.json(response));
  vi.stubGlobal("fetch", fetchMock);

  await expect(getGradingAIPlan(examId)).resolves.toEqual(response);
  expect(fetchMock).toHaveBeenCalledExactlyOnceWith(planPath, expect.objectContaining({ method: "GET", credentials: "include" }));
});

it("保存时原样发送方案和修订，保留回执和过期冲突", async () => {
  const payload: SaveGradingAIPlan = {
    expected_revision: "absent",
    fallback_model_config_id: modelConfigId,
    roles: {
      primary_a: { model_config_id: modelConfigId, strength_rank: 1 },
      primary_b: { model_config_id: "", strength_rank: 1 },
      arbiter: { model_config_id: "", strength_rank: 2 },
    },
    decision_config: decisionConfig,
  };
  const saved = { ...response, plan: { ...response.plan, revision: "saved-revision" }, can_configure: true };
  const fetchMock = vi.fn<typeof fetch>()
    .mockResolvedValueOnce(Response.json(saved))
    .mockResolvedValueOnce(Response.json({ error: { code: "grading_ai_plan_changed" } }, { status: 409 }));
  vi.stubGlobal("fetch", fetchMock);

  await expect(saveGradingAIPlan(examId, payload)).resolves.toEqual(saved);
  await expect(saveGradingAIPlan(examId, payload))
    .rejects.toMatchObject({ name: "ApiClientError", status: 409, code: "grading_ai_plan_changed" });
  expect(fetchMock).toHaveBeenCalledTimes(2);
  for (const [path, init] of fetchMock.mock.calls) {
    expect(path).toBe(planPath);
    expect(init).toMatchObject({ method: "PUT", credentials: "include" });
    const headers = new Headers(init?.headers);
    expect(headers.get("X-EduGrade-CSRF")).toBe("1");
    expect(headers.get("Idempotency-Key")).toMatch(/^[0-9a-f-]{36}$/);
    expect(JSON.parse(String(init?.body))).toEqual(payload);
  }
});

it("未收到检测回执时重试仍使用冻结的请求标识和两个修订，并保留换版冲突", async () => {
  const frozen = { requestId: "original-request", configRevision: "config-1", bindingRevision: "binding-1" };
  const probe = { model_config_id: modelConfigId, vision_probe_status: "passed", vision_probe_reason: "", cache_hit: true };
  const fetchMock = vi.fn<typeof fetch>()
    .mockRejectedValueOnce(new TypeError("synthetic network interruption"))
    .mockResolvedValueOnce(Response.json(probe))
    .mockResolvedValueOnce(Response.json({ error: { code: "grading_ai_model_changed" } }, { status: 409 }));
  vi.stubGlobal("fetch", fetchMock);

  await expect(probeGradingAIModel(examId, modelConfigId, frozen)).rejects.toThrow("synthetic network interruption");
  await expect(probeGradingAIModel(examId, modelConfigId, frozen)).resolves.toEqual(probe);
  const stale = { ...frozen, requestId: "stale-request", bindingRevision: "older-binding" };
  await expect(probeGradingAIModel(examId, modelConfigId, stale))
    .rejects.toMatchObject({ name: "ApiClientError", status: 409, code: "grading_ai_model_changed" });

  expect(fetchMock).toHaveBeenCalledTimes(3);
  for (const [index, [path, init]] of fetchMock.mock.calls.entries()) {
    const expected = index === 2 ? stale : frozen;
    expect(path).toBe(`${planPath}/probe`);
    expect(init).toMatchObject({ method: "POST", credentials: "include" });
    expect(JSON.parse(String(init?.body))).toEqual({
      model_config_id: modelConfigId,
      request_id: expected.requestId,
      expected_config_revision: expected.configRevision,
      expected_binding_revision: expected.bindingRevision,
    });
  }
});

it("未提供冻结快照的单次检测省略修订，每次请求使用独立标识", async () => {
  const probe = { model_config_id: modelConfigId, vision_probe_status: "failed", vision_probe_reason: "unsupported", cache_hit: false };
  const fetchMock = vi.fn<typeof fetch>().mockImplementation(async () => Response.json(probe));
  vi.stubGlobal("fetch", fetchMock);

  await expect(probeGradingAIModel(examId, modelConfigId)).resolves.toEqual(probe);
  await expect(probeGradingAIModel(examId, modelConfigId)).resolves.toEqual(probe);

  const requestIds = fetchMock.mock.calls.map(([path, init]) => {
    expect(path).toBe(`${planPath}/probe`);
    const body = JSON.parse(String(init?.body));
    expect(body).toEqual({ model_config_id: modelConfigId, request_id: expect.stringMatching(/^[0-9a-f-]{36}$/) });
    return body.request_id;
  });
  expect(new Set(requestIds).size).toBe(2);
});
