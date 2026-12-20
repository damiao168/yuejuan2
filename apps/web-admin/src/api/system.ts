import { EduGradeApi, type SystemObservabilityStatus, type SystemStatusResponse } from "@edugrade/sdk";
import { apiClient } from "./client";

export type {
  AIGradingRuntimeStatus,
  OcrAvailability,
  SystemDependencyStatus as DependencyStatus,
  SystemWorkerServiceStatus as WorkerServiceStatus
} from "@edugrade/sdk";

const generatedApi = new EduGradeApi(apiClient);

// 旧版系统状态可能缺少 Worker、AI 和指标监听信息，状态页仍需能展示已有的诊断结果。
type OptionalFields<T, K extends keyof T> = Omit<T, K> & Partial<Pick<T, K>>;
export type ObservabilityStatus = OptionalFields<SystemObservabilityStatus, "metrics_endpoint" | "metrics_enabled" | "metrics_listener">;
export type SystemStatus = Omit<OptionalFields<SystemStatusResponse, "worker_services" | "ai_grading">, "observability"> & {
  observability: ObservabilityStatus;
};

export function getSystemStatus(): Promise<SystemStatus> {
  return generatedApi.getSystemStatus();
}

export function getOcrAvailability(signal?: AbortSignal) {
  return generatedApi.getOcrAvailability({ signal });
}

export function getAIGradingStatus() {
  return generatedApi.getAIGradingStatus();
}
