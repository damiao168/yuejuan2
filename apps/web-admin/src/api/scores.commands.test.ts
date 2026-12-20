import { afterEach, expect, it, vi } from "vitest";
import { setBusinessCommandScope } from "./businessCommand";
import { confirmExamGrades, publishExamGrades } from "./scores";

afterEach(() => {
  setBusinessCommandScope("", "");
  vi.unstubAllGlobals();
});

it.each([
  { action: confirmExamGrades, suffix: "confirm-grades", receipt: { grades: [] } },
  { action: publishExamGrades, suffix: "publish", receipt: { status: "published", submission_grades: null } },
])("保留成绩命令 $suffix 的幂等标识、考试路径与响应", async ({ action, suffix, receipt }) => {
  const values = new Map<string, string>();
  vi.stubGlobal("localStorage", {
    getItem: (key: string) => values.get(key) ?? null,
    setItem: (key: string, value: string) => values.set(key, value),
    removeItem: (key: string) => values.delete(key),
  });
  setBusinessCommandScope("tenant", "actor");

  const fetchMock = vi.fn<typeof fetch>().mockImplementation(async (_path, request) => {
    // 实际传输中的键须匹配刚持久化的业务命令，不能由 SDK 另发一个键。
    const pending = JSON.parse(Array.from(values.values())[0] ?? "{}");
    const headers = new Headers(request?.headers);
    expect(pending.id).toEqual(expect.any(String));
    expect(headers.get("Idempotency-Key")).toBe(pending.id);
    expect(headers.get("Content-Type")).toBe("application/json");
    return Response.json(receipt);
  });
  vi.stubGlobal("fetch", fetchMock);

  await expect(action("exam /1", "复核通过")).resolves.toEqual(receipt);
  expect(fetchMock).toHaveBeenCalledExactlyOnceWith(
    `/api/v1/exams/exam%20%2F1/${suffix}`,
    expect.objectContaining({ method: "POST", body: JSON.stringify({ reason: "复核通过" }), credentials: "include" }),
  );
  expect(values.size).toBe(0);
});
