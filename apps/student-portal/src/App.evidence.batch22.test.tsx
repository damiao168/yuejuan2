import { fireEvent, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import App from "./App";
import { installApi, jsonResponse, makeQuestion, makeResult, resultRoute } from "./test/studentAppBatch8Fixtures";

beforeEach(() => {
  window.location.hash = "/exams/exam-1";
  window.sessionStorage.clear();
});
afterEach(() => vi.unstubAllGlobals());

describe("题目与批注的发布版本核对", () => {
  it.each([
    { name: "批注版本冲突不能继续显示成功返回的题目", questionError: undefined },
    { name: "题目普通失败不能掩盖批注版本冲突", questionError: "unavailable" }
  ])("$name", async ({ questionError }) => {
    const result = makeResult();
    installApi((call) => {
      if (call.url.pathname.endsWith("question-1/annotations")) {
        return jsonResponse({ error: { code: "student_release_changed" } }, 409);
      }
      if (call.url.pathname.endsWith("questions/question-1") && questionError) {
        return jsonResponse({ error: { code: questionError } }, 503);
      }
      return resultRoute(call, result);
    });
    render(<App />);
    fireEvent.click((await screen.findByLabelText(/^第 1 题，/)).closest("tr")!.querySelector<HTMLButtonElement>("button.text-button")!);
    await screen.findByText("学校已更新当前成绩。原版本草稿已保留，请查看当前成绩并重新核对题目后再申请复核。");
    expect(screen.queryByRole("textbox", { name: "具体说明" })).toBeNull();
    expect(screen.queryByRole("button", { name: "重新登录" })).toBeNull();
  });

  it("题目换版与批注401同时返回时，失效会话退出成绩和复核页面", async () => {
    installApi((call) => {
      if (call.url.pathname.endsWith("question-1/annotations")) return jsonResponse({ error: { code: "unauthenticated" } }, 401);
      if (call.url.pathname.endsWith("questions/question-1")) return jsonResponse({ error: { code: "student_release_changed" } }, 409);
      return resultRoute(call, makeResult());
    });
    render(<App />);
    fireEvent.click((await screen.findByLabelText(/^第 1 题，/)).closest("tr")!.querySelector<HTMLButtonElement>("button.text-button")!);
    await screen.findByText("登录状态已失效，请重新登录");
    expect(screen.queryByLabelText(/^第 1 题，/)).toBeNull();
    expect(screen.queryByRole("textbox", { name: "具体说明" })).toBeNull();
  });

  it("返回其他题目的详情时不显示或提交该题证据", async () => {
    const result = makeResult();
    installApi((call) => {
      if (call.url.pathname.endsWith("questions/question-1")) {
        return jsonResponse({ question: makeQuestion({ question_id: "question-2", stem: "不应显示的另一题题干" }) });
      }
      return resultRoute(call, result);
    });
    render(<App />);
    fireEvent.click((await screen.findByLabelText(/^第 1 题，/)).closest("tr")!.querySelector<HTMLButtonElement>("button.text-button")!);
    await screen.findByText("暂时无法连接服务，请稍后重试。");
    expect(screen.queryByText("不应显示的另一题题干")).toBeNull();
    expect(screen.queryByRole("textbox", { name: "具体说明" })).toBeNull();
  });
});
