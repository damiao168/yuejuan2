import { expect, test } from "@playwright/test";
import { makeAppeal, makeResult, studentUser } from "../../../apps/student-portal/src/test/studentResultFixtures";
import { expectNoSeriousAccessibilityViolations } from "../fixtures/accessibility";

test("学生考试列表、成绩详情、复核表单和回执通过 WCAG 2.1 AA 严重项检查", async ({ page }) => {
  test.setTimeout(120_000);
  await page.emulateMedia({ reducedMotion: "reduce" });
  const exam = { name: "合成数学测验", subject: "math", exam_type: "unit_test", published_at: "2026-10-01T08:00:00Z" };
  const result = makeResult(undefined, { exam });
  const listedExam = {
    ...exam, exam_id: result.exam_id, release_version: result.release_version,
    total_score: result.total_score, max_score: result.max_score
  };
  let appeal: ReturnType<typeof makeAppeal> | undefined;
  const unexpectedCalls: string[] = [];

  // 所有 API 走合成发布和申诉，不经过 Vite 的后端代理；未知请求记为失败，避免漏掉真实依赖。
  await page.route("**/api/**", async (route) => {
    const request = route.request();
    const { pathname } = new URL(request.url());
    const examPath = "/api/v1/student/exams/exam-1";
    if (request.method() === "GET") {
      if (pathname === "/api/v1/auth/me") return route.fulfill({ json: { user: studentUser } });
      if (pathname === "/api/v1/student/exams") return route.fulfill({ json: { exams: [listedExam] } });
      if (pathname === `${examPath}/result`) return route.fulfill({ json: { result } });
      if (pathname === `${examPath}/questions/question-1`) return route.fulfill({ json: { question: result.questions?.[0] } });
      if (pathname === `${examPath}/questions/question-1/annotations`) return route.fulfill({ json: { annotations: [] } });
      if (pathname === `${examPath}/questions/question-1/answer-image`) {
        return route.fulfill({ status: 404, json: { error: { code: "student_answer_image_unavailable" } } });
      }
      if (pathname === "/api/v1/student/question-appeals") return route.fulfill({ json: { appeals: appeal ? [appeal] : [] } });
    }
    if (request.method() === "POST" && pathname === `${examPath}/question-appeals`) {
      appeal = makeAppeal({ reason: request.postDataJSON().reason });
      return route.fulfill({ status: 201, json: { appeal } });
    }
    unexpectedCalls.push(`${request.method()} ${pathname}`);
    await route.fulfill({ status: 501, json: { error: { code: "unexpected_test_request" } } });
  });

  await page.goto("/", { waitUntil: "domcontentloaded" });
  await expect(page.getByRole("heading", { name: exam.name })).toBeVisible();
  await expect(page.getByRole("button", { name: /EduGrade.*学生端.*回到我的考试/ })).toBeVisible();
  await expectNoSeriousAccessibilityViolations(page, "已发布考试列表");

  await page.getByRole("button", { name: /查看成绩与分析/ }).click();
  const review = page.getByRole("button", { name: "申请本题复核" });
  await expect(review).toBeVisible();
  await expectNoSeriousAccessibilityViolations(page, "学生成绩详情");

  await review.click();
  const explanation = page.getByRole("textbox", { name: "具体说明" });
  const submit = page.getByRole("button", { name: "提交复核申请" });
  await explanation.fill("第二步已列出完整计算过程，请核对。");
  await expect(submit).toBeEnabled();
  await expectNoSeriousAccessibilityViolations(page, "逐题复核表单与草稿提示");

  await submit.click();
  await expect(page.getByText("已收到第 7 版的本题申请，不可重复提交。")).toBeVisible();
  const records = page.getByRole("region", { name: "我的复核申请" });
  await expect(records.getByText("学校复核中", { exact: true })).toBeVisible();
  await records.getByText("处理详情", { exact: true }).click();
  await expect(records.getByText(/针对第 7 版/)).toBeVisible();
  await expectNoSeriousAccessibilityViolations(page, "提交回执与处理记录");
  expect(appeal?.reason).toBe("第二步已列出完整计算过程，请核对。");
  expect(unexpectedCalls).toEqual([]);
});
