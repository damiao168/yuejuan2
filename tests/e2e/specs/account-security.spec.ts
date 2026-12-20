import { expect, test } from "@playwright/test";
import { installApiMocks } from "../fixtures/apiMocks";

test("安全活动合并设备名称并精简侧栏品牌区", async ({ page }) => {
  const authenticatorRequests: string[] = [];
  page.on("request", (request) => {
    if (/\/auth\/(?:mfa|step-up)(?:\/|$)/.test(new URL(request.url()).pathname)) authenticatorRequests.push(request.url());
  });
  await installApiMocks(page, { role: "school_admin", initiallyAuthenticated: true });

  await page.goto("/#/admin/account/sessions", { waitUntil: "domcontentloaded" });

  await expect(page.getByRole("heading", { name: "账户安全" })).toBeVisible({ timeout: 30_000 });
  await expect(page.getByRole("heading", { name: "安全活动" })).toBeVisible();
  await expect(page.getByRole("heading", { name: "登录设备" })).toHaveCount(0);
  await expect(page.getByText(/身份验证器|验证器动态码|重新生成恢复码/)).toHaveCount(0);
  await expect(page.getByRole("heading", { name: "修改密码" })).toBeVisible();
  await page.getByRole("button", { name: "刷新", exact: true }).click();
  await expect(page.getByRole("heading", { name: "安全活动" })).toBeVisible();
  expect(authenticatorRequests).toEqual([]);
  const expandActivity = page.getByRole("button", { name: "展开安全活动" });
  await expect(expandActivity).toHaveAttribute("aria-expanded", "false");
  await expect(page.locator("#account-security-activity-details")).toBeHidden();
  await expandActivity.click();
  await expect(page.getByRole("button", { name: "收起安全活动" })).toHaveAttribute("aria-expanded", "true");
  await expect(page.getByRole("heading", { name: /办公室 Windows 电脑/ })).toBeVisible();
  await expect(page.getByRole("heading", { name: /教务处平板/ })).toBeVisible();

  const brand = page.getByRole("button", { name: "返回管理端工作台" });
  await expect(brand).toHaveText("EduGrade");
  const toggle = page.getByRole("button", { name: "收起导航" });
  const [brandBox, toggleBox] = await Promise.all([brand.boundingBox(), toggle.boundingBox()]);
  expect(brandBox).not.toBeNull();
  expect(toggleBox).not.toBeNull();
  expect(Math.abs((brandBox!.y + brandBox!.height / 2) - (toggleBox!.y + toggleBox!.height / 2))).toBeLessThanOrEqual(1);
});

test("操作时收到会话撤销响应会要求重登，并回到账户安全深链", async ({ page }) => {
  // 冷启动还需加载登录和账户两个路由，预留整条链路的时间，各步骤仍使用原断言期限。
  test.setTimeout(60_000);
  await installApiMocks(page, { role: "school_admin", initiallyAuthenticated: true });
  let revoked = false;
  await page.route("**/api/v1/auth/security-events", (route) => revoked
    ? route.fulfill({ status: 401, json: { error: { code: "unauthenticated" } } })
    : route.fallback());
  await page.route("**/api/v1/auth/login", (route) => {
    revoked = false;
    return route.fallback();
  });

  await page.goto("/admin/account/sessions?from=security");
  const accountSecurity = page.getByRole("heading", { name: "账户安全" });
  await expect(accountSecurity).toBeVisible({ timeout: 30_000 });
  const refresh = page.getByRole("button", { name: "刷新", exact: true });
  await expect(refresh).toBeEnabled();
  const deepLink = page.url();

  // 页面已经带有效身份加载。撤销在下一次真实页面操作时生效。
  revoked = true;
  await refresh.click();
  await expect(page.getByText("登录状态已失效，请重新登录")).toBeVisible();
  await expect(accountSecurity).toHaveCount(0);
  await expect(page).toHaveURL(deepLink);

  await page.getByLabel("学校代码").fill("demo-school");
  await page.getByLabel("账号", { exact: true }).fill("school_admin");
  await page.getByLabel("密码", { exact: true }).fill("synthetic-test-password");
  await page.getByRole("button", { name: "登录", exact: true }).click();
  await expect(accountSecurity).toBeVisible();
  await expect(page).toHaveURL(deepLink);
});

for (const { role, experience } of [
  { role: "platform_admin", experience: "admin" },
  { role: "teacher", experience: "teacher" },
  { role: "grader", experience: "teacher" },
  { role: "arbitrator", experience: "teacher" }
] as const) {
  test(`${role} 的安全活动默认收起且可以展开和收起`, async ({ page }) => {
    await installApiMocks(page, { role, initiallyAuthenticated: true });
    await page.goto(`/#/${experience}/account/sessions`, { waitUntil: "domcontentloaded" });

    await expect(page.getByRole("heading", { name: "安全活动" })).toBeVisible({ timeout: 30_000 });
    const expandActivity = page.getByRole("button", { name: "展开安全活动" });
    await expect(expandActivity).toHaveAttribute("aria-expanded", "false");
    await expect(page.locator("#account-security-activity-details")).toBeHidden();
    await expandActivity.click();
    const collapseActivity = page.getByRole("button", { name: "收起安全活动" });
    await expect(collapseActivity).toHaveAttribute("aria-expanded", "true");
    await expect(page.getByRole("heading", { name: /办公室 Windows 电脑/ })).toBeVisible();
    await collapseActivity.click();
    await expect(expandActivity).toHaveAttribute("aria-expanded", "false");
    await expect(page.locator("#account-security-activity-details")).toBeHidden();
  });
}
