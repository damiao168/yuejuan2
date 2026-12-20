export const colorTokens = {
  action: "var(--eg-color-action)",
  success: "var(--eg-color-success)",
  warning: "var(--eg-color-warning)",
  danger: "var(--eg-color-danger)",
  muted: "var(--eg-color-muted)",
  text: "var(--eg-color-text)",
  border: "var(--eg-color-border)",
  surface: "var(--eg-color-surface)"
} as const;

// Ant Design 用色值推导悬停和背景色。修改此处时同步更新 tokens.css，由令牌测试核对两处值。
export const componentColorValues = {
  action: "#1677ff",
  successAccent: "#52c41a",
  warning: "#ad6800",
  danger: "#c9363e",
  info: "#13c2c2"
} as const;
