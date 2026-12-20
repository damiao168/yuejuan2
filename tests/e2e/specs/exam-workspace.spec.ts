import { expect, test } from "@playwright/test";
import { captureFailedRequests, installApiMocks } from "../fixtures/apiMocks";

test("mock API 支持动态考试 ID，并在测试层拦截未配置接口", async ({ page }) => {
  await installApiMocks(page, { role: "school_admin", initiallyAuthenticated: true });
  const failedRequests = captureFailedRequests(page);
  let capabilitiesSucceeded = false;
  page.on("response", (response) => {
    if (new URL(response.url()).pathname === "/api/v1/school-assistant/capabilities" && response.status() === 200) capabilitiesSucceeded = true;
  });
  await page.goto("/#/admin/dashboard", { waitUntil: "domcontentloaded" });

  const result = await page.evaluate(async () => {
    const workspaceResponse = await fetch("/api/v1/exams/exam-created-math/workspace");
    const workspace = await workspaceResponse.json();
    const missingResponse = await fetch("/api/v1/e2e-unconfigured");
    const missing = await missingResponse.json();
    return {
      workspaceStatus: workspaceResponse.status,
      workspaceExamID: workspace.workspace.exam_id,
      missingStatus: missingResponse.status,
      missingCode: missing.error.code
    };
  });

  expect(result).toEqual({
    workspaceStatus: 200,
    workspaceExamID: "exam-created-math",
    missingStatus: 404,
    missingCode: "e2e_mock_missing"
  });
  // StrictMode 会取消首次后台能力查询；这里只检查本用例的两次接口，并另核实能力查询最终成功。
  expect(failedRequests.filter((failure) => /\/api\/v1\/(?:exams\/exam-created-math\/workspace|e2e-unconfigured)(?:[?\s]|$)/.test(failure))).toEqual([]);
  await expect.poll(() => capabilitiesSucceeded).toBe(true);
});

test("考试工作区保留当前考试和六步导航，阅卷与成绩从业务入口进入", async ({ page }) => {
  await installApiMocks(page, { role: "school_admin", initiallyAuthenticated: true });
  await page.goto("/#/admin/exams/exam-1/overview", { waitUntil: "domcontentloaded" });

  await expect(page.getByRole("heading", { name: "2026 春季数学期中考试" })).toBeVisible({ timeout: 30_000 });
  const preparation = page.getByRole("navigation", { name: "考试准备与答卷导入", exact: true });
  await expect(preparation.locator("button > span:last-child")).toHaveText([
    "学生范围", "考试资料", "小题与分值", "答题卡设置", "确认准备完成", "学生答卷"
  ]);
  await expect(page.getByRole("combobox", { name: "切换考试环节", exact: true })).toHaveCount(0);
  await expect(page.locator("#primary-navigation")).toBeVisible();

  await preparation.getByRole("button", { name: /^学生答卷，/ }).click();
  await expect(page).toHaveURL(/\/admin\/exams\/exam-1\/capture$/);
  await expect(preparation.getByRole("button", { name: /^学生答卷，/ })).toHaveAttribute("aria-current", "step");
  await expect(page.locator("#primary-navigation")).toBeVisible();

  // 准备与答卷共用考试内导航；新增本场直达入口后，左侧全校业务入口仍应可用。
  await page.locator("#primary-navigation").getByRole("menuitem", { name: "阅卷管理", exact: true }).click();
  await expect(page).toHaveURL(/\/admin\/grading$/);
  await expect(page.locator("#primary-navigation")).toBeVisible();
  await page.locator("#primary-navigation").getByRole("menuitem", { name: "成绩发布", exact: true }).click();
  await expect(page).toHaveURL(/\/admin\/scores$/);
  await expect(page.locator("#primary-navigation")).toBeVisible();
});

test("顶部显示准备与答卷六步入口，内容区仅显示当前任务", async ({ page }) => {
  await installApiMocks(page, { role: "school_admin", initiallyAuthenticated: true });
  await page.goto("/#/admin/exams/exam-created-math/settings", { waitUntil: "domcontentloaded" });

  await expect(page.getByRole("heading", { name: "确认准备完成" })).toBeVisible({ timeout: 60_000 });
  await expect(page.locator(".exam-preparation-nav button > span:last-child")).toHaveText([
    "学生范围", "考试资料", "小题与分值", "答题卡设置", "确认准备完成", "学生答卷"
  ]);
  await expect(page.locator(".exam-preparation-nav .exam-preparation-step-number")).toHaveText(["1", "2", "3", "4", "5", "6"]);
  await expect(page.locator(".exam-setup-questions")).toHaveCount(0);
  await expect(page.locator(".exam-readiness-issues")).toContainText("请上传并确认考试资料");

  await page.locator(".exam-readiness-issues li").filter({ hasText: "上传试卷" }).getByRole("button", { name: "去处理" }).click();
  await expect(page).toHaveURL(/\/admin\/exams\/exam-created-math\/paper$/);

  await page.getByRole("navigation", { name: "考试准备与答卷导入", exact: true }).getByRole("button", { name: /^学生范围，/ }).click();
  await expect(page).toHaveURL(/\/admin\/exams\/exam-created-math\/students$/);
  await expect(page.getByRole("heading", { name: "学生范围" })).toBeVisible();
});

test("没有考试资料时仍可手动配置小题", async ({ page }) => {
  await installApiMocks(page, { role: "school_admin", initiallyAuthenticated: true });
  await page.route("**/api/v1/exams/exam-1/papers", (route) => route.fulfill({ json: { papers: [] } }));
  await page.route("**/api/v1/exams/exam-1/questions", (route) => route.fulfill({ json: { questions: [] } }));
  await page.route("**/api/v1/exams/exam-1/paper-imports", (route) => route.fulfill({ json: { imports: [] } }));

  await page.goto("/#/admin/exams/exam-1/questions", { waitUntil: "domcontentloaded" });

  await expect(page.getByText("尚未上传考试资料", { exact: true })).toBeVisible({ timeout: 30_000 });
  await expect(page.getByText("也可以继续手动添加题目。", { exact: false })).toBeVisible();
  await expect(page.getByRole("button", { name: "新建", exact: true })).toBeEnabled();
});

test("阅卷员无法通过考试工作区深链访问学校管理员环节", async ({ page }) => {
  await installApiMocks(page, { role: "grader", initiallyAuthenticated: true });
  let workspaceReads = 0;
  page.on("request", (request) => { if (/\/api\/v1\/exams\/[^/]+\/workspace$/.test(new URL(request.url()).pathname)) workspaceReads++; });
  await page.goto("/#/admin/exams/exam-1/overview", { waitUntil: "domcontentloaded" });

  await expect(page.getByText("暂时不能使用考试工作区", { exact: true })).toBeVisible();
  await expect(page.getByRole("combobox", { name: "切换考试环节", exact: true })).toHaveCount(0);
  await expect(page.locator(".exam-workspace-canvas")).toHaveCount(0);
  expect(workspaceReads).toBe(0);
});

test("嵌入式考试资料固定当前考试，并直接显示空资料上传入口", async ({ page }) => {
  await installApiMocks(page, { role: "school_admin", initiallyAuthenticated: true });
  let examListRequests = 0;
  page.on("request", (request) => {
    if (new URL(request.url()).pathname === "/api/v1/exams") examListRequests += 1;
  });
  await page.route("**/api/v1/exams/exam-1/papers", (route) => route.fulfill({ json: { papers: [] } }));
  await page.route("**/api/v1/exams/exam-1/questions", (route) => route.fulfill({ json: { questions: [] } }));
  await page.route("**/api/v1/exams/exam-1/paper-imports", (route) => route.fulfill({ json: { imports: [] } }));

  await page.goto("/#/admin/exams/exam-1/paper", { waitUntil: "domcontentloaded" });

  await expect(page.getByRole("heading", { name: "添加试卷资料" })).toBeVisible({ timeout: 30_000 });
  await expect(page.getByText("选择文件或拖到这里", { exact: true })).toBeVisible();
  await expect(page.getByPlaceholder("选择考试")).toHaveCount(0);
  expect(examListRequests).toBe(0);
});

test("同场次学科切换直接使用工作台投影，不拉取全校考试列表", async ({ page }) => {
  await installApiMocks(page, { role: "school_admin", initiallyAuthenticated: true, sessionSubjects: true });
  let examListRequests = 0;
  page.on("request", (request) => {
    if (new URL(request.url()).pathname === "/api/v1/exams") examListRequests += 1;
  });

  await page.goto("/#/admin/exams/exam-1/settings", { waitUntil: "domcontentloaded" });
  await expect(page.getByRole("heading", { name: "2026 春季期中考试" })).toBeVisible();
  await page.getByRole("combobox", { name: "切换考试学科", exact: true }).press("ArrowDown");
  await page.getByTitle("物理 · 100 分").click();
  await expect(page).toHaveURL(/\/admin\/exams\/exam-physics\/settings$/);
  expect(examListRequests).toBe(0);
});
