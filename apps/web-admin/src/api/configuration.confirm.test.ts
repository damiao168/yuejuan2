import { afterEach, describe, expect, it, vi } from "vitest";
import { confirmExamReadiness, getExamReadiness, lockAnswerSheetTemplate, startExamCollection } from "./configuration";

afterEach(() => vi.unstubAllGlobals());

it("答题卡锁定保留无正文兼容、版本字段和原冲突响应", async () => {
  const fetch = vi.fn<typeof globalThis.fetch>()
    .mockImplementationOnce(async () => Response.json({ template: { id: "sheet/1", status: "locked" } }))
    .mockImplementationOnce(async () => Response.json({ error: { code: "revision_conflict" } }, { status: 409 }));
  vi.stubGlobal("fetch", fetch);

  await expect(lockAnswerSheetTemplate("sheet/1")).resolves.toMatchObject({ template: { status: "locked" } });
  await expect(lockAnswerSheetTemplate("sheet/1", 2)).rejects.toMatchObject({ status: 409, code: "revision_conflict" });
  expect(fetch.mock.calls.map(([path]) => path)).toEqual([
    "/api/v1/answer-sheet-templates/sheet%2F1/lock", "/api/v1/answer-sheet-templates/sheet%2F1/lock"
  ]);
  expect(fetch.mock.calls[0]?.[1]).toMatchObject({ method: "POST", credentials: "include" });
  expect(fetch.mock.calls[0]?.[1]?.body).toBeUndefined();
  expect(fetch.mock.calls[1]?.[1]?.body).toBe(JSON.stringify({ expected_revision: 2 }));
});

describe("准备冻结正式契约", () => {
  it("读取准备度时保留对应考试的哈希、确认快照和空集合", async () => {
    const response = { readiness: {
      ready: true, confirmed: true, configuration_hash: "reviewed-hash", import_snapshot_available: true,
      snapshot_id: "snapshot", checks: [], advisories: [], scoring_preview: []
    } } satisfies Awaited<ReturnType<typeof getExamReadiness>>;
    const fetchMock = vi.fn<typeof fetch>().mockResolvedValueOnce(Response.json(response));
    vi.stubGlobal("fetch", fetchMock);

    await expect(getExamReadiness("exam/1")).resolves.toEqual(response);
    expect(fetchMock).toHaveBeenCalledExactlyOnceWith("/api/v1/exams/exam%2F1/readiness", expect.objectContaining({ method: "GET", credentials: "include" }));
  });

  it("开始采集保留无正文请求和失效回包中的准备度空值", async () => {
    const notReady = { ready: false, confirmed: false, configuration_hash: "", import_snapshot_available: false,
      checks: null, advisories: null, scoring_preview: null };
    const failure = { error: { code: "readiness_confirmation_required", message: "准备确认已失效" }, readiness: notReady };
    const success = {
      status: "collecting", readiness: { ...notReady, ready: true, confirmed: true, checks: [], advisories: [], scoring_preview: [] }
    } satisfies Awaited<ReturnType<typeof startExamCollection>>;
    const fetchMock = vi.fn<typeof fetch>()
      .mockResolvedValueOnce(Response.json(failure, { status: 409 }))
      .mockResolvedValueOnce(Response.json(success));
    vi.stubGlobal("fetch", fetchMock);

    await expect(startExamCollection("exam/1")).rejects.toMatchObject({ status: 409, code: failure.error.code, payload: failure });
    await expect(startExamCollection("exam/1")).resolves.toEqual(success);
    expect(fetchMock.mock.calls).toHaveLength(2);
    for (const [path, init] of fetchMock.mock.calls) {
      expect(path).toBe("/api/v1/exams/exam%2F1/start-collection");
      expect(init).toMatchObject({ method: "POST", credentials: "include" });
      expect(init?.body).toBeUndefined();
      const headers = new Headers(init?.headers);
      expect(headers.has("Content-Type")).toBe(false);
      expect(headers.get("Idempotency-Key")).toMatch(/^[0-9a-f-]{36}$/);
    }
  });

  it("提交管理员复核的 hash，防止预读后改动被无提示冻结", async () => {
    const fetch = vi.fn().mockResolvedValue(new Response(JSON.stringify({ readiness: { confirmed: true } })));
    vi.stubGlobal("fetch", fetch);
    await confirmExamReadiness("exam/1", "reviewed-hash");
    const [url, request] = fetch.mock.calls[0];
    expect(url).toContain("/exams/exam%2F1/readiness/confirm");
    expect(request.method).toBe("POST");
    expect(JSON.parse(request.body)).toEqual({ expected_configuration_hash: "reviewed-hash" });
  });
});
