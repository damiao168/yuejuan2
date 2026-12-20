import { afterEach, expect, it, vi } from "vitest";
import {
  addModelEvaluationCandidate,
  completeModelEvaluationRun,
  createModelApproval,
  createModelEvaluationRun,
  getCurrentRuntimePrompt,
  getModelPolicy,
  invalidateModelEvaluationRun,
  listModelApprovals,
  listModelEvaluationRuns,
  revokeModelApproval,
  updateModelPolicy,
  type AddEvaluationCandidateInput,
  type CreateEvaluationRunInput,
  type UpdatePolicyInput,
} from "./modelGovernance";

afterEach(() => vi.unstubAllGlobals());

function expectGovernanceTransport(request: RequestInit | undefined, method: string) {
  const headers = new Headers(request?.headers);
  expect(request).toMatchObject({ method, credentials: "include" });
  expect(headers.get("X-EduGrade-CSRF")).toBe(method === "GET" ? null : "1");
  expect(headers.has("Idempotency-Key")).toBe(method !== "GET");
  expect(headers.get("Content-Type")).toBe(method === "GET" ? null : "application/json");
}

it("sends each model evaluation operation with its HTTP method and selected school scope", async () => {
  const tenantID = "school/a";
  const runID = "run-1";
  const reason = "人工核对评测证据";
  const listResult = { evaluation_runs: [{ id: runID }], has_more: true, next_cursor: "page-2" };
  const candidateResult = { candidate: { id: "candidate-1", model_config_id: "model-1" } };
  const statuses = ["draft", "completed", "invalidated"].map(status => ({ evaluation_run: { id: runID, status } }));
  const fetchMock = vi.fn<(url: string, init: RequestInit) => Promise<Response>>()
    .mockResolvedValueOnce(Response.json(listResult))
    .mockResolvedValueOnce(Response.json(statuses[0], { status: 201 }))
    .mockResolvedValueOnce(Response.json(candidateResult, { status: 201 }))
    .mockResolvedValueOnce(Response.json(statuses[1]))
    .mockResolvedValueOnce(Response.json(statuses[2]));
  vi.stubGlobal("fetch", fetchMock);

  const run: CreateEvaluationRunInput = {
    tenant_id: tenantID, run_key: "fixture-1", display_name: "离线评测",
    dataset_reference: "report-1", dataset_sha256: "a".repeat(64), evidence_class: "protocol_fixture",
    subject: "数学", grade: "九年级", question_type: "short_answer", modality: "text",
    sample_count: 2, repeat_count: 1, reason,
  };
  const candidate: AddEvaluationCandidateInput = {
    model_config_id: "model-1", prompt_version: "prompt-1", rubric_version: "rubric-1",
    evaluated_samples: 2, teacher_reviewed_samples: 0, teacher_accepted_samples: 0, serious_error_samples: 0,
    evidence_valid_samples: 2, repeat_comparisons: 0, stable_repeat_samples: 0, p95_latency_ms: 135,
    total_cost_micros: 50, reason,
  };
  await expect(listModelEvaluationRuns(tenantID, { limit: 20, cursor: "page 1" })).resolves.toEqual(listResult);
  await expect(createModelEvaluationRun(run)).resolves.toEqual(statuses[0]);
  await expect(addModelEvaluationCandidate(tenantID, runID, candidate)).resolves.toEqual(candidateResult);
  await expect(completeModelEvaluationRun(tenantID, runID, reason)).resolves.toEqual(statuses[1]);
  await expect(invalidateModelEvaluationRun(tenantID, runID, reason)).resolves.toEqual(statuses[2]);
  fetchMock.mock.calls.forEach(([, init], index) => expectGovernanceTransport(init, index === 0 ? "GET" : "POST"));

  // 登记请求的学校在请求体中，候选和状态操作按查询参数选择学校。
  expect(fetchMock.mock.calls.map(([url, init]) => {
    const request = new URL(url, "https://web.example.test");
    return {
      path: request.pathname,
      method: init.method ?? "GET",
      query: Object.fromEntries(request.searchParams),
      body: init.body ? JSON.parse(String(init.body)) : undefined,
    };
  })).toEqual([
    { path: "/api/v1/model-evaluation-runs", method: "GET", query: { limit: "20", cursor: "page 1", tenant_id: tenantID } },
    { path: "/api/v1/model-evaluation-runs", method: "POST", query: {}, body: run },
    { path: "/api/v1/model-evaluation-runs/run-1/candidates", method: "POST", query: { tenant_id: tenantID }, body: candidate },
    { path: "/api/v1/model-evaluation-runs/run-1/complete", method: "POST", query: { tenant_id: tenantID }, body: { reason } },
    { path: "/api/v1/model-evaluation-runs/run-1/invalidate", method: "POST", query: { tenant_id: tenantID }, body: { reason } },
  ]);
});

it("空分页条件仍指定学校，状态变更只编码一次批次 ID 并保留权限错误", async () => {
  const empty = { evaluation_runs: [], has_more: false, next_cursor: "" };
  const fetchMock = vi.fn<typeof fetch>()
    .mockResolvedValueOnce(Response.json(empty))
    .mockResolvedValueOnce(Response.json({ error: { code: "tenant_scope_forbidden" } }, { status: 403 }));
  vi.stubGlobal("fetch", fetchMock);

  await expect(listModelEvaluationRuns("school/a", { limit: 0, cursor: "" })).resolves.toEqual(empty);
  await expect(invalidateModelEvaluationRun("school/a", "run/1 %", "凭证失效")).rejects.toMatchObject({
    status: 403, code: "tenant_scope_forbidden",
  });
  expect(fetchMock.mock.calls.map(([url]) => url)).toEqual([
    "/api/v1/model-evaluation-runs?tenant_id=school%2Fa",
    "/api/v1/model-evaluation-runs/run%2F1%20%25/invalidate?tenant_id=school%2Fa",
  ]);
});

it("策略保存按目标学校提交受管模型和原始版本，冲突后不重试", async () => {
  const policy = { id: "policy", tenant_id: "school/a", allowed_model_config_ids: [], version: 4 };
  const input: UpdatePolicyInput = {
    display_name: "学校策略", mode: "cloud_suggestion", external_enabled: true, text_export_enabled: true,
    image_export_enabled: false, allowed_model_config_ids: ["model-1"], max_cost_micros_per_question: 0,
    max_cost_micros_per_exam: 12345, fallback_mode: "manual_only", expected_version: policy.version, reason: "核对学校模型",
  };
  const fetchMock = vi.fn<typeof fetch>()
    .mockResolvedValueOnce(Response.json({ policy }))
    .mockResolvedValueOnce(Response.json({ error: { code: "model_governance_conflict" } }, { status: 409 }));
  vi.stubGlobal("fetch", fetchMock);

  await expect(getModelPolicy(policy.tenant_id)).resolves.toEqual({ policy });
  await expect(updateModelPolicy(policy.tenant_id, input)).rejects.toMatchObject({ status: 409, code: "model_governance_conflict" });
  expect(fetchMock).toHaveBeenCalledTimes(2);
  fetchMock.mock.calls.forEach(([url, init], index) => {
    expect(url).toBe("/api/v1/model-policy?tenant_id=school%2Fa");
    expectGovernanceTransport(init, index === 0 ? "GET" : "PUT");
    expect(init?.body).toBe(index === 0 ? undefined : JSON.stringify(input));
  });
});

it("当前提示词从部署清单只读获取，评分服务不可用时向上报告", async () => {
  const prompt = { prompt_version: "test", activation_mode: "deployment_manifest", mutable_at_runtime: false };
  const fetchMock = vi.fn<typeof fetch>()
    .mockResolvedValueOnce(Response.json({ prompt }))
    .mockResolvedValueOnce(Response.json({ error: { code: "runtime_prompt_unavailable" } }, { status: 503 }));
  vi.stubGlobal("fetch", fetchMock);

  await expect(getCurrentRuntimePrompt()).resolves.toEqual({ prompt });
  await expect(getCurrentRuntimePrompt()).rejects.toMatchObject({ status: 503, code: "runtime_prompt_unavailable" });
  expect(fetchMock).toHaveBeenCalledTimes(2);
  for (const [url, init] of fetchMock.mock.calls) {
    expect(url).toBe("/api/v1/model-prompts/current");
    expectGovernanceTransport(init, "GET");
    expect(init?.body).toBeUndefined();
  }
});

it("审批创建从正文选择学校，撤销按查询学校和审批修订号处理并发冲突", async () => {
  const input = {
    tenant_id: "school/a", evaluation_run_id: "run", model_config_id: "managed", manual_review_rate: 0,
    decision_reference: "decision-1", expires_at: "2027-03-01T00:00:00Z", reason: "审批通过",
  };
  const approval = { id: "approval/1", tenant_id: input.tenant_id, revision: 2 };
  const fetchMock = vi.fn<typeof fetch>()
    .mockResolvedValueOnce(Response.json({ model_approvals: [] }))
    .mockResolvedValueOnce(Response.json({ model_approval: approval }, { status: 201 }))
    .mockResolvedValueOnce(Response.json({ error: { code: "resource_version_conflict" } }, { status: 409 }));
  vi.stubGlobal("fetch", fetchMock);

  await expect(listModelApprovals(input.tenant_id)).resolves.toEqual({ model_approvals: [] });
  await expect(createModelApproval(input)).resolves.toEqual({ model_approval: approval });
  await expect(revokeModelApproval(input.tenant_id, approval.id, "撤销原审批", approval.revision))
    .rejects.toMatchObject({ status: 409, code: "resource_version_conflict" });
  expect(fetchMock.mock.calls.map(([url, init], index) => {
    expectGovernanceTransport(init, index === 0 ? "GET" : "POST");
    return [url, init?.body && JSON.parse(String(init.body))];
  })).toEqual([
    ["/api/v1/model-approvals?tenant_id=school%2Fa", undefined],
    ["/api/v1/model-approvals", input],
    ["/api/v1/model-approvals/approval%2F1/revoke?tenant_id=school%2Fa", { reason: "撤销原审批", expected_revision: 2 }],
  ]);
});
