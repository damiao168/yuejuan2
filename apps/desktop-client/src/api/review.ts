import { EduGradeApi, type operations, type ReviewCommandSubmitGradeInput } from "@edugrade/sdk";
import type { AiGrade, ReviewTask, RubricSelection } from "../types";
import type { DesktopApiClient } from "./client";

export type ReviewTaskFilter = Pick<NonNullable<operations["listReviewTasks"]["args"]["query"]>, "status" | "assigned_to">;

export async function listReviewTasks(client: DesktopApiClient, filter: ReviewTaskFilter = {}): Promise<{ tasks: ReviewTask[] }> {
  const { status, assigned_to } = filter;
  return new EduGradeApi(client).listReviewTasks({ query: { status, assigned_to } });
}

export async function getReviewTask(client: DesktopApiClient, id: string) {
  return new EduGradeApi(client).getReviewTask({ path: { id } });
}

// 离线包和同步预检都读取任务绑定的冻结题目及细则，不回查可继续编辑的考试题库。
export async function getReviewTaskContext(client: DesktopApiClient, id: string) {
  return new EduGradeApi(client).getReviewTaskContext({ path: { taskId: id } });
}

/**
 * 下载任务上下文返回的受控答卷图像地址。
 * 该地址由 review-task context 按当前阅卷人权限生成，只允许当前任务的片段图片入口，
 * 因而离线端不会为了找图像回查提交、答题片段或文件管理接口。
 */
export async function downloadReviewTaskImage(client: DesktopApiClient, imagePath: string, taskId: string) {
  const expectedPath = `/api/v1/review-tasks/${encodeURIComponent(taskId)}/segment-image`;
  // 图片版本可放在查询参数中；旧包里保留的文件地址和其他任务地址不能携带本次登录凭据读取。
  if (!taskId || imagePath.split("?")[0] !== expectedPath || imagePath.includes("#") || imagePath.includes("\\")) {
    throw new Error("任务答卷图片地址无效，请重新读取任务材料。");
  }
  return client.requestBlob(imagePath);
}

/** AI 评分仅作为当前阅卷任务的辅助证据，不能替代教师填写最终分。 */
export async function listAiGrades(client: DesktopApiClient, segmentId: string): Promise<{ grades: AiGrade[] }> {
  return new EduGradeApi(client).listSegmentAIGrades({ path: { id: segmentId } });
}

// 必须使用下载任务包时的版本，服务端据此阻止旧草稿覆盖后续评分。离线端始终保留采分点数组。
export type SubmitHumanGradePayload = Pick<ReviewCommandSubmitGradeInput,
  "expected_revision" | "score" | "comments" | "private_note" | "student_feedback" | "reason"
> & { rubric_selections: RubricSelection[] };

export async function submitHumanGrade(client: DesktopApiClient, taskId: string, payload: SubmitHumanGradePayload, commandId?: string) {
  // 离线重试沿用已持久化的命令键；缺省键只用于本次请求。
  return new EduGradeApi(client).submitHumanGrade({
    path: { id: taskId },
    headers: { "Idempotency-Key": commandId || crypto.randomUUID() },
    body: payload,
  });
}

export async function getReviewCommand(client: DesktopApiClient, commandId: string) {
  return new EduGradeApi(client).recoverReviewCommand({ path: { commandId } });
}
