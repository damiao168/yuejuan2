import { afterEach, expect, it, vi } from "vitest";
import { getChatModelAccess, saveChatModelAccess } from "./chatModelAccess";

const path = "/api/v1/platform/chat-model-access";
const school = "00000000-0000-4000-8000-000000000030";

afterEach(() => vi.unstubAllGlobals());

it("读取沿用学校查询参数、Cookie 和开放模型回执", async () => {
  const payload = { access: { revision: "revision-1", model_ids: ["model-a"] } };
  const fetchMock = vi.fn<typeof fetch>().mockResolvedValue(Response.json(payload));
  vi.stubGlobal("fetch", fetchMock);

  await expect(getChatModelAccess(school)).resolves.toEqual(payload);

  expect(fetchMock).toHaveBeenCalledExactlyOnceWith(`${path}?tenant_id=${school}`, expect.objectContaining({
    method: "GET", credentials: "include"
  }));
});

it("空学校交由网关拒绝", async () => {
  const fetchMock = vi.fn<typeof fetch>().mockResolvedValue(Response.json({
    error: { code: "school_tenant_required" }
  }, { status: 400 }));
  vi.stubGlobal("fetch", fetchMock);

  await expect(getChatModelAccess("")).rejects.toMatchObject({ status: 400, code: "school_tenant_required" });
  expect(fetchMock).toHaveBeenCalledExactlyOnceWith(path, expect.objectContaining({ method: "GET" }));
});

it.each([
  { expectedRevision: "absent", modelIDs: ["model-a"] },
  { expectedRevision: "revision-1", modelIDs: [] }
])("保存保留修订 $expectedRevision 和明确选择的模型列表", async ({ expectedRevision, modelIDs }) => {
  const payload = { access: { revision: "revision-2", model_ids: modelIDs } };
  const fetchMock = vi.fn<typeof fetch>().mockResolvedValue(Response.json(payload));
  vi.stubGlobal("fetch", fetchMock);

  await expect(saveChatModelAccess(school, { revision: expectedRevision, model_ids: ["old-model"] }, modelIDs))
    .resolves.toEqual(payload);

  expect(fetchMock).toHaveBeenCalledExactlyOnceWith(path, expect.objectContaining({ method: "PUT", credentials: "include" }));
  const init = fetchMock.mock.calls[0]?.[1];
  expect(JSON.parse(String(init?.body))).toEqual({ tenant_id: school, expected_revision: expectedRevision, model_ids: modelIDs });
  const headers = new Headers(init?.headers);
  expect(headers.get("X-EduGrade-CSRF")).toBe("1");
  expect(headers.get("Idempotency-Key")).toMatch(/^[0-9a-f-]{36}$/);
});

it("旧修订冲突保留原错误码供页面提示刷新", async () => {
  const fetchMock = vi.fn<typeof fetch>().mockResolvedValue(Response.json({
    error: { code: "chat_model_access_changed" }
  }, { status: 409 }));
  vi.stubGlobal("fetch", fetchMock);

  await expect(saveChatModelAccess(school, { revision: "old-revision", model_ids: [] }, ["model-a"]))
    .rejects.toMatchObject({ name: "ApiClientError", status: 409, code: "chat_model_access_changed" });
  expect(fetchMock).toHaveBeenCalledTimes(1);
});
