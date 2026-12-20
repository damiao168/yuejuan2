import {
  EduGradeApi, type CaptureIssuedStudentBarcodes, type CaptureIssuedStudentBarcodeSet,
  type CaptureStudentPrintBatchSummary, type CaptureStudentPrintCandidate, type CaptureStudentPrintContext,
  type CaptureStudentPrintLayout, type CaptureStudentPrintQRPage, type CaptureStudentPrintSource as StudentPrintSource,
} from "@edugrade/sdk";
import { downloadAsyncExport } from "./asyncExport";
import { apiClient, ApiClientError } from "./client";

export type { StudentPrintSource };

const printingApi = new EduGradeApi(apiClient);
const printPackageApi = new EduGradeApi({
  request: (path, options) => apiClient.request(path, { ...options, cache: "no-store", redirect: "error" }),
  requestBlob: (path, options) => apiClient.requestBlob(path, { ...options, cache: "no-store", redirect: "error" })
});

export type StudentPrintCandidate = Omit<CaptureStudentPrintCandidate, "attendance_status" | "active_sheet_status"> & {
  attendance_status: "expected" | "absent";
  active_sheet_status?: "issued" | "observed" | "conflict";
};

export type StudentPrintBatchSummary = Omit<CaptureStudentPrintBatchSummary, "operation" | "qr_layout_required"> & {
  operation: "initial" | "reprint";
  qr_layout_required?: boolean;
};

/** 以原页左上角为原点，坐标和宽高均按整页归一化。矩形覆盖打印时的全部区域。 */
export type StudentPrintQRPage = CaptureStudentPrintQRPage;

// 只包含模板缺少专用二维码区的页。已有专用区的位置由后端读取，不能在此覆盖。
export type StudentPrintLayout = CaptureStudentPrintLayout;

export type StudentPrintContext = Pick<CaptureStudentPrintContext, "exam_id" | "template_id" | "template_content_hash">
  & Partial<Pick<CaptureStudentPrintContext, "print_source" | "qr_layout_required" | "qr_layout_page_nos">>
  & { candidates: StudentPrintCandidate[]; batches: StudentPrintBatchSummary[] };

// 发放成功时学生和页码列表都已初始化，打印页面直接按页遍历。
export type IssuedStudentBarcodes = Omit<CaptureIssuedStudentBarcodes, "students"> & {
  students: Array<CaptureIssuedStudentBarcodeSet & { pages: NonNullable<CaptureIssuedStudentBarcodeSet["pages"]> }>;
};

export async function getStudentPrintContext(templateId: string) {
  // 打印上下文的成功响应始终初始化名单和批次列表，界面按原有状态取值。
  return printingApi.getStudentAnswerSheetPrintContext({ path: { id: templateId } }) as Promise<{ print_context: StudentPrintContext }>;
}

export async function issueStudentPrintBatch(templateId: string, studentIds: string[], idempotencyKey: string, qrLayout?: StudentPrintLayout) {
  // HTTP 收据键随请求生成，打印台账仍用正文里的稳定键恢复同一发放结果。
  return printingApi.issueStudentBoundAnswerSheetBarcodes({
    path: { id: templateId },
    headers: { "Idempotency-Key": crypto.randomUUID() },
    body: { student_ids: studentIds, idempotency_key: idempotencyKey, ...(qrLayout ? { qr_layout: qrLayout } : {}) }
  }) as Promise<{ barcodes: IssuedStudentBarcodes }>;
}

export async function downloadStudentPrintPackage(printBatchId: string, signal: AbortSignal) {
  const path = { id: printBatchId };
  const downloadInline = async () => {
    signal.throwIfAborted();
    const result = await printPackageApi.downloadAnswerSheetPrintPackage({ path, signal });
    signal.throwIfAborted();
    return result;
  };
  try {
    return await downloadInline();
  } catch (error) {
    signal.throwIfAborted();
    // 页数阈值由服务端决定。版式、权限和状态错误仍回到原打印入口处理。
    if (!(error instanceof ApiClientError) || error.status !== 409 || error.code !== "print_package_async_required") throw error;
  }
  const receipt = await printPackageApi.createAnswerSheetPrintPackageJob({ path, signal });
  signal.throwIfAborted();
  if (receipt?.status === "inline") return downloadInline();
  // 服务端按打印台账复用任务。切换模板或会话时只停止查询，稍后可以继续下载。
  return downloadAsyncExport("打印包", {}, signal,
    async () => receipt,
    exportId => printPackageApi.getAnswerSheetPrintPackageJob({ path: { ...path, exportId }, signal }),
    exportId => printPackageApi.downloadAnswerSheetPrintPackageJob({ path: { ...path, exportId }, signal })
  );
}

export function downloadStudentPrintSource(templateId: string) {
  // 打印管理员通过模板所属考试读取底图；不依赖通用文件管理权限。
  return apiClient.requestBlob(`/api/v1/answer-sheet-templates/${encodeURIComponent(templateId)}/print-source`);
}

export async function reprintStudentSheet(sheetSerial: string, reason: string, idempotencyKey: string, qrLayout?: StudentPrintLayout) {
  // 补打同样由正文键去重，HTTP 收据键只属于本次请求。
  return printingApi.reprintStudentBoundAnswerSheet({
    path: { id: sheetSerial },
    headers: { "Idempotency-Key": crypto.randomUUID() },
    body: { reason, idempotency_key: idempotencyKey, ...(qrLayout ? { qr_layout: qrLayout } : {}) }
  }) as Promise<{ barcodes: IssuedStudentBarcodes }>;
}

export function confirmStudentPrintLayout(printBatchId: string, layout: StudentPrintLayout) {
  return printingApi.confirmStudentAnswerSheetPrintLayout({
    path: { id: printBatchId }, headers: { "Idempotency-Key": crypto.randomUUID() }, body: layout
  });
}
