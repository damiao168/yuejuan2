import { expect, test } from "@playwright/test";
import { makeResult, studentUser } from "../../../apps/student-portal/src/test/studentResultFixtures";

test("已撤销会话在刷新成绩时回到统一登录，重登后重新读取原考试", async ({ page, baseURL }) => {
  test.setTimeout(120_000);
  const exam = { name: "合成数学测验", subject: "math", exam_type: "unit_test", published_at: "2026-10-01T08:00:00Z" };
  const initialResult = makeResult([], { exam });
  const nextResult = { ...initialResult, release_id: "release-8", release_version: 8 };
  const nextUser = { ...studentUser, id: "student-user-2", username: "student-002", display_name: "另一位测试学生" };
  const examPage = "/student/exams/exam-1?school=S053";
  const resultPath = "/api/v1/student/exams/exam-1/result";
  const unexpectedCalls: string[] = [];
  let revoked = false;
  let signedInAgain = false;

  // 先让旧会话载入成绩，再模拟服务端撤销。统一登录完成后，恢复请求返回另一学生，检查旧页面数据已卸载。
  await page.route((url) => url.pathname.startsWith("/api/v1/"), async (route) => {
    const request = route.request();
    const { pathname } = new URL(request.url());
    if (request.method() === "POST" && pathname === "/api/v1/auth/login") {
      signedInAgain = true;
      return route.fulfill({ json: { user: nextUser } });
    }
    if (request.method() === "GET") {
      const expired = revoked && !signedInAgain;
      if (pathname === "/api/v1/auth/me") {
        return expired
          ? route.fulfill({ status: 401, json: { error: { code: "unauthenticated" } } })
          : route.fulfill({ json: { user: signedInAgain ? nextUser : studentUser } });
      }
      if (pathname === resultPath) {
        return expired
          ? route.fulfill({ status: 401, body: "unauthenticated" })
          : route.fulfill({ json: { result: signedInAgain ? nextResult : initialResult } });
      }
      if (pathname === "/api/v1/student/question-appeals") return route.fulfill({ json: { appeals: [] } });
    }
    unexpectedCalls.push(`${request.method()} ${pathname}`);
    await route.fulfill({ status: 501, json: { error: { code: "unexpected_test_request" } } });
  });

  await page.goto(examPage);
  await expect(page.getByText("已发布成绩 · 第 7 版")).toBeVisible();
  await expect(page.getByText(studentUser.display_name, { exact: true })).toBeVisible();
  const refresh = page.getByRole("button", { name: "更新成绩与复核进度" });
  await expect(refresh).toBeEnabled();
  revoked = true;
  const rejectedRefresh = page.waitForResponse((response) => new URL(response.url()).pathname === resultPath && response.status() === 401);
  await refresh.click();
  await rejectedRefresh;

  await expect(page.getByRole("heading", { name: "EduGrade Enterprise" })).toBeVisible({ timeout: 45_000 });
  await expect(page.getByText("登录状态已失效，请重新登录", { exact: true })).toBeVisible();
  await expect(page.getByText("已发布成绩 · 第 7 版")).toHaveCount(0);
  const loginLink = new URL(page.url());
  expect(loginLink.pathname).toBe("/");
  expect(loginLink.searchParams.get("return_to")).toBe(examPage);
  expect(loginLink.searchParams.get("tenant")).toBe("S053");
  expect(loginLink.searchParams.get("session_expired")).toBe("1");

  await page.getByLabel("账号", { exact: true }).fill(nextUser.username);
  await page.getByLabel("密码", { exact: true }).fill("synthetic-password");
  await page.getByRole("button", { name: "登录", exact: true }).click();

  await expect(page).toHaveURL(new URL(examPage, baseURL).href);
  await expect(page.getByText("已发布成绩 · 第 8 版")).toBeVisible();
  await expect(page.getByText(nextUser.display_name, { exact: true })).toBeVisible();
  await expect(page.getByText(studentUser.display_name, { exact: true })).toHaveCount(0);
  expect(unexpectedCalls).toEqual([]);
});
