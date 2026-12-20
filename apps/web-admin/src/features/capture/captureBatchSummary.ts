import type { CaptureBatch } from "../../api/capture";

export function captureProgressPercent(batch?: CaptureBatch): number | null {
  if (!batch) return null;
  if (batch.status === "completed") return 100;
  if (batch.page_count === 0) return null;
  return Math.min(100, Math.round(batch.normal_count / batch.page_count * 100));
}

export function captureSummary(batch?: CaptureBatch) {
  return batch
    ? [
        { label: "文件", value: batch.file_count },
        { label: "页面", value: batch.page_count },
        { label: "答卷", value: batch.submission_count },
        { label: "待确认", value: batch.review_count },
        { label: "失败", value: batch.failed_count },
      ]
    : [];
}
