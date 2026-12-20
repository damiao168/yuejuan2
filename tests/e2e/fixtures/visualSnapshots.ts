// Linux CI 使用固定的 Playwright 镜像和字体。Windows 继续比较自己的截图，其他环境只检查布局并附截图。
export const hasVisualSnapshotBaseline =
  process.platform === "win32" || (process.platform === "linux" && Boolean(process.env.CI));
