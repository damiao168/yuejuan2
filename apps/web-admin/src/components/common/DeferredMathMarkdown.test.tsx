// @vitest-environment jsdom
import { act, cleanup, render, screen } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { DeferredMathMarkdown } from "./DeferredMathMarkdown";

const katexLoad = vi.hoisted(() => {
  let reject!: (error: Error) => void;
  const module = new Promise<never>((_resolve, rejectModule) => { reject = rejectModule; });
  return { started: vi.fn(), module, reject };
});

vi.mock("./mathMarkdownKatex", () => {
  katexLoad.started();
  return katexLoad.module;
});

afterEach(cleanup);

it("纯文本和 Markdown 代码示例无需 KaTeX，公式库加载失败时保留源文稿", async () => {
  const plain = render(<DeferredMathMarkdown>冻结参考答案。</DeferredMathMarkdown>);
  expect(plain.container.querySelector("p")?.textContent).toBe("冻结参考答案。");
  expect(screen.queryByText("正在加载排版…")).toBeNull();
  expect(katexLoad.started).not.toHaveBeenCalled();
  plain.unmount();

  const markdown = "**说明**\n\n`$x_1$`；[材料](https://example.test/$y_2$)";
  const view = render(<DeferredMathMarkdown>{markdown}</DeferredMathMarkdown>);
  await screen.findByText("说明", { selector: "strong" }, { timeout: 4_000 });
  expect(screen.getByText("$x_1$", { selector: "code" })).toBeTruthy();
  expect(screen.queryByText("正在加载排版…")).toBeNull();
  expect(katexLoad.started).not.toHaveBeenCalled();

  const formula = "作答 $x_1$";
  view.rerender(<DeferredMathMarkdown>{formula}</DeferredMathMarkdown>);
  expect(screen.getByText(formula)).toBeTruthy();
  expect(screen.getByRole("status").textContent).toBe("正在加载排版…");
  await vi.waitFor(() => expect(katexLoad.started).toHaveBeenCalledTimes(1));

  // 共享的公式块还在加载时切题，失败只能回写仍在使用该块的内容。
  const other = render(<DeferredMathMarkdown>旧题 $y_2$</DeferredMathMarkdown>);
  other.rerender(<DeferredMathMarkdown>**当前题目**</DeferredMathMarkdown>);
  await screen.findByText("当前题目", { selector: "strong" });
  await act(async () => { katexLoad.reject(new Error("模拟公式文件不可用")); });

  expect((await screen.findByRole("alert")).textContent).toBe("排版加载失败，已显示原文。");
  expect(screen.getByText(formula)).toBeTruthy();
  expect(screen.getByText("当前题目", { selector: "strong" })).toBeTruthy();
  expect(screen.queryByText("旧题 $y_2$")).toBeNull();
  expect(screen.queryByText("正在加载排版…")).toBeNull();
}, 10_000);
