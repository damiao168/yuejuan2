import { afterEach, expect, it, vi } from "vitest";
import { listAuditLogs } from "./audit";
import { getDashboardSummary } from "./dashboard";
import { getPlatformSchool, getPlatformSchoolActivity, getPlatformSchoolModelHealth, getPlatformSchoolUsage, listPlatformSchoolMembers, listPlatformSchools } from "./platformSchools";
import { getSchoolAssistantCapabilities } from "./schoolAssistant";

afterEach(() => vi.unstubAllGlobals());

it("保留平台学校和审计列表的筛选、游标与中止请求", async () => {
  const schools = { schools: [], summary: { total: 0, active: 0, disabled: 0 }, next_cursor: "school-page", has_more: true };
  const audit = { audit_logs: [], next_cursor: "audit-page", has_more: true };
  const fetch = vi.fn<(path: string, init: RequestInit) => Promise<Response>>()
    .mockResolvedValueOnce(Response.json(schools))
    .mockResolvedValueOnce(Response.json(audit));
  vi.stubGlobal("fetch", fetch);
  const signal = new AbortController().signal;
  await expect(listPlatformSchools({ q: "高一 A+", limit: 0, cursor: "next/1", model_health: "warning" }, signal)).resolves.toEqual(schools);
  await expect(listAuditLogs({ exam_id: "exam/1", target_type: "exam", cursor: "next/2", limit: 40, q: "" }, signal)).resolves.toEqual(audit);

  const [schoolURL, auditURL] = fetch.mock.calls.map(([path]) => new URL(path, "https://example.test"));
  expect(schoolURL.pathname).toBe("/api/v1/platform/schools");
  expect(Object.fromEntries(schoolURL.searchParams)).toEqual({ q: "高一 A+", cursor: "next/1", model_health: "warning" });
  expect(auditURL.pathname).toBe("/api/v1/audit-logs");
  expect(Object.fromEntries(auditURL.searchParams)).toEqual({ exam_id: "exam/1", target_type: "exam", cursor: "next/2", limit: "40" });
  expect(fetch.mock.calls.map(([, init]) => [init.method, init.credentials, init.signal])).toEqual([["GET", "include", signal], ["GET", "include", signal]]);
});

it("学校详情按同一租户编码，主页保留空值和缺失字段", async () => {
  const dashboard = { grading_progress: null, recent_activities: [] };
  const fetch = vi.fn<(path: string, init: RequestInit) => Promise<Response>>()
    .mockResolvedValueOnce(Response.json({ school: { tenant_id: "school/1 +", school_id: "other" } }))
    .mockResolvedValueOnce(Response.json({ default_model: { status: "unconfigured" }, roles: [] }))
    .mockResolvedValueOnce(Response.json({ activities: [] }))
    .mockResolvedValueOnce(Response.json({ trend: [] }))
    .mockResolvedValueOnce(Response.json(dashboard));
  vi.stubGlobal("fetch", fetch);
  const signal = new AbortController().signal;
  await expect(getPlatformSchool("school/1 +", signal)).resolves.toHaveProperty("school.tenant_id", "school/1 +");
  await getPlatformSchoolModelHealth("school/1 +", signal);
  await getPlatformSchoolActivity("school/1 +", signal);
  await getPlatformSchoolUsage("school/1 +", { start_date: "2026-12-01", end_date: "2026-12-05" }, signal);
  await expect(getDashboardSummary(signal)).resolves.toEqual(dashboard);

  const urls = fetch.mock.calls.map(([path]) => new URL(path, "https://example.test"));
  const school = "/api/v1/platform/schools/school%2F1%20%2B";
  expect(urls.map((url) => url.pathname)).toEqual([school, `${school}/model-health`, `${school}/activity`, `${school}/usage`, "/api/v1/dashboard/summary"]);
  expect(Object.fromEntries(urls[3].searchParams)).toEqual({ start_date: "2026-12-01", end_date: "2026-12-05" });
  expect(fetch.mock.calls.every(([, init]) => init.signal === signal)).toBe(true);
});

it("平台成员筛选与旧状态响应通过同一个租户请求", async () => {
  const result = { members: [{ id: "member", roles: ["teacher"], status: "legacy_state" }], summary: { total: 3, unknown: 1 } };
  const fetch = vi.fn<(path: string, init: RequestInit) => Promise<Response>>().mockResolvedValue(Response.json(result));
  vi.stubGlobal("fetch", fetch);
  const signal = new AbortController().signal;

  await expect(listPlatformSchoolMembers("tenant/1", { q: "李 老师", role: "teacher", status: "active" }, signal)).resolves.toEqual(result);

  const [path, init] = fetch.mock.calls[0];
  const url = new URL(path, "https://example.test");
  expect(url.pathname).toBe("/api/v1/platform/schools/tenant%2F1/members");
  expect(Object.fromEntries(url.searchParams)).toEqual({ q: "李 老师", role: "teacher", status: "active" });
  expect(init.signal).toBe(signal);
});

it("学校助手能力查询沿用会话和取消信号", async () => {
  const capabilities = { web_search: { available: false, message: "联网搜索尚未配置" } };
  const fetch = vi.fn<(path: string, init: RequestInit) => Promise<Response>>().mockResolvedValue(Response.json(capabilities));
  vi.stubGlobal("fetch", fetch);
  const signal = new AbortController().signal;

  await expect(getSchoolAssistantCapabilities(signal)).resolves.toEqual(capabilities);
  expect(fetch).toHaveBeenCalledWith("/api/v1/school-assistant/capabilities", expect.objectContaining({ method: "GET", credentials: "include", signal }));
});
