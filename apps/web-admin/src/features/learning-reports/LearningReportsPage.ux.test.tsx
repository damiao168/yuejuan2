// @vitest-environment jsdom
import { act, type ReactNode } from "react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { LearningReportsPage } from "./LearningReportsPage";
import { PageReadinessContext } from "../../components/common/pageReadiness";
import { ApiClientError } from "../../api/client";
import { AuthProvider } from "../../auth/AuthContext";
import { sessionFromAuthUser, type SessionUser } from "../../auth/session";
const mocks = vi.hoisted(() => ({ exams: vi.fn(), questions: vi.fn(), overview: vi.fn(), classes: vi.fn(), quality: vi.fn(), export: vi.fn() }));
vi.mock("../../api/exams", () => ({ listAllExams: mocks.exams }));
vi.mock("../../components/common/PageState", () => ({ EmptyState: ({ title }: { title: string }) => <p>{title}</p>, ErrorState: ({ message }: { message: string }) => <p>{message}</p>, LoadingState: ({ label }: { label: string }) => <p>{label}</p> }));
vi.mock("../../api/reports", () => ({ exportLearningReportAsync: mocks.export, getReportOverview: mocks.overview, listClassReports: mocks.classes, listQuestionReports: mocks.questions, getGradingQualityReport: mocks.quality }));
vi.mock("../../components/common/ResponsiveTable", () => ({ ResponsiveTable: ({ dataSource, columns }: { dataSource: Record<string, unknown>[]; columns: { title: string; dataIndex?: string; render?: (value: unknown, row: Record<string, unknown>) => ReactNode }[] }) => <table><thead><tr>{columns.map(column => <th key={column.title}>{column.title}</th>)}</tr></thead><tbody>{dataSource.map((row, index) => <tr key={index}>{columns.map(column => <td key={column.title}>{column.render ? column.render(row[column.dataIndex || ""], row) : String(row[column.dataIndex || ""] ?? "")}</td>)}</tr>)}</tbody></table> }));
vi.mock("antd", () => ({ App: { useApp: () => ({ message: { error: vi.fn() }, modal: { confirm: vi.fn() } }) }, Alert: ({ title, description, action }: { title: ReactNode; description: ReactNode; action?: ReactNode }) => <aside role="alert">{title}<span>{description}</span>{action}</aside>, Tag: ({ children }: { children: ReactNode }) => <span>{children}</span>, Button: ({ children, onClick, disabled }: { children: ReactNode; onClick: () => void; disabled?: boolean }) => <button onClick={onClick} disabled={disabled}>{children}</button>, Space: ({ children }: { children: ReactNode }) => <div>{children}</div>, Segmented: ({ options, value, onChange }: { options: { value: string; label: ReactNode }[]; value: string; onChange: (value: string) => void }) => <div>{options.map(option => <button key={option.value} aria-pressed={option.value === value} onClick={() => onChange(option.value)}>{option.label}</button>)}</div>, Select: ({ options, value, onChange, placeholder, "aria-label": label }: { options: { value: string; label: string }[]; value: string; onChange: (value: string) => void; placeholder?: string; "aria-label"?: string }) => <select aria-label={label || placeholder} value={value} onChange={event => onChange(event.target.value)}>{options.map(option => <option key={option.value} value={option.value}>{option.label}</option>)}</select> }));
vi.mock("recharts", () => { const passthrough = ({ children }: { children: ReactNode }) => <div>{children}</div>; return { ResponsiveContainer: passthrough, BarChart: ({ children, data }: { children: ReactNode; data: unknown }) => <div data-bar-chart-values={JSON.stringify(data)}>{children}</div>, LineChart: ({ children, data }: { children: ReactNode; data: unknown }) => <div data-chart-values={JSON.stringify(data)}>{children}</div>, CartesianGrid: () => null, XAxis: () => null, YAxis: ({ domain, label }: { domain?: number[]; label?: { value: string } }) => <div data-domain={JSON.stringify(domain)} data-axis-label={label?.value} />, Tooltip: () => null, Line: () => null, Bar: ({ dataKey, name, fill }: { dataKey: string; name: string; fill: string }) => <div data-bar-key={dataKey} data-bar-name={name} data-bar-fill={fill} /> }; });
let client: QueryClient;
const user = sessionFromAuthUser({ id: "admin", tenant_id: "tenant", tenant_code: "school", username: "admin", display_name: "管理员", status: "active", roles: ["school_admin"], permissions: ["report:read", "report:export"], data_scope: {}, organization_scope: { tenant_wide: false, school_ids: ["school-a", "school-b"], grade_ids: [], class_ids: [] } });
function report(page: ReactNode, session: SessionUser = user) {
  return <AuthProvider user={session} logout={vi.fn()}><QueryClientProvider client={client}>{page}</QueryClientProvider></AuthProvider>;
}
function deferred<T>() {
  let resolve!: (value: T) => void;
  const promise = new Promise<T>(done => { resolve = done; });
  return { promise, resolve };
}
beforeEach(() => {
  vi.resetAllMocks();
  client = new QueryClient();
  mocks.overview.mockResolvedValue({ overview: { student_count: 10, stats: { distribution: [] }, empty: { empty: false } } });
  mocks.classes.mockResolvedValue({ classes: [] });
  mocks.quality.mockResolvedValue({ grading_quality: null });
  mocks.questions.mockResolvedValue({ questions: [] });
});
afterEach(() => { cleanup(); client.clear(); });
describe("学情题目统计可解释与完整访问", () => {
  it("同一考试的重复点击只启动一次导出，切换考试停止旧下载", async () => {
    mocks.exams.mockResolvedValue({ exams: [{ id: "exam", name: "考试一" }, { id: "other", name: "考试二" }] });
    mocks.questions.mockResolvedValue({ questions: [] });
    let finishExport!: (result: { blob: Blob }) => void;
    mocks.export.mockReturnValueOnce(new Promise(resolve => { finishExport = resolve; }));
    const createObjectURL = vi.fn(() => "blob:report");
    const oldCreateObjectURL = URL.createObjectURL;
    URL.createObjectURL = createObjectURL;
    try {
      const { container } = render(report(<LearningReportsPage canRead canExport initialExamId="exam" />));
      await waitFor(() => expect(container.querySelector(".reports-kpi-strip")?.textContent).toContain("参考人数10"));
      const button = screen.getByRole("button", { name: "导出本场学情报告 CSV" });
      fireEvent.click(button);
      fireEvent.click(button);
      expect(mocks.export).toHaveBeenCalledTimes(1);
      expect(mocks.export.mock.calls[0].slice(0, 2)).toEqual(["exam", { idempotencyKey: expect.any(String) }]);
      const signal = mocks.export.mock.calls[0][2] as AbortSignal;
      fireEvent.change(screen.getByLabelText("选择考试"), { target: { value: "other" } });
      expect(signal.aborted).toBe(true);
      await act(async () => finishExport({ blob: new Blob(["report"]) }));
      expect(createObjectURL).not.toHaveBeenCalled();
    } finally {
      URL.createObjectURL = oldCreateObjectURL;
    }
  });

  it("质量报告失败不清空成功的总览和题目数据，区域重试只请求失败项", async () => {
    mocks.exams.mockResolvedValue({ exams: [{ id: "exam", name: "考试一", subject: "biology" }] });
    mocks.questions.mockResolvedValue({ questions: [{ question_id: "q", question_no: "Q1", question_type: "single_choice", score_rate: .8, correct_rate: .6, discrimination: .25, option_distribution: [], frequent_errors: [] }] });
    mocks.quality.mockRejectedValueOnce(new Error("阅卷质量暂不可用"));
    render(report(<LearningReportsPage canRead canExport={false} initialExamId="exam" />));
    await screen.findByText("阅卷质量暂不可用");
    expect(screen.getByText("阅卷质量尚未读取成功，请使用上方重试入口。")).toBeTruthy();
    await waitFor(() => {
      expect(document.querySelector(".reports-kpi-strip")?.textContent).toContain("参考人数10");
      expect(document.querySelector('[data-chart-values]')?.getAttribute("data-chart-values")).toContain('"name":"Q1"');
    });
    const overviewCalls = mocks.overview.mock.calls.length, questionCalls = mocks.questions.mock.calls.length;
    fireEvent.click(screen.getByRole("button", { name: "重试阅卷质量" }));
    await waitFor(() => expect(screen.queryByText("阅卷质量暂不可用")).toBeNull());
    expect(screen.queryByText("阅卷质量尚未读取成功，请使用上方重试入口。")).toBeNull();
    expect(mocks.quality).toHaveBeenCalledTimes(2);
    expect(mocks.overview).toHaveBeenCalledTimes(overviewCalls);
    expect(mocks.questions).toHaveBeenCalledTimes(questionCalls);
    expect(screen.queryByText("阅卷质量暂不可用")).toBeNull();
  });
  it("切页等待从考试目录交接到报告首读，报告完成后解除阻塞", async () => {
    let finishExams!: (value: { exams: { id: string; name: string; subject: string }[] }) => void;
    let finishOverview!: (value: { overview: { student_count: number; stats: { distribution: never[] }; empty: { empty: boolean } } }) => void;
    mocks.exams.mockReturnValue(new Promise((resolve) => { finishExams = resolve; }));
    mocks.overview.mockReturnValue(new Promise((resolve) => { finishOverview = resolve; }));
    mocks.questions.mockResolvedValue({ questions: [] });
    const blockers = new Set<symbol>();
    const readiness = { registerLoading: () => { const token = Symbol(); blockers.add(token); return () => { blockers.delete(token); }; } };
    render(report(<PageReadinessContext.Provider value={readiness}><LearningReportsPage canRead canExport={false} /></PageReadinessContext.Provider>));
    expect(blockers.size).toBeGreaterThan(0);
    await act(async () => finishExams({ exams: [{ id: "exam", name: "考试一", subject: "math" }] }));
    await waitFor(() => expect(mocks.overview).toHaveBeenCalledWith("exam", expect.any(AbortSignal)));
    expect(blockers.size).toBeGreaterThan(0);
    await act(async () => finishOverview({ overview: { student_count: 10, stats: { distribution: [] }, empty: { empty: false } } }));
    await waitFor(() => expect(blockers.size).toBe(0));
  });

  it.each([true, false])("读取失败与无权限均可结束切页，读取权限=%s", async (canRead) => {
    let rejectCatalog!: (error: Error) => void;
    mocks.exams.mockReturnValue(new Promise((_resolve, reject) => { rejectCatalog = reject; }));
    const blockers = new Set<symbol>();
    const readiness = { registerLoading: () => { const token = Symbol(); blockers.add(token); return () => { blockers.delete(token); }; } };
    render(report(<PageReadinessContext.Provider value={readiness}><LearningReportsPage canRead={canRead} canExport={false} /></PageReadinessContext.Provider>));
    expect(mocks.exams).toHaveBeenCalledOnce();
    expect(blockers.size > 0).toBe(canRead);
    await act(async () => rejectCatalog(new Error("考试目录无法读取")));
    expect(await screen.findByText("考试目录无法读取")).toBeTruthy();
    expect(blockers.size).toBe(0);
    if (!canRead) expect(screen.getByText("无报告查看权限")).toBeTruthy();
  });

  it("有权限且尚未发布时显示空报告", async () => {
    mocks.exams.mockResolvedValue({ exams: [{ id: "exam", name: "考试一", subject: "biology" }] });
    mocks.questions.mockResolvedValue({ questions: [] });
    mocks.overview.mockResolvedValue({ overview: { student_count: 0, stats: { distribution: [] }, empty: { empty: true, reason: "not_released" } } });
    render(report(<LearningReportsPage canRead canExport={false} initialExamId="exam" />));
    await screen.findByText("报告为空");
    expect(screen.queryByText("无报告查看权限")).toBeNull();
  });

  it("无报表查看权限仍能显示授权目录，四项报表不发请求", async () => {
    mocks.exams.mockResolvedValue({ exams: [{ id: "exam", name: "考试一", subject: "biology" }] });
    render(report(<LearningReportsPage canRead={false} canExport initialExamId="exam" />));
    await waitFor(() => expect((screen.getByLabelText("选择考试") as HTMLSelectElement).value).toBe("exam"));
    expect(screen.getByText("无报告查看权限")).toBeTruthy();
    expect(screen.queryByText("报告为空")).toBeNull();
    for (const endpoint of [mocks.overview, mocks.classes, mocks.questions, mocks.quality]) expect(endpoint).not.toHaveBeenCalled();
    expect((screen.getByRole("button", { name: "导出本场学情报告 CSV" }) as HTMLButtonElement).disabled).toBe(true);
  });

  it("目录刷新期间换考，旧目录回执不能重新刷新当前或先前报表", async () => {
    const exams = [{ id: "exam", name: "考试一" }, { id: "other", name: "考试二" }];
    const pending = deferred<{ exams: typeof exams }>();
    mocks.exams.mockResolvedValueOnce({ exams }).mockReturnValueOnce(pending.promise);
    const { container } = render(report(<LearningReportsPage canRead canExport={false} initialExamId="exam" />));
    await waitFor(() => expect(container.querySelector(".reports-kpi-strip")?.textContent).toContain("参考人数10"));
    fireEvent.click(screen.getByRole("button", { name: "刷新" }));
    await waitFor(() => expect(mocks.exams).toHaveBeenCalledTimes(2));
    fireEvent.change(screen.getByLabelText("选择考试"), { target: { value: "other" } });
    await waitFor(() => expect(mocks.overview).toHaveBeenLastCalledWith("other", expect.any(AbortSignal)));
    await act(async () => pending.resolve({ exams }));
    expect(mocks.overview.mock.calls.map(([id]) => id)).toEqual(["exam", "other"]);
    expect((screen.getByLabelText("选择考试") as HTMLSelectElement).value).toBe("other");
  });

  it("同账号收紧学校授权时取消原请求，迟到报表不能覆盖新授权结果", async () => {
    const late = deferred<{ questions: Array<{ question_id: string; question_no: string }> }>();
    mocks.exams.mockResolvedValue({ exams: [{ id: "exam", name: "考试一" }] });
    mocks.questions.mockReturnValueOnce(late.promise);
    const page = <LearningReportsPage canRead canExport={false} initialExamId="exam" />;
    const view = render(report(page));
    await waitFor(() => expect(mocks.questions).toHaveBeenCalledOnce());
    const signal: AbortSignal = mocks.questions.mock.calls[0][1];
    const restricted = { ...user, organizationScope: { ...user.organizationScope, schoolIds: ["school-b"] } };
    mocks.overview.mockResolvedValue({ overview: { student_count: 2, stats: { distribution: [] } } });
    view.rerender(report(page, restricted));
    await waitFor(() => expect(view.container.querySelector(".reports-kpi-strip")?.textContent).toContain("参考人数2"));
    expect(signal.aborted).toBe(true);
    await act(async () => late.resolve({ questions: [{ question_id: "old", question_no: "旧校题目" }] }));
    expect(view.container.textContent).not.toContain("旧校题目");
    expect(mocks.exams).toHaveBeenCalledTimes(2);
    expect(mocks.questions).toHaveBeenCalledTimes(2);
  });

  it.each([
    [403, "resource_scope_forbidden", "无报告查看权限"],
    [404, "report_resource_not_found", "当前发布快照暂不可读，请刷新后重试。"],
  ] as const)("分项刷新返回 %i 时隐藏同场旧报表，取消已在途的导出", async (status, code, notice) => {
    mocks.exams.mockResolvedValue({ exams: [{ id: "exam", name: "考试一" }] });
    const pendingExport = deferred<{ blob: Blob }>();
    mocks.export.mockReturnValue(pendingExport.promise);
    const createObjectURL = vi.fn(() => "blob:unexpected");
    vi.stubGlobal("URL", Object.assign(class extends URL {}, { createObjectURL, revokeObjectURL: vi.fn() }));
    const consoleError = vi.spyOn(console, "error").mockImplementation(() => {});
    try {
      const { container } = render(report(<LearningReportsPage canRead canExport initialExamId="exam" />));
      const button = screen.getByRole("button", { name: "导出本场学情报告 CSV" }) as HTMLButtonElement;
      await waitFor(() => expect(button.disabled).toBe(false));
      fireEvent.click(button);
      expect(mocks.export).toHaveBeenCalledOnce();
      const signal: AbortSignal = mocks.export.mock.calls[0][2];
      mocks.quality.mockRejectedValue(new ApiClientError(status, code, "test failure"));
      fireEvent.click(screen.getByRole("button", { name: "刷新" }));
      await screen.findByText(notice);
      expect(signal.aborted).toBe(true);
      expect(button.disabled).toBe(true);
      expect(container.querySelector(".reports-kpi-strip")?.textContent).not.toContain("参考人数10");
      await act(async () => pendingExport.resolve({ blob: new Blob(["old report"]) }));
      expect(createObjectURL).not.toHaveBeenCalled();
    } finally {
      consoleError.mockRestore();
      vi.unstubAllGlobals();
    }
  });

  it("区分度保留负值轴，选项题默认前4并能访问第5题与全部，切考试重置", async () => {
    mocks.exams.mockResolvedValue({ exams: [{ id: "exam", name: "考试一", subject: "biology" }, { id: "other", name: "考试二", subject: "biology" }] });
    mocks.questions.mockImplementation(async (exam: string) => ({ questions: Array.from({ length: exam === "exam" ? 6 : 1 }, (_, index) => ({ question_id: `${exam}-${index + 1}`, question_no: `Q${index + 1}`, question_type: "single_choice", score_rate: .8, correct_rate: .6, discrimination: -.25, option_distribution: [{ option: "A", count: 2 }], frequent_errors: [] })) }));
    render(report(<LearningReportsPage canRead canExport={false} initialExamId="exam" />));
    await screen.findByText("统计客观题各选项的作答人数。当前显示 4 / 6 题。");
    expect(document.querySelector('[data-domain="[-1,1]"]')).not.toBeNull();
    expect(document.querySelector('[data-chart-values]')?.getAttribute("data-chart-values")).toContain('"discrimination":-0.25');
    expect([...document.querySelectorAll("th")].map(item => item.textContent)).not.toContain("难度");
    const range = screen.getByLabelText("选项分布题目范围");
    fireEvent.change(range, { target: { value: "exam-5" } }); expect(document.querySelectorAll(".reports-option-block")).toHaveLength(1); expect(document.querySelector(".reports-option-block strong")?.textContent).toBe("Q5");
    fireEvent.change(range, { target: { value: "all" } }); expect(document.querySelectorAll(".reports-option-block")).toHaveLength(6);
    fireEvent.change(screen.getByLabelText("选择考试"), { target: { value: "other" } }); await screen.findByText("统计客观题各选项的作答人数。当前显示 1 / 1 题。"); expect((screen.getByLabelText("选项分布题目范围") as HTMLSelectElement).value).toBe("first-four");
  });

  it.each(["overview", "classes"] as const)("班级对比使用 %s 数据时，切换指标同步更新刻度、标题与柱形", async (source) => {
    const comparison = { class_id: "class-1", class_name: "一班", student_count: 10, average: 72.5, median: 75, pass_rate: 0.8, excellent_rate: 0.2 };
    mocks.exams.mockResolvedValue({ exams: [{ id: "exam", name: "考试一", subject: "biology" }] });
    mocks.questions.mockResolvedValue({ questions: [] });
    mocks.overview.mockResolvedValue({ overview: { student_count: 10, stats: { distribution: [] }, empty: { empty: false }, class_comparisons: source === "overview" ? [comparison] : [] } });
    mocks.classes.mockResolvedValue({ classes: source === "classes" ? [{ class_id: comparison.class_id, class_name: comparison.class_name, student_count: comparison.student_count, stats: comparison }] : [] });
    render(report(<LearningReportsPage canRead canExport={false} initialExamId="exam" />));
    const classPanel = () => screen.getByRole("heading", { name: "班级对比" }).closest("section")!;
    // 目录加载前的空面板也有标题和说明，应等实际柱形图挂载后读取图表属性。
    const panel = await waitFor(() => {
      const section = classPanel();
      expect(section.querySelector("[data-bar-chart-values]")).not.toBeNull();
      return section;
    });
    expect(screen.getByText("按平均分比较，使用同一分数刻度。")).toBeTruthy();
    const readBar = () => panel.querySelector("[data-bar-key]")!;
    const readAxis = () => panel.querySelector("[data-axis-label]")!;
    expect(JSON.parse(panel.querySelector("[data-bar-chart-values]")!.getAttribute("data-bar-chart-values")!)).toEqual([{ name: "一班", average: 72.5, median: 75, passRate: 80, excellentRate: 20, studentCount: 10 }]);
    expect(readBar().getAttribute("data-bar-key")).toBe("average");
    expect(readBar().getAttribute("data-bar-name")).toBe("平均分");
    expect(readBar().getAttribute("data-bar-fill")).toBe("#1677ff");
    expect(readAxis().getAttribute("data-domain")).toBeNull();
    expect(readAxis().getAttribute("data-axis-label")).toBe("分数");
    fireEvent.click(screen.getByRole("button", { name: "及格率" }));
    expect(screen.getByText("按及格率比较，使用同一百分比刻度。")).toBeTruthy();
    expect(readBar().getAttribute("data-bar-key")).toBe("passRate");
    expect(readBar().getAttribute("data-bar-name")).toBe("及格率%");
    expect(readBar().getAttribute("data-bar-fill")).toBe("#52c41a");
    expect(readAxis().getAttribute("data-domain")).toBe("[0,100]");
    expect(readAxis().getAttribute("data-axis-label")).toBe("百分比");
    fireEvent.click(screen.getByRole("button", { name: "平均分" }));
    expect(readBar().getAttribute("data-bar-key")).toBe("average");
    expect(readAxis().getAttribute("data-domain")).toBeNull();
    expect(screen.getByText("按平均分比较，使用同一分数刻度。")).toBeTruthy();
  });
});
