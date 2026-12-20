// @vitest-environment jsdom
import { act } from "react";
import { createRoot } from "react-dom/client";
import { describe, expect, it, vi } from "vitest";
import { useCaptureMatchActions } from "./useCaptureMatchActions";

const mocks = vi.hoisted(() => ({ merge: vi.fn(), message: { success: vi.fn(), warning: vi.fn(), error: vi.fn() } }));
vi.mock("antd", () => ({ App: { useApp: () => ({ message: mocks.message }) } }));
vi.mock("../../api/capture", () => ({ mergeCaptureSubmissions: mocks.merge }));
vi.mock("../../api/client", () => ({ getUserErrorMessage: (error: unknown, fallback: string) => error instanceof Error ? error.message : fallback }));

describe("合并答卷提交与批次刷新结果", () => {
  it("确认框的旧批次操作不能返回假成功", async () => {
    vi.resetAllMocks(); Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true });
    let actions!: ReturnType<typeof useCaptureMatchActions>;
    const setActioning = vi.fn();
    function Harness({ batch }: { batch: string }) {
      actions = useCaptureMatchActions({ selectedId: batch, loadMatching: vi.fn(), loadDetail: vi.fn(), applyMatchingOrganization: vi.fn(), setActioning });
      return null;
    }
    const root = createRoot(document.createElement("div"));
    await act(async () => root.render(<Harness batch="old" />));
    const confirmOldBatch = actions.mergeSubmissions;
    await act(async () => root.render(<Harness batch="new" />));
    await expect(confirmOldBatch("target", "source")).rejects.toThrow("合并未执行");
    expect(mocks.merge).not.toHaveBeenCalled();
    expect(mocks.message.success).not.toHaveBeenCalled();
    await act(async () => root.unmount());
  });
  it("远端合并失败传回面板；合并成功但刷新失败保留成功事实", async () => {
    vi.resetAllMocks(); Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true });
    const refresh = vi.fn(); const applyMatchingOrganization = vi.fn(); const setActioning = vi.fn();
    let actions!: ReturnType<typeof useCaptureMatchActions>;
    function Harness() {
      actions = useCaptureMatchActions({ selectedId: "batch", loadMatching: vi.fn(), loadDetail: refresh, applyMatchingOrganization, setActioning });
      return null;
    }
    const root = createRoot(document.createElement("div"));
    await act(async () => root.render(<Harness />));
    mocks.merge.mockRejectedValueOnce(new Error("合并冲突"));
    await expect(actions.mergeSubmissions("target", "source")).rejects.toThrow("合并冲突");
    expect(applyMatchingOrganization).not.toHaveBeenCalled(); expect(setActioning).toHaveBeenLastCalledWith(false);
    const saved = { submissions: [{ id: "target" }] }; mocks.merge.mockResolvedValueOnce(saved);
    refresh.mockRejectedValueOnce(new Error("网络中断"));
    await expect(actions.mergeSubmissions("target", "source")).resolves.toBeUndefined();
    expect(applyMatchingOrganization).toHaveBeenCalledWith("batch", saved);
    expect(mocks.message.warning).toHaveBeenCalledWith("答卷已合并；批次刷新失败，请刷新查看最新页面。网络中断");
    await act(async () => root.unmount());
  });
});
