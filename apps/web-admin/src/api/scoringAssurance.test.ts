import { afterEach, expect, it, vi } from "vitest";
import { createScoringAssuranceApi, getAIEligibilityDecision, listAIEligibilityDecisions } from "./scoringAssurance";

afterEach(() => vi.unstubAllGlobals());

it("治理筛选不能覆盖工作区学校，写入仍沿用会话和幂等头", async () => {
  const fetch = vi.fn<(path: string, init: RequestInit) => Promise<Response>>()
    .mockImplementation(async () => Response.json({}));
  vi.stubGlobal("fetch", fetch);
  const signal = new AbortController().signal;
  // 筛选对象可能来自已有查询。额外键不能让服务端先读到另一个学校，也不能给默认工作区指定学校。
  const filter = { severity: "warning", limit: 8, tenant_id: "旧学校" } as const;
  const api = createScoringAssuranceApi("学校/A");
  await api.listAIHumanDisagreements(filter, signal);
  await createScoringAssuranceApi("").listAIHumanDisagreements(filter);
  await api.invalidateModelCalibration("id/1", "复核记录");

  const [[listPath, listInit], [ownPath], [writePath, writeInit]] = fetch.mock.calls;
  const list = new URL(listPath, "https://example.test");
  expect([...list.searchParams.entries()]).toEqual([["limit", "8"], ["severity", "warning"], ["tenant_id", "学校/A"]]);
  expect(listInit.signal).toBe(signal);
  expect(new URL(ownPath, "https://example.test").searchParams.has("tenant_id")).toBe(false);
  expect(writePath).toBe(`/api/v1/model-calibrations/id%2F1/invalidate?tenant_id=${encodeURIComponent("学校/A")}`);
  expect(writeInit).toMatchObject({ method: "POST", credentials: "include", body: JSON.stringify({ reason: "复核记录" }) });
  const headers = new Headers(writeInit.headers);
  expect(headers.get("X-EduGrade-CSRF")).toBe("1");
  expect(headers.get("Idempotency-Key")).toBeTruthy();
});

it("并行工作区和无代管请求分别保持自己的学校范围", async () => {
  const pending: Array<() => void> = [];
  const fetchMock = vi.fn((_path: string, _init: RequestInit) => new Promise<Response>((resolve) => {
    pending.push(() => resolve(new Response("{}")));
  }));
  vi.stubGlobal("fetch", fetchMock);
  const first = createScoringAssuranceApi("学校/A");
  const firstList = first.listGradingEvaluations();
  const second = createScoringAssuranceApi("学校&B");
  const secondList = second.listModelCalibrations();
  // 第二个工作区已建立，先前工作区的后续写请求仍携带原来的学校。
  const firstWrite = first.completeGradingEvaluation("run-1");
  const defaultList = createScoringAssuranceApi("").listGradingEvaluations();
  const decision = getAIEligibilityDecision("item-1");

  expect(fetchMock.mock.calls.map(([path, init]) => {
    const url = new URL(path, "https://example.test");
    return [url.searchParams.getAll("tenant_id"), url.searchParams.get("limit"), init.method];
  })).toEqual([
    [["学校/A"], "100", "GET"],
    [["学校&B"], "100", "GET"],
    [["学校/A"], null, "POST"],
    [[], "100", "GET"],
    [[], null, "GET"]
  ]);

  for (const resolve of pending.reverse()) resolve();
  await Promise.all([firstList, secondList, firstWrite, defaultList, decision]);
});

it("按当前学校和游标读取准入决定，不自动放宽代管范围", async () => {
  const listPage = { decisions: [], next_cursor: "page/2", has_more: true };
  const fetch = vi.fn<(path: string, init: RequestInit) => Promise<Response>>()
    .mockResolvedValueOnce(Response.json(listPage))
    .mockResolvedValueOnce(Response.json({ error: { code: "forbidden" } }, { status: 403 }))
    .mockResolvedValueOnce(Response.json({ decision: { id: "decision-1" } }));
  vi.stubGlobal("fetch", fetch);
  const signal = new AbortController().signal;

  await expect(listAIEligibilityDecisions("学校/A", { q: "高中 +", cursor: "page/2" }, signal)).resolves.toEqual(listPage);
  await expect(getAIEligibilityDecision("run/item 1", "学校&B", signal)).rejects.toMatchObject({ status: 403, code: "forbidden" });
  await expect(getAIEligibilityDecision("run/item 1")).resolves.toEqual({ decision: { id: "decision-1" } });

  const [list, denied, own] = fetch.mock.calls.map(([path]) => new URL(path, "https://example.test"));
  expect(list.pathname).toBe("/api/v1/ai-eligibility/decisions");
  expect(Object.fromEntries(list.searchParams)).toEqual({ tenant_id: "学校/A", q: "高中 +", cursor: "page/2", limit: "30" });
  expect(denied.pathname).toBe("/api/v1/ai-eligibility/decisions/run%2Fitem%201");
  expect(denied.searchParams.getAll("tenant_id")).toEqual(["学校&B"]);
  expect(own.searchParams.has("tenant_id")).toBe(false);
  expect(fetch.mock.calls.slice(0, 2).map(([, init]) => init.signal)).toEqual([signal, signal]);
  expect(fetch).toHaveBeenCalledTimes(3);
});
