// @vitest-environment jsdom
import { act, type ReactNode } from "react";
import { createRoot, type Root } from "react-dom/client";
import { fireEvent } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { CapturePage, MatchingQueue } from "../../api/capture";
import { MatchingWorkspace } from "./MatchingWorkspace";

const mocks = vi.hoisted(() => ({ confirm: vi.fn(), merge: vi.fn(), preview: vi.fn(), pages: vi.fn(), candidates: vi.fn() }));
vi.mock("antd", () => ({
  App: { useApp: () => ({ modal: { confirm: mocks.confirm } }) },
  Alert: ({ message }: { message: ReactNode }) => <div role="alert">{message}</div>,
  Button: ({ children, onClick, disabled }: { children: ReactNode; onClick?: () => void; disabled?: boolean }) => <button type="button" disabled={disabled} onClick={onClick}>{children}</button>,
  Empty: ({ description }: { description: string }) => <p>{description}</p>,
  InputNumber: () => null,
  Select: ({ value, options, onChange, placeholder, disabled, onOpenChange, onSearch, popupRender }: {
    value?: string; options: { value: string; label: string }[]; onChange: (value: string) => void; placeholder: string;
    disabled?: boolean; onOpenChange?: (open: boolean) => void; onSearch?: (term: string) => void;
    popupRender?: (menu: ReactNode) => ReactNode;
  }) => <>
    <select aria-label={placeholder} value={value ?? ""} disabled={disabled} onChange={(event) => onChange(event.target.value)}><option value="">请选择</option>{options.map((option) => <option key={option.value} value={option.value}>{option.label}</option>)}</select>
    {onOpenChange ? <button type="button" onClick={() => onOpenChange(true)}>打开学生候选</button> : null}
    {onSearch ? <input aria-label="查找学生候选" onChange={event => onSearch(event.target.value)} /> : null}
    {popupRender?.(null)}
  </>,
  Space: ({ children, "aria-label": label }: { children: ReactNode; "aria-label"?: string }) => <div aria-label={label}>{children}</div>,
  Tag: ({ children }: { children: ReactNode }) => <span>{children}</span>,
}));
vi.mock("../../api/client", () => ({ getUserErrorMessage: (error: unknown, fallback: string) => error instanceof Error ? error.message : fallback }));
vi.mock("../../api/capture", () => ({ listCaptureBatchPages: mocks.pages, listMatchingCandidates: mocks.candidates }));

function queue(): MatchingQueue {
  return {
    batch_id: "batch", exam_id: "exam",
    candidates: [{ id: "student-a", name: "张同学", student_no: "001", class_id: "class", class_name: "高一一班" }, { id: "student-b", name: "李同学", student_no: "002", class_id: "class", class_name: "高一一班" }],
    submissions: ["a", "b", "c"].map((id, index) => ({ id, student_id: index === 0 ? "student-a" : index === 1 ? "student-b" : undefined, identity_status: index < 2 ? "matched" : "unassigned", identity_revision: 1, identity_evidence: {}, pages: [{ id: `page-${id}`, sequence_no: index + 1, status: "normalized", assigned_page_no: 1, revision: 1 }] })),
  } as MatchingQueue;
}

describe("合并答卷对象核对", () => {
  let root: Root;
  let host: HTMLDivElement;
  let current = queue();
  beforeEach(() => {
    vi.resetAllMocks(); mocks.merge.mockResolvedValue(undefined); current = queue();
    Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true });
    host = document.createElement("div"); document.body.append(host); root = createRoot(host);
  });
  afterEach(async () => { await act(async () => root.unmount()); host.remove(); });
  async function render(canManage = true, actioning = false) {
    await act(async () => root.render(<MatchingWorkspace queue={current} canManage={canManage} actioning={actioning} onPreview={mocks.preview} onConfirmStudent={vi.fn()} onUnknown={vi.fn()} onConfirmPage={vi.fn()} onMerge={mocks.merge} />));
  }
  function button(text: string) { const found = [...host.querySelectorAll<HTMLButtonElement>("button")].find((item) => item.textContent === text); expect(found).toBeDefined(); return found!; }
  async function chooseTarget(id: string) {
    const input = host.querySelector<HTMLSelectElement>('[aria-label="合并到其他答卷"]')!;
    await act(async () => { input.value = id; input.dispatchEvent(new Event("change", { bubbles: true })); });
  }

  it("过滤当前答卷后目标编号与左栏一致，可查看目标页，确认框明确来源和目标", async () => {
    await render();
    const input = host.querySelector<HTMLSelectElement>('[aria-label="合并到其他答卷"]')!;
    expect(input.options[1].textContent).toBe("答卷 2 · 李同学 · 002 · 1 页");
    await chooseTarget("b");
    await act(async () => button("查看目标第 1 页").click());
    expect(mocks.preview).toHaveBeenCalledWith(current.submissions[1].pages[0]);
    await act(async () => button("合并").click());
    expect(mocks.merge).not.toHaveBeenCalled();
    const options = mocks.confirm.mock.calls[0][0] as { content: ReactNode; onOk: () => Promise<void> };
    const confirmation = document.createElement("div"); const confirmationRoot = createRoot(confirmation);
    await act(async () => confirmationRoot.render(options.content));
    expect(confirmation.textContent).toContain("来源：答卷 1 · 张同学 · 001 · 1 页");
    expect(confirmation.textContent).toContain("目标：答卷 2 · 李同学 · 002 · 1 页");
    await act(async () => options.onOk());
    expect(mocks.merge).toHaveBeenCalledWith("b", "a");
    expect(host.querySelector('[role="alert"]')?.textContent).toContain("已将答卷 1");
    await act(async () => confirmationRoot.unmount());
    current = { ...current, submissions: current.submissions.slice(1) }; await render();
    expect(host.querySelector(".matching-submissions strong")?.textContent).toBe("答卷");
    expect([...host.querySelectorAll(".capture-batch-row strong")].map((item) => item.textContent)).toEqual(["答卷 2", "答卷 3"]);
  });

  it("合并失败保留对象并显示失败，切换答卷清除上次合并目标", async () => {
    await render(); await chooseTarget("b");
    mocks.merge.mockRejectedValueOnce(new Error("目标答卷已变化，请重新核对"));
    await act(async () => button("合并").click());
    await act(async () => mocks.confirm.mock.calls[0][0].onOk());
    expect(host.querySelector('[role="alert"]')?.textContent).toContain("目标答卷已变化");
    expect(host.querySelector(".capture-batch-row.active strong")?.textContent).toBe("答卷 1");
    await act(async () => host.querySelectorAll<HTMLButtonElement>(".capture-batch-row")[2].click());
    expect(host.querySelector<HTMLSelectElement>('[aria-label="合并到其他答卷"]')?.value).toBe("");
    expect(button("合并").disabled).toBe(true);
  });

  it("有界工作区只读选定答卷，合并目标拥有独立的页游标", async () => {
    current = { ...current, pagination: { nextCursor: "next", revision: 0 } };
    mocks.pages.mockImplementation(async (_batch, filter) => ({
      pages: [{
        id: `page-${filter.submission_id}-${filter.cursor || "first"}`, capture_batch_id: "batch",
        submission_id: filter.submission_id, assigned_page_no: filter.cursor ? 2 : 1,
        sequence_no: filter.cursor ? 2 : 1, status: "ready", revision: 1, page_identity: {},
      } as CapturePage],
      next_cursor: filter.cursor ? "" : `next-${filter.submission_id}`, has_more: !filter.cursor,
    }));
    await render();
    expect(mocks.pages.mock.calls.map(call => call[1].submission_id)).toEqual(["a"]);
    expect(mocks.candidates).not.toHaveBeenCalled();
    await chooseTarget("b");
    expect(mocks.pages.mock.calls.map(call => [call[1].submission_id, call[1].cursor])).toEqual([["a", ""], ["b", ""]]);
    const next = (panel: string) => Array.from(host.querySelectorAll<HTMLButtonElement>(`[aria-label="${panel}分页"] button`))
      .find(item => item.textContent === "下一页")!;
    await act(async () => next("合并目标页面").click());
    expect(mocks.pages.mock.lastCall?.[1]).toMatchObject({ submission_id: "b", cursor: "next-b", limit: 20 });
    await act(async () => next("当前答卷页面").click());
    expect(mocks.pages.mock.lastCall?.[1]).toMatchObject({ submission_id: "a", cursor: "next-a", limit: 20 });
    await act(async () => button("查看目标第 2 页").click());
    expect(mocks.preview).toHaveBeenCalledWith(expect.objectContaining({ submission_id: "b", assigned_page_no: 2 }));
  });

  it("候选搜索从服务器取当前答卷的冻结名册，换词从第一页读", async () => {
    current = { ...current, pagination: { nextCursor: "", revision: 0 } };
    mocks.pages.mockResolvedValue({ pages: [], next_cursor: "", has_more: false });
    mocks.candidates.mockImplementation(async (_batch, filter) => ({
      exam_id: "exam", candidates: filter.search ? [{ id: "student-c", name: "陈同学", student_no: "009", class_name: "高一一班", class_id: "class" }] : [],
      next_cursor: !filter.search && !filter.cursor ? "next-candidates" : "", has_more: !filter.search && !filter.cursor,
    }));
    await render();
    expect(mocks.candidates).not.toHaveBeenCalled();
    await act(async () => button("打开学生候选").click());
    expect(mocks.candidates.mock.lastCall?.[1]).toMatchObject({ submission_id: "a", search: "", limit: 20, cursor: "" });
    await act(async () => button("下一页").click());
    expect(mocks.candidates.mock.lastCall?.[1]).toMatchObject({ cursor: "next-candidates" });
    await act(async () => { fireEvent.change(host.querySelector('[aria-label="查找学生候选"]')!, { target: { value: "009" } }); });
    expect(mocks.candidates.mock.lastCall?.[1]).toMatchObject({ submission_id: "a", search: "009", cursor: "" });
    expect(host.querySelector('[aria-label="按姓名或学号查找"]')?.textContent).toContain("陈同学 · 009");
  });

  it.each([[false, false], [true, true]])("权限或处理中状态禁止合并", async (canManage, actioning) => {
    await render(); await chooseTarget("b"); await render(canManage, actioning);
    expect(button("合并").disabled).toBe(true);
    await act(async () => button("合并").click()); expect(mocks.confirm).not.toHaveBeenCalled();
  });
});
