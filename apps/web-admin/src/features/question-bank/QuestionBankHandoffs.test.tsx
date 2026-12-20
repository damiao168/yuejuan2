// @vitest-environment jsdom
import { act, type ReactNode } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import type { SessionUser } from "../../auth/session";
import { QuestionBankHandoffs } from "./QuestionBankHandoffs";

const search = vi.hoisted(() => vi.fn());
vi.mock("../../api/questionBank", () => ({ questionBankApi: { searchQuestionBankItems: search } }));
vi.mock("antd", () => ({ Button: ({ children, onClick, disabled }: { children: ReactNode; onClick?: () => void; disabled?: boolean }) => <button onClick={onClick} disabled={disabled}>{children}</button>, Space: ({ children }: { children: ReactNode }) => <div>{children}</div> }));
vi.mock("../../components/common/PageState", () => ({ ErrorState: ({ message, onRetry }: { message: string; onRetry: () => void }) => <div role="alert">{message}<button onClick={onRetry}>重试</button></div> }));
let host: HTMLDivElement; let root: Root;
const user = { id: "reviewer", tenant: "school", permissions: ["question_bank:read", "question_bank:review", "question_bank:publish"] } as SessionUser;
beforeEach(() => {
  search.mockReset(); Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true });
  host = document.createElement("div"); document.body.append(host); root = createRoot(host);
  search.mockResolvedValue({ total: 1, items: [{ item: { id: "item", bank_id: "bank", item_code: "Q1" }, version: { id: "version", stem: "待审核的题干" } }] });
});
afterEach(async () => { await act(async () => root.unmount()); host.remove(); });

async function click(label: string) {
  const button = [...host.querySelectorAll("button")].find(candidate => candidate.textContent === label);
  expect(button).toBeDefined();
  expect(button?.disabled).toBe(false);
  await act(async () => button?.click());
}

function handoffPage(stem: string, id: string, nextCursor?: string) {
  return { total: 15, next_cursor: nextCursor, items: [{ item: { id, bank_id: "bank", item_code: "Q1" }, version: { id: `version-${id}`, stem } }] };
}

it("待办自动读取当前职责范围并直达确切版本，发布待办独立查询", async () => {
  const navigate = vi.fn();
  await act(async () => root.render(<QuestionBankHandoffs user={user} onNavigate={navigate} />));
  expect(search).toHaveBeenLastCalledWith(expect.objectContaining({ query: { pending_action: "review", limit: 5, cursor: "start" } }));
  await click("待审核的题干");
  expect(navigate).toHaveBeenCalledWith("/question-bank?bank=bank&item=item&version=version");
  await click("待我发布");
  expect(search).toHaveBeenLastCalledWith(expect.objectContaining({ query: { pending_action: "publish", limit: 5, cursor: "start" } }));
});

it("审核待办跟随服务端游标，回退请求前一页入口，切换发布时从首页读取", async () => {
  const navigate = vi.fn();
  const second = handoffPage("第二页题干", "second", "next-C");
  search.mockResolvedValueOnce(handoffPage("第一页题干", "first", "next+B/"))
    .mockResolvedValueOnce(second)
    .mockResolvedValueOnce({ ...handoffPage("第三页题干", "third"), total: 400 })
    .mockResolvedValueOnce(second);
  await act(async () => root.render(<QuestionBankHandoffs user={user} onNavigate={navigate} />));
  await click("下一页");
  expect(search).toHaveBeenLastCalledWith(expect.objectContaining({ query: { pending_action: "review", limit: 5, cursor: "next+B/" } }));
  await click("下一页");
  expect(search).toHaveBeenLastCalledWith(expect.objectContaining({ query: { pending_action: "review", limit: 5, cursor: "next-C" } }));
  expect([...host.querySelectorAll("button")].find(button => button.textContent === "下一页")?.disabled).toBe(true);
  await click("第三页题干");
  expect(navigate).toHaveBeenCalledWith("/question-bank?bank=bank&item=third&version=version-third");
  await click("上一页");
  expect(search).toHaveBeenLastCalledWith(expect.objectContaining({ query: { pending_action: "review", limit: 5, cursor: "next+B/" } }));
  expect(host.textContent).toContain("第二页题干");
  await click("待我发布");
  expect(search).toHaveBeenLastCalledWith(expect.objectContaining({ query: { pending_action: "publish", limit: 5, cursor: "start" } }));
});

it("翻页失败后重试同一游标", async () => {
  search.mockResolvedValueOnce(handoffPage("第一页题干", "first", "next-page"))
    .mockRejectedValueOnce(new Error("query failed"))
    .mockResolvedValueOnce(handoffPage("重新读取的第二页", "second"));
  await act(async () => root.render(<QuestionBankHandoffs user={user} onNavigate={vi.fn()} />));
  await click("下一页");
  expect(host.querySelector("[role='alert']")).not.toBeNull();
  expect(host.textContent).not.toContain("第一页题干");
  await click("重试");
  expect(search).toHaveBeenLastCalledWith(expect.objectContaining({ query: { pending_action: "review", limit: 5, cursor: "next-page" } }));
  expect(host.textContent).toContain("重新读取的第二页");
});

it.each([
  { scopeChange: "换账号", changedUser: { ...user, id: "new-actor" } },
  { scopeChange: "同账号学校范围变化", changedUser: { ...user, organizationScope: { resolved: true, tenantWide: false, schoolIds: ["another-school"], gradeIds: [], classIds: [] } } }
])("只有读权限不查询工作待办；$scopeChange 后旧查询不能回填", async ({ changedUser }) => {
  const navigate = vi.fn();
  await act(async () => root.render(<QuestionBankHandoffs user={{ ...user, permissions: ["question_bank:read"] }} onNavigate={navigate} />));
  expect(search).not.toHaveBeenCalled();
  let complete!: (value: unknown) => void;
  search.mockResolvedValueOnce(handoffPage("旧账号的首页", "old-first", "other-account-cursor"))
    .mockImplementationOnce(() => new Promise(resolve => { complete = resolve; }));
  await act(async () => root.render(<QuestionBankHandoffs user={user} onNavigate={navigate} />));
  await click("下一页");
  const signal = search.mock.calls[1][0].signal;
  await act(async () => root.render(<QuestionBankHandoffs user={changedUser} onNavigate={navigate} />));
  expect(search).toHaveBeenLastCalledWith(expect.objectContaining({ query: { pending_action: "review", limit: 5, cursor: "start" } }));
  await act(async () => complete({ total: 1, items: [{ item: { id: "old" }, version: { id: "old", stem: "旧账号题干" } }] }));
  expect(signal.aborted).toBe(true); expect(host.textContent).not.toContain("旧账号题干");
});
it("当前账号只剩发布权限时自动切换待办，已加载的审核题目不残留", async () => {
  await act(async () => root.render(<QuestionBankHandoffs user={user} onNavigate={vi.fn()} />));
  search.mockResolvedValueOnce({ total: 1, items: [{ item: { id: "published-item", bank_id: "bank" }, version: { id: "to-publish", stem: "等待发布题目" } }] });
  await act(async () => root.render(<QuestionBankHandoffs user={{ ...user, permissions: ["question_bank:read", "question_bank:publish"] }} onNavigate={vi.fn()} />));
  expect(search).toHaveBeenLastCalledWith(expect.objectContaining({ query: { pending_action: "publish", limit: 5, cursor: "start" } }));
  expect(host.textContent).not.toContain("待审核的题干"); expect(host.textContent).toContain("等待发布题目");
});
