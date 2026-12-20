import { Alert, Button } from "antd";
import { Activity } from "lucide-react";
import { useOcrAvailability } from "../../../../query/ocrAvailability";

export function OcrWorkerAlert({ enabled }: Readonly<{ enabled: boolean }>) {
  // 撤销权限时移除订阅，最后一个查看者离开后取消在途请求。
  return enabled ? <ActiveOcrWorkerAlert /> : null;
}

function ActiveOcrWorkerAlert() {
  const { data: worker, isError: statusError, refetch } = useOcrAvailability();
  if (!statusError && (!worker || worker.automation_available)) return null;

  const stale = worker?.availability === "stale";
  let statusMessage = "自动识别已暂停";
  if (statusError) statusMessage = "暂时无法获取自动识别状态";
  else if (stale) statusMessage = "自动识别服务可能已中断";
  return (
    <Alert
      className="ocr-worker-alert"
      type={stale || statusError ? "warning" : "error"}
      showIcon
      icon={<Activity size={18} />}
      message={statusMessage}
      description={statusError ? (
        "暂时无法获取识别服务状态。填空题如未自动识别，请先按人工方式评阅，稍后点击『重新检查』。"
      ) : (
        <div className="ocr-worker-alert-detail">
          <span>{worker!.impact}</span>
          <strong>待处理 {worker!.queued_tasks} · 处理中 {worker!.in_flight_tasks} · 多次失败 {worker!.dead_letter_tasks}</strong>
          <span>处理建议：{worker!.action}</span>
        </div>
      )}
      action={<Button size="small" onClick={() => void refetch({ cancelRefetch: false })}>重新检查</Button>}
    />
  );
}
