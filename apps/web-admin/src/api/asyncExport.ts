import { ApiClientError } from "./client";

const pollIntervalMs = 1500;
const maxPolls = 60;

type ExportReceipt = { export_id: string; status: string };
type TerminalStatus = "failed" | "cancelled" | "expired";
export type AsyncExportAttempt = {
  idempotencyKey: string;
  exportId?: string;
  route?: "checking-async" | "async" | "legacy";
};

export class AsyncExportTerminalError extends Error {
  constructor(label: string, status: TerminalStatus) {
    const messages = {
      failed: `${label}导出失败，请重新发起导出。`,
      cancelled: `${label}导出已取消，请重新发起导出。`,
      expired: "导出文件已过期，请重新发起导出。"
    };
    super(messages[status]);
  }
}

export function isMissingExportRoute(error: unknown): boolean {
  return error instanceof ApiClientError && error.status === 404 && error.code === "route_not_found";
}

export async function downloadAsyncExport<T>(
  label: string,
  attempt: Pick<AsyncExportAttempt, "exportId" | "route">,
  signal: AbortSignal,
  submit: () => Promise<ExportReceipt>,
  read: (exportId: string) => Promise<ExportReceipt>,
  download: (exportId: string) => Promise<T>,
  legacy?: () => Promise<T>,
  isLegacyRouteMissing = isMissingExportRoute
): Promise<T> {
  signal.throwIfAborted();
  try {
    let receipt: ExportReceipt;
    if (attempt.exportId) {
      receipt = await read(attempt.exportId);
    } else if (legacy && attempt.route === "legacy") {
      const result = await legacy();
      signal.throwIfAborted();
      return result;
    } else {
      // 只有首次且未重叠的提交收到明确的缺路由响应时才可回退。
      // 提交重叠或回包丢失时，异步任务可能已受理。
      attempt.route = legacy && attempt.route === undefined ? "checking-async" : "async";
      try {
        receipt = await submit();
      } catch (error) {
        signal.throwIfAborted();
        if (!legacy || attempt.route !== "checking-async" || !isLegacyRouteMissing(error)) throw error;
        // 同步请求的回包也可能丢失，发出前先为本次尝试固定入口。
        attempt.route = "legacy";
        const result = await legacy();
        signal.throwIfAborted();
        return result;
      } finally {
        if (attempt.route === "checking-async") attempt.route = "async";
      }
    }
    signal.throwIfAborted();
    const exportId = attempt.exportId ?? receipt?.export_id;
    if (typeof exportId !== "string" || !/^[a-zA-Z0-9_-]{1,128}$/.test(exportId)) {
      throw new Error(`无法确认${label}导出任务，请重试。`);
    }
    attempt.exportId = exportId;
    for (let polls = 0; ; polls++) {
      signal.throwIfAborted();
      if (receipt?.export_id !== exportId) throw new Error(`${label}导出任务编号不匹配，请重试。`);
      switch (receipt.status) {
        case "succeeded": {
          // 任务编号绑定网关的下载路由，回执里的 URL 不能决定下载目的地。
          const result = await download(exportId);
          signal.throwIfAborted();
          return result;
        }
        case "failed":
        case "cancelled":
        case "expired":
          throw new AsyncExportTerminalError(label, receipt.status);
        case "queued":
        case "leased":
        case "running":
          break;
        default:
          throw new Error(`无法确认${label}导出进度，请重试。`);
      }
      if (polls >= maxPolls) throw new Error(`${label}仍在导出，请稍后重试以继续查询原任务。`);
      await waitForExportPoll(signal);
      signal.throwIfAborted();
      receipt = await read(exportId);
    }
  } catch (error) {
    if (error instanceof ApiClientError && error.status === 410) {
      throw new AsyncExportTerminalError(label, "expired");
    }
    throw error;
  }
}

function waitForExportPoll(signal: AbortSignal) {
  return new Promise<void>((resolve, reject) => {
    const cancel = () => {
      clearTimeout(timer);
      reject(signal.reason);
    };
    const timer = setTimeout(() => {
      signal.removeEventListener("abort", cancel);
      resolve();
    }, pollIntervalMs);
    signal.addEventListener("abort", cancel, { once: true });
  });
}
