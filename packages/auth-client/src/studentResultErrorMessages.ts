import { getSharedApiErrorMessage, lookupErrorMessage } from "./errorMessages";

export type StudentErrorContext = "result" | "question" | "appeal" | "image" | "login";

const questionUnavailable = "本题详情暂不可用，考试总分仍可查看。请重试本题或返回成绩。";
const scoreUnpublished = "学校尚未发布这场考试的成绩。";
const studentScopeRequired = "学生账号尚未关联本人学籍，请联系学校管理员核对账号与学号。";
export const studentResultErrorMessages: Readonly<Record<string, string>> = {
  student_scope_required: studentScopeRequired,
  student_score_scope_required: studentScopeRequired,
  appeal_window_closed: "本版成绩的复核窗口已截止，不能再提交；说明已保留，可联系学校管理员。",
  appeal_already_filed: "本题在这一版成绩下已经提交过复核申请，请查看已有申请记录。",
  student_release_changed: "学校已更新当前成绩。原版本草稿已保留，请查看当前成绩并重新核对题目后再申请复核。",
  appeal_source_release_invalid: "申请对应的成绩版本已不可用。请先查看当前成绩，草稿仍按原版本保留。",
  invalid_appeal_input: "复核说明或圈选区域不符合要求，请核对 10—500 字的说明及所选区域。",
  appeal_resource_not_found: "暂未找到这条复核记录，请刷新申请记录后再查看。",
  student_question_unavailable: questionUnavailable,
};

const studentNotFoundMessages: Readonly<Record<StudentErrorContext, string>> = {
  result: scoreUnpublished,
  question: questionUnavailable,
  appeal: "未找到这条复核申请，请刷新我的申请。",
  image: "本页图像暂不可用，题目文字反馈仍可查看。",
  login: scoreUnpublished,
};

const studentStatusMessages: Readonly<Record<string, string>> = {
  401: "登录状态已失效，请重新登录；未提交的复核草稿会在同一账号登录后恢复。",
  403: "你无权查看此内容，请联系学校管理员核对账号权限。",
  429: "请求过于频繁，请稍后重试。",
};

export function getStudentApiErrorMessage(code?: string, status?: number, context: StudentErrorContext = "result"): string {
  // 特定业务错误优先。否则按学生所在页面解释 404，保留可继续查看的内容和恢复步骤。
  return getSharedApiErrorMessage(code, "student-portal") ??
    lookupErrorMessage(studentResultErrorMessages, code) ??
    (status === 404 ? lookupErrorMessage(studentNotFoundMessages, context) : lookupErrorMessage(studentStatusMessages, status?.toString())) ??
    "暂时无法连接服务，请稍后重试。";
}
