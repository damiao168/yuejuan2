import type { AuthUser, StudentQuestion, StudentQuestionAppeal, StudentResult } from "../api";

export const studentUser: AuthUser = {
  id: "student-user-1",
  tenant_id: "tenant-1",
  tenant_code: "school-a",
  username: "student-001",
  display_name: "测试学生",
  status: "active",
  roles: ["student"],
  permissions: ["student:grade:read"],
  data_scope: { student_id: "student-1" }
};

export function makeQuestion(overrides: Partial<StudentQuestion> = {}): StudentQuestion {
  return {
    question_id: "question-1",
    question_no: "1",
    subject: "math",
    score: 14,
    max_score: 20,
    correct_answer: "A",
    actual_answer: "B",
    feedback: "第一题公开评分依据",
    ...overrides
  };
}

export function makeResult(questions: StudentQuestion[] = [makeQuestion()], overrides: Partial<StudentResult> = {}): StudentResult {
  return {
    exam_id: "exam-1",
    release_id: "release-7",
    release_version: 7,
    total_score: 82,
    max_score: 100,
    questions,
    appeal_window: {
      open: true,
      allowed_reason_codes: ["recognition_error", "rubric_disagreement"]
    },
    ...overrides
  };
}

export function makeAppeal(overrides: Partial<StudentQuestionAppeal> = {}): StudentQuestionAppeal {
  return {
    id: "appeal-1",
    exam_id: "exam-1",
    source_release_id: "release-7",
    source_release_version: 7,
    question_id: "question-1",
    question_no: "1",
    source_score: 14,
    source_max_score: 20,
    reason_code: "recognition_error",
    reason: "原卷第二步已经写出，请核对识别内容。",
    status: "submitted",
    created_at: "2026-10-01T08:00:00Z",
    updated_at: "2026-10-01T08:00:00Z",
    ...overrides
  };
}
