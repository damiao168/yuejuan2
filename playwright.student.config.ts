import { defineConfig } from "@playwright/test";
import adminConfig from "./playwright.config";

const studentURL = "http://127.0.0.1:5174";
const loginURL = "http://127.0.0.1:5173";

// 使用两端默认开发端口，学生过期后可走实际统一登录页并返回原考试。
export default defineConfig({
  ...adminConfig,
  testDir: "./tests/e2e/student",
  reporter: [
    ["list"],
    ["html", { outputFolder: "output/playwright/student-report", open: "never" }]
  ],
  outputDir: "output/playwright/student-test-results",
  use: { ...adminConfig.use, baseURL: studentURL },
  webServer: [
    {
      command: "npm --workspace apps/student-portal run dev -- --port 5174 --strictPort",
      url: studentURL,
      timeout: 120_000
    },
    {
      command: "npm --workspace apps/web-admin run dev -- --port 5173 --strictPort",
      url: loginURL,
      timeout: 120_000
    }
  ]
});
