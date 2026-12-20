import {
  EduGradeApi,
  type MaterialReceiptSummary,
  type QuestionReferenceMaterials,
  type ReferenceMaterialBinding,
  type ReferenceMaterialCommandResponse,
  type ReferenceMaterialCropRequest,
  type ReferenceMaterialItem,
  type ReferenceMaterialSource,
  type ReferencePixelBox,
  type SaveReferenceMaterialsRequest,
  type WithdrawReferenceMaterialsRequest,
} from "@edugrade/sdk";
import { apiClient } from "./client";
import { createCommandApi } from "./commandApi";

export type ReferenceRole = SaveReferenceMaterialsRequest["items"][number]["role"];
// 裁图坐标以来源页左上角为原点，使用原图像素。
export type ReferenceBox = ReferencePixelBox;
// 历史裁图允许缺少来源版本，并保留后续增加的来源类型。
export type ReferenceSource = Pick<ReferenceMaterialSource, "page_ref" | "name" | "page_no" | "sha256" | "width" | "height"> & { kind: string };
export type ReferenceItem = Omit<ReferenceMaterialItem, "role" | "source"> & { role: ReferenceRole; source: ReferenceSource };
export type ReferenceBinding = ReferenceMaterialBinding;
export type ReferenceMaterials = Omit<QuestionReferenceMaterials, "items" | "created_by" | "created_at"> & { items: ReferenceItem[] };
// 清单条目保存时已选角色，生成类型也描述未选角色的裁图。
type ReferenceMaterialsResponse = Promise<{ materials: ReferenceMaterials }>;
export type ReferenceCropInput = ReferenceMaterialCropRequest;
export type ReferenceSaveInput = SaveReferenceMaterialsRequest;
export type ReferenceWithdrawInput = WithdrawReferenceMaterialsRequest;
export type ReferenceCommand = Pick<ReferenceMaterialCommandResponse["command"], "command_id" | "operation" | "target_id">
  & { status: string; result?: ReferenceItem | ReferenceMaterials };
// 回执保留原始结果，编辑器按命令种类核对裁图或清单。
type ReferenceCommandResponse = Promise<{ command: ReferenceCommand }>;
export type MaterialReceipt = Omit<MaterialReceiptSummary, "stage"> & { stage: string };

const referenceApi = new EduGradeApi(apiClient);
const examPath = (exam: string) => `/api/v1/exams/${encodeURIComponent(exam)}`;
const questionPath = (exam: string, question: string) => `${examPath(exam)}/questions/${encodeURIComponent(question)}`;
export const getReferenceSources = (exam: string): Promise<{ sources: ReferenceSource[] }> =>
  referenceApi.listReferenceMaterialSources({ path: { examId: exam } });
export const getReferenceMaterials = (exam: string, question: string): ReferenceMaterialsResponse =>
  referenceApi.getQuestionReferenceMaterials({ path: { examId: exam, questionId: question } }) as ReferenceMaterialsResponse;
export const getReferenceSourceImage = (exam: string, ref: string) => apiClient.requestBlob(`${examPath(exam)}/reference-material-sources/${encodeURIComponent(ref)}/image`);
export const getReferenceCropImage = (exam: string, question: string, crop: string) => apiClient.requestBlob(`${questionPath(exam, question)}/reference-material-crops/${encodeURIComponent(crop)}/image`);
// 三种写入都保留正文的命令 ID，回执丢失后可用同一 ID 查询服务端记录。
export const createReferenceCrop = (exam: string, question: string, input: ReferenceCropInput): Promise<{ crop: ReferenceItem }> =>
  createCommandApi(input.command_id).createReferenceMaterialCrop({ path: { examId: exam, questionId: question }, body: input }) as Promise<{ crop: ReferenceItem }>;
export const saveReferenceMaterials = (exam: string, question: string, input: ReferenceSaveInput): ReferenceMaterialsResponse =>
  createCommandApi(input.command_id).saveQuestionReferenceMaterials({ path: { examId: exam, questionId: question }, body: input }) as ReferenceMaterialsResponse;
export const withdrawReferenceMaterials = (exam: string, question: string, manifest: string, input: ReferenceWithdrawInput): ReferenceMaterialsResponse =>
  createCommandApi(input.command_id).withdrawQuestionReferenceMaterials({ path: { examId: exam, questionId: question, manifestId: manifest }, body: input }) as ReferenceMaterialsResponse;
export const recoverReferenceCommand = (exam: string, command: string): ReferenceCommandResponse =>
  referenceApi.recoverReferenceMaterialCommand({ path: { examId: exam, commandId: command } }) as ReferenceCommandResponse;
export const resumeReferenceCommand = (exam: string, question: string, command: string): ReferenceCommandResponse =>
  referenceApi.resumeReferenceMaterialCommand({ path: { examId: exam, questionId: question, commandId: command } }) as ReferenceCommandResponse;
export const getTaskReferenceMaterials = (task: string): ReferenceMaterialsResponse =>
  referenceApi.getTaskReferenceMaterials({ path: { id: task } }) as ReferenceMaterialsResponse;
export const getTaskReferenceImage = (task: string, item: string) => apiClient.requestBlob(`/api/v1/review-tasks/${encodeURIComponent(task)}/reference-materials/${encodeURIComponent(item)}/image`);
export const getRunReferenceMaterials = (run: string, question: string): ReferenceMaterialsResponse =>
  referenceApi.getScoringReferenceMaterials({ path: { runId: run, questionId: question } }) as ReferenceMaterialsResponse;
export const getRunReferenceImage = (run: string, question: string, item: string) => apiClient.requestBlob(`/api/v1/scoring-runs/${encodeURIComponent(run)}/questions/${encodeURIComponent(question)}/reference-materials/${encodeURIComponent(item)}/image`);
export function materialReceiptLabel(receipt?: MaterialReceipt): string {
  if (!receipt) return "历史未记录图片发送情况";
  if (receipt.stage === "provider_response_received") return `已收到本次模型响应；请求包含 ${receipt.image_count} 张参考图`;
  if (receipt.stage === "provider_request_attempted") return "已发起图像请求，等待回执";
  if (receipt.stage === "failed_before_send") return "未发起图像请求";
  if (receipt.permit_consumed || receipt.stage === "unknown_after_attempt") return "可能已发起图像请求，发送结果待核实";
  return "材料已核验，尚未发起";
}
