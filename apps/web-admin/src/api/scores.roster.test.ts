import { afterEach, expect, it, vi } from "vitest";
import { listExamRoster, type RosterReport } from "./scores";

afterEach(() => vi.unstubAllGlobals());

it("读取本场考试的成绩名册，保留汇总、缺页状态及网关权限错误", async () => {
  const roster: RosterReport = {
    entries: [{ key: "student-1", status: "missing_pages", resolution_code: "missing_pages", expected_page_count: 3, actual_page_count: 2 }],
    summary: { expected: 1, received: 1, graded: 0, absent: 0, unresolved: 1, missing_pages: 1, unidentified: 0 },
  };
  const fetchMock = vi.fn<typeof fetch>()
    .mockResolvedValueOnce(Response.json({ roster }))
    .mockResolvedValueOnce(Response.json({ error: { code: "forbidden" } }, { status: 403 }));
  vi.stubGlobal("fetch", fetchMock);

  await expect(listExamRoster("exam /1")).resolves.toEqual({ roster });
  await expect(listExamRoster("exam /1")).rejects.toMatchObject({ name: "ApiClientError", status: 403, code: "forbidden" });
  expect(fetchMock.mock.calls.map(([path, init]) => [path, init?.method, init?.credentials])).toEqual([
    ["/api/v1/exams/exam%20%2F1/roster", "GET", "include"],
    ["/api/v1/exams/exam%20%2F1/roster", "GET", "include"],
  ]);
  expect(fetchMock.mock.calls[0][1]?.cache).toBeUndefined();
  expect(fetchMock.mock.calls[0][1]?.redirect).toBeUndefined();
});
