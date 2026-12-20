import { afterEach, expect, it, vi } from "vitest";
import { ApiClientError } from "./client";
import {
  autoCreateManagedModelAPIConfig,
  createManagedModelAPIConfig,
  deleteManagedModelAPIConfig,
  getModelApplications,
  listAvailableManagedModels,
  listManagedModelAPIConfigs,
  listPanelModelRoleBindings,
  managedModelDiscoveryErrorMessage,
  probeGradingModelSelection,
  probeManagedModelAPIConfig,
  resolveManagedModelAPIProvider,
  rotateManagedModelAPIConfigCredential,
  saveAnswerSheetModelSelection,
  saveDocumentModelSelection,
  saveGradingModelSelection,
  savePanelModelRoleBinding,
  updateManagedModelAPIConfig,
  validateManagedModelAPIConfig,
} from "./modelApiConfig";

afterEach(() => vi.unstubAllGlobals());

const configsPath = "/api/v1/platform/model-api-configs";

it("按学校读取空配置列表，探测与删除使用同一租户和编码后的配置 ID，204 无需解析正文", async () => {
  const probe = { result: { ok: false, probe_mode: "quick", error_code: "provider_timeout" }, config: { id: "model/1" } };
  const fetchMock = vi.fn<typeof fetch>()
    .mockResolvedValueOnce(Response.json({ configs: [] }))
    .mockResolvedValueOnce(Response.json(probe))
    .mockResolvedValueOnce(new Response(null, { status: 204 }))
    .mockResolvedValueOnce(Response.json({ error: { code: "managed_model_in_use" } }, { status: 409 }));
  vi.stubGlobal("fetch", fetchMock);

  const tenant = "school /1&2";
  await expect(listManagedModelAPIConfigs(tenant)).resolves.toEqual({ configs: [] });
  await expect(probeManagedModelAPIConfig("model/1", tenant)).resolves.toEqual(probe);
  await expect(deleteManagedModelAPIConfig("model/1", tenant)).resolves.toBeUndefined();
  await expect(deleteManagedModelAPIConfig("model/2", tenant)).rejects.toMatchObject({ status: 409, code: "managed_model_in_use" });
  expect(fetchMock.mock.calls.map(([path, init]) => {
    const url = new URL(String(path), "https://school.example");
    const headers = new Headers(init?.headers);
    expect(init?.credentials).toBe("include");
    expect(init?.body).toBeUndefined();
    expect(headers.get("X-EduGrade-CSRF")).toBe(init?.method === "GET" ? null : "1");
    expect(headers.has("Idempotency-Key")).toBe(init?.method !== "GET");
    return [init?.method, url.pathname, Object.fromEntries(url.searchParams)];
  })).toEqual([
    ["GET", configsPath, { tenant_id: tenant }],
    ["POST", `${configsPath}/model%2F1/probe`, { tenant_id: tenant, mode: "quick" }],
    ["DELETE", `${configsPath}/model%2F1`, { tenant_id: tenant }],
    ["DELETE", `${configsPath}/model%2F2`, { tenant_id: tenant }],
  ]);
});

it("供应商识别只发送模型或供应商相关字段，保留无法识别时的候选列表", async () => {
  const input = { provider: "custom", base_url: "https://model.example/v1", tenant_id: "school", api_key: "synthetic-form-value" };
  const provider = { key: "custom", display_name: "自定义" };
  const resolved = { provider, model_name: "", registry_version: "v1" };
  const fetchMock = vi.fn<typeof fetch>()
    .mockResolvedValueOnce(Response.json(resolved))
    .mockResolvedValueOnce(Response.json({ error: { code: "provider_unknown" }, providers: [provider] }, { status: 422 }));
  vi.stubGlobal("fetch", fetchMock);

  await expect(resolveManagedModelAPIProvider(input)).resolves.toEqual(resolved);
  await expect(resolveManagedModelAPIProvider({ model_name: "unknown" })).rejects.toMatchObject({
    status: 422, code: "provider_unknown", payload: { providers: [provider] },
  });
  expect(fetchMock.mock.calls.map(([path, init]) => [path, init?.method, JSON.parse(String(init?.body))])).toEqual([
    [`${configsPath}/resolve`, "POST", { provider: "custom", base_url: input.base_url }],
    [`${configsPath}/resolve`, "POST", { model_name: "unknown" }],
  ]);
});

it("手动创建只在正文提交新密钥，验证和自动创建可复用同校凭据，保留两类检测失败", async () => {
  const manual = {
    tenant_id: "school", provider_key: "custom", display_name: "测试配置", adapter_type: "openai_compatible" as const,
    base_url: "https://model.example/v1", model_name: "model", model_version: "v1", api_key: "synthetic-new-model-key",
  };
  const saved = {
    tenant_id: manual.tenant_id, provider: manual.provider_key, base_url: manual.base_url, model_name: manual.model_name,
    credential_source_id: "source", context_policy: { context_window_tokens: 8192 },
  };
  const created = { config: { credential_configured: true }, validation: { ok: true } };
  const validation = { ok: false, error_code: "credential_invalid" };
  const fetchMock = vi.fn<typeof fetch>()
    .mockResolvedValueOnce(Response.json(created, { status: 201 }))
    .mockResolvedValueOnce(Response.json({ provider: { key: "custom" }, validation }))
    .mockResolvedValueOnce(Response.json({ error: { code: "credential_invalid" }, validation }, { status: 422 }))
    .mockResolvedValueOnce(Response.json(created, { status: 201 }));
  vi.stubGlobal("fetch", fetchMock);

  await expect(createManagedModelAPIConfig(manual)).resolves.toEqual(created);
  await expect(validateManagedModelAPIConfig(saved)).resolves.toMatchObject({ validation });
  await expect(autoCreateManagedModelAPIConfig(saved)).rejects.toMatchObject({ status: 422, payload: { validation } });
  await expect(autoCreateManagedModelAPIConfig(saved)).resolves.toEqual(created);
  expect(fetchMock.mock.calls.map(([path, init]) => {
    const headers = new Headers(init?.headers);
    expect(init).toMatchObject({ method: "POST", credentials: "include" });
    expect(headers.get("Content-Type")).toBe("application/json");
    expect(headers.get("X-EduGrade-CSRF")).toBe("1");
    expect(headers.get("Idempotency-Key")).toBeTruthy();
    expect(JSON.stringify([...headers])).not.toContain(manual.api_key);
    return [path, JSON.parse(String(init?.body))];
  })).toEqual([
    [configsPath, manual],
    [`${configsPath}/validate`, saved],
    [`${configsPath}/auto`, saved],
    [`${configsPath}/auto`, saved],
  ]);
});

it("按指定学校读取模型用途并保留旧版本回执与作用域错误", async () => {
  const applications = { document_selection: { mode: "follow_chat", revision: "document-r1" }, grading_model_ids: ["model-1"] };
  const fetchMock = vi.fn<typeof fetch>()
    .mockResolvedValueOnce(Response.json(applications))
    .mockResolvedValueOnce(Response.json({ error: { code: "tenant_scope_forbidden" } }, { status: 403 }));
  vi.stubGlobal("fetch", fetchMock);

  await expect(getModelApplications("school /1")).resolves.toEqual(applications);
  await expect(getModelApplications("school-2")).rejects.toMatchObject({ name: "ApiClientError", status: 403, code: "tenant_scope_forbidden" });

  expect(fetchMock.mock.calls.map(([path, init]) => {
    const url = new URL(String(path), "https://school.example");
    return [url.pathname, Object.fromEntries(url.searchParams), init?.method, init?.credentials];
  })).toEqual([
    ["/api/v1/platform/model-applications", { tenant_id: "school /1" }, "GET", "include"],
    ["/api/v1/platform/model-applications", { tenant_id: "school-2" }, "GET", "include"],
  ]);
});

it("模型普通编辑请求保留打开表单时的精确版本", async () => {
  const fetch = vi.fn().mockResolvedValue(new Response(JSON.stringify({ config: {} })));
  vi.stubGlobal("fetch", fetch);
  await updateManagedModelAPIConfig("config", "school", { display_name: "模型", adapter_type: "openai_compatible", base_url: "https://model.example/v1", model_name: "model", model_version: "v1", region: "test", api_key: "", status: "active", is_default: false, expected_updated_at: "2026-10-30T01:02:03.123456Z" });
  expect(JSON.parse(fetch.mock.calls[0][1].body).expected_updated_at).toBe("2026-10-30T01:02:03.123456Z");
});

it("模型密钥轮换仅向指定学校提交新密钥和原版本", async () => {
  const fetch = vi.fn<typeof globalThis.fetch>().mockResolvedValue(
    Response.json({ config: { id: "config/1", credential_configured: true } })
  );
  vi.stubGlobal("fetch", fetch);

  const version = "2026-10-30T01:02:03.123456Z";
  await expect(rotateManagedModelAPIConfigCredential("config/1", "school/2", "synthetic-new-secret", version))
    .resolves.toMatchObject({ config: { id: "config/1", credential_configured: true } });
  expect(fetch.mock.calls[0]?.[0]).toBe("/api/v1/platform/model-api-configs/config%2F1?tenant_id=school%2F2");
  const request = fetch.mock.calls[0]?.[1];
  expect(request).toMatchObject({ method: "PATCH", credentials: "include" });
  expect(request?.body).toBe(JSON.stringify({
    credential_only: true, api_key: "synthetic-new-secret", expected_updated_at: version
  }));
});

it.each(["quick", "text", "structured", "capability"] as const)("探测 %s 保留学校和模式，结构化兼容旧模式调用", async (mode) => {
  const fetch = vi.fn().mockResolvedValue(new Response(JSON.stringify({ result: {}, config: {} })));
  vi.stubGlobal("fetch", fetch);
  await probeManagedModelAPIConfig("model-a", "school-1", mode, mode === "structured");
  const requestURL = new URL(fetch.mock.calls[0][0], "http://local");
  expect(requestURL.pathname).toBe("/api/v1/platform/model-api-configs/model-a/probe");
  expect(requestURL.searchParams.get("tenant_id")).toBe("school-1");
  expect(requestURL.searchParams.get("mode")).toBe(mode);
  expect(requestURL.searchParams.has("force")).toBe(mode === "structured");
  expect(fetch.mock.calls[0][1].method).toBe("POST");
});

it.each(["model", "unconfigured"] as const)("答题卡用途 %s 单独携带学校与修订，不更改聊天默认", async mode => {
  const fetch = vi.fn().mockResolvedValue(new Response(JSON.stringify({ selection: {} })));
  vi.stubGlobal("fetch", fetch);
  await saveAnswerSheetModelSelection("school-1", { expected_revision: "vision-selection-2", mode,
    model_config_id: mode === "model" ? "vision-config" : undefined });
  expect(new URL(fetch.mock.calls[0][0], "http://local").pathname).toBe("/api/v1/platform/answer-sheet-model-selection");
  expect(fetch.mock.calls[0][1].method).toBe("PUT");
  const body = JSON.parse(fetch.mock.calls[0][1].body);
  expect(body).toEqual({ tenant_id: "school-1", expected_revision: "vision-selection-2", mode,
    ...(mode === "model" ? { model_config_id: "vision-config" } : {}) });
  expect(body).not.toHaveProperty("is_default");
});

it.each([
  {
    purpose: "document", mode: "follow_chat", expectedRevision: "absent",
    send: () => saveDocumentModelSelection("school-1", { mode: "follow_chat", expected_revision: "absent" })
  },
  {
    purpose: "grading", mode: "model", expectedRevision: "grading-selection-2", modelConfigId: "grading-model",
    send: () => saveGradingModelSelection("school-1", { mode: "model", expected_revision: "grading-selection-2", model_config_id: "grading-model" })
  }
])("保存 $purpose 用途时保留学校、修订和可选模型，读取保存回执", async ({ purpose, mode, expectedRevision, modelConfigId, send }) => {
  const model = modelConfigId === undefined ? {} : { model_config_id: modelConfigId };
  const selection = { revision: "saved-revision", mode, ...model, updated_at: "2026-12-05T08:00:00Z" };
  const fetchMock = vi.fn<typeof fetch>().mockResolvedValue(Response.json({ selection }));
  vi.stubGlobal("fetch", fetchMock);

  await expect(send()).resolves.toEqual({ selection });

  expect(fetchMock).toHaveBeenCalledExactlyOnceWith(`/api/v1/platform/${purpose}-model-selection`, expect.objectContaining({
    method: "PUT", credentials: "include"
  }));
  const init = fetchMock.mock.calls[0]?.[1];
  expect(JSON.parse(String(init?.body))).toEqual({ tenant_id: "school-1", mode, expected_revision: expectedRevision, ...model });
  const headers = new Headers(init?.headers);
  expect(headers.get("X-EduGrade-CSRF")).toBe("1");
  expect(headers.get("Idempotency-Key")).toMatch(/^[0-9a-f-]{36}$/);
});

it("保留旧修订保存冲突供页面刷新核对", async () => {
  vi.stubGlobal("fetch", vi.fn<typeof fetch>().mockResolvedValue(Response.json({
    error: { code: "grading_model_selection_changed" }
  }, { status: 409 })));

  await expect(saveGradingModelSelection("school-1", { mode: "unconfigured", expected_revision: "stale-revision" }))
    .rejects.toMatchObject({ name: "ApiClientError", status: 409, code: "grading_model_selection_changed" });
});

it("每次图片检测只发送学校和独立检测标识，保留能力回执和网关错误", async () => {
  const response = { capability: { visual_supported: true, model_version: "v1", model_binding: "binding", config_revision: "revision" } };
  const fetchMock = vi.fn<typeof fetch>()
    .mockResolvedValueOnce(Response.json(response))
    .mockResolvedValueOnce(Response.json({ error: { code: "visual_model_probe_failed" } }, { status: 502 }));
  vi.stubGlobal("fetch", fetchMock);

  await expect(probeGradingModelSelection("school-1")).resolves.toEqual(response);
  await expect(probeGradingModelSelection("school-1"))
    .rejects.toMatchObject({ name: "ApiClientError", status: 502, code: "visual_model_probe_failed" });

  expect(fetchMock).toHaveBeenCalledTimes(2);
  const requestIds = fetchMock.mock.calls.map(([path, init]) => {
    expect(path).toBe("/api/v1/platform/grading-model-selection/probe");
    expect(init).toMatchObject({ method: "POST", credentials: "include" });
    const body = JSON.parse(String(init?.body));
    expect(body).toEqual({ tenant_id: "school-1", request_id: expect.stringMatching(/^vision-probe-[0-9a-f-]{36}$/) });
    return body.request_id;
  });
  expect(new Set(requestIds).size).toBe(2);
});

it("keeps panel-role API calls scoped to a school and separate from the chat default", async () => {
  const fetch = vi.fn()
    .mockResolvedValueOnce(new Response(JSON.stringify({ bindings: [] })))
    .mockResolvedValueOnce(new Response(JSON.stringify({ binding: { id: "binding-1" } })));
  vi.stubGlobal("fetch", fetch);

  const signal = new AbortController().signal;
  await listPanelModelRoleBindings("school-1", "senior", "mathematics", "structured_steps", signal);
  const listURL = new URL(fetch.mock.calls[0][0], "http://local");
  expect(listURL.pathname).toBe("/api/v1/platform/panel-model-bindings");
  expect(Object.fromEntries(listURL.searchParams)).toEqual({
    tenant_id: "school-1", education_stage: "senior", subject_code: "mathematics", archetype_code: "structured_steps"
  });
  expect(fetch.mock.calls[0][1].signal).toBe(signal);

  const result = await savePanelModelRoleBinding({
    tenant_id: "school-1", education_stage: "senior", subject_code: "mathematics", archetype_code: "structured_steps",
    agent_role: "arbiter", managed_model_api_config_id: "model-c", prompt_version: "arbiter-v1", strength_rank: 2,
    status: "active", expected_revision: "absent"
  });
  expect(result.binding.id).toBe("binding-1");
  expect(new URL(fetch.mock.calls[1][0], "http://local").pathname).toBe("/api/v1/platform/panel-model-bindings");
  expect(fetch.mock.calls[1][1].method).toBe("PUT");
  expect(fetch.mock.calls[1][1].credentials).toBe("include");
  const headers = new Headers(fetch.mock.calls[1][1].headers);
  expect(headers.get("Content-Type")).toBe("application/json");
  expect(headers.get("Idempotency-Key")).toBeTruthy();
  expect(JSON.parse(fetch.mock.calls[1][1].body)).toEqual({
    tenant_id: "school-1", education_stage: "senior", subject_code: "mathematics", archetype_code: "structured_steps",
    agent_role: "arbiter", managed_model_api_config_id: "model-c", prompt_version: "arbiter-v1", strength_rank: 2,
    status: "active", expected_revision: "absent"
  });
  expect(JSON.parse(fetch.mock.calls[1][1].body)).not.toHaveProperty("is_default");
});

it("uses the saved credential reference for same-key discovery and explains an old API", async () => {
  const fetch = vi.fn().mockResolvedValueOnce(new Response(JSON.stringify({ provider: { key: "deepseek" }, models: ["model-a"] })));
  vi.stubGlobal("fetch", fetch);

  await listAvailableManagedModels({ tenant_id: "school-1", provider: "deepseek", credential_source_id: "existing-model" });
  const body = JSON.parse(fetch.mock.calls[0][1].body);
  expect(body).toEqual({ tenant_id: "school-1", provider: "deepseek", credential_source_id: "existing-model" });
  expect(body).not.toHaveProperty("api_key");
  expect(managedModelDiscoveryErrorMessage(new ApiClientError(400, "invalid_request", "invalid json body"), true))
    .toContain("API 服务未识别同 Key 模型请求");
  expect(managedModelDiscoveryErrorMessage(new ApiClientError(400, "invalid_request", "invalid json body"), false))
    .toBe("请检查必填项和填写格式。");
});

it.each([null, []])("空模型列表 %j 统一返回数组，保留手工输入入口", async (models) => {
  vi.stubGlobal("fetch", vi.fn().mockResolvedValue(new Response(JSON.stringify({ provider: { key: "deepseek" }, models, latency_ms: 12 }))));

  const response = await listAvailableManagedModels({ tenant_id: "school-1", provider: "deepseek", credential_source_id: "existing-model" });

  expect(response.models).toEqual([]);
  expect(response.latency_ms).toBe(12);
});

it.each([{ id: "model-a" }, ["model-a", { id: "model-b" }], undefined])("异常模型列表 %j 在进入表单前拒绝", async (models) => {
  vi.stubGlobal("fetch", vi.fn().mockResolvedValue(new Response(JSON.stringify({ provider: { key: "deepseek" }, models }))));

  await expect(listAvailableManagedModels({ tenant_id: "school-1", provider: "deepseek", credential_source_id: "existing-model" }))
    .rejects.toMatchObject({ code: "provider_invalid_response" });
});
