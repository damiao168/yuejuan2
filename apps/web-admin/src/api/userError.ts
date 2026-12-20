import { describeUserError, getWebAdminApiErrorMessage, translatePaperImportIssueCodes } from "@edugrade/auth-client";

export { DEFAULT_USER_ERROR_MESSAGE, getSafeUserText, NETWORK_USER_ERROR_MESSAGE } from "@edugrade/auth-client";

export function getUserErrorMessage(error: unknown, fallback?: string): string {
  return describeUserError(error, getWebAdminApiErrorMessage, fallback);
}

/** 导入结果中的旧英文提示转成页面文案。无法识别的整段英文使用本页兜底。 */
export function getPaperImportUserMessage(value: unknown, fallback = "考试资料识别失败，请检查资料后重试"): string {
  if (typeof value !== "string" || !value.trim()) return fallback;
  const message = translatePaperImportIssueCodes(value.trim().replace(/\bOCR\b/gi, "文字识别"))
    .replace(/扫描文档\s+文字识别\s+失败/gi, "扫描文档文字识别失败")
    .replace(/exam has no questions/gi, "试卷尚未配置题目")
    .replace(/question is missing question_no or question_type/gi, "题目缺少题号或题型")
    .replace(/question\s+([^\s]+)\s+is missing answer_area/gi, "第$1题缺少答题区域")
    .replace(/question total\s+[\d.]+\s+does not equal exam total\s+[\d.]+/gi, "题目总分与考试总分不一致");
  return /[\u3400-\u9fff]/u.test(message) ? message : fallback;
}
