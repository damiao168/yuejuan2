import {
  EduGradeApi,
  type DashboardReviewTeacher as SdkDashboardReviewTeacher,
  type DashboardSummary as SdkDashboardSummary,
} from "@edugrade/sdk";
import { apiClient } from "./client";

export type {
  DashboardActiveExam,
  DashboardAppealStatistics,
  DashboardBlockingIssue,
  DashboardGradingProgress,
  DashboardGradingQuestionProgress,
  DashboardOrganizationStatistics,
  DashboardRecentActivity as DashboardActivity,
  DashboardReviewTeacherSummary,
  DashboardStatistics,
} from "@edugrade/sdk";

const dashboardApi = new EduGradeApi(apiClient);

// 页面接受历史学科字符串，当前 SDK 的学科代码范围更窄。
export type DashboardReviewTeacher = Omit<SdkDashboardReviewTeacher, "teaching_subjects"> & {
  teaching_subjects: string[];
};

// 旧后端可能没有教师进度。页面据此隐藏对应区块。
export type DashboardSummary = Omit<SdkDashboardSummary, "review_teachers" | "review_teacher_summary"> & {
  review_teachers?: DashboardReviewTeacher[];
  review_teacher_summary?: SdkDashboardSummary["review_teacher_summary"];
};

/**
 * 考试计数只覆盖未发布、未归档的考试。准备中包含 draft、configured、ready，阅卷中包含 grading、reviewing。
 * 小题任务排除 cancelled，已交包含 submitted、completed。近时完成数按已交任务的最后更新时间近似，时窗以响应的秒数为准。
 * 旧后端省略的计数表示未知。名册来源失败时人数为 null，尚未冻结名册时人数为 0。
 * 阅卷任务来源失败时 grading_progress 为 null，同时返回告警。
 * 申诉计数与教职工申诉列表同范围。待分派是已提交的申诉，待裁决是复核教师已给意见的申诉。
 * 缺少 appeal:manage 时省略申诉计数。申诉来源失败时也省略，并返回告警。
 */
export function getDashboardSummary(signal?: AbortSignal): Promise<DashboardSummary> {
  return dashboardApi.getDashboardSummary({ signal });
}
