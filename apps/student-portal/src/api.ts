import { ApiClientError, createEduGradeTransport, createSessionExpiryMonitor, getStudentApiErrorMessage } from "@edugrade/auth-client";
import {
  EduGradeApi,
  type CanonicalImageGeometry,
  type CreatePublishedQuestionAppealRequest,
  type StudentPublishedExam,
  type StudentPublishedQuestion,
  type StudentPublishedQuestionAppeal,
  type StudentPublishedResult,
  type StudentReviewAnnotation
} from "@edugrade/sdk";

export type { AuthUser } from "@edugrade/sdk";

export type PublishedExam = StudentPublishedExam;
export type StudentQuestion = StudentPublishedQuestion;

// 网关可能省略未公开的逐题成绩；保留字段缺失，页面据此区分未公开和空题目列表。
export type StudentResult = Omit<StudentPublishedResult, "questions"> & {
  questions?: StudentQuestion[];
};

export type StudentQuestionAppeal = StudentPublishedQuestionAppeal;

export type SelectedAppealRegion = CanonicalImageGeometry;

// 学生可省略圈选；提交时只接受相对于答题裁切图的归一化矩形。
type StudentAppealInput = Omit<CreatePublishedQuestionAppealRequest, "exam_id" | "selected_region"> & {
  selected_region?: SelectedAppealRegion;
};

// 由公开 OpenAPI 契约生成，刻意不包含
// reviewer、tenant、revision、visibility 或 payload 字段。
export type StudentQuestionAnnotation = StudentReviewAnnotation;

export class PortalApiError extends ApiClientError {
  override readonly name = "PortalApiError";
}

function normalizeApiBaseUrl(value: string): string {
  // 空地址用于同源请求，相对路径也可配置；只清除首尾空白和末尾斜杠。
  const trimmed = value.trim();
  let end = trimmed.length;
  while (end > 0 && trimmed[end - 1] === "/") end -= 1;
  return trimmed.slice(0, end);
}

const baseUrl = normalizeApiBaseUrl(import.meta.env.VITE_API_BASE_URL ?? "");
const sessionExpiry = createSessionExpiryMonitor();

export { SESSION_EXPIRED_EVENT } from "@edugrade/auth-client";
export const activatePortalSession = sessionExpiry.activate;

const portalTransport = createEduGradeTransport({
  url: (path) => `${baseUrl}${path}`,
  authMode: "cookie-csrf",
  watchSession: (path, credentials) => sessionExpiry.watch(path, credentials),
  createError({ status, code, payload, retryAfterSeconds }) {
    return new PortalApiError(status, code, getStudentApiErrorMessage(code, status), payload, retryAfterSeconds);
  },
});

// 学校名称仅用于登录前的提示，不发送会话 Cookie，也不会因公开查询失败清理活动会话。
const publicSdk = new EduGradeApi({
  async request<T>(path: string, init?: RequestInit): Promise<T> {
    try {
      return await portalTransport.request<T>(path, { ...init, credentials: "omit" });
    } catch (error) {
      if (error instanceof PortalApiError) throw new Error("暂时无法核对学校名称，请核对学校代码后登录");
      throw error;
    }
  }
});

export async function getPublicSchool(code: string): Promise<{ code: string; name: string }> {
  const data = await publicSdk.getPublicSchoolName({ path: { code } });
  if (data.school?.code !== code || typeof data.school.name !== "string" || !data.school.name.trim()) throw new Error("学校信息与入口不一致，请核对学校代码");
  return data.school;
}

const sdk = new EduGradeApi(portalTransport);

export function currentUser() {
  return sdk.getCurrentUser();
}

export function login(input: { tenant_code: string; username: string; password: string; public_device?: boolean }) {
  return sdk.login({ body: input });
}

export async function logout() {
  try {
    await sdk.logout();
  } catch (error) {
    // 已失效会话不必再次撤销；只接受明确的未认证响应，不能把断网当成退出成功。
    if (error instanceof PortalApiError && error.status === 401 && error.code === "unauthenticated") return;
    throw error;
  }
}

export function changePassword(input: { current_password: string; new_password: string }) {
  return sdk.changePassword({ body: input });
}

export function listPublishedExams() {
  return sdk.listStudentPublishedExams();
}

export function getResult(examID: string): Promise<{ result: StudentResult }> {
  return sdk.getStudentPublishedResult({ path: { examId: examID } });
}

export function getQuestion(examID: string, questionID: string, expectedReleaseID?: string) {
  // 题目绑定考试页的不可变发布标识，网关用它拒绝混入新版的证据。
  return sdk.getStudentPublishedQuestion({ path: { examId: examID, questionId: questionID }, query: { expected_release_id: expectedReleaseID } });
}

// 这是限定到学生及单道题的裁切图 URL。API 根据
// 该学生当前已发布的成绩版本进行授权；学生端不会获得
// 答题片段 ID 或存储 URL。
export function studentQuestionAnswerImageURL(examID: string, questionID: string, expectedReleaseID?: string) {
  return `${baseUrl}/api/v1/student/exams/${encodeURIComponent(examID)}/questions/${encodeURIComponent(questionID)}/answer-image${studentReleaseQuery(expectedReleaseID)}`;
}

export function studentPaperPageImageURL(examID: string, questionID: string, highScore = false, expectedReleaseID?: string, paperID?: string) {
  const query = studentReleaseQuery(expectedReleaseID, highScore, paperID);
  return `${baseUrl}/api/v1/student/exams/${encodeURIComponent(examID)}/questions/${encodeURIComponent(questionID)}/page-image${query}`;
}

export function listQuestionAnnotations(examID: string, questionID: string, expectedReleaseID?: string) {
  return sdk.listStudentQuestionReviewAnnotations({ path: { examId: examID, questionId: questionID }, ...(expectedReleaseID ? { query: { expected_release_id: expectedReleaseID } } : {}) });
}

export function createQuestionAppeal(examID: string, input: StudentAppealInput) {
  // 服务端从申请绑定的发布版本读取原始成绩，表单只提交发布、题目及复核材料。
  return sdk.createStudentQuestionAppeal({ path: { examId: examID }, body: input });
}

export function listQuestionAppeals(examID: string) {
  return sdk.listStudentQuestionAppeals({ query: { exam_id: examID } });
}

// 页面绑定的发布 ID 随每次证据请求发送；服务端比较实际读取版本，不能由前端预查指针代替。
function studentReleaseQuery(expectedReleaseID?: string, highScore = false, paperID?: string) {
 const query = new URLSearchParams();
 if (expectedReleaseID) query.set("expected_release_id", expectedReleaseID);
 if (highScore) query.set("variant", "high_score");
 if (highScore && paperID) query.set("paper_id", paperID);
 const value = query.toString();
 return value ? `?${value}` : "";
}
