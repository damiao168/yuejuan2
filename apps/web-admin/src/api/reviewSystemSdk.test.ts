import { afterEach, expect, it, vi } from "vitest";
import { getReviewTask } from "./review";
import { getSystemStatus } from "./system";

afterEach(() => vi.unstubAllGlobals());

it("阅卷任务点查保留路径编码、冻结任务事实及权限错误", async () => {
  const task = { id: "task/甲", answer_segment_id: "opaque", revision: 3 };
  const fetchMock = vi.fn<typeof fetch>()
    .mockImplementationOnce(async () => Response.json({ task }))
    .mockImplementationOnce(async () => Response.json({ error: { code: "permission_denied" } }, { status: 403 }));
  vi.stubGlobal("fetch", fetchMock);

  await expect(getReviewTask(task.id)).resolves.toEqual({ task });
  await expect(getReviewTask(task.id)).rejects.toMatchObject({ status: 403, code: "permission_denied" });
  expect(fetchMock.mock.calls.map(([path]) => path)).toEqual([
    "/api/v1/review-tasks/task%2F%E7%94%B2", "/api/v1/review-tasks/task%2F%E7%94%B2",
  ]);
});

it("系统诊断保留 HTTP 200 中的降级状态和现有认证行为", async () => {
  const status = { status: "degraded", worker_services: [], observability: { metrics_endpoint: "" } };
  const fetchMock = vi.fn<typeof fetch>()
    .mockImplementationOnce(async () => Response.json(status))
    .mockImplementationOnce(async () => Response.json({ error: { code: "permission_denied" } }, { status: 403 }));
  vi.stubGlobal("fetch", fetchMock);

  await expect(getSystemStatus()).resolves.toEqual(status);
  await expect(getSystemStatus()).rejects.toMatchObject({ status: 403, code: "permission_denied" });
  expect(fetchMock).toHaveBeenNthCalledWith(
    1, "/api/v1/system/status", expect.objectContaining({ method: "GET", credentials: "include" }),
  );
});
