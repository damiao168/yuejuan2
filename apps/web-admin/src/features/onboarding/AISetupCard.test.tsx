// @vitest-environment jsdom
import { cleanup, render, screen } from "@testing-library/react";
import type { ReactNode } from "react";
import { afterEach, expect, it, vi } from "vitest";
import { AISetupCard } from "./AISetupCard";

vi.mock("antd", () => ({
  Button: ({ children }: { children: ReactNode }) => <button type="button">{children}</button>
}));

afterEach(cleanup);

it.each([["local", "人工阅卷"], ["external", "受管模型 API"]])("将引导模式 %s 显示为 %s", (mode, selected) => {
  const { container } = render(<AISetupCard check={{ key: "ai_mode", title: "AI 阅卷模式", state: "action_required", severity: "recommended", metadata: { mode } }} onNavigate={vi.fn()} />);
  expect(screen.queryByText("本地模型")).toBeNull();
  expect(container.querySelector(".onboarding-mode-list .selected strong")).toBe(screen.getByText(selected));
});
