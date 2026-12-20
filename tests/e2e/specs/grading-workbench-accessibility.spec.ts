import { expect, test } from "@playwright/test";
import { expectNoSeriousAccessibilityViolations } from "../fixtures/accessibility";
import { createGradingWorkbenchMockState, installGradingWorkbenchMocks } from "../fixtures/gradingWorkbenchMocks";

test("阅卷工作台和任务抽屉通过 WCAG 2.1 AA 严重项检查", async ({ page }) => {
  test.setTimeout(120_000);
  await page.emulateMedia({ reducedMotion: "reduce" });
  await installGradingWorkbenchMocks(page, createGradingWorkbenchMockState(1));
  await page.goto("/#/teacher/grading", { waitUntil: "domcontentloaded" });
  // 等到题目和录分控件都加载后再检查，避免只扫描骨架屏。
  await expect(page.getByRole("spinbutton", { name: "最终得分" })).toBeVisible({ timeout: 30_000 });
  await expect(page.locator(".answer-panel")).toContainText("fixture-01");
  await expectNoSeriousAccessibilityViolations(page, "阅卷工作台");

  await page.getByRole("button", { name: "任务", exact: true }).click();
  await expect(page.getByRole("dialog", { name: "阅卷任务", exact: true })).toContainText("fixture-01");
  await expectNoSeriousAccessibilityViolations(page, "任务抽屉");
});
