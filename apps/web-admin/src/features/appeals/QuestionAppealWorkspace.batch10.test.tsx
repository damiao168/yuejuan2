// @vitest-environment jsdom
import { act, type ChangeEvent, type ReactNode } from "react";
import { notifyManager, QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { PublishedQuestionAppeal, PublishedQuestionAppealContext } from "../../api/questionAppeals";
import type { ManagedUser } from "../../api/users";
import { QuestionAppealWorkspace } from "./QuestionAppealWorkspace";
import { ApiClientError } from "../../api/client";
import { PageReadinessContext, PageVisibilityContext } from "../../components/common/pageReadiness";
import { setBusinessCommandScope } from "../../api/businessCommand";
import { AuthProvider } from "../../auth/AuthContext";
import type { SessionUser } from "../../auth/session";
import * as opinionDraft from "../../auth/reviewOpinionDraft";
import { clearAllReviewDraftFallbacks } from "../../auth/reviewDraftFallback";

const mocks = vi.hoisted(() => ({
  list: vi.fn(), context: vi.fn(), image: vi.fn(), users: vi.fn(), assign: vi.fn(), restart: vi.fn(), decide: vi.fn(), opinion: vi.fn(), resolve: vi.fn(), jobs: vi.fn(), confirm: vi.fn(), changed: vi.fn(),
  students: vi.fn(), createURL: vi.fn(), revokeURL: vi.fn(), controls: new Map<string, Record<string, unknown>>()
}));
const NativeURL = globalThis.URL;
vi.mock("../../api/questionAppeals", () => ({ listQuestionAppeals: mocks.list, getQuestionAppealContext: mocks.context, getQuestionAppealAnswerImage: mocks.image, startQuestionAppealReview: mocks.assign, restartQuestionAppealReview: mocks.restart, decideQuestionAppeal: mocks.decide, submitQuestionAppealReviewOpinion: mocks.opinion, resolveQuestionAppeal: mocks.resolve }));
vi.mock("../../api/users", () => ({ listManagedUsers: mocks.users }));
vi.mock("../../api/org", () => ({ listStudents: mocks.students }));
vi.mock("../../api/scoreReleases", () => ({ listRegradeJobs: mocks.jobs }));
vi.mock("../../router/useUnsavedChangesGuard", () => ({ useUnsavedChangesGuard: vi.fn() }));
vi.mock("./QuestionAppealRegradeLaunch", () => ({ QuestionAppealRegradeLaunch: () => null }));
vi.mock("antd", async () => {
  const React = await vi.importActual<typeof import("react")>("react");
  const Text = ({ children }: { children: ReactNode }) => React.createElement("span", null, children);
  const List = Object.assign(({ dataSource, renderItem, className }: { dataSource: Array<Record<string, unknown>>; renderItem: (item: Record<string, unknown>) => ReactNode; className?: string }) => React.createElement("div", { className }, dataSource.map((item, index) => React.createElement("div", { key: String(item.id ?? item.key ?? index), "data-item-key": String(item.key ?? item.id ?? index) }, renderItem(item)))), {
    Item: ({ children, actions, className }: { children: ReactNode; actions?: ReactNode[]; className?: string }) => React.createElement("article", { className }, children, actions)
  });
  const Empty = Object.assign(({ description }: { description: string }) => React.createElement("div", null, description), { PRESENTED_IMAGE_SIMPLE: "simple" });
  return {
    List, Empty, Typography: { Text, Paragraph: Text }, App: { useApp: () => ({ modal: { confirm: mocks.confirm } }) },
    Alert: ({ message, description, action }: { message: string; description?: string; action?: ReactNode }) => React.createElement("div", { "data-alert": message }, message, description, action),
    Button: (props: Record<string, unknown>) => { mocks.controls.set(String(props.children), props); return React.createElement("button", { disabled: Boolean(props.disabled), onClick: props.onClick as () => void }, props.children as ReactNode); },
    Drawer: (props: Record<string, unknown>) => { mocks.controls.set("drawer", props); return React.createElement("div", null, props.children as ReactNode); },
    Select: (props: Record<string, unknown>) => {
      mocks.controls.set(props.className === "question-appeal-regrade-id" ? "job" : props["aria-label"] === "选择复核结果成绩版本" ? "result" : props.id === "question-appeal-review-opinion" ? "opinion" : "reviewer", props);
      return React.createElement("select", { className: props.className as string, value: String(props.value ?? ""), onChange: (event: ChangeEvent<HTMLSelectElement>) => (props.onChange as (value: string) => void)(event.target.value) },
        React.createElement("option", { value: "" }, props.placeholder as string),
        (props.options as Array<{ value: string; label: string }>).map((option) => React.createElement("option", { key: option.value, value: option.value }, option.label)));
    },
    InputNumber: (props: Record<string, unknown>) => { mocks.controls.set("suggested-score", props); return React.createElement("input", { id: props.id as string, value: String(props.value ?? ""), onChange: (event: ChangeEvent<HTMLInputElement>) => (props.onChange as (value: number | null) => void)(event.target.value ? Number(event.target.value) : null) }); },
    Input: { TextArea: (props: Record<string, unknown>) => { mocks.controls.set(props.id === "question-appeal-restart-reason" ? "restart-reason" : props.id === "question-appeal-review-explanation" ? "explanation" : "reply", props); return React.createElement("textarea", { id: props.id as string, value: String(props.value), onChange: props.onChange as (event: ChangeEvent<HTMLTextAreaElement>) => void }); } },
    Space: ({ children }: { children: ReactNode }) => React.createElement("div", null, children),
    Tag: ({ children, color }: { children: ReactNode; color?: string }) => React.createElement("span", { "data-color": color }, children)
  };
});

function appeal(id: string, overrides: Partial<PublishedQuestionAppeal> = {}): PublishedQuestionAppeal {
  return { id, tenant_id: "tenant", exam_id: "exam", exam_subject: "math", submission_id: `submission-${id}`, source_release_id: "release", source_release_version: 2, question_id: `question-${id}`, question_no: id, source_score: 0, source_max_score: 10, reason_code: "rubric_disagreement", reason: `${id} 学生说明`, status: "under_review", assigned_to: "teacher", revision: 3, created_at: "2026-10-04", updated_at: "2026-10-04", ...overrides };
}
function context(id: string, overrides: Partial<PublishedQuestionAppealContext> = {}): PublishedQuestionAppealContext {
  return { appeal: appeal(id), source_type: "human", rubric_snapshot: { points: [{ id: 0, code: "代码", description: "说明", score: 0, points: 2 }, { name: "  名称  ", points: 2 }] }, release_history: [{ id: "release", version: 2, source: "initial", status: "published", reason: "首次发布" }], answer_image_ready: false, ...overrides };
}
function user(id: string, roles: string[], status = "active"): ManagedUser { return { id, username: id, display_name: `${id} 姓名`, status, roles, teaching_subjects: ["mathematics"] }; }
function deferred<T>() { let resolve!: (value: T) => void; let reject!: (reason: Error) => void; const promise = new Promise<T>((done, fail) => { resolve = done; reject = fail; }); return { promise, resolve, reject }; }

describe("题目申诉共同旧新回归：模拟 API/控件", () => {
  let root: Root;
  let host: HTMLDivElement;
  let queryClient: QueryClient;
  let actor: SessionUser;
  beforeEach(() => {
    vi.resetAllMocks(); mocks.controls.clear();
    actor = {
      id: "manager", username: "manager", displayName: "管理员", name: "管理员", role: "school_admin",
      roles: ["school_admin"], tenant: "tenant", school: "school", currentExam: "", permissions: ["appeal:manage"],
      publicComputer: false, organizationScope: { resolved: true, tenantWide: false, schoolIds: ["school"], gradeIds: [], classIds: [] }
    };
    clearAllReviewDraftFallbacks(); setBusinessCommandScope(actor.tenant, actor.id);
    Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true });
    vi.stubGlobal("URL", Object.assign(class extends NativeURL {}, { createObjectURL: mocks.createURL, revokeObjectURL: mocks.revokeURL }));
    host = document.createElement("div"); document.body.append(host); root = createRoot(host);
    queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    notifyManager.setScheduler(queueMicrotask);
    mocks.list.mockResolvedValue({ appeals: [appeal("A"), appeal("B")] });
    mocks.context.mockImplementation(async (id: string) => ({ context: context(id) }));
    mocks.users.mockResolvedValue({ users: [user("teacher", ["teacher"])] });
    mocks.assign.mockResolvedValue({ appeal: appeal("A") }); mocks.decide.mockResolvedValue({ appeal: appeal("A") });
    mocks.resolve.mockResolvedValue({ appeal: appeal("A", { status: "resolved" }) });
    mocks.jobs.mockResolvedValue({ regrade_jobs: [{ id: "governed-job", question_id: "question-A", source_release_id: "release", reason_text: "本题人工复评", affected_count: 1 }, { id: "other-job", question_id: "question-B", source_release_id: "release", reason_text: "其他题", affected_count: 1 }] });
    mocks.confirm.mockImplementation((options: { onOk: () => void }) => options.onOk());
    mocks.createURL.mockReturnValue("blob:answer-A");
  });
  afterEach(async () => {
    await act(async () => root.unmount());
    setBusinessCommandScope("", "");
    vi.restoreAllMocks();
    queryClient.clear();
    notifyManager.setScheduler((callback) => { setTimeout(callback, 0); });
    host.remove();
    vi.unstubAllGlobals();
  });
  function mount(page: ReactNode) {
    root.render(<QueryClientProvider client={queryClient}><AuthProvider user={actor} logout={() => undefined}>{page}</AuthProvider></QueryClientProvider>);
  }
  async function render(props: Partial<Parameters<typeof QuestionAppealWorkspace>[0]> = {}) {
    if (props.currentUserId) {
      actor = { ...actor, id: props.currentUserId };
      setBusinessCommandScope(actor.tenant, actor.id);
    }
    await act(async () => mount(<QuestionAppealWorkspace examId="exam" canManage canWork canManageScores onChanged={mocks.changed} {...props} />));
    // 业务回归显式选择第一条；产品初次进入只显示队列，不主动打开材料。
    if (!host.querySelector(".question-appeal-list article button")) {
      const status = host.querySelector<HTMLSelectElement>('[aria-label="复核处理状态"]');
      if (status) await act(async () => { status.value = "all"; status.dispatchEvent(new Event("change", { bubbles: true })); });
    }
    const button = host.querySelector<HTMLButtonElement>(".question-appeal-list article button");
    if (button) await act(async () => button.click());
  }
  function control(label: string) { const value = mocks.controls.get(label); expect(value, label).toBeDefined(); return value!; }
  function click(label: string) { return (control(label).onClick as () => unknown)(); }
  function select(id: string) { const row = [...host.querySelectorAll(".question-appeal-list article")].find((node) => node.querySelector("strong")?.textContent?.startsWith(`${id} ·`)); expect(row).toBeDefined(); row!.querySelector<HTMLButtonElement>("button")!.click(); }
  function job(value: string) { (control("job").onChange as (value: string) => void)(value); }
  function reply(value: string) { (control("reply").onChange as (event: { target: { value: string } }) => void)({ target: { value } }); }

  it("切换申请会取消前一条复评查询，刷新失败保留回复草稿", async () => {
    const previous = deferred<{ regrade_jobs: Array<{ id: string; question_id: string; source_release_id: string }> }>();
    mocks.jobs.mockImplementationOnce(() => previous.promise);
    await render({ currentUserId: "administrator" });
    const previousSignal = mocks.jobs.mock.calls[0]?.[1] as AbortSignal;
    expect(previousSignal.aborted).toBe(false);

    await act(async () => { select("B"); });
    expect(previousSignal.aborted).toBe(true);
    expect(control("job").options).toEqual([{ value: "other-job", label: "其他题 · 1 份答卷" }]);
    await act(async () => { previous.resolve({ regrade_jobs: [{ id: "outdated", question_id: "question-A", source_release_id: "release" }] }); });
    expect(control("job").options).toEqual([{ value: "other-job", label: "其他题 · 1 份答卷" }]);

    await act(async () => { reply("尚未提交的回复"); });
    mocks.jobs.mockRejectedValueOnce(new Error("临时网络错误"));
    await act(async () => { click("刷新复评任务"); });
    expect(control("job").options).toEqual([]);
    expect(control("reply").value).toBe("尚未提交的回复");
    await act(async () => { click("刷新复评任务"); });
    expect(control("job").options).toEqual([{ value: "other-job", label: "其他题 · 1 份答卷" }]);
    expect(control("reply").value).toBe("尚未提交的回复");
  });

  it("过时待更正申请重新处理需原因和详情修订，刷新后只选择本轮成绩的复评", async () => {
    const old = appeal("A", { status: "upheld_pending_regrade", revision: 7, regrade_job_id: "old-job", public_response: "原回复" });
    const next = appeal("A", { status: "under_review", revision: 8, review_source_release_id: "latest", review_source_score: 7, review_source_max_score: 10 });
    mocks.list.mockResolvedValue({ appeals: [old] });
    mocks.context.mockResolvedValueOnce({ context: context("A", { appeal: old }) }).mockResolvedValue({ context: context("A", { appeal: next }) });
    mocks.restart.mockResolvedValue({ appeal: next });
    mocks.jobs.mockResolvedValue({ regrade_jobs: [
      { id: "old-job", question_id: "question-A", source_release_id: "release", selector: { submission_ids: ["submission-A"] }, reason_text: "旧轮次", affected_count: 1 },
      { id: "latest-job", question_id: "question-A", source_release_id: "latest", selector: { score_band: { min: 6, max: 8 } }, reason_text: "新轮次", affected_count: 1 }
    ] });
    await render();
    await act(async () => { click("重新处理"); });
    expect(control("确认重新处理").disabled).toBe(true);
    await act(async () => { (control("restart-reason").onChange as (event: { target: { value: string } }) => void)({ target: { value: "其他更正已发布，按最新成绩重新核对" } }); });
    mocks.list.mockResolvedValue({ appeals: [next] });
    await act(async () => { click("确认重新处理"); });
    expect(mocks.restart).toHaveBeenCalledWith("A", { expected_revision: 7, reason: "其他更正已发布，按最新成绩重新核对" });
    expect(host.textContent).toContain("已基于最新公布成绩重新处理");
    expect(control("reply").value).toBe("");
    expect(control("job").options).toEqual([{ value: "latest-job", label: "新轮次 · 1 份答卷" }]);
    expect(host.textContent).toContain("本轮复核基于最新公布成绩：7 / 10");
  });

  it("重新处理失败时保留原因和原面板，不宣称已完成", async () => {
    mocks.list.mockResolvedValue({ appeals: [appeal("A", { status: "upheld_pending_regrade" })] });
    mocks.context.mockResolvedValue({ context: context("A", { appeal: appeal("A", { status: "upheld_pending_regrade" }) }) });
    mocks.restart.mockRejectedValue(new ApiClientError(409, "question_appeal_restart_unavailable", "unavailable"));
    await render();
    await act(async () => { click("重新处理"); });
    await act(async () => { (control("restart-reason").onChange as (event: { target: { value: string } }) => void)({ target: { value: "保留的重试原因" } }); });
    expect(control("restart-reason").value).toBe("保留的重试原因");
    await act(async () => { click("确认重新处理"); });
    expect(control("restart-reason").value).toBe("保留的重试原因");
    expect(control("确认重新处理").disabled).toBe(false);
    expect(host.textContent).not.toContain("已基于最新公布成绩重新处理");
    expect(host.textContent).toContain("当前申请不符合重新处理条件");
  });

  it("候选页只等待队列，选择申请后才读取依据并打开材料", async () => {
    const list = deferred<{ appeals: PublishedQuestionAppeal[] }>();
    const detail = deferred<{ context: PublishedQuestionAppealContext }>();
    mocks.list.mockReturnValue(list.promise); mocks.context.mockReturnValue(detail.promise);
    const blockers = new Set<symbol>();
    const readiness = { registerLoading: () => { const token = Symbol(); blockers.add(token); return () => { blockers.delete(token); }; } };
    const page = (visible: boolean) => <PageReadinessContext.Provider value={readiness}><PageVisibilityContext.Provider value={visible}>
      <QuestionAppealWorkspace examId="exam" canManage canWork />
    </PageVisibilityContext.Provider></PageReadinessContext.Provider>;
    await act(async () => mount(page(false)));
    expect(blockers.size).toBeGreaterThan(0);
    expect(mocks.list).toHaveBeenCalledOnce();
    await act(async () => list.resolve({ appeals: [appeal("A")] }));
    expect(mocks.context).not.toHaveBeenCalled();
    expect(blockers.size).toBe(0);
    expect(control("drawer").open).toBe(false);
    await act(async () => mount(page(true)));
    expect(control("drawer").open).toBe(false);
    await act(async () => select("A"));
    expect(mocks.context).toHaveBeenCalledWith("A", expect.any(AbortSignal));
    expect(blockers.size).toBeGreaterThan(0);
    await act(async () => detail.resolve({ context: context("A") }));
    expect(blockers.size).toBe(0);
    expect(control("drawer").open).toBe(true);
    expect(mocks.list).toHaveBeenCalledOnce(); expect(mocks.context).toHaveBeenCalledOnce();
  });

  it("默认聚焦待处理，已完成记录可切换并按题号搜索，筛选不会自动打开材料", async () => {
    mocks.list.mockResolvedValue({ appeals: [appeal("A"), appeal("B", { status: "resolved" })] });
    await act(async () => mount(<QuestionAppealWorkspace examId="exam" canManage canWork />));
    expect(host.querySelectorAll(".question-appeal-list article")).toHaveLength(1);
    const status = host.querySelector<HTMLSelectElement>('[aria-label="复核处理状态"]')!;
    await act(async () => { status.value = "all"; status.dispatchEvent(new Event("change", { bubbles: true })); });
    expect(host.querySelectorAll(".question-appeal-list article")).toHaveLength(2);
    const input = host.querySelector<HTMLInputElement>('[aria-label="搜索复核申请"]')!;
    await act(async () => { Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!.call(input, "B"); input.dispatchEvent(new Event("input", { bubbles: true })); });
    expect(host.querySelectorAll(".question-appeal-list article")).toHaveLength(1);
    expect(host.querySelector(".question-appeal-list article strong")?.textContent).toContain("B");
    expect(mocks.context).not.toHaveBeenCalled(); expect(control("drawer").open).toBe(false);
  });

  it("本次登录切换申请可恢复未提交回复，来源修订变化后须明确核对再恢复", async () => {
    setBusinessCommandScope("tenant", "manager");
    await render();
    await act(async () => reply("本次登录需要保留的复核回复"));
    await act(async () => select("B"));
    expect(mocks.confirm).not.toHaveBeenCalled();
    await act(async () => select("A"));
    expect(control("reply").value).toBe("本次登录需要保留的复核回复");
    await act(async () => select("B"));
    mocks.context.mockImplementation(async (id: string) => ({ context: context(id, { appeal: appeal(id, { revision: 4 }) }) }));
    await act(async () => select("A"));
    expect(control("reply").value).toBe(""); expect(host.textContent).toContain("已有另一版未提交意见，请核对后恢复");
    await act(async () => click("已核对，恢复旧输入"));
    expect(control("reply").value).toBe("本次登录需要保留的复核回复");
    const warning = new Event("beforeunload", { cancelable: true }); window.dispatchEvent(warning); expect(warning.defaultPrevented).toBe(true);
    expect(mocks.decide).not.toHaveBeenCalled();
  });

  it.each(["无读取权限", "列表失败", "依据失败"])("%s 不会让切页一直等待", async (scenario) => {
    if (scenario === "列表失败") mocks.list.mockRejectedValue(new Error("列表无法读取"));
    if (scenario === "依据失败") mocks.context.mockRejectedValue(new Error("依据无法读取"));
    const blockers = new Set<symbol>();
    const readiness = { registerLoading: () => { const token = Symbol(); blockers.add(token); return () => { blockers.delete(token); }; } };
    await act(async () => mount(<PageReadinessContext.Provider value={readiness}>
      <QuestionAppealWorkspace examId="exam" canManage canWork canRead={scenario !== "无读取权限"} />
    </PageReadinessContext.Provider>));
    if (scenario === "依据失败") await act(async () => select("A"));
    expect(blockers.size).toBe(0);
    if (scenario === "无读取权限") expect(mocks.list).not.toHaveBeenCalled();
    else expect(host.textContent).toContain(scenario === "列表失败" ? "列表无法读取" : "依据无法读取");
  });

  it("没有管理或工作权限时不显示也不取列表", async () => {
    await render({ canManage: false, canWork: false });
    expect(host.textContent).toBe(""); expect(mocks.list).not.toHaveBeenCalled(); expect(mocks.users).not.toHaveBeenCalled();
  });

  it("切换考试后取消旧队列，迟到的申请不能启动目录读取", async () => {
    const old = deferred<{ appeals: PublishedQuestionAppeal[] }>();
    mocks.list.mockReturnValueOnce(old.promise).mockResolvedValueOnce({ appeals: [appeal("B", { exam_id: "new" })] });
    const page = (examId: string) => <QuestionAppealWorkspace examId={examId} canManage canWork />;
    await act(async () => mount(page("exam")));
    const signal = mocks.list.mock.calls[0][1] as AbortSignal;
    expect(mocks.users).not.toHaveBeenCalled();
    await act(async () => mount(page("new")));
    expect(signal.aborted).toBe(true);
    expect(mocks.list).toHaveBeenLastCalledWith("new", expect.any(AbortSignal));
    await act(async () => old.resolve({ appeals: [appeal("A")] }));
    expect(host.querySelector(".question-appeal-list strong")?.textContent).toContain("B ·");
    expect(mocks.users).toHaveBeenCalledOnce();
    expect(mocks.context).not.toHaveBeenCalled();
  });

  it("撤销权限时中止人员分页，迟到的游标不再触发下一页", async () => {
    const page = deferred<{ users: ManagedUser[]; has_more: boolean; next_cursor: string }>();
    mocks.users.mockReturnValueOnce(page.promise);
    await render();
    const signal = mocks.users.mock.calls[0][1] as AbortSignal;
    expect(signal.aborted).toBe(false);
    await act(async () => mount(<QuestionAppealWorkspace examId="exam" canManage canWork canRead={false} />));
    expect(signal.aborted).toBe(true);
    await act(async () => page.resolve({ users: [user("old", ["teacher"])], has_more: true, next_cursor: "old" }));
    expect(mocks.users).toHaveBeenCalledOnce();
    expect(host.textContent).toBe("");
  });

  it("队列被拒后清除申请和材料，再次刷新断网也不恢复旧队列", async () => {
    await render();
    mocks.list.mockRejectedValueOnce(new ApiClientError(403, "forbidden", "禁止访问")).mockRejectedValueOnce(new Error("网络不可用"));
    await act(async () => click("刷新"));
    expect(host.querySelector('[data-alert="题目申诉暂时无法加载"]')).not.toBeNull();
    expect(host.querySelector(".question-appeal-list")).toBeNull();
    expect(host.querySelector(".question-appeal-context")).toBeNull();
    expect(control("drawer").open).toBe(false);
    await act(async () => click("刷新"));
    expect(host.querySelector(".question-appeal-list")).toBeNull();
    expect(mocks.users).toHaveBeenCalledOnce();
    expect(mocks.context).toHaveBeenCalledOnce();
    await act(async () => click("刷新"));
    expect(host.querySelectorAll(".question-appeal-list article")).toHaveLength(2);
    expect(mocks.users).toHaveBeenCalledTimes(2);
    expect(control("drawer").open).toBe(false);
  });

  it("锁屏及切换会话时旧页面停止读取，原账号重登也需从队列重新选择", async () => {
    const late = deferred<{ context: PublishedQuestionAppealContext }>();
    mocks.context.mockReturnValueOnce(late.promise);
    await render();
    const signal = mocks.context.mock.calls[0][1] as AbortSignal;
    await act(async () => setBusinessCommandScope("", ""));
    expect(signal.aborted).toBe(true);
    expect(host.textContent).toBe("");
    await act(async () => setBusinessCommandScope("other-school", actor.id));
    expect(mocks.list).toHaveBeenCalledOnce();
    await act(async () => setBusinessCommandScope(actor.tenant, actor.id));
    await act(async () => late.resolve({ context: context("A", { answer_image_ready: true }) }));
    expect(mocks.list).toHaveBeenCalledTimes(2);
    expect(mocks.context).toHaveBeenCalledOnce();
    expect(control("drawer").open).toBe(false);
    expect(mocks.image).not.toHaveBeenCalled();
  });

  it("同账号重登后，旧答复回执不清新草稿也不触发刷新", async () => {
    const late = deferred<{ appeal: PublishedQuestionAppeal }>();
    mocks.decide.mockReturnValueOnce(late.promise);
    await render();
    await act(async () => reply("原会话答复"));
    await act(async () => click("答复并维持原成绩"));
    expect(mocks.decide).toHaveBeenCalledOnce();
    await act(async () => setBusinessCommandScope(actor.tenant, actor.id));
    await act(async () => select("A"));
    expect(control("reply").value).toBe("");
    await act(async () => reply("重登后填写的回复"));
    await act(async () => late.resolve({ appeal: appeal("A", { status: "rejected" }) }));
    expect(mocks.changed).not.toHaveBeenCalled();
    expect(mocks.list).toHaveBeenCalledTimes(2);
    expect(opinionDraft.loadOpinionDraft<{ publicResponse: string }>("question-appeal", "A", "release", 3)?.values.publicResponse).toBe("重登后填写的回复");
  });

  it("同账号学校范围变化后取消旧姓名查询，撤销身份权限后不再读取", async () => {
    const late = deferred<{ students: Array<{ id: string; name: string; student_no: string }> }>();
    mocks.students.mockReturnValueOnce(late.promise).mockResolvedValueOnce({ students: [{ id: "student", name: "新范围学生", student_no: "02" }] });
    mocks.list.mockResolvedValue({ appeals: [appeal("A", { student_id: "student" })] });
    const page = (canReadIdentities: boolean) => <QuestionAppealWorkspace examId="exam" canManage canWork canReadIdentities={canReadIdentities} />;
    await act(async () => mount(page(true)));
    expect(mocks.students).toHaveBeenCalledExactlyOnceWith({ ids: ["student"], limit: 200 }, expect.any(AbortSignal));
    const signal = mocks.students.mock.calls[0][1] as AbortSignal;
    actor = { ...actor, organizationScope: { ...actor.organizationScope, schoolIds: ["new-school"] } };
    await act(async () => mount(page(true)));
    expect(signal.aborted).toBe(true);
    await act(async () => late.resolve({ students: [{ id: "student", name: "旧范围学生", student_no: "01" }] }));
    expect(host.textContent).toContain("新范围学生 · 02");
    expect(host.textContent).not.toContain("旧范围学生");
    await act(async () => mount(page(false)));
    expect(host.textContent).not.toContain("新范围学生");
    expect(mocks.students).toHaveBeenCalledTimes(2);
  });

  it("个人视角必须匹配当前账号，即使具备目录权限也不读取学生姓名", async () => {
    mocks.list.mockResolvedValue({ appeals: [appeal("A", { assigned_to: actor.id, student_id: "student" })] });
    const page = (id?: string) => <QuestionAppealWorkspace examId="exam" canManage={false} canWork personalScope currentUserId={id} canReadIdentities />;
    await act(async () => mount(page()));
    await act(async () => mount(page("someone-else")));
    expect(mocks.list).not.toHaveBeenCalled();
    await act(async () => mount(page(actor.id)));
    expect(mocks.list).toHaveBeenCalledOnce();
    expect(host.querySelectorAll(".question-appeal-list article")).toHaveLength(1);
    expect(mocks.students).not.toHaveBeenCalled();
    expect(host.textContent).not.toContain("student");
  });

  it("受派教师只提交独立意见，不显示管理员答复分派或关联复评", async () => {
    await render({ canManage: false, canManageScores: false, currentUserId: "teacher" });
    expect(host.querySelector(".question-appeal-draft-note")?.textContent).toBe("提交后才会正式保存。");
    expect(mocks.list).toHaveBeenCalledWith("exam", expect.any(AbortSignal)); expect(mocks.users).not.toHaveBeenCalled();
    expect(host.textContent).toContain("保存意见并移交学校管理员"); expect(host.textContent).not.toContain("答复并维持原成绩"); expect(host.textContent).not.toContain("关联题目级复评"); expect(host.querySelector(".question-appeal-reviewer")).toBeNull(); expect(mocks.jobs).not.toHaveBeenCalled();
  });

  it("仅管理权限仍显示复核和复评入口，Drawer 保持原尺寸", async () => {
    await render({ canWork: false });
    expect(mocks.list).toHaveBeenCalledWith("exam", expect.any(AbortSignal)); expect(mocks.users).toHaveBeenCalledWith({ limit: 100 }, expect.any(AbortSignal));
    expect(host.textContent).toContain("答复并维持原成绩"); expect(host.textContent).toContain("关联题目级复评"); expect(control("drawer").width).toBe(760); expect(control("drawer").open).toBe(true);
  });

  it.each(["support_adjustment", "do_not_support", "needs_evidence"] as const)("受派教师将 %s 意见和零分建议移交，仍等待管理员且不调用裁决或成绩接口", async (opinion) => {
    // 保留内存暂存失败的提示场景，同时使用有效会话读取材料。
    vi.spyOn(opinionDraft, "saveOpinionDraft").mockReturnValue(false);
    mocks.context.mockResolvedValue({ context: context("A", { appeal: appeal("A", { revision: 7 }) }) });
    const saved = { opinion, suggested_score: 0, explanation: "核对原卷后提出独立意见", submitted_at: "2026-10-09T03:00:00Z" };
    mocks.opinion.mockResolvedValue({ appeal: appeal("A", { revision: 8, review_opinion: saved }) });
    await render({ canManage: false, canManageScores: false, currentUserId: "teacher", personalScope: true });
    await act(async () => {
      (control("opinion").onChange as (value: string) => void)(opinion);
      (control("suggested-score").onChange as (value: number) => void)(0);
      (control("explanation").onChange as (event: { target: { value: string } }) => void)({ target: { value: "  核对原卷后提出独立意见  " } });
    });
    expect(host.querySelector(".question-appeal-draft-note")?.textContent).toBe("有未提交内容；离开后无法恢复。");
    await act(async () => click("保存意见并移交学校管理员"));
    expect(mocks.opinion).toHaveBeenCalledWith("A", { opinion, suggested_score: 0, explanation: saved.explanation, expected_revision: 7 });
    expect(mocks.decide).not.toHaveBeenCalled(); expect(mocks.resolve).not.toHaveBeenCalled(); expect(mocks.jobs).not.toHaveBeenCalled();
    expect(host.textContent).toContain("待学校管理员处理意见"); expect(host.textContent).toContain("成绩尚未改变");
    expect(host.textContent).toContain("建议本题得分：0 / 10"); expect(mocks.changed).toHaveBeenCalledTimes(1);
    expect(host.textContent).toContain("修改后需再次提交；意见和建议分仅供教职工查看。");
    expect(host.textContent).not.toContain("核对原公布材料后提交独立意见。");
    expect(host.querySelector(".question-appeal-draft-note")?.textContent).toBe("提交后才会正式保存。");
  });

  it("意见提交同步防重复，修订冲突保留意见分值说明且不自动刷新重发", async () => {
    const pending = deferred<{ appeal: PublishedQuestionAppeal }>(); mocks.opinion.mockReturnValue(pending.promise);
    await render({ canManage: false, canManageScores: false, currentUserId: "teacher" });
    await act(async () => {
      (control("opinion").onChange as (value: string) => void)("support_adjustment");
      (control("suggested-score").onChange as (value: number) => void)(7);
      (control("explanation").onChange as (event: { target: { value: string } }) => void)({ target: { value: "第二步应补过程分" } });
    });
    await act(async () => { click("保存意见并移交学校管理员"); click("保存意见并移交学校管理员"); select("B"); });
    expect(mocks.opinion).toHaveBeenCalledTimes(1); expect(control("drawer").title).toContain("第 A 题复核材料");
    await act(async () => pending.reject(new Error("resource_version_conflict")));
    expect(control("opinion").value).toBe("support_adjustment"); expect(control("suggested-score").value).toBe(7); expect(control("explanation").value).toBe("第二步应补过程分");
    expect(mocks.context).toHaveBeenCalledTimes(1); expect(mocks.changed).not.toHaveBeenCalled();
    expect(control("保存意见并移交学校管理员").loading).toBe(false);
  });

  it.each(["", "unassigned-worker"])("账号 %s 未被当前指派时没有意见提交入口", async (currentUserId) => {
    await render({ canManage: false, canManageScores: false, currentUserId });
    expect(host.textContent).not.toContain("保存意见并移交学校管理员"); expect(host.textContent).not.toContain("答复并维持原成绩");
  });

  it.each([
    ["appeal_source_release_invalid", "学校已更新当前公布成绩"],
    ["resource_version_conflict", "本申请已被其他人更新"]
  ])("%s 拒绝意见时保留填写内容并指出当前核对对象", async (code, message) => {
    mocks.opinion.mockRejectedValue(new ApiClientError(409, code, "internal detail"));
    await render({ canManage: false, canManageScores: false, currentUserId: "teacher" });
    await act(async () => {
      (control("opinion").onChange as (value: string) => void)("needs_evidence");
      (control("explanation").onChange as (event: { target: { value: string } }) => void)({ target: { value: "请补充原卷第二页" } });
    });
    await act(async () => click("保存意见并移交学校管理员"));
    expect(host.textContent).toContain(message); expect(host.textContent).toContain("填写内容已保留");
    expect(control("explanation").value).toBe("请补充原卷第二页"); expect(control("opinion").value).toBe("needs_evidence");
    expect(mocks.context).toHaveBeenCalledTimes(1); expect(mocks.decide).not.toHaveBeenCalled(); expect(mocks.opinion.mock.calls[0][1]).not.toHaveProperty("suggested_score");
  });

  it("管理员读取已移交的私有建议，学校队列区分等待教师与等待管理员", async () => {
    const review_opinion = { opinion: "needs_evidence" as const, explanation: "请补充原始扫描证据", submitted_at: "2026-10-09T03:00:00Z" };
    mocks.list.mockResolvedValue({ appeals: [appeal("A", { review_opinion }), appeal("B")] });
    mocks.context.mockResolvedValue({ context: context("A", { appeal: appeal("A", { review_opinion }) }) });
    await render();
    expect(host.textContent).toContain("请补充原始扫描证据"); expect(host.textContent).toContain("待学校管理员处理意见"); expect(host.textContent).toContain("待独立教师意见");
    expect(host.textContent).toContain("答复并维持原成绩"); expect(host.textContent).toContain("关联题目级复评");
    expect(host.textContent).not.toContain("保存意见并移交学校管理员");
  });

  it.each([
    { subject: "  语文 / 历史  ", expected: "语文 / 历史" },
    { subject: "  english  ", expected: "英语" },
    { subject: "mathematics", expected: "数学" },
    { subject: "unknown", expected: "其他学科" },
    { subject: "  ", expected: "" },
    { subject: undefined, expected: "" },
  ])("队列和材料摘要保持学科分支：$subject", async ({ subject, expected }) => {
    const task = appeal("A", { exam_name: "  高一期中  ", exam_subject: subject, question_no: "3" });
    mocks.list.mockResolvedValue({ appeals: [task] });
    mocks.context.mockResolvedValue({ context: context("A", { appeal: task }) });
    await render({ canManage: false, canManageScores: false, personalScope: true, currentUserId: "teacher" });
    const summary = ["高一期中", expected, "第 3 题"].filter(Boolean).join(" · ");
    expect(host.querySelector(".question-appeal-list")?.textContent).toContain(summary);
    expect(host.querySelector(".question-appeal-context")?.textContent).toContain(summary);
    expect(mocks.users).not.toHaveBeenCalled();
    expect(mocks.jobs).not.toHaveBeenCalled();
  });

  it.each([
    { status: "submitted", label: "待处理", color: "orange" },
    { status: "rejected", label: "已答复", color: "blue" },
    { status: "upheld_pending_regrade", label: "已转复评", color: "blue" },
    { status: "resolved", label: "已完成", color: "green" },
    { status: "unknown", label: "处理中", color: "blue" },
  ])("非意见等待状态 $status 保持队列名称与颜色", async ({ status, label, color }) => {
    const task = appeal("A", { status });
    mocks.list.mockResolvedValue({ appeals: [task] });
    mocks.context.mockResolvedValue({ context: context("A", { appeal: task }) });
    await render();
    const tag = host.querySelector(".question-appeal-list [data-color]");
    expect(tag?.textContent).toBe(label);
    expect(tag?.getAttribute("data-color")).toBe(color);
  });

  it.each(["rejected", "resolved", "unknown"])("%s 状态保持只读，不显示处理控件", async (status) => {
    mocks.context.mockResolvedValue({ context: context("A", { appeal: appeal("A", { status }) }) });
    await render();
    expect(host.querySelector(".question-appeal-actions")).toBeNull(); expect(host.querySelector(".question-appeal-facts")).not.toBeNull();
  });

  it("工作端不能分派待处理申诉，空队列显示原空状态", async () => {
    mocks.context.mockResolvedValue({ context: context("A", { appeal: appeal("A", { status: "submitted" }) }) });
    await render({ canManage: false }); expect(host.querySelector(".question-appeal-actions")).toBeNull();
    mocks.list.mockResolvedValueOnce({ appeals: [] });
    await act(async () => { click("刷新"); });
    expect(host.textContent).toContain("当前考试没有题目申诉"); expect(host.querySelector(".question-appeal-list")).toBeNull(); expect(control("drawer").open).toBe(false);
  });

  it("管理端只列活跃同学科teacher岗位，分派仍使用队列 revision", async () => {
    mocks.users.mockResolvedValue({ users: [user("teacher", ["teacher"]), user("grader", ["grader"]), user("arbitrator", ["arbitrator"]), user("admin", ["admin"]), user("inactive", ["teacher"], "disabled"), { ...user("english", ["teacher"]), teaching_subjects: ["english"] }, { ...user("unset", ["teacher"]), teaching_subjects: [] }] });
    mocks.context.mockResolvedValue({ context: context("A", { appeal: appeal("A", { status: "submitted", revision: 9 }) }) });
    await render(); expect(mocks.users).toHaveBeenCalledWith({ limit: 100 }, expect.any(AbortSignal));
    expect(control("reviewer").options).toEqual([{ value: "teacher", label: "teacher 姓名" }]);
    await act(async () => { (control("reviewer").onChange as (value: string) => void)("teacher"); });
    await act(async () => { expect(click("开始复核")).toBeUndefined(); });
    expect(mocks.assign).toHaveBeenCalledWith("A", { assigned_to: "teacher", expected_revision: 3 }); expect(mocks.changed).toHaveBeenCalledTimes(1);
  });

  it("分派选择重渲染保持 DOM 与焦点，未选择人员时保持禁用", async () => {
    mocks.users.mockResolvedValue({ users: [user("teacher", ["teacher"]), user("grader", ["grader"])] });
    mocks.context.mockResolvedValue({ context: context("A", { appeal: appeal("A", { status: "submitted", assigned_to: "" }) }) });
    await render(); const selectElement = host.querySelector<HTMLSelectElement>(".question-appeal-reviewer")!; selectElement.focus();
    expect(control("开始复核").disabled).toBe(true);
    await act(async () => { (control("reviewer").onChange as (value: string) => void)("teacher"); });
    expect(host.querySelector(".question-appeal-reviewer")).toBe(selectElement); expect(document.activeElement).toBe(selectElement); expect(control("开始复核").disabled).toBe(false);
  });

  it("刷新保留现有选择，移除该项后回到队列，关闭只清选择", async () => {
    await render(); await act(async () => select("B"));
    await act(async () => { expect(click("刷新")).toBeUndefined(); });
    expect(control("drawer").title).toContain("第 B 题复核材料");
    mocks.list.mockResolvedValueOnce({ appeals: [appeal("A")] });
    await act(async () => { click("刷新"); }); expect(control("drawer").open).toBe(false);
    await act(async () => select("A")); expect(control("drawer").title).toContain("第 A 题复核材料");
    await act(async () => { (control("drawer").onClose as () => void)(); });
    expect(control("drawer").open).toBe(false); expect(host.querySelector(".question-appeal-context")).toBeNull();
  });

  it("刷新队列失败和重试成功都保留未暂存的回复与原核对修订", async () => {
    vi.spyOn(opinionDraft, "saveOpinionDraft").mockReturnValue(false);
    await render();
    await act(async () => { reply("核对中的回复"); job("governed-job"); });
    mocks.list.mockRejectedValueOnce(new Error("暂时断网")).mockResolvedValueOnce({ appeals: [appeal("A", { revision: 9 })] });
    await act(async () => click("刷新"));
    expect(control("reply").value).toBe("核对中的回复");
    expect(host.textContent).toContain("申请队列刷新失败");
    await act(async () => click("刷新"));
    expect(host.textContent).not.toContain("申请队列刷新失败");
    expect(control("reply").value).toBe("核对中的回复");
    expect(control("job").value).toBe("governed-job");
    expect(mocks.context).toHaveBeenCalledOnce();
    expect(mocks.confirm).not.toHaveBeenCalled();
    await act(async () => click("答复并维持原成绩"));
    expect(mocks.decide).toHaveBeenCalledWith("A", { decision: "reject", public_response: "核对中的回复", expected_revision: 3 });
  });

  it("B 已选中后 A 迟到详情不能改事实或分派选择", async () => {
    // 模拟接口忽略取消仍返回 A，不能回写 B 的事实和分派选择。
    const late = deferred<{ context: PublishedQuestionAppealContext }>();
    mocks.context.mockImplementation((id: string) => id === "A" ? late.promise : Promise.resolve({ context: context("B", { appeal: appeal("B", { status: "submitted", assigned_to: "teacher" }) }) }));
    await render();
    const signal = mocks.context.mock.calls[0][1] as AbortSignal;
    expect(signal.aborted).toBe(false);
    await act(async () => select("B"));
    expect(signal.aborted).toBe(true);
    await act(async () => late.resolve({ context: context("A", { appeal: appeal("A", { status: "submitted", assigned_to: "old" }) }) }));
    expect(host.querySelector(".question-appeal-facts")?.textContent).toContain("B 学生说明"); expect(control("reviewer").value).toBe("teacher");
  });

  it("旧详情失败不覆盖 B；当前详情失败可通过重新选择重试", async () => {
    const late = deferred<{ context: PublishedQuestionAppealContext }>();
    mocks.context.mockReturnValueOnce(late.promise).mockRejectedValueOnce(new Error("detail failed"));
    await render(); await act(async () => select("B"));
    expect(host.querySelector('[data-alert="无法处理此申诉"]')).not.toBeNull();
    await act(async () => late.reject(new Error("old detail failed")));
    await act(async () => select("A"));
    expect(host.querySelector('[data-alert="无法处理此申诉"]')).toBeNull(); expect(host.querySelector(".question-appeal-facts")?.textContent).toContain("A 学生说明");
  });

  it("当前材料读取失败可单独重试，无需刷新队列", async () => {
    mocks.context.mockRejectedValueOnce(new Error("detail failed"));
    await render();
    expect(mocks.context).toHaveBeenCalledOnce();
    expect(mocks.image).not.toHaveBeenCalled();
    expect(mocks.jobs).not.toHaveBeenCalled();
    await act(async () => click("重新读取复核材料"));
    expect(mocks.list).toHaveBeenCalledOnce();
    expect(mocks.context).toHaveBeenCalledTimes(2);
    expect(host.querySelector('[data-alert="无法处理此申诉"]')).toBeNull();
    expect(host.querySelector(".question-appeal-facts")?.textContent).toContain("A 学生说明");
  });

  it.each([{ id: "B" }, { tenant_id: "other" }, { exam_id: "other" }, { assigned_to: "other" }])("个人队列与详情范围不符时不展示材料或读取答题图 %j", async (fields) => {
    mocks.context.mockResolvedValue({ context: context("A", { appeal: appeal("A", fields), answer_image_ready: true }) });
    await render({ canManage: false, currentUserId: "teacher", personalScope: true });
    expect(host.textContent).toContain("该申请已不在当前复核范围");
    expect(host.querySelector(".question-appeal-context")).toBeNull();
    expect(mocks.image).not.toHaveBeenCalled();
    expect(mocks.jobs).not.toHaveBeenCalled();
  });

  it("列表失败结束 loading，刷新重试沿用考试范围", async () => {
    mocks.list.mockRejectedValueOnce(new Error("list failed"));
    await render(); expect(control("刷新").loading).toBe(false); expect(host.querySelector('[data-alert="题目申诉暂时无法加载"]')).not.toBeNull();
    await act(async () => { click("刷新"); });
    expect(mocks.list).toHaveBeenLastCalledWith("exam", expect.any(AbortSignal)); expect(host.querySelector('[data-alert="题目申诉暂时无法加载"]')).toBeNull(); expect(host.querySelector(".question-appeal-facts")).toBeNull();
    await act(async () => select("A")); expect(host.querySelector(".question-appeal-facts")).not.toBeNull();
  });

  it("答复用详情 revision与教师填写的公开回复，不附复评编号", async () => {
    mocks.context.mockResolvedValue({ context: context("A", { appeal: appeal("A", { revision: 7 }) }) });
    await render(); await act(async () => { reply("已核对第二步过程，按评分要点维持原成绩。"); });
    await act(async () => { expect(click("答复并维持原成绩")).toBeUndefined(); });
    expect(mocks.decide).toHaveBeenCalledWith("A", { decision: "reject", public_response: "已核对第二步过程，按评分要点维持原成绩。", expected_revision: 7 });
    expect(mocks.changed).toHaveBeenCalledTimes(1); expect(host.textContent).toContain("已答复学生，原成绩保持不变。");
  });

  it("未填写回复不能直接调用处理；没有成绩管理权限不读取或关联复评", async () => {
    await render({ canManageScores: false });
    await act(async () => { click("答复并维持原成绩"); });
    expect(mocks.decide).not.toHaveBeenCalled(); expect(mocks.jobs).not.toHaveBeenCalled();
    expect(host.textContent).toContain("请填写给学生的复核回复"); expect(host.textContent).not.toContain("关联题目级复评");
  });

  it("教师视角只显示分派给当前账号的申请，即使后端返回双角色全校列表", async () => {
    mocks.list.mockResolvedValue({ appeals: [appeal("A", { assigned_to: "teacher", student_id: "private-student-identity" }), appeal("B", { assigned_to: "other" })] });
    await render({ canManage: false, canManageScores: false, personalScope: true, currentUserId: "teacher" });
    expect(host.querySelectorAll(".question-appeal-list article")).toHaveLength(1);
    expect(host.textContent).toContain("A 学生说明"); expect(mocks.users).not.toHaveBeenCalled();
    expect(host.textContent).not.toContain("private-student-identity");
  });

  it.each(["A", "B"])("个人视角的旧书签 %s 只预选本人任务，计数不含他人申请", async id => {
    const original = window.location.href;
    window.history.replaceState(null, "", `/#/teacher/appeals?appeal=${id}`);
    try {
      mocks.list.mockResolvedValue({ appeals: [appeal("A", { assigned_to: actor.id }), appeal("B", { assigned_to: "someone" })] });
      mocks.context.mockResolvedValue({ context: context("A", { appeal: appeal("A", { assigned_to: actor.id }) }) });
      await act(async () => mount(<QuestionAppealWorkspace canManage={false} canWork personalScope currentUserId={actor.id} />));
      expect(host.textContent).toContain("当前 1 条 / 共 1 条");
      expect(control("drawer").open).toBe(id === "A");
      if (id === "A") expect(mocks.context).toHaveBeenCalledExactlyOnceWith("A", expect.any(AbortSignal));
      else expect(mocks.context).not.toHaveBeenCalled();
      expect(mocks.users).not.toHaveBeenCalled();
    } finally {
      window.history.replaceState(null, "", original);
    }
  });

  it("提交教师意见取消仍在途的旧队列，迟到结果不能回退已移交计数", async () => {
    const old = deferred<{ appeals: PublishedQuestionAppeal[] }>();
    const review_opinion = { opinion: "needs_evidence" as const, explanation: "请补交第二页", submitted_at: "" };
    mocks.opinion.mockResolvedValue({ appeal: appeal("A", { review_opinion, revision: 4 }) });
    await render({ canManage: false, canManageScores: false, personalScope: true, currentUserId: "teacher" });
    mocks.list.mockReturnValueOnce(old.promise);
    await act(async () => click("刷新"));
    const signal = mocks.list.mock.calls[1][1] as AbortSignal;
    await act(async () => {
      (control("opinion").onChange as (value: string) => void)(review_opinion.opinion);
      (control("explanation").onChange as (event: { target: { value: string } }) => void)({ target: { value: review_opinion.explanation } });
    });
    await act(async () => click("保存意见并移交学校管理员"));
    expect(signal.aborted).toBe(true);
    await act(async () => old.resolve({ appeals: [appeal("A")] }));
    expect(host.textContent).toContain("意见已移交待管理员处理 1 条");
    expect(mocks.changed).toHaveBeenCalledOnce();
    expect(mocks.context).toHaveBeenCalledOnce();
  });

  it("受派教师无需人员或考试目录管理权限，队列详情和保存回执共用任务名称学科题号", async () => {
    const task = appeal("A", { exam_id: "11111111-2222-3333-4444-555555555555", exam_name: "高一第一次月考", exam_subject: "english", student_id: "private-student", question_no: "3" });
    mocks.list.mockResolvedValue({ appeals: [task] }); mocks.context.mockResolvedValue({ context: context("A", { appeal: task }) });
    mocks.opinion.mockResolvedValue({ appeal: { ...task, review_opinion: { opinion: "needs_evidence", explanation: "请核对第二步证据", submitted_at: "" }, revision: 4 } });
    await render({ canManage: false, canManageScores: false, canReadIdentities: false, currentUserId: "teacher", personalScope: true });
    expect(host.querySelector(".question-appeal-list")!.textContent).toContain("高一第一次月考 · 英语 · 第 3 题");
    expect(host.querySelector(".question-appeal-context")!.textContent).toContain("高一第一次月考 · 英语 · 第 3 题");
    expect(host.textContent).not.toContain(task.exam_id); expect(host.textContent).not.toContain("private-student");
    expect(host.querySelector(".question-appeal-list")!.textContent).not.toContain("申请 A");
    expect(mocks.users).not.toHaveBeenCalled(); expect(mocks.jobs).not.toHaveBeenCalled();
    await act(async () => {
      (control("opinion").onChange as (value: string) => void)("needs_evidence");
      (control("explanation").onChange as (event: { target: { value: string } }) => void)({ target: { value: "请核对第二步证据" } });
    });
    await act(async () => click("保存意见并移交学校管理员"));
    expect(host.textContent).toContain("高一第一次月考 · 英语 · 第 3 题：复核意见已保存并移交学校管理员");
  });

  it("考试摘要失败显示同页恢复，重读只更新摘要并保留草稿和原核对版本", async () => {
    const task = appeal("A", { exam_id: "11111111-2222-3333-4444-555555555555" });
    mocks.list.mockResolvedValue({ appeals: [task] }); mocks.context.mockResolvedValue({ context: context("A", { appeal: task }) });
    await render({ canManage: false, canManageScores: false, currentUserId: "teacher", personalScope: true });
    expect(host.textContent).toContain("考试名称暂未读取"); expect(host.textContent).not.toContain(task.exam_id);
    await act(async () => {
      (control("opinion").onChange as (value: string) => void)("needs_evidence");
      (control("suggested-score").onChange as (value: number) => void)(7);
      (control("explanation").onChange as (event: { target: { value: string } }) => void)({ target: { value: "请补充原卷第二页" } });
    });
    mocks.context.mockRejectedValueOnce(new Error("exam summary unavailable"));
    await act(async () => click("重新读取本任务摘要"));
    expect(host.textContent).toContain("考试名称暂未读取"); expect(control("explanation").value).toBe("请补充原卷第二页");
    // 名称恢复时服务端已出现新版分数和修订，摘要重读不能替代教师原先核对的事实或促成新版自动重发。
    mocks.context.mockResolvedValueOnce({ context: context("A", { appeal: { ...task, exam_name: "高一第一次月考", exam_subject: "english", source_score: 9, revision: 999 } }) });
    await act(async () => click("重新读取本任务摘要"));
    expect(host.textContent).toContain("高一第一次月考 · 英语 · 第 A 题");
    expect(control("explanation").value).toBe("请补充原卷第二页"); expect(control("suggested-score").value).toBe(7);
    expect(mocks.confirm).not.toHaveBeenCalled(); expect(mocks.opinion).not.toHaveBeenCalled();
    mocks.opinion.mockResolvedValue({ appeal: { ...task, exam_name: "高一第一次月考", exam_subject: "english" } });
    await act(async () => click("保存意见并移交学校管理员"));
    expect(mocks.opinion).toHaveBeenCalledWith("A", { opinion: "needs_evidence", suggested_score: 7, explanation: "请补充原卷第二页", expected_revision: 3 });
  });

  it("切换申请后迟到的摘要不会改变当前任务", async () => {
    await render({ canManage: false, canManageScores: false, currentUserId: "teacher", personalScope: true });
    const late = deferred<{ context: PublishedQuestionAppealContext }>(); mocks.context.mockReturnValueOnce(late.promise);
    await act(async () => click("重新读取本任务摘要"));
    const signal = mocks.context.mock.calls[1][1] as AbortSignal;
    expect(signal.aborted).toBe(false);
    await act(async () => select("B"));
    expect(signal.aborted).toBe(true);
    await act(async () => late.resolve({ context: context("A", { appeal: appeal("A", { exam_name: "上一任务考试", exam_subject: "english" }) }) }));
    expect(host.querySelector(".question-appeal-context")!.textContent).not.toContain("上一任务考试");
    expect(control("drawer").title).toContain("第 B 题复核材料");
  });

  it("分派人员读取完整分页；人员接口失败不把真实申请队列隐藏或误报列表失败", async () => {
    mocks.users.mockResolvedValueOnce({ users: [user("first", ["teacher"])], has_more: true, next_cursor: "next" }).mockResolvedValueOnce({ users: [user("second", ["teacher"])], has_more: false });
    mocks.context.mockResolvedValue({ context: context("A", { appeal: appeal("A", { status: "submitted", assigned_to: "" }) }) });
    await render();
    expect(mocks.users).toHaveBeenCalledWith({ limit: 100, cursor: "next" }, expect.any(AbortSignal));
    expect(mocks.users.mock.calls[1][1]).toBe(mocks.users.mock.calls[0][1]);
    expect(control("reviewer").options).toEqual([{ value: "first", label: "first 姓名" }, { value: "second", label: "second 姓名" }]);
    mocks.users.mockRejectedValueOnce(new Error("没有人员管理权限"));
    await act(async () => click("刷新"));
    expect(host.querySelectorAll(".question-appeal-list article")).toHaveLength(2);
    expect(host.textContent).toContain("可分派教师暂时无法读取");
    expect(control("reviewer").options).toEqual([]);
    expect(host.querySelector('[data-alert="题目申诉暂时无法加载"]')).toBeNull();
  });

  it("转入重评后可以选择真实后续已发布版本结案，失败保留输入和revision", async () => {
    mocks.context.mockResolvedValue({ context: context("A", { appeal: appeal("A", { status: "upheld_pending_regrade", revision: 11, public_response: "正在重新评分" }), release_history: [{ id: "release", version: 2, source: "initial", status: "published", reason: "原版" }, { id: "next", version: 3, source: "regrade", status: "published", reason: "复评完成", eligible_for_resolution: true }, { id: "draft", version: 4, source: "regrade", status: "draft", reason: "未发布" }, { id: "unrelated", version: 5, source: "regrade", status: "published", reason: "另一任务" }] }) });
    await render();
    expect(host.textContent).toContain("已匹配本次复评结果：第 3 版 · 复评完成");
    expect(mocks.controls.has("result")).toBe(false);
    await act(async () => { reply("复核后本题得分已更正，请查看新版成绩。"); });
    mocks.resolve.mockRejectedValueOnce(new Error("resource_version_conflict"));
    await act(async () => click("公布复核结果"));
    expect(control("reply").value).toContain("复核后本题得分已更正"); expect(host.textContent).toContain("已匹配本次复评结果：第 3 版 · 复评完成");
    await act(async () => click("公布复核结果"));
    expect(mocks.resolve).toHaveBeenLastCalledWith("A", { new_release_id: "next", public_response: "复核后本题得分已更正，请查看新版成绩。", expected_revision: 11 });
    expect(host.textContent).toContain("结果已公布，学生可以在我的复核申请中查看");
  });

  it("关联复评只允许真实同题同版本任务，操作失败保留回复与选择", async () => {
    await render(); await act(async () => { reply("已受理，将按本题人工复评流程处理。"); job(""); });
    await act(async () => { expect(click("关联题目级复评")).toBeUndefined(); });
    expect(mocks.decide).not.toHaveBeenCalled(); expect(host.textContent).toContain("请先创建或选择同题同发布版本的复评任务");
    expect(control("job").options).toEqual([{ value: "governed-job", label: "本题人工复评 · 1 份答卷" }]);
    await act(async () => { job("governed-job"); });
    const pending = deferred<{ appeal: PublishedQuestionAppeal }>(); mocks.decide.mockReturnValueOnce(pending.promise);
    await act(async () => { click("关联题目级复评"); }); expect(control("关联题目级复评").loading).toBe(true);
    await act(async () => pending.reject(new Error("decision failed")));
    expect(control("关联题目级复评").loading).toBe(false); expect(control("job").value).toBe("governed-job"); expect(control("reply").value).toBe("已受理，将按本题人工复评流程处理。"); expect(mocks.changed).not.toHaveBeenCalled();
    await act(async () => { click("关联题目级复评"); });
    expect(mocks.decide).toHaveBeenLastCalledWith("A", { decision: "refer_regrade", public_response: "已受理，将按本题人工复评流程处理。", regrade_job_id: "governed-job", expected_revision: 3 }); expect(mocks.changed).toHaveBeenCalledTimes(1);
  });

  it("分派失败保留选项，成功后等待列表及用户刷新再通知", async () => {
    mocks.context.mockResolvedValue({ context: context("A", { appeal: appeal("A", { status: "submitted" }) }) });
    await render(); mocks.assign.mockRejectedValueOnce(new Error("assign failed"));
    await act(async () => { click("开始复核"); }); expect(control("开始复核").loading).toBe(false); expect(control("reviewer").value).toBe("teacher"); expect(mocks.changed).not.toHaveBeenCalled();
    const pendingUsers = deferred<{ users: ManagedUser[] }>(); mocks.users.mockReturnValueOnce(pendingUsers.promise);
    await act(async () => { click("开始复核"); });
    expect(mocks.list).toHaveBeenCalledTimes(2); expect(mocks.changed).not.toHaveBeenCalled(); expect(control("开始复核").loading).toBe(true);
    await act(async () => pendingUsers.resolve({ users: [user("teacher", ["teacher"])] }));
    expect(mocks.changed).toHaveBeenCalledTimes(1); expect(control("开始复核").loading).toBe(false);
  });

  it("处理结论等待刷新后通知，通知时详情重读尚可未完成", async () => {
    await render();
    await act(async () => reply("已核对原卷，维持原成绩。"));
    const pendingList = deferred<{ appeals: PublishedQuestionAppeal[] }>();
    const pendingDetail = deferred<{ context: PublishedQuestionAppealContext }>();
    mocks.list.mockReturnValueOnce(pendingList.promise); mocks.context.mockReturnValueOnce(pendingDetail.promise);
    await act(async () => { expect(click("答复并维持原成绩")).toBeUndefined(); });
    expect(mocks.changed).not.toHaveBeenCalled(); expect(control("答复并维持原成绩").loading).toBe(true); expect(mocks.context).toHaveBeenCalledTimes(1);
    await act(async () => pendingList.resolve({ appeals: [appeal("A"), appeal("B")] }));
    expect(mocks.changed).toHaveBeenCalledTimes(1); expect(mocks.context).toHaveBeenCalledTimes(2); expect(host.querySelector(".question-appeal-context")).toBeNull();
    await act(async () => pendingDetail.resolve({ context: context("A") }));
    expect(control("答复并维持原成绩").loading).toBe(false); expect(host.textContent).toContain("已答复学生，原成绩保持不变。");
  });

  it("答复已受理但队列刷新失败时同时提示结果和读取错误，重试不再提交", async () => {
    await render();
    await act(async () => reply("核对后维持原成绩"));
    mocks.list.mockRejectedValueOnce(new Error("队列暂时不可用"));
    await act(async () => click("答复并维持原成绩"));
    expect(host.textContent).toContain("已答复学生，原成绩保持不变。");
    expect(host.textContent).toContain("申请队列刷新失败");
    expect(mocks.changed).toHaveBeenCalledOnce();
    expect(mocks.context).toHaveBeenCalledTimes(2);
    await act(async () => click("刷新"));
    expect(host.textContent).not.toContain("申请队列刷新失败");
    expect(mocks.decide).toHaveBeenCalledOnce();
  });

  it("输入重渲染保持 DOM 与焦点，切换申请先确认再清理上条回复", async () => {
    vi.spyOn(opinionDraft, "saveOpinionDraft").mockReturnValue(false);
    await render(); const input = host.querySelector<HTMLTextAreaElement>("textarea")!; input.focus();
    await act(async () => { reply("A题复核草稿"); });
    expect(host.querySelector("textarea")).toBe(input); expect(document.activeElement).toBe(input);
    await act(async () => select("B")); expect(mocks.confirm).toHaveBeenCalledTimes(1); expect(control("reply").value).toBe(""); expect(control("job").value).toBeUndefined();
  });

  it("图像和归一化框保留原样，切换后撤销已经创建的 URL", async () => {
    mocks.context.mockImplementation(async (id: string) => ({ context: context(id, { answer_image_ready: id === "A", appeal: appeal(id, { selected_region: { coordinate_space: "canonical_image_normalized", x: 0.1, y: 0.2, width: 0.3, height: 0.4 } }) }) }));
    mocks.image.mockResolvedValue({ blob: new Blob(["mock answer"]) });
    await render(); expect(mocks.image).toHaveBeenCalledWith("A", expect.any(AbortSignal));
    const image = host.querySelector<HTMLImageElement>(".question-appeal-image img")!; expect(image.getAttribute("src")).toBe("blob:answer-A"); expect(image.alt).toBe("A 答题区域");
    const region = host.querySelector<HTMLElement>(".question-appeal-region")!; expect([region.style.left, region.style.top, region.style.width, region.style.height]).toEqual(["10%", "20%", "30%", "40%"]);
    await act(async () => select("B")); expect(mocks.revokeURL).toHaveBeenCalledWith("blob:answer-A"); expect(host.querySelector(".question-appeal-image img")).toBeNull(); expect(host.textContent).toContain("答题图暂不可用");
    expect(mocks.image).toHaveBeenCalledOnce();
    expect(host.textContent).not.toContain("重新读取答题图");
  });

  it("切换申请取消旧图下载，迟到文件不分配 URL，撤销读取权限时释放当前图", async () => {
    const late = deferred<{ blob: Blob }>();
    const answerB = new Blob(["B"]);
    mocks.context.mockImplementation(async (id: string) => ({ context: context(id, { answer_image_ready: true }) }));
    mocks.image.mockReturnValueOnce(late.promise).mockResolvedValueOnce({ blob: answerB });
    mocks.createURL.mockReturnValue("blob:answer-B");
    await render();
    const signal = mocks.image.mock.calls[0][1] as AbortSignal;
    expect(signal.aborted).toBe(false);
    await act(async () => select("B"));
    expect(signal.aborted).toBe(true);
    await act(async () => late.resolve({ blob: new Blob(["A"]) }));
    expect(mocks.createURL).toHaveBeenCalledOnce();
    expect(mocks.createURL).toHaveBeenCalledWith(answerB);
    expect(host.querySelector("img")?.getAttribute("src")).toBe("blob:answer-B");
    await act(async () => mount(<QuestionAppealWorkspace examId="exam" canManage canWork canManageScores canRead={false} />));
    expect(host.textContent).toBe("");
    expect(mocks.revokeURL).toHaveBeenCalledExactlyOnceWith("blob:answer-B");
    expect(mocks.list).toHaveBeenCalledOnce();
  });

  it.each([
    { coordinate_space: "source_image_pixels", x: 1, y: 2, width: 3, height: 4 },
    { coordinate_space: "canonical_image_normalized", x: "0.1", y: 0.2, width: 0.3, height: 0.4 }
  ])("非标准坐标系或非 number 坐标不渲染区域框", async (region) => {
    mocks.context.mockResolvedValue({ context: context("A", { answer_image_ready: true, appeal: appeal("A", { selected_region: region }) }) });
    mocks.image.mockResolvedValue({ blob: new Blob(["mock answer"]) });
    await render(); expect(host.querySelector(".question-appeal-image img")).not.toBeNull(); expect(host.querySelector(".question-appeal-region")).toBeNull();
  });

  it("图像请求失败不影响冻结事实，仍显示原图像不可用提示", async () => {
    mocks.context.mockResolvedValue({ context: context("A", { answer_image_ready: true }) }); mocks.image.mockRejectedValue(new Error("image failed"));
    await render(); expect(host.querySelector(".question-appeal-facts")?.textContent).toContain("A 学生说明"); expect(host.querySelector(".question-appeal-image img")).toBeNull(); expect(host.textContent).toContain("答题图暂不可用");
  });

  it("答题图单独重试保留教师意见、零分建议和说明，卸载后释放 URL", async () => {
    mocks.context.mockResolvedValue({ context: context("A", { answer_image_ready: true }) });
    mocks.image.mockRejectedValueOnce(new Error("image failed")).mockResolvedValueOnce({ blob: new Blob(["A"]) });
    await render({ canManage: false, canManageScores: false, currentUserId: "teacher", personalScope: true });
    await act(async () => {
      (control("opinion").onChange as (value: string) => void)("needs_evidence");
      (control("suggested-score").onChange as (value: number) => void)(0);
      (control("explanation").onChange as (event: { target: { value: string } }) => void)({ target: { value: "请核对第二页" } });
    });
    expect(mocks.image).toHaveBeenCalledOnce();
    await act(async () => click("重新读取答题图"));
    expect(mocks.context).toHaveBeenCalledOnce();
    expect(mocks.image).toHaveBeenCalledTimes(2);
    expect(host.querySelector("img")?.getAttribute("src")).toBe("blob:answer-A");
    expect(control("opinion").value).toBe("needs_evidence");
    expect(control("suggested-score").value).toBe(0);
    expect(control("explanation").value).toBe("请核对第二页");
    expect(mocks.opinion).not.toHaveBeenCalled();
    await act(async () => mount(null));
    expect(mocks.revokeURL).toHaveBeenCalledExactlyOnceWith("blob:answer-A");
  });

  it("合法 rubric 标量键、零分与原标签空白保持，历史回退仍可见", async () => {
    mocks.context.mockResolvedValue({ context: context("A", { rubric_snapshot: { points: [null, "bad", { id: 0, code: "代码", score: 0, points: 9 }, { id: false, name: "  名称  ", points: 2 }, {}] }, release_history: [{ id: "old", version: 1, source: "regrade", status: "superseded", reason: "重评" }, { id: "unknown", version: 3, source: "unknown", status: "unknown", reason: "未知" }] }) });
    await render(); expect(host.querySelector('[data-item-key="0"]')?.textContent).toContain("代码0 分"); expect(host.querySelector('[data-item-key="false"]')?.textContent).toContain("  名称  2 分");
    expect(host.textContent).toContain("评分点 5"); expect(host.textContent).toContain("重评发布已被替代"); expect(host.textContent).toContain("其他来源未知状态");
  });
});
