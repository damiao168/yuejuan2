// @vitest-environment jsdom
import { act, lazy, StrictMode, useEffect, useState, type ComponentType, type ReactNode } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { RouteContent } from "./RouteContent";
import { LoadingState, ErrorState } from "../components/common/PageState";
import { usePageLoading, usePageVisible } from "../components/common/pageReadiness";

vi.mock("antd", async () => {
  const { createElement } = await import("react");
  return {
    Alert: () => createElement("div", { role: "alert" }, "加载失败"), Empty: () => null, Spin: () => createElement("span", { "data-loading-spinner": true }),
    Button: ({ children, onClick }: { children: ReactNode; onClick?: () => void }) => createElement("button", { onClick }, children),
    Result: ({ title, subTitle, extra }: { title: ReactNode; subTitle: ReactNode; extra: ReactNode }) =>
      createElement("section", { role: "alert" }, title, subTitle, extra)
  };
});

function controlledPage(label: string) {
  let resolve!: (module: { default: ComponentType }) => void;
  let reject!: (error: Error) => void;
  const module = new Promise<{ default: ComponentType }>((accept, fail) => { resolve = accept; reject = fail; });
  const Page = lazy(() => module);
  return { Page, resolve: () => resolve({ default: () => <section>{label}</section> }), reject };
}

describe("route content loading continuity", () => {
  let host: HTMLDivElement;
  let root: Root;

  beforeEach(() => {
    Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true });
    host = document.createElement("div");
    document.body.append(host);
    root = createRoot(host);
  });

  afterEach(async () => {
    await act(async () => root.unmount());
    host.remove();
    vi.restoreAllMocks();
  });

  const visibleText = () => host.querySelector(".route-content-stage:not(.route-content-stage-pending)")?.textContent;
  const settle = () => act(async () => { await new Promise(resolve => setTimeout(resolve, 5)); });

  async function render(children: ReactNode, locationKey: string, title = "新栏目", scopeKey = "school:user:permissions:admin") {
    await act(async () => root.render(<RouteContent locationKey={locationKey} title={title} scopeKey={scopeKey}>{children}</RouteContent>));
    await settle();
  }

  it("已显示的草稿立即导航并返回时保留原节点，无需等待下一轮计时器", async () => {
    // 冻结计时器，让输入和导航都发生在首次提交后、下一轮任务前。
    vi.useFakeTimers();
    const next = controlledPage("尚未到达的目标页");
    const show = (path: string, page: ReactNode) => act(async () => {
      root.render(<RouteContent locationKey={path} title="栏目" scopeKey="school:user">{page}</RouteContent>);
    });
    try {
      await show("/edit", <input defaultValue="初始值" />);
      const editor = host.querySelector("input")!;
      editor.value = "尚未保存";
      await show("/next", <next.Page />);
      expect(editor.isConnected).toBe(true);
      expect(editor.closest(".route-content-stage")?.hasAttribute("inert")).toBe(true);
      await show("/edit", <input defaultValue="初始值" />);
      expect(host.querySelector("input")).toBe(editor);
      expect(editor.value).toBe("尚未保存");
    } finally {
      vi.useRealTimers();
      await act(async () => next.resolve());
    }
  });

  it("保留旧页面节点和编辑内容直到新页面就绪，等待期间禁止操作旧页面", async () => {
    const next = controlledPage("新页面");
    await render(<section>旧页面<input defaultValue="原草稿" /></section>, "/old");
    const oldPage = host.querySelector("section");
    const draft = host.querySelector("input")!;
    draft.value = "尚未提交的草稿";

    await render(<next.Page />, "/next", "学生管理");
    expect(host.querySelector("section")).toBe(oldPage);
    expect(draft.value).toBe("尚未提交的草稿");
    expect(host.querySelector(".route-content-stage")?.hasAttribute("inert")).toBe(true);
    expect(host.querySelector(".route-content")?.getAttribute("aria-busy")).toBe("true");
    expect(host.querySelector("output")?.textContent).toBe("正在打开学生管理");
    expect(visibleText()).not.toContain("正在加载页面");

    await act(async () => next.resolve());
    await settle();
    expect(visibleText()).toBe("新页面");
    expect(host.querySelector(".route-content-stage")?.hasAttribute("inert")).toBe(false);
    expect(host.querySelector(".route-content")?.getAttribute("aria-busy")).toBe("false");
    expect(host.querySelector("output")).toBeNull();
  });

  it("首次进入没有旧页面时显示正常加载状态", async () => {
    const first = controlledPage("首个页面");
    await render(<first.Page />, "/first");
    expect(visibleText()).toContain("正在加载页面");
    expect(host.querySelector("output")).toBeNull();
    await act(async () => first.resolve());
    await settle();
    expect(visibleText()).toBe("首个页面");
  });

  it.each([true, false])("快速切换后只显示最新目标，前目标先返回=%s", async (previousResolvesFirst) => {
    const second = controlledPage("第二页");
    const third = controlledPage("第三页");
    await render(<section>第一页</section>, "/first");
    await render(<second.Page />, "/second", "第二页");
    await render(<third.Page />, "/third", "第三页");
    expect(visibleText()).toContain("第一页");
    expect(host.querySelector("output")?.textContent).toBe("正在打开第三页");
    if (previousResolvesFirst) {
      await act(async () => second.resolve());
      expect(visibleText()).toContain("第一页");
      expect(visibleText()).not.toContain("第二页");
    }
    await act(async () => third.resolve());
    await settle();
    expect(visibleText()).toBe("第三页");
    if (!previousResolvesFirst) await act(async () => second.resolve());
    expect(visibleText()).toBe("第三页");
  });

  it("身份或授权作用域变化时立即移除旧数据，即使新页面尚未加载", async () => {
    const next = controlledPage("新作用域页面");
    await render(<section>旧作用域业务数据</section>, "/old");
    await render(<next.Page />, "/next", "新栏目", "school:another-user:permissions:admin");
    expect(visibleText()).not.toContain("旧作用域业务数据");
    expect(visibleText()).toContain("正在加载页面");
    expect(host.querySelector("output")).toBeNull();
    await act(async () => next.resolve());
    await settle();
    expect(visibleText()).toBe("新作用域页面");
  });

  it("模块加载失败进入正常错误边界，后续导航仍能恢复", async () => {
    vi.spyOn(console, "error").mockImplementation(() => undefined);
    const broken = controlledPage("不会显示的页面");
    await render(<section>旧页面</section>, "/old");
    await render(<broken.Page />, "/broken");
    await act(async () => broken.reject(new Error("module unavailable")));
    await settle();
    expect(visibleText()).toContain("页面出现异常");
    expect(visibleText()).not.toContain("旧页面");
    expect(host.querySelector(".route-content-stage")?.hasAttribute("inert")).toBe(false);
    expect(host.querySelector("output")).toBeNull();
    await render(<section>已恢复页面</section>, "/recovered");
    expect(visibleText()).toBe("已恢复页面");
  });

  function dataPage(label: string) {
    let finish!: (failed?: boolean) => void;
    let refresh!: () => void;
    const mounted = vi.fn();
    const Page = () => {
      const [status, setStatus] = useState("loading");
      finish = failed => setStatus(failed ? "error" : "ready");
      refresh = () => setStatus("loading");
      useEffect(() => { mounted(); }, []);
      if (status === "loading") return <LoadingState label={`读取${label}`} />;
      if (status === "error") return <ErrorState message="读取失败" />;
      return <section>{label}<input defaultValue="目标草稿" /></section>;
    };
    return { Page, finish: (failed = false) => finish(failed), refresh: () => refresh(), mounted };
  }

  it("模块加载后立即展示目标页的数据等待，不再把慢请求藏在旧页面后", async () => {
    const data = dataPage("学生数据");
    let finishModule!: () => void;
    const Next = lazy(() => new Promise<{ default: ComponentType }>(resolve => {
      finishModule = () => resolve({ default: data.Page });
    }));
    await render(<section>原页面</section>, "/old");
    await render(<Next />, "/next");
    const candidate = host.querySelector(".route-content-stage-pending");
    expect(visibleText()).toBe("原页面");
    await act(async () => finishModule());
    await settle();
    expect(visibleText()).toContain("读取学生数据");
    expect(host.querySelector(".route-content-stage")).toBe(candidate);
    expect(host.querySelector(".route-content-stage-pending")).toBeNull();
    expect(host.querySelector(".route-content-stage")?.hasAttribute("inert")).toBe(false);
    expect(host.querySelector("output")).toBeNull();
    await act(async () => data.finish());
    await settle();
    expect(visibleText()).toBe("学生数据");
    expect(host.querySelector(".route-content-stage")).toBe(candidate);
    expect(data.mounted).toHaveBeenCalledTimes(1);
    await act(async () => data.refresh());
    await settle();
    expect(visibleText()).toContain("读取学生数据");
    expect(host.textContent).not.toContain("原页面");
  });

  it("目标模块的父子取数及effect取数都在当前页显示加载状态", async () => {
    const child = dataPage("子数据");
    let finishParent!: () => void;
    function Parent() {
      const [ready, setReady] = useState(false);
      finishParent = () => setReady(true);
      return ready ? <child.Page /> : <LoadingState label="父数据" />;
    }
    await render(<section>原页面</section>, "/old");
    await render(<Parent />, "/parent");
    expect(visibleText()).toContain("父数据");
    await act(async () => finishParent());
    await settle();
    expect(visibleText()).toContain("读取子数据");
    await act(async () => child.finish());
    await settle();
    expect(visibleText()).toBe("子数据");

    function EffectLoader() {
      const [loading, setLoading] = useState(false);
      useEffect(() => { setLoading(true); }, []);
      return loading ? <LoadingState /> : <section>取数前一帧</section>;
    }
    await render(<EffectLoader />, "/effect");
    expect(visibleText()).toContain("加载中");
    expect(host.textContent).not.toContain("子数据");
  });

  it("模块加载期间返回旧栏目保留草稿，之后晚到模块不影响显示", async () => {
    const next = controlledPage("下一页");
    await render(<section>原页面<input defaultValue="草稿" /></section>, "/old");
    const input = host.querySelector("input")!;
    input.value = "编辑中";
    await render(<next.Page />, "/next");
    await render(<section>原页面<input defaultValue="草稿" /></section>, "/old");
    expect(host.querySelector("input")).toBe(input);
    expect(input.value).toBe("编辑中");
    expect(host.querySelectorAll(".route-content-stage")).toHaveLength(1);
    await act(async () => next.resolve());
    await settle();
    expect(visibleText()).toBe("原页面");
  });

  it("连续导航即刻显示最新页面等待，旧请求返回不能覆盖当前页面错误", async () => {
    const second = dataPage("第二页");
    const third = dataPage("第三页");
    await render(<section>原页面</section>, "/old");
    await render(<second.Page />, "/second");
    await render(<third.Page />, "/third");
    expect(host.querySelectorAll(".route-content-stage")).toHaveLength(1);
    expect(visibleText()).toContain("读取第三页");
    await act(async () => second.finish());
    await settle();
    expect(visibleText()).toContain("读取第三页");
    await act(async () => third.finish(true));
    await settle();
    expect(visibleText()).toBe("加载失败");
  });

  it("同组件查询变化和普通重渲染保留编辑内容及挂载次数", async () => {
    const mounted = vi.fn();
    function Editor({ query }: { query: string }) {
      useEffect(() => { mounted(); }, []);
      return <section>{query}<input defaultValue="草稿" /></section>;
    }
    await render(<Editor query="甲" />, "/editor?q=a");
    const input = host.querySelector("input")!;
    input.value = "编辑中";
    await render(<Editor query="乙" />, "/editor?q=b");
    await render(<Editor query="丙" />, "/editor?q=b");
    expect(visibleText()).toBe("丙");
    expect(host.querySelector("input")).toBe(input);
    expect(input.value).toBe("编辑中");
    expect(mounted).toHaveBeenCalledTimes(1);
  });

  it("共用考试外壳切换子栏目时立即显示新栏目的加载状态", async () => {
    const data = dataPage("新栏目");
    function Workspace({ next = false }: { next?: boolean }) {
      return next ? <data.Page /> : <section>旧栏目</section>;
    }
    await render(<Workspace />, "/exams/1/students");
    await render(<Workspace next />, "/exams/1/settings");
    expect(visibleText()).toContain("读取新栏目");
    expect(host.textContent).not.toContain("旧栏目");
    await act(async () => data.finish());
    await settle();
    expect(visibleText()).toBe("新栏目");
  });

  it("StrictMode下模块尚未展示不激活浮层，展示后不再等待业务数据", async () => {
    let finishModule!: (module: { default: ComponentType }) => void;
    const visibleStates = vi.fn();
    function Candidate() {
      const visible = usePageVisible();
      usePageLoading(true);
      useEffect(() => { visibleStates(visible); }, [visible]);
      return <section>{visible ? "浮层可见" : "候选隐藏"}</section>;
    }
    const Next = lazy(() => new Promise<{ default: ComponentType }>(resolve => { finishModule = resolve; }));
    await render(<section>原页面</section>, "/old");
    await render(<StrictMode><Next /></StrictMode>, "/next");
    expect(visibleText()).toBe("原页面");
    expect(visibleStates).not.toHaveBeenCalled();
    await act(async () => finishModule({ default: Candidate }));
    await settle();
    expect(visibleStates).toHaveBeenCalledWith(false);
    expect(visibleStates).toHaveBeenLastCalledWith(true);
    expect(visibleText()).toBe("浮层可见");
  });

});
