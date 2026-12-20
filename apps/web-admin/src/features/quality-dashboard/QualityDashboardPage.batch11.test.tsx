// @vitest-environment jsdom
import { act, type ReactNode } from "react";
import { createRoot, type Root } from "react-dom/client";
import { notifyManager, onlineManager, QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { QualityDashboard } from "../../api/qualityDashboard";
import type { BackmarkBatch, BackmarkSummary } from "../../api/backmark";
import { ApiClientError } from "../../api/client";
import { setBusinessCommandScope } from "../../api/businessCommand";
import { AuthProvider } from "../../auth/AuthContext";
import type { SessionUser } from "../../auth/session";
import { QualityDashboardPage } from "./QualityDashboardPage";

const mocks = vi.hoisted(() => ({
  dashboard: vi.fn(), seed: vi.fn(), saveSeed: vi.fn(), batches: vi.fn(), users: vi.fn(), summary: vi.fn(), releases: vi.fn(),
  preview: vi.fn(), create: vi.fn(), regradePreview: vi.fn(), regradeCreate: vi.fn(), incidents: vi.fn(), resolve: vi.fn(), recompute: vi.fn(),
  message: { success: vi.fn(), error: vi.fn(), warning: vi.fn() },
  forms: [] as Array<{
    setFieldsValue: (values: Record<string, unknown>) => void;
    getFieldsValue: () => Record<string, unknown>;
    validateFields: () => Promise<Record<string, unknown>>;
  }>
}));
vi.mock("../../api/qualityDashboard", () => ({ getExamQualityDashboard: mocks.dashboard }));
vi.mock("../../api/qualityOperations", () => ({ getSeedPolicy: mocks.seed, putSeedPolicy: mocks.saveSeed, listBackmarkBatches: mocks.batches }));
vi.mock("../../api/backmark", () => ({ getBackmarkBatch: mocks.summary, previewBackmarkBatch: mocks.preview, createBackmarkBatch: mocks.create, previewBackmarkBatchRegrade: mocks.regradePreview, createBackmarkBatchRegradeJob: mocks.regradeCreate }));
vi.mock("../../api/scoreReleases", () => ({ listScoreReleases: mocks.releases }));
vi.mock("../../api/workflowActors", () => ({ listReviewActors: mocks.users }));
vi.mock("../../api/graderDrift", () => ({ listGradingQualityIncidents: mocks.incidents, resolveGradingQualityIncident: mocks.resolve, recomputeGraderDrift: mocks.recompute }));
vi.mock("../../components/common/PageState", () => ({ LoadingState: ({ label }: { label: string }) => <p>{label}</p>, ErrorState: ({ message }: { message: string }) => <p>{message}</p> }));
vi.mock("../gold-papers/GoldPaperManagerDrawer", () => ({ GoldPaperManagerDrawer: ({ examId, questionId }: { examId: string; questionId: string }) => <div data-material="gold">{examId}:{questionId}</div> }));
vi.mock("../calibration/CalibrationDrawer", () => ({ CalibrationDrawer: ({ examId, questionId }: { examId: string; questionId: string }) => <div data-material="calibration">{examId}:{questionId}</div> }));
vi.mock("../answer-groups/AnswerGroupingDrawer", () => ({ AnswerGroupingDrawer: ({ examId, initialQuestionId }: { examId: string; initialQuestionId: string }) => <div data-material="groups">{examId}:{initialQuestionId}</div> }));

// 组件 mock 只转交字段和回调，用同一公共页面输入核对展示与请求；不模拟 Ant Design 校验规则。
vi.mock("antd", async () => {
  const React = await import("react");
  type Store = {
    values: Record<string, unknown>; version: number; listeners: Set<() => void>;
    setFieldsValue: (values: Record<string, unknown>) => void; getFieldsValue: () => Record<string, unknown>;
    getFieldValue: (name: string) => unknown; validateFields: () => Promise<Record<string, unknown>>;
    subscribe: (listener: () => void) => () => void;
  };
  const Context = React.createContext<{ store: Store; change?: (changed: Record<string, unknown>) => void } | null>(null);
  function makeStore(): Store {
    const store: Store = {
      values: {}, version: 0, listeners: new Set(),
      setFieldsValue(values) { Object.assign(store.values, values); store.version++; for (const listener of store.listeners) listener(); },
      getFieldsValue() { return { ...store.values }; }, getFieldValue(name) { return store.values[name]; },
      async validateFields() { return store.getFieldsValue(); },
      subscribe(listener) { store.listeners.add(listener); return () => { store.listeners.delete(listener); }; }
    };
    mocks.forms.push(store);
    return store;
  }
  function FormItem({ name, label, valuePropName = "value", children, getValueProps, normalize }: {
    name?: string; label?: string; valuePropName?: string;
    getValueProps?: (value: unknown) => Record<string, unknown>; normalize?: (value: unknown) => unknown;
    children: React.ReactElement<Record<string, unknown>> | ((form: Store) => ReactNode);
  }) {
    const context = React.useContext(Context)!;
    React.useSyncExternalStore(context.store.subscribe, () => context.store.version);
    if (typeof children === "function") return children(context.store);
    if (!name) return <label>{label}{children}</label>;
    return <label data-field={name}>{label}{React.cloneElement(children, {
      ...(getValueProps ? getValueProps(context.store.getFieldValue(name)) : { [valuePropName]: context.store.getFieldValue(name) ?? "" }),
      onChange: (value: unknown) => {
        const next = typeof value === "object" && value !== null && "target" in value ? (value.target as HTMLInputElement).value : value;
        const stored = normalize ? normalize(next) : next;
        context.store.setFieldsValue({ [name]: stored }); context.change?.({ [name]: stored });
      }
    })}</label>;
  }
  const Form = Object.assign(({ form, onValuesChange, children }: { form: Store; onValuesChange?: (changed: Record<string, unknown>) => void; children: ReactNode }) =>
    <Context.Provider value={{ store: form, change: onValuesChange }}>{children}</Context.Provider>, { useForm: () => [React.useState(makeStore)[0]], Item: FormItem });
  const Space = Object.assign(({ children }: { children: ReactNode }) => <div>{children}</div>, { Compact: ({ children }: { children: ReactNode }) => <div>{children}</div> });
  function Table({ dataSource, columns, rowKey, footer, expandable, locale }: {
    dataSource: Record<string, unknown>[];
    columns: Array<{ title: string; dataIndex?: string | string[]; render?: (value: unknown, record: Record<string, unknown>) => ReactNode }>;
    rowKey: string | ((row: Record<string, unknown>) => string); footer?: () => ReactNode;
    expandable?: { expandedRowRender: (row: Record<string, unknown>) => ReactNode }; locale?: { emptyText: string };
  }) {
    return <><table><tbody>{dataSource.map((row) => {
      const id = typeof rowKey === "function" ? rowKey(row) : String(row[rowKey]);
      return <React.Fragment key={id}><tr data-row={id}>{columns.map((column) => {
        const path = Array.isArray(column.dataIndex) ? column.dataIndex : [column.dataIndex];
        const value = path.reduce<unknown>((current, key) => key && current && typeof current === "object" ? (current as Record<string, unknown>)[key] : undefined, row);
        return <td key={column.title} data-column={column.title}>{column.render ? column.render(value, row) : String(value ?? "")}</td>;
      })}</tr>{expandable ? <tr><td>{expandable.expandedRowRender(row)}</td></tr> : null}</React.Fragment>;
    })}</tbody></table>{!dataSource.length ? locale?.emptyText : null}{footer?.()}</>;
  }
  return {
    App: { useApp: () => ({ message: mocks.message }) }, Form, Space, Table,
    Button: ({ children, onClick, loading, disabled }: { children: ReactNode; onClick?: () => void; loading?: boolean; disabled?: boolean }) => <button type="button" disabled={loading || disabled} onClick={onClick}>{children}</button>,
    Drawer: ({ title, open, extra, children, onClose }: { title: string; open: boolean; extra?: ReactNode; children: ReactNode; onClose: () => void }) => open ? <section data-drawer={title}><h2>{title}</h2><button onClick={onClose}>关闭工作区</button>{extra}{children}</section> : null,
    Alert: ({ type, message, description, action }: { type: string; message: string; description?: string; action?: ReactNode }) => <aside data-tone={type}><strong>{message}</strong><p>{description}</p>{action}</aside>,
    Tag: ({ color, children }: { color?: string; children: ReactNode }) => <span data-tone={color}>{children}</span>,
    Statistic: ({ title, value }: { title: string; value: number }) => <span>{title}{value}</span>,
    Empty: Object.assign(({ description }: { description: string }) => <p>{description}</p>, { PRESENTED_IMAGE_SIMPLE: "simple" }),
    Descriptions: ({ items }: { items: Array<{ key: string; label: string; children: ReactNode }> }) => <dl>{items.map((item) => <div key={item.key} data-description={item.label}><dt>{item.label}</dt><dd>{item.children}</dd></div>)}</dl>,
    Collapse: ({ items }: { items: Array<{ key: string; label: string; children: ReactNode }> }) => <div>{items.map((item) => <section key={item.key}><h3>{item.label}</h3>{item.children}</section>)}</div>,
    Select: ({ options, value, placeholder, onChange }: { options: Array<{ value: string; label: string }>; value?: string; placeholder?: string; onChange?: (value: string) => void }) => <select aria-label={placeholder} value={value ?? ""} onChange={(event) => onChange?.(event.target.value)}>{options.map((option) => <option key={option.value} value={option.value}>{option.label}</option>)}</select>,
    Input: ({ value, onChange }: { value?: string; onChange?: React.ChangeEventHandler<HTMLInputElement> }) => <input value={value ?? ""} onChange={onChange} />,
    InputNumber: ({ value, onChange }: { value?: number; onChange?: (value: number) => void }) => <input type="number" value={value ?? ""} onChange={(event) => onChange?.(Number(event.target.value))} />,
    Switch: ({ checked, onChange }: { checked: boolean; onChange: (checked: boolean) => void }) => <input type="checkbox" checked={Boolean(checked)} onChange={(event) => onChange(event.target.checked)} />,
    DatePicker: { RangePicker: () => <input aria-label="date range" readOnly /> }
  };
});

const now = "2026-10-01T01:02:03Z";
const ratio = { numerator: 0, denominator: 0, sample_size: 0 };
function dashboard(gate: QualityDashboard["gate"] = "ready"): QualityDashboard {
  return { exam_id: "exam", gate, blocking: [], warnings: [], generated_at: now, questions: [{
    question: { id: "q1", question_no: "Q1", archetype_code: "", risk_tier: "", max_score: 10 }, gate,
    gold: { ready: true, active_approved: 2, gaps: [], score_bands: [] },
    calibration: { configured: false, completed: 0, passed: 0, pass_rate: ratio, graders: [] },
    seed: { policy_status: "paused", sample_size: 0, exact_agreement: ratio, within_one_agreement: ratio, criterion_agreement: ratio, graders: [] },
    human_human_agreement: { sample_size: 0, within_rule_agreement: ratio, open_cases: 0 },
    answer_groups: { group_count: 0, member_count: 0, open_sample_groups: 0 }, drift: { open_warnings: 0, open_critical: 0, incidents: [] },
    backmark: { open_batches: 1, pending_items: 0, completed_items: 1, correction_rate: ratio }, findings: []
  }] };
}
const batch: BackmarkBatch = { id: "batch", exam_id: "exam", question_id: "q1", source_incident_id: "incident", selector: {}, policy: { disposition: "regrade" }, affected_count: 10, status: "ready_for_confirmation", created_by: "admin", created_at: now, updated_at: now };
const backmarkItem: BackmarkSummary["items"][number] = { id: "item", batch_id: "batch", review_task_id: "task", original_grade_id: "grade", original_reviewer_id: "original", reassigned_to: "grader", original_score: 0, max_score: 10, status: "regrade_required", revision: 1, created_at: now, updated_at: now };
const openIncident = { id: "incident", exam_id: "exam", question_id: "q1", grader_id: "grader", status: "open", severity: "warning", type: "grader_bias_high", metric_snapshot: {}, created_at: now };
function summary(overrides: Partial<BackmarkSummary> = {}): BackmarkSummary { return { batch, items: [], diff_histogram: [], regrade_required_count: 8, ...overrides }; }
function deferred<T>() { let resolve!: (value: T) => void; const promise = new Promise<T>((done) => { resolve = done; }); return { promise, resolve }; }

const dashboardUser: SessionUser = {
  id: "manager", username: "manager", displayName: "管理员", name: "管理员", role: "school_admin",
  roles: ["school_admin"], tenant: "tenant", school: "school", currentExam: "", permissions: ["review:manage"],
  publicComputer: false, organizationScope: { resolved: true, tenantWide: false, schoolIds: ["school"], gradeIds: [], classIds: [] }
};
const logout = () => undefined;

describe("质量看板展示职责回归", () => {
  let host: HTMLDivElement;
  let root: Root;
  let queryClient: QueryClient;
  beforeEach(() => {
    vi.resetAllMocks(); mocks.forms.length = 0;
    setBusinessCommandScope(dashboardUser.tenant, dashboardUser.id);
    Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true });
    queryClient = new QueryClient();
    notifyManager.setScheduler(queueMicrotask);
    mocks.dashboard.mockResolvedValue({ dashboard: dashboard() }); mocks.batches.mockResolvedValue({ backmark_batches: [batch], has_more: true, next_cursor: "batch-next" });
    mocks.users.mockResolvedValue([{ id: "grader", display_name: "阅卷员", username: "grader" }]);
    mocks.summary.mockResolvedValue({ backmark: summary(), has_more: true, next_cursor: "item-next" });
    mocks.releases.mockResolvedValue({ score_releases: [
      { id: "draft", exam_id: "exam", status: "draft" }, { id: "release", exam_id: "exam", status: "published", version: 1, reason: "" },
      { id: "release-2", exam_id: "exam", status: "published", version: 2, reason: "补发" }
    ] });
    mocks.regradePreview.mockImplementation(async (_id: string, { source_release_id }: { source_release_id: string }) => ({
      preview: { exam_id: "exam", question_id: "q1", source_release_id, affected_count: 8, source_release_version: source_release_id === "release" ? 1 : 2 }
    }));
    mocks.regradeCreate.mockImplementation(async (_id: string, { source_release_id }: { source_release_id: string }) => ({
      regrade: { job: { exam_id: "exam", question_id: "q1", source_release_id, affected_count: 8 } }
    }));
    mocks.preview.mockResolvedValue({ preview: { affected_count: 1, selector_hash: "hash", time_range: {}, score_bands: [] } });
    mocks.recompute.mockResolvedValue({});
    mocks.incidents.mockResolvedValue({ incidents: [] });
    mocks.seed.mockResolvedValue({ policy: { exam_id: "exam", question_id: "q1", rate: .1, min_interval: 10, max_interval: 30, status: "active", revision: 3 } });
    mocks.saveSeed.mockResolvedValue({ policy: { exam_id: "exam", question_id: "q1", rate: .1, min_interval: 10, max_interval: 30, status: "paused", revision: 4 } });
    host = document.createElement("div"); document.body.append(host); root = createRoot(host);
  });
  afterEach(async () => {
    await act(async () => root.unmount());
    setBusinessCommandScope("", "");
    queryClient.clear();
    notifyManager.setScheduler((callback) => setTimeout(callback, 0));
    host.remove();
    vi.restoreAllMocks();
  });
  async function render(canManage = true, user = dashboardUser, examId = "exam") {
    await act(async () => root.render(
      <QueryClientProvider client={queryClient}>
        <AuthProvider user={user} logout={logout}><QualityDashboardPage examId={examId} canManage={canManage} /></AuthProvider>
      </QueryClientProvider>
    ));
  }
  function button(label: string, scope: ParentNode = host) { const found = [...scope.querySelectorAll<HTMLButtonElement>("button")].find((item) => item.textContent === label); expect(found).toBeDefined(); return found!; }
  async function click(label: string, scope: ParentNode = host) { await act(async () => button(label, scope).click()); }
  it("换考试取消旧查询，同账号授权变化时重新读取且不显示旧数据", async () => {
    const first = deferred<{ dashboard: QualityDashboard }>();
    const refreshed = deferred<{ dashboard: QualityDashboard }>();
    const next = dashboard();
    next.exam_id = "another-exam";
    next.questions[0].question.question_no = "新考试题号";
    const stale = dashboard();
    stale.questions[0].question.question_no = "旧考试题号";
    mocks.dashboard.mockReturnValueOnce(first.promise).mockResolvedValueOnce({ dashboard: next }).mockReturnValueOnce(refreshed.promise);

    await render();
    const originalSignal = mocks.dashboard.mock.calls[0][1] as AbortSignal;
    await render(true, dashboardUser, "another-exam");
    expect(originalSignal.aborted).toBe(true);
    expect(mocks.dashboard).toHaveBeenLastCalledWith("another-exam", expect.any(AbortSignal));
    expect(host.textContent).toContain("新考试题号");
    await act(async () => first.resolve({ dashboard: stale }));
    expect(host.textContent).not.toContain("旧考试题号");

    await render(false, { ...dashboardUser, permissions: [] }, "another-exam");
    expect(mocks.dashboard).toHaveBeenCalledTimes(3);
    expect(host.textContent).toContain("正在加载评分质量");
    expect(host.textContent).not.toContain("新考试题号");
    await act(async () => refreshed.resolve({ dashboard: next }));
    expect(host.textContent).toContain("新考试题号");
  });
  async function openSummary() { await render(); await click("创建回标"); await click("查看差异"); }
  const drawer = () => host.querySelector<HTMLElement>('[data-drawer="回标差异与复评交接"]')!;

  it("差异首次读取失败结束加载，刷新按已选择批次重新读取", async () => {
    mocks.summary.mockRejectedValueOnce(new Error("差异暂不可读"));
    await openSummary();
    expect(drawer().textContent).toContain("回标差异读取失败");
    expect(drawer().textContent).toContain("差异暂不可读");
    expect(drawer().textContent).not.toContain("正在加载回标差异");
    await click("刷新", drawer());
    expect(mocks.summary).toHaveBeenCalledTimes(2);
    expect(mocks.summary).toHaveBeenLastCalledWith("batch", { status: "regrade_required" }, expect.any(AbortSignal));
    expect(drawer().querySelector('[data-description="回标题目"] dd')?.textContent).toBe("Q1");
  });

  it.each(["releases", "users"] as const)("%s 交接读取失败不遮住已成功的差异，可同页重读恢复", async (part) => {
    await render(); await click("创建回标");
    mocks[part].mockRejectedValueOnce(new Error("交接目录暂不可读"));
    await click("查看差异");
    expect(drawer().querySelector('[data-description="受影响答卷"] dd')?.textContent).toBe("10 份");
    expect(drawer().textContent).toContain("回标差异已读取，复评交接资料尚未齐全");
    expect(drawer().textContent).not.toContain("正在加载回标差异");
    await click("重新读取交接资料", drawer());
    expect(button("预览正式复评范围", drawer()).disabled).toBe(false);
  });

  it("切批次后迟到差异不能覆盖新题，关闭后结果不能重开工作区", async () => {
    const first = deferred<{ backmark: BackmarkSummary; has_more: boolean }>();
    const value = dashboard(); value.questions.push({ ...value.questions[0], question: { ...value.questions[0].question, id: "q2", question_no: "Q2" } });
    mocks.dashboard.mockResolvedValue({ dashboard: value });
    const secondBatch = { ...batch, id: "batch-2", question_id: "q2", affected_count: 20 };
    mocks.batches.mockResolvedValue({ backmark_batches: [batch, secondBatch], has_more: false });
    mocks.summary.mockReturnValueOnce(first.promise).mockResolvedValueOnce({ backmark: summary({ batch: secondBatch }), has_more: false });
    await render(); await click("创建回标");
    await click("查看差异", host.querySelector('[data-row="batch"]')!);
    await click("查看差异", host.querySelector('[data-row="batch-2"]')!);
    await act(async () => first.resolve({ backmark: summary(), has_more: false }));
    expect(drawer().querySelector('[data-description="回标题目"] dd')?.textContent).toBe("Q2");
    expect(drawer().querySelector('[data-description="受影响答卷"] dd')?.textContent).toBe("20 份");
    const late = deferred<{ backmark: BackmarkSummary; has_more: boolean }>();
    mocks.summary.mockReturnValueOnce(late.promise);
    await click("刷新", drawer()); await click("关闭工作区", drawer());
    await act(async () => late.resolve({ backmark: summary(), has_more: false }));
    expect(drawer()).toBeNull();
  });

  it("重登取消本次交接资料读取，重开同一批次也不接收上次的迟到页", async () => {
    const pending = deferred<unknown>();
    await render(); await click("创建回标");
    for (const read of [mocks.summary, mocks.users, mocks.releases]) read.mockReturnValueOnce(pending.promise);
    await click("查看差异");
    const actorSignal = mocks.users.mock.calls[1][1] as AbortSignal;
    const summarySignal = mocks.summary.mock.calls[0][2] as AbortSignal;
    const releaseSignal = mocks.releases.mock.calls[0][1] as AbortSignal;
    await act(async () => setBusinessCommandScope("tenant", "manager"));
    expect(summarySignal.aborted).toBe(true);
    expect(actorSignal.aborted).toBe(true);
    expect(releaseSignal.aborted).toBe(true);
    await click("创建回标"); await click("查看差异");
    await act(async () => pending.resolve({ backmark: summary({ batch: { ...batch, affected_count: 42 } }) }));
    expect(drawer().querySelector('[data-description="受影响答卷"] dd')?.textContent).toBe("10 份");
  });

  it("差异续页重复时去重并停止，刷新只读首屏，临时失败保留证据并禁止交接", async () => {
    mocks.summary.mockResolvedValue({ backmark: summary({ items: [backmarkItem] }), has_more: true, next_cursor: "item-next" });
    await openSummary();
    await click("加载更多回标结果", drawer());
    expect(drawer().querySelectorAll('[data-row="item"]')).toHaveLength(1);
    expect(drawer().textContent).toContain("回标差异分页未能继续");
    expect(drawer().textContent).not.toContain("加载更多回标结果");
    mocks.summary.mockRejectedValueOnce(new Error("差异暂不可读"));
    await click("刷新", drawer());
    expect(drawer().textContent).toContain("刷新失败，暂时保留上次读取的差异");
    expect(drawer().querySelector('[data-row="item"]')).not.toBeNull();
    expect(drawer().textContent).not.toContain("预览正式复评范围");
    await click("重新读取回标差异", drawer());
    expect(mocks.summary).toHaveBeenCalledTimes(4);
    expect(mocks.summary).toHaveBeenLastCalledWith("batch", { status: "regrade_required" }, expect.any(AbortSignal));
    expect(button("预览正式复评范围", drawer()).disabled).toBe(false);
  });

  it("差异续页拒绝访问后隐藏旧证据，重试遇到普通错误也不恢复旧页", async () => {
    await openSummary();
    await click("预览正式复评范围", drawer());
    mocks.summary.mockRejectedValueOnce(new ApiClientError(403, "forbidden", "denied")).mockRejectedValueOnce(new Error("暂不可读"));
    await click("加载更多回标结果", drawer());
    expect(drawer().textContent).toContain("回标差异读取失败");
    expect(drawer().textContent).not.toContain("创建复评任务");
    await click("重新读取回标差异", drawer());
    expect(drawer().querySelector('[data-description="受影响答卷"]')).toBeNull();
    expect(drawer().textContent).toContain("暂不可读");
  });

  it("拒绝跨考试版本和串批次的差异续页，仍展示本批次已读取的证据", async () => {
    mocks.releases.mockResolvedValueOnce({ score_releases: [{ id: "wrong", exam_id: "other", status: "published" }] });
    await openSummary();
    expect(drawer().textContent).toContain("成绩版本与当前考试不一致");
    mocks.summary.mockResolvedValueOnce({ backmark: summary({ batch: { ...batch, id: "other", affected_count: 90 } }) });
    await click("加载更多回标结果", drawer());
    expect(drawer().textContent).toContain("返回的差异与当前批次不一致");
    expect(drawer().querySelector('[data-description="受影响答卷"] dd')?.textContent).toBe("10 份");
    expect(drawer().textContent).not.toContain("预览正式复评范围");
  });

  it("同名教师的回标与复评选项均含账号，确认和成功回执显示实际接手人", async () => {
    mocks.users.mockResolvedValue([{ id: "grader", display_name: "王老师", username: "wang.math" }, { id: "grader-2", display_name: "王老师", username: "wang.physics" }]);
    await openSummary();
    for (const field of ["grader_id", "reassigned_to"]) expect(host.querySelector(`[data-field="${field}"] select`)?.textContent).toContain("王老师（账号：wang.physics）");
    const assignee = drawer().querySelector<HTMLSelectElement>('select[aria-label="选择复评阅卷员"]')!;
    await act(async () => { assignee.value = "grader-2"; assignee.dispatchEvent(new Event("change", { bubbles: true })); });
    await click("预览正式复评范围", drawer());
    expect(drawer().textContent).toContain("Q1 · 接手教师：王老师（账号：wang.physics）");
    await click("创建复评任务", drawer());
    expect(mocks.regradeCreate).toHaveBeenCalledWith("batch", { source_release_id: "release", assignee_id: "grader-2" });
    expect(mocks.message.success).toHaveBeenCalledWith(expect.stringContaining("接手教师：王老师（账号：wang.physics）"));
  });

  it("回标历史和差异主信息显示题号、份数、时间及中文去向", async () => {
    await openSummary();
    const row = host.querySelector('[data-row="batch"]')!;
    expect(row.querySelector('[data-column="题目"]')?.textContent).toBe("Q1");
    expect(row.querySelector('[data-column="影响答卷"]')?.textContent).toBe("10 份");
    expect(row.querySelector('[data-column="状态"]')?.textContent).toBe("待确认");
    expect(row.querySelector('[data-column="创建时间"]')?.textContent).toContain("2026");
    expect(row.querySelector('[data-column="差异去向"]')?.textContent).toBe("进入题目重评流程");
    expect(drawer().querySelector('[data-description="差异去向"] dd')?.textContent).toBe("进入题目重评流程");
  });

  it.each([
    ["blocked", "不可发布", "error", "存在必须先处置的质量问题，不能发布成绩。"],
    ["ready", "可继续", "success", "未发现阻断性质量事件；其他发布条件以成绩发布检查为准。"],
    ["warning", "需要关注", "warning", "当前没有阻断项，但仍有待补齐的质量证据或处理项。"],
    ["insufficient_data", "需要关注", "warning", "当前没有阻断项，但仍有待补齐的质量证据或处理项。"]
  ])("发布状态 %s 与题目证据保留原展示", async (gate, label, tone, description) => {
    mocks.dashboard.mockResolvedValue({ dashboard: dashboard(gate as QualityDashboard["gate"]) }); await render(false);
    expect(host.querySelector("aside")?.getAttribute("data-tone")).toBe(tone); expect(host.querySelector("aside strong")?.textContent).toBe(`评分质量检查：${label}`); expect(host.querySelector("aside p")?.textContent).toBe(description);
    expect(host.querySelector('[data-column="质量状态"] [data-tone]')?.textContent).toBe(label);
    expect(host.textContent).toContain("样本不足 · 0 份"); expect(host.textContent).toContain("当前没有待处理事项");
    expect([...host.querySelectorAll("button")].map((item) => item.textContent)).toEqual(["刷新"]);
  });

  it.each([
    ["completed", "已完成"], ["cancelled", "已取消"], ["ready_for_confirmation", "待确认"],
    // 刻意模拟服务端返回 SDK 尚未识别的状态，核对界面兜底；不放宽生产状态枚举。
    ["other" as unknown as BackmarkBatch["status"], "处理中"]
  ] as const)("批次 %s 保留状态兜底", async (status, label) => {
    mocks.summary.mockResolvedValue({ backmark: summary({ batch: { ...batch, status } }), has_more: false }); await openSummary();
    expect(drawer().querySelector('[data-description="批次状态"] dd')?.textContent).toBe(label);
  });

  it.each([
    { count: 0, status: "ready_for_confirmation", releases: true, expected: "没有需要题目复评的严重差异" },
    { count: 8, status: "completed", releases: true, expected: "回标批次尚未完成" },
    { count: 8, status: "ready_for_confirmation", releases: false, expected: "当前考试没有已发布的成绩版本" }
  ] as const)("复评条件 count=$count/status=$status 保留优先级", async ({ count, status, releases, expected }) => {
    mocks.summary.mockResolvedValue({ backmark: summary({ batch: { ...batch, status }, regrade_required_count: count }), has_more: false }); if (!releases) mocks.releases.mockResolvedValue({ score_releases: [] }); await openSummary();
    expect(drawer().textContent).toContain(expected); expect([...drawer().querySelectorAll("button")].some((item) => item.textContent === "预览正式复评范围")).toBe(false);
  });

  it("分差区分缺失、负数、零、正数，只列严重项", async () => {
    mocks.summary.mockResolvedValue({ backmark: summary({ items: [undefined, -1, 0, 1].map((diff, index) => ({ ...backmarkItem, id: `item-${index}`, diff })), diff_histogram: [{ delta: -1, count: 1 }, { delta: 0, count: 1 }, { delta: 1, count: 1 }] }), has_more: false }); await openSummary();
    expect([...drawer().querySelectorAll('[data-column="分差"]')].map((cell) => cell.textContent)).toEqual(["-", "-1", "0", "+1"]);
    expect([...drawer().querySelectorAll('[data-column="新旧分差"]')].map((cell) => cell.textContent)).toEqual(["-1 分", "0 分", "+1 分"]);
  });

  it("批次和严重项分页分别追加，空当前页仍按总数显示复评入口", async () => {
    await render(); await click("创建回标"); mocks.batches.mockResolvedValueOnce({ backmark_batches: [{ ...batch, id: "batch-2" }], has_more: false }); await click("加载更多批次");
    expect(mocks.batches).toHaveBeenLastCalledWith("exam", "batch-next", expect.any(AbortSignal)); expect(host.querySelector('[data-row="batch-2"]')).not.toBeNull();
    await click("查看差异"); expect(drawer().textContent).toContain("转入题目复评"); expect(drawer().textContent).toContain("当前页暂无需重评项，请加载更多结果");
    mocks.summary.mockResolvedValueOnce({ backmark: summary(), has_more: false }); await click("加载更多回标结果", drawer());
    expect(mocks.summary).toHaveBeenLastCalledWith("batch", { limit: 50, cursor: "item-next", status: "regrade_required" }, expect.any(AbortSignal));
  });

  it("复评选择变化清预览，创建保持批次和来源版本请求", async () => {
    await openSummary(); await click("预览正式复评范围", drawer()); expect(mocks.regradePreview).toHaveBeenCalledWith("batch", { source_release_id: "release", assignee_id: "grader" }); expect(drawer().textContent).toContain("将冻结 8 份答卷");
    const select = drawer().querySelector<HTMLSelectElement>('select[aria-label="选择已发布成绩版本"]')!;
    await act(async () => { select.value = "release-2"; select.dispatchEvent(new Event("change", { bubbles: true })); }); expect(drawer().textContent).not.toContain("将冻结");
    await click("预览正式复评范围", drawer()); await click("创建复评任务", drawer());
    expect(mocks.regradeCreate).toHaveBeenCalledWith("batch", { source_release_id: "release-2", assignee_id: "grader" }); expect(drawer()).toBeNull(); expect(mocks.dashboard).toHaveBeenCalledTimes(2);
  });

  it("切换接手教师后即使选回原账号，迟到预览也不能覆盖新预览", async () => {
    const first = deferred<unknown>();
    mocks.users.mockResolvedValue([{ id: "grader", username: "grader" }, { id: "another", username: "another" }]);
    mocks.regradePreview.mockReturnValueOnce(first.promise);
    await openSummary();
    const preview = button("预览正式复评范围", drawer());
    await act(async () => { preview.click(); preview.click(); });
    expect(mocks.regradePreview).toHaveBeenCalledTimes(1);
    // 直接触发选择回调，模拟下拉框禁用前已排队的变更，检验相同账号的两次预览也能隔离。
    const field = drawer().querySelector<HTMLSelectElement>('select[aria-label="选择复评阅卷员"]')!;
    for (const value of ["another", "grader"]) {
      await act(async () => { field.value = value; field.dispatchEvent(new Event("change", { bubbles: true })); });
    }
    await click("预览正式复评范围", drawer());
    await act(async () => first.resolve({ preview: { exam_id: "exam", question_id: "q1", source_release_id: "release", affected_count: 99 } }));
    expect(drawer().textContent).toContain("将冻结 8 份答卷");
    expect(mocks.regradePreview).toHaveBeenCalledTimes(2);
  });

  it("错版本预览不能提交，跨题的复评回执不能误报为本题成功", async () => {
    mocks.regradePreview.mockResolvedValueOnce({ preview: { exam_id: "exam", question_id: "q1", source_release_id: "release-2" } });
    await openSummary(); await click("预览正式复评范围", drawer());
    expect(mocks.message.error).toHaveBeenCalledWith(expect.stringContaining("复评预览与当前题目或成绩版本不一致"));
    expect(drawer().textContent).not.toContain("创建复评任务");
    await click("预览正式复评范围", drawer());
    mocks.regradeCreate.mockResolvedValueOnce({ regrade: { job: { exam_id: "exam", question_id: "q2", source_release_id: "release" } } });
    await click("创建复评任务", drawer());
    expect(mocks.message.success).not.toHaveBeenCalled();
    expect(mocks.message.error).toHaveBeenLastCalledWith(expect.stringContaining("复评任务与当前题目或成绩版本不一致"));
    expect(drawer()).not.toBeNull();
  });

  it("提交复评按批次防重，关窗后受理只刷新看板，不关闭重开的差异", async () => {
    const pending = deferred<unknown>();
    mocks.regradeCreate.mockReturnValueOnce(pending.promise);
    await openSummary(); await click("预览正式复评范围", drawer());
    const submit = button("创建复评任务", drawer());
    await act(async () => { submit.click(); submit.click(); });
    await click("关闭工作区", drawer()); await click("查看差异");
    expect(button("预览正式复评范围", drawer()).disabled).toBe(true);
    await act(async () => pending.resolve({ regrade: { job: { exam_id: "exam", question_id: "q1", source_release_id: "release", affected_count: 8 } } }));
    expect(mocks.regradeCreate).toHaveBeenCalledTimes(1);
    expect(mocks.dashboard).toHaveBeenCalledTimes(2);
    expect(mocks.message.success).not.toHaveBeenCalled();
    expect(button("预览正式复评范围", drawer()).disabled).toBe(false);
  });

  it("重登后不再提示上次登录的复评结果，也不刷新新会话的看板", async () => {
    const pending = deferred<unknown>();
    mocks.regradeCreate.mockReturnValueOnce(pending.promise);
    await openSummary(); await click("预览正式复评范围", drawer()); await click("创建复评任务", drawer());
    await act(async () => setBusinessCommandScope("tenant", "manager"));
    await click("创建回标"); await click("查看差异");
    const calls = mocks.dashboard.mock.calls.length;
    await act(async () => pending.resolve({ regrade: { job: { exam_id: "exam", question_id: "q1", source_release_id: "release", affected_count: 8 } } }));
    expect(mocks.dashboard).toHaveBeenCalledTimes(calls);
    expect(mocks.message.success).not.toHaveBeenCalled();
    expect(button("预览正式复评范围", drawer()).disabled).toBe(false);
  });

  it.each(["regradePreview", "regradeCreate"] as const)("%s 离线即报错，撤权后重连不补发", async command => {
    await openSummary();
    if (command === "regradeCreate") await click("预览正式复评范围", drawer());
    mocks[command].mockRejectedValue(new TypeError("offline"));
    const online = onlineManager.isOnline();
    try {
      onlineManager.setOnline(false);
      await click(command === "regradeCreate" ? "创建复评任务" : "预览正式复评范围", drawer());
      expect(mocks.message.error).toHaveBeenCalledTimes(1);
      await render(false, { ...dashboardUser, permissions: [] });
    } finally {
      await act(async () => onlineManager.setOnline(online));
    }
    expect(mocks[command]).toHaveBeenCalledTimes(1);
    expect(drawer()).toBeNull();
  });

  it("普通刷新保持字段节点和值，题目重算转交对应题目", async () => {
    await render(); await click("创建回标"); const field = host.querySelector<HTMLSelectElement>('[data-field="grader_id"] select')!;
    await act(async () => mocks.forms[0].setFieldsValue({ grader_id: "grader" })); field.focus(); await render(); expect(document.activeElement).toBe(field);
    await click("刷新", host.querySelector(".page-heading")!); expect(host.querySelector('[data-field="grader_id"] select')).toBe(field); expect(field.value).toBe("grader"); expect(mocks.forms).toHaveLength(2);
    await click("重新计算本题质量"); expect(mocks.recompute).toHaveBeenCalledWith("exam", "q1");
  });

  it("同场看板刷新失败保留可见数据，重新读取时清除上次失败提示", async () => {
    const refreshed = deferred<{ dashboard: QualityDashboard }>();
    const refreshWarning = "本轮质量看板读取失败";
    mocks.dashboard.mockResolvedValueOnce({ dashboard: dashboard() })
      .mockRejectedValueOnce(new Error(refreshWarning))
      .mockReturnValueOnce(refreshed.promise);

    await render();
    const heading = host.querySelector(".page-heading")!;
    await click("刷新", heading);
    expect(host.textContent).toContain(refreshWarning);
    expect(host.textContent).toContain("Q1");

    await click("刷新", heading);
    expect(host.textContent).not.toContain(refreshWarning);
    expect(host.textContent).toContain("Q1");
    await act(async () => refreshed.resolve({ dashboard: dashboard() }));
    expect(host.textContent).toContain("Q1");
  });

  it("范围变化淘汰迟到预览，不能重新开放创建", async () => {
    const pending = deferred<{ preview: { affected_count: number; selector_hash: string; time_range: object; score_bands: unknown[] } }>(); mocks.preview.mockReturnValue(pending.promise);
    await render(); await click("创建回标"); await click("预览影响范围");
    const field = host.querySelector<HTMLInputElement>('[data-field="score_min"] input')!;
    await act(async () => { Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!.call(field, "1"); field.dispatchEvent(new Event("input", { bubbles: true })); });
    await act(async () => pending.resolve({ preview: { affected_count: 1, selector_hash: "hash", time_range: {}, score_bands: [] } }));
    expect(button("创建并分配回标").disabled).toBe(true); expect(host.querySelector('[data-description="受影响任务"]')).toBeNull();
  });

  it("盲测保存继续提交修订号和暂停值", async () => {
    await render(); await click("盲测策略"); await act(async () => mocks.forms[1].setFieldsValue({ enabled: false })); await click("保存");
    expect(mocks.saveSeed).toHaveBeenCalledWith("exam", "q1", { rate: .1, min_interval: 10, max_interval: 30, status: "paused", expected_revision: 3 }); expect(mocks.message.success).toHaveBeenCalledWith("盲测策略已保存");
  });

  it.each(["gold_set_changed", "gold_set_missing"] as const)("盲投证据%s保留原策略可编辑，以原修订号重新确认", async reason => {
    mocks.seed.mockResolvedValue({ policy: { exam_id: "exam", question_id: "q1", rate: .1, min_interval: 10, max_interval: 30, status: "active", revision: 3, needs_confirmation: true, confirmation_reason: reason } });
    await render();
    await click("盲测策略");
    const warning = host.querySelector('[data-drawer="盲测策略"] [data-tone="warning"]');
    expect(warning?.textContent).toContain(reason === "gold_set_missing" ? "缺少可用盲投标准卷" : "盲投标准卷已变化");
    expect(warning?.textContent).toContain("普通阅卷可继续");
    expect(button("保存并重新确认").disabled).toBe(false);
    expect(host.querySelector<HTMLInputElement>('[data-field="rate"] input')?.value).toBe("10");
    await click("保存并重新确认");
    expect(mocks.saveSeed).toHaveBeenCalledWith("exam", "q1", { rate: .1, min_interval: 10, max_interval: 30, status: "active", expected_revision: 3 });
    expect(host.querySelector('[data-drawer="盲测策略"] [data-tone="warning"]')).toBeNull();
  });

  it("抽样比例以百分数编辑，提交仍保持原协议小数单位", async () => {
    await render(); await click("盲测策略");
    const rate = host.querySelector<HTMLInputElement>('[data-field="rate"] input')!;
    expect(rate.value).toBe("10");
    await act(async () => { Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!.call(rate, "0.1"); rate.dispatchEvent(new Event("input", { bubbles: true })); });
    await click("保存");
    expect(mocks.saveSeed).toHaveBeenCalledWith("exam", "q1", expect.objectContaining({ rate: .001 }));
  });

  it("发布前待办直接提供本题处理入口，无需展开质量证据", async () => {
    const value = dashboard("blocked");
    const finding = { code: "calibration_not_configured", status: "blocked" as const, question_id: "q1", question_no: "Q1", reason: "本题尚未设置试评", owner: "学校管理员", resolution: "设置本题试评" };
    value.blocking = [finding]; value.questions[0].findings = [finding];
    mocks.dashboard.mockResolvedValue({ dashboard: value });
    await render();
    const pending = host.querySelector<HTMLElement>('[aria-label="发布前待办"]')!;
    expect(pending.textContent).toContain("本题尚未设置试评");
    await click("处理本题事项", pending);
    expect(host.querySelector('[data-material="calibration"]')?.textContent).toBe("exam:q1");
  });

  it("选人走考试专属目录，质量事件只可选择当前题并在切题后清除", async () => {
    const value = dashboard(); value.questions.push({ ...value.questions[0], question: { ...value.questions[0].question, id: "q2", question_no: "Q2" } });
    mocks.dashboard.mockResolvedValue({ dashboard: value }); mocks.incidents.mockResolvedValue({ incidents: [{ ...openIncident, id: "event-1", type: "drift", metric_snapshot: { sample_count: 12 } }, { ...openIncident, id: "event-2", question_id: "q2", severity: "critical", type: "severe", metric_snapshot: { sample_count: 3 } }] });
    await render(); await click("创建回标"); expect(mocks.users).toHaveBeenCalledWith("exam", expect.any(AbortSignal));
    expect(host.querySelector('[data-field="source_incident_id"]')?.textContent).toContain("12份样本"); expect(host.querySelector('[data-field="source_incident_id"]')?.textContent).not.toContain("3份样本");
    await act(async () => { mocks.forms[0].setFieldsValue({ source_incident_id: "event-1" }); const select = host.querySelector<HTMLSelectElement>('[data-field="question_id"] select')!; select.value = "q2"; select.dispatchEvent(new Event("change", { bubbles: true })); });
    expect(mocks.forms[0].getFieldsValue().source_incident_id).toBeUndefined(); expect(host.querySelector('[data-field="source_incident_id"]')?.textContent).toContain("3份样本");
  });

  it("质量事件继续读取后页，回标来源也包含后页题目的开放事件", async () => {
    const value = dashboard();
    value.questions.push({ ...value.questions[0], question: { ...value.questions[0].question, id: "q2", question_no: "Q2" } });
    mocks.dashboard.mockResolvedValue({ dashboard: value });
    mocks.incidents.mockImplementation((_exam: string, filter?: { cursor?: string }) => Promise.resolve(filter?.cursor
      ? { incidents: [{ ...openIncident, id: "old-critical", question_id: "q2", severity: "critical", type: "severe_seed_failure" }], has_more: false, next_cursor: "" }
      : { incidents: [{ ...openIncident, id: "first-warning" }], has_more: true, next_cursor: "older" }));
    await render(); await click("质量事件");
    await click("加载更多质量事件");
    expect(mocks.incidents).toHaveBeenLastCalledWith("exam", { cursor: "older" }, expect.any(AbortSignal));
    expect(host.querySelector('[data-row="old-critical"]')).not.toBeNull();
    const event = host.querySelector('[data-row="old-critical"]')!;
    await click("创建回标", event);
    expect(host.querySelector<HTMLSelectElement>('[data-field="source_incident_id"] select')?.value).toBe("old-critical");
    expect(host.querySelector('[data-field="source_incident_id"]')?.textContent).toContain("Q2");
  });

  it("关闭事件后取消在途续页，迟到的重复记录不能回到列表", async () => {
    const late = deferred<unknown>();
    mocks.incidents.mockResolvedValueOnce({ incidents: [openIncident], has_more: true, next_cursor: "next" }).mockReturnValueOnce(late.promise);
    await render(); await click("质量事件"); await click("加载更多质量事件");
    await click("关闭", host.querySelector('[data-row="incident"]')!);
    expect(mocks.incidents.mock.calls[1][2].aborted).toBe(true);
    await act(async () => late.resolve({ incidents: [openIncident], has_more: false }));
    expect(host.querySelector('[data-row="incident"]')).toBeNull();
    expect(mocks.resolve).toHaveBeenCalledExactlyOnceWith("incident");
    expect(mocks.message.success).toHaveBeenCalledExactlyOnceWith("质量事件已关闭");
  });

  it("关闭命令在途时重开抽屉仍防重，成功后同步列表和看板", async () => {
    const pending = deferred<unknown>();
    mocks.resolve.mockReturnValueOnce(pending.promise);
    mocks.incidents.mockResolvedValue({ incidents: [openIncident] });
    await render(); await click("质量事件");
    const close = button("关闭", host.querySelector('[data-row="incident"]')!);
    await act(async () => { close.click(); close.click(); });
    await click("关闭工作区"); await click("质量事件");
    expect(button("关闭", host.querySelector('[data-row="incident"]')!).disabled).toBe(true);
    await act(async () => pending.resolve({}));
    expect(mocks.resolve).toHaveBeenCalledExactlyOnceWith("incident");
    expect(host.querySelector('[data-row="incident"]')).toBeNull();
    expect(mocks.dashboard).toHaveBeenCalledTimes(2);
  });

  it("离线时的重算立即报告失败，撤权后恢复网络不补发", async () => {
    await render();
    mocks.recompute.mockRejectedValue(new TypeError("offline"));
    const online = onlineManager.isOnline();
    try {
      onlineManager.setOnline(false);
      await click("重新计算本题质量");
      expect(mocks.message.error).toHaveBeenCalledTimes(1);
      await render(false, { ...dashboardUser, permissions: [] });
    } finally {
      await act(async () => onlineManager.setOnline(online));
    }
    expect(mocks.recompute).toHaveBeenCalledExactlyOnceWith("exam", "q1");
  });

  it("目录、批次与来源在同账号重新登录后全部取消，旧批次不进入新抽屉", async () => {
    const pending = deferred<unknown>();
    for (const read of [mocks.users, mocks.batches, mocks.incidents]) read.mockReturnValueOnce(pending.promise);
    await render(); await click("创建回标");
    await act(async () => setBusinessCommandScope("tenant", "manager"));
    for (const signal of [mocks.users.mock.calls[0][1], mocks.batches.mock.calls[0][2], mocks.incidents.mock.calls[0][2]]) {
      expect(signal?.aborted).toBe(true);
    }
    await click("创建回标");
    await act(async () => pending.resolve({ backmark_batches: [{ ...batch, id: "old" }] }));
    expect(host.querySelector('[data-row="old"]')).toBeNull();
    expect(host.querySelector('[data-row="batch"]')).not.toBeNull();
  });

  it("事件游标重复时停止续页，回标来源不得使用不完整的集合", async () => {
    mocks.incidents.mockResolvedValue({ incidents: [openIncident], has_more: true, next_cursor: "cycle" });
    await render(); await click("质量事件"); await click("加载更多质量事件");
    expect(host.textContent).toContain("质量事件分页未能继续");
    expect(host.querySelectorAll('[data-row="incident"]')).toHaveLength(1);
    await click("创建回标", host.querySelector('[data-row="incident"]')!);
    expect(mocks.incidents).toHaveBeenCalledTimes(4);
    expect(host.textContent).toContain("回标交接资料读取失败");
    expect(button("创建并分配回标").disabled).toBe(true);
    expect(host.querySelector('[data-field="source_incident_id"] option')).toBeNull();
  });

  it("批次跨页去重、重复游标提示刷新，跨考试结果拒绝展示", async () => {
    await render(); await click("创建回标"); await click("加载更多批次");
    expect(host.querySelectorAll('[data-row="batch"]')).toHaveLength(1);
    expect(host.textContent).toContain("回标批次分页未能继续");
    expect(host.textContent).not.toContain("加载更多批次");
    mocks.batches.mockResolvedValueOnce({ backmark_batches: [{ ...batch, exam_id: "other" }], has_more: false });
    await click("刷新", host.querySelector('[data-drawer="创建回标批次"]')!);
    expect(host.textContent).toContain("回标批次与当前考试不一致");
    expect(host.querySelector('[data-row="batch"]')).toBeNull();
  });

  async function prepareAssignment() {
    mocks.incidents.mockResolvedValue({ incidents: [openIncident] });
    await render(); await click("创建回标");
    await act(async () => mocks.forms[0].setFieldsValue({ source_incident_id: "incident", reassigned_to: "grader" }));
    await click("预览影响范围");
    expect(button("创建并分配回标").disabled).toBe(false);
  }

  it("回标提交跨表单校验同步防重，关窗重开后旧成功只刷新历史和看板", async () => {
    const pending = deferred<unknown>();
    mocks.create.mockReturnValue(pending.promise);
    await prepareAssignment();
    const submit = button("创建并分配回标");
    await act(async () => { submit.click(); submit.click(); });
    expect(mocks.create).toHaveBeenCalledTimes(1);
    expect(submit.disabled).toBe(true);
    await click("取消"); await click("创建回标"); await click("预览影响范围");
    const created = { ...batch, id: "created" };
    mocks.batches.mockResolvedValue({ backmark_batches: [created, batch] });
    await act(async () => pending.resolve({ backmark: { batch: created } }));
    expect(host.querySelector('[data-row="created"]')).not.toBeNull();
    expect(host.querySelector('[data-description="受影响任务"]')).not.toBeNull();
    expect(mocks.message.success).not.toHaveBeenCalled();
    expect(mocks.dashboard).toHaveBeenCalledTimes(2);
  });

  it.each(["预览影响范围", "创建并分配回标"])("%s 校验中撤权，不得借重开后的身份发送", async label => {
    await prepareAssignment();
    const form = mocks.forms[0];
    const validation = deferred<Record<string, unknown>>();
    vi.spyOn(form, "validateFields").mockReturnValueOnce(validation.promise);
    await click(label);
    await render(false, { ...dashboardUser, permissions: [] });
    await render();
    await act(async () => validation.resolve(form.getFieldsValue()));
    expect(mocks.preview).toHaveBeenCalledTimes(1);
    expect(mocks.create).not.toHaveBeenCalled();
  });

  it("看板刷新拒绝后移除旧题目和所有操作，待校验的创建同时作废", async () => {
    await prepareAssignment();
    const form = mocks.forms[0];
    const validation = deferred<Record<string, unknown>>();
    vi.spyOn(form, "validateFields").mockReturnValueOnce(validation.promise);
    await click("创建并分配回标");
    mocks.dashboard.mockRejectedValueOnce(new ApiClientError(403, "forbidden", "denied"));
    await click("刷新", host.querySelector(".page-heading")!);
    await act(async () => validation.resolve(form.getFieldsValue()));
    expect(host.textContent).not.toContain("Q1");
    expect(host.textContent).not.toContain("创建回标");
    expect(mocks.create).not.toHaveBeenCalled();
  });

  it("不展示其他考试的看板或操作", async () => {
    await render(true, dashboardUser, "other");
    expect(host.textContent).toContain("质量看板与当前考试不一致");
    expect(host.textContent).not.toContain("Q1");
    expect(host.textContent).not.toContain("创建回标");
  });

  it.each([{ exam_id: "other" }, { status: "resolved" }])("来源有异常事件 %o 时不交接部分结果", async invalid => {
    mocks.incidents.mockResolvedValue({ incidents: [openIncident, { ...openIncident, id: "invalid", ...invalid }] });
    await render(); await click("创建回标");
    expect(host.textContent).toContain("回标交接资料读取失败");
    expect(host.querySelector('[data-field="source_incident_id"] option')).toBeNull();
    expect(button("预览影响范围").disabled).toBe(true);
  });

  it("批次续页拒绝时隐藏旧历史，已有预览也不能分配", async () => {
    await prepareAssignment();
    mocks.batches.mockRejectedValueOnce(new ApiClientError(403, "forbidden", "denied"));
    await click("加载更多批次");
    expect(host.querySelector('[data-row="batch"]')).toBeNull();
    expect(button("创建并分配回标").disabled).toBe(true);
    expect(host.textContent).not.toContain("加载更多批次");
  });

  it("批次首屏暂时失败仍能完成合法交接，创建后重新同步历史", async () => {
    mocks.batches.mockRejectedValueOnce(new TypeError("offline"));
    await prepareAssignment();
    expect(host.querySelector('[data-row="batch"]')).toBeNull();
    mocks.create.mockResolvedValueOnce({ backmark: { batch } });
    await click("创建并分配回标");
    expect(mocks.create).toHaveBeenCalledExactlyOnceWith("exam", "q1", expect.objectContaining({
      source_incident_id: "incident", selector_hash: "hash", reassigned_to: "grader"
    }));
    expect(host.querySelector('[data-row="batch"]')).not.toBeNull();
    expect(mocks.message.success).toHaveBeenCalledExactlyOnceWith(expect.stringContaining("已创建 10 份"));
    expect(button("创建并分配回标").disabled).toBe(true);
  });

  it("创建回执题目不符时不报成功，网络错误可见且释放占用", async () => {
    await prepareAssignment();
    mocks.create.mockRejectedValueOnce(new TypeError("offline"))
      .mockResolvedValueOnce({ backmark: { batch: { ...batch, id: "wrong", question_id: "other" } } });
    await click("创建并分配回标");
    expect(mocks.message.error).toHaveBeenCalledTimes(1);
    expect(button("创建并分配回标").disabled).toBe(false);
    await click("创建并分配回标");
    expect(mocks.message.error).toHaveBeenLastCalledWith(expect.stringContaining("返回的回标批次与当前考试或题目不一致"));
    expect(mocks.message.success).not.toHaveBeenCalled();
    expect(host.querySelector('[data-row="wrong"]')).toBeNull();
  });

  it("质量事件和来源选项展示真实题号、中文原因、教师账号及时间", async () => {
    mocks.incidents.mockResolvedValue({ incidents: [{ ...openIncident, id: "event-readable", metric_snapshot: { sample_count: 12 } }] });
    await render(); await click("质量事件");
    const event = host.querySelector('[data-row="event-readable"]')!;
    expect(event.querySelector('[data-column="题目"]')?.textContent).toBe("Q1");
    expect(event.querySelector('[data-column="类型"]')?.textContent).toBe("评分持续偏高");
    expect(event.querySelector('[data-column="阅卷教师"]')?.textContent).toBe("阅卷员（账号：grader）");
    expect(event.querySelector('[data-column="发生时间"]')?.textContent).toContain("2026");
    await click("创建回标", event);
    const option = host.querySelector('[data-field="source_incident_id"]')!;
    expect(option.textContent).toContain("评分持续偏高");
    expect(option.textContent).not.toContain("grader_bias_high");
  });

  it("人员目录读取失败时保留真实事件，题号缺失和新类型使用可读兜底", async () => {
    mocks.incidents.mockResolvedValue({ incidents: [{ ...openIncident, id: "event-partial", question_id: "unreadable-question-uuid", grader_id: "unreadable-teacher-uuid", type: "future_internal_code" }] });
    mocks.users.mockRejectedValue(new Error("directory unavailable"));
    await render(); await click("质量事件");
    const event = host.querySelector('[data-row="event-partial"]')!;
    expect(event.textContent).toContain("题号暂不可读");
    expect(event.textContent).toContain("其他评分质量异常");
    expect(event.textContent).toContain("教师姓名暂不可读");
    expect(event.textContent).not.toMatch(/uuid|future_internal_code/);
    expect(mocks.message.warning).toHaveBeenCalledWith("质量事件已读取，教师姓名暂不可读；可刷新重试。");
  });

  it.each([["核对本题标准卷", "gold"], ["处理标定", "calibration"], ["复核分组样本", "groups"]])("%s 直接打开本题材料工作区", async (label, material) => {
    await render(); await click(label); expect(host.querySelector(`[data-material="${material}"]`)?.textContent).toBe("exam:q1");
  });

  it.each([true, false])("盲测切题读取失败=%s时只能保存当前题已成功读取的策略", async failed => {
    const value = dashboard(); value.questions.push({ ...value.questions[0], question: { ...value.questions[0].question, id: "q2", question_no: "Q2" } });
    mocks.dashboard.mockResolvedValue({ dashboard: value });
    mocks.seed.mockImplementation(async (_exam: string, question: string) => {
      if (question === "q2" && failed) throw new Error("second question policy unavailable");
      return { policy: { exam_id: "exam", question_id: question, rate: question === "q1" ? .1 : .7, min_interval: question === "q1" ? 10 : 20, max_interval: question === "q1" ? 30 : 50, status: "active", revision: 3 } };
    });
    mocks.saveSeed.mockImplementation(async (_exam: string, question: string, body: Record<string, unknown>) => ({ policy: { ...body, exam_id: "exam", question_id: question, revision: 4 } }));
    await render(); await click("盲测策略");
    const pane = host.querySelector('[data-drawer="盲测策略"]')!;
    const select = pane.querySelector<HTMLSelectElement>("select")!;
    await act(async () => { select.value = "q2"; select.dispatchEvent(new Event("change", { bubbles: true })); });
    expect(select.value).toBe("q2"); expect(button("保存", pane).disabled).toBe(failed);
    await click("保存", pane);
    if (failed) {
      expect(mocks.saveSeed).not.toHaveBeenCalled();
      expect(pane.textContent).toContain("当前题目的盲测策略读取失败，暂不能保存");
      expect(mocks.forms[1].getFieldsValue().rate).toBeUndefined();
    } else {
      expect(mocks.saveSeed).toHaveBeenCalledWith("exam", "q2", { rate: .7, min_interval: 20, max_interval: 50, status: "active", expected_revision: 3 });
      expect(mocks.message.success).toHaveBeenCalledWith("盲测策略已保存");
    }
  });

  it("离线保存盲测策略立即返回失败，同账号重登联网不补发旧表单", async () => {
    await render(); await click("盲测策略");
    mocks.saveSeed.mockRejectedValueOnce(new TypeError("offline"));
    const online = onlineManager.isOnline();
    try {
      onlineManager.setOnline(false);
      await click("保存");
      expect(mocks.saveSeed).toHaveBeenCalledTimes(1);
      expect(mocks.message.error).toHaveBeenCalledTimes(1);
      expect(button("保存").disabled).toBe(false);
      await act(async () => setBusinessCommandScope("tenant", "manager"));
    } finally {
      await act(async () => onlineManager.setOnline(online));
    }
    expect(mocks.saveSeed).toHaveBeenCalledTimes(1);
    expect(host.querySelector('[data-drawer="盲测策略"]')).toBeNull();
    expect(mocks.message.success).not.toHaveBeenCalled();
  });

  it("未创建的盲测策略使用默认值和修订 0，其他读取错误禁止保存", async () => {
    mocks.seed.mockRejectedValueOnce(new ApiClientError(403, "forbidden", "denied"))
      .mockRejectedValueOnce(new ApiClientError(404, "seed_policy_not_found", "missing"));
    await render(); await click("盲测策略");
    const pane = host.querySelector('[data-drawer="盲测策略"]')!;
    expect(button("保存", pane).disabled).toBe(true);
    expect(mocks.forms[1].getFieldsValue().rate).toBeUndefined();

    await click("重新读取盲测策略", pane);
    expect(button("保存", pane).disabled).toBe(false);
    await click("保存", pane);
    expect(mocks.saveSeed).toHaveBeenCalledWith("exam", "q1", {
      rate: .1, min_interval: 10, max_interval: 30, status: "paused", expected_revision: 0
    });
  });

  it("切题取消旧策略读取，迟到旧结果不会提供可保存修订", async () => {
    const value = dashboard();
    value.questions.push({ ...value.questions[0], question: { ...value.questions[0].question, id: "q2", question_no: "Q2" } });
    mocks.dashboard.mockResolvedValue({ dashboard: value });
    const first = deferred<{ policy: { exam_id: string; question_id: string; rate: number; min_interval: number; max_interval: number; status: string; revision: number } }>();
    mocks.seed.mockReturnValueOnce(first.promise).mockResolvedValueOnce({
      policy: { exam_id: "exam", question_id: "q2", rate: .25, min_interval: 4, max_interval: 10, status: "active", revision: 8 }
    });
    mocks.saveSeed.mockResolvedValue({ policy: { exam_id: "exam", question_id: "q2", rate: .25, min_interval: 4, max_interval: 10, status: "active", revision: 9 } });
    await render(); await click("盲测策略");
    const oldSignal: AbortSignal = mocks.seed.mock.calls[0][2];
    const pane = host.querySelector('[data-drawer="盲测策略"]')!;
    const select = pane.querySelector<HTMLSelectElement>("select")!;
    await act(async () => { select.value = "q2"; select.dispatchEvent(new Event("change", { bubbles: true })); });
    expect(oldSignal.aborted).toBe(true);
    await act(async () => first.resolve({ policy: { exam_id: "exam", question_id: "q1", rate: .1, min_interval: 10, max_interval: 30, status: "active", revision: 3 } }));
    await click("保存", pane);
    expect(mocks.saveSeed).toHaveBeenCalledWith("exam", "q2", {
      rate: .25, min_interval: 4, max_interval: 10, status: "active", expected_revision: 8
    });
  });

  it("表单校验期间失去管理权限时终止尚未发送的保存", async () => {
    await render(); await click("盲测策略");
    const validation = deferred<Record<string, unknown>>();
    vi.spyOn(mocks.forms[1], "validateFields").mockReturnValueOnce(validation.promise);
    const pane = host.querySelector('[data-drawer="盲测策略"]')!;
    await click("保存", pane);
    expect(button("保存", pane).disabled).toBe(true);
    await render(false, { ...dashboardUser, permissions: [] });
    await act(async () => validation.resolve({ rate: .1, min_interval: 10, max_interval: 30, enabled: true }));
    expect(mocks.saveSeed).not.toHaveBeenCalled();
    expect(host.querySelector('[data-drawer="盲测策略"]')).toBeNull();
  });
});
