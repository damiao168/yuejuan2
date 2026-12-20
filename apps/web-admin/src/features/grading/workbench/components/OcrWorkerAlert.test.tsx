// @vitest-environment jsdom
import { act, type ReactNode } from "react";
import { createRoot, type Root } from "react-dom/client";
import { QueryClientProvider, type QueryClient } from "@tanstack/react-query";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { setBusinessCommandScope } from "../../../../api/businessCommand";
import { getOcrAvailability, type OcrAvailability } from "../../../../api/system";
import { createAppQueryClient } from "../../../../query/client";
import { OcrWorkerAlert } from "./OcrWorkerAlert";

vi.mock("../../../../api/system", () => ({ getOcrAvailability: vi.fn() }));
vi.mock("antd", () => ({
  Alert: ({ message, description, action }: { message: ReactNode; description: ReactNode; action: ReactNode }) => (
    <aside>{message}{description}{action}</aside>
  ),
  Button: ({ onClick, children }: { onClick: () => void; children: ReactNode }) => (
    <button type="button" onClick={onClick}>{children}</button>
  )
}));

const read = vi.mocked(getOcrAvailability);
const offline: OcrAvailability = {
  generated_at: "2026-12-15T00:00:00Z",
  worker: {
    name: "ocr_worker", worker_service: "ocr-worker", queue_name: "ocr", status: "error", availability: "stale",
    automation_available: false, fresh_instances: 0, stale_instances: 1, stale_after_sec: 30, queued_tasks: 4,
    in_flight_tasks: 2, dead_letter_tasks: 1, failed_last_hour: 0, impact_code: "worker_status_unavailable",
    impact: "旧队列未完成", action: "检查服务"
  }
};
const online: OcrAvailability = { ...offline, worker: { ...offline.worker, automation_available: true, availability: "online" } };
let client: QueryClient;
let root: Root;
let host: HTMLDivElement;

beforeEach(() => {
  vi.useFakeTimers();
  vi.stubGlobal("IS_REACT_ACT_ENVIRONMENT", true);
  read.mockReset();
  setBusinessCommandScope("school", "teacher");
  client = createAppQueryClient();
  host = document.createElement("div");
  root = createRoot(host);
});

afterEach(() => {
  act(() => root.unmount());
  client.clear();
  setBusinessCommandScope("", "");
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

async function tick(ms = 1) {
  await act(async () => { await vi.advanceTimersByTimeAsync(ms); });
}

async function render(enabled: boolean, twice = false) {
  await act(async () => root.render(<QueryClientProvider client={client}>
    <OcrWorkerAlert enabled={enabled} />
    {twice && <OcrWorkerAlert enabled={enabled} />}
  </QueryClientProvider>));
  await tick();
}

it("同一会话并排出现的告警共享一次读取，停用时取消并且不继续轮询", async () => {
  read.mockImplementation(() => new Promise(() => {}));
  await render(false);
  expect(read).not.toHaveBeenCalled();
  await render(true, true);
  expect(read).toHaveBeenCalledOnce();
  const signal = read.mock.calls[0][0];
  expect(signal?.aborted).toBe(false);
  await render(false);
  expect(signal?.aborted).toBe(true);
  await tick(60_000);
  expect(read).toHaveBeenCalledOnce();
});

it("同账号重登后取消旧请求并隔离不响应取消的迟到结果", async () => {
  let finish!: (value: OcrAvailability) => void;
  read.mockImplementationOnce(() => new Promise(resolve => { finish = resolve; })).mockResolvedValueOnce(online);
  await render(true);
  act(() => setBusinessCommandScope("school", "teacher"));
  await tick();
  expect(read).toHaveBeenCalledTimes(2);
  expect(read.mock.calls[0][0]?.aborted).toBe(true);
  finish(offline);
  await tick();
  expect(host.textContent).toBe("");
  act(() => setBusinessCommandScope("", ""));
  await tick(30_000);
  expect(read).toHaveBeenCalledTimes(2);
});

it("轮询失败时隐藏上次队列数字，手动重查成功后撤销告警", async () => {
  read.mockResolvedValueOnce(offline).mockRejectedValueOnce(new Error("internal")).mockResolvedValueOnce(online);
  await render(true);
  expect(host.textContent).toContain("自动识别服务可能已中断");
  expect(host.textContent).toContain("待处理 4");
  await tick(30_000);
  expect(host.textContent).toContain("暂时无法获取自动识别状态");
  expect(host.textContent).not.toContain("旧队列未完成");
  await act(async () => host.querySelector("button")!.click());
  await tick();
  expect(read).toHaveBeenCalledTimes(3);
  expect(host.textContent).toBe("");
});
