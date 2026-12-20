// @vitest-environment jsdom
import type { MouseEvent, ReactNode } from "react";
import { cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { EvaluationCandidate, EvaluationRun } from "../../api/modelGovernance";
import type { ManagedModelAPIConfig } from "../../api/modelApiConfig";
import { ModelEvaluationWorkspace } from "./ModelEvaluationWorkspace";
import { ManagedGovernanceWorkspace } from "./ManagedGovernanceWorkspace";

const mocks = vi.hoisted(() => ({
  form: { resetFields: vi.fn(), setFieldsValue: vi.fn(), validateFields: vi.fn() },
  addCandidate: vi.fn(), completeRun: vi.fn(), invalidateRun: vi.fn(), createRun: vi.fn(), listRuns: vi.fn()
}));
vi.mock("../../api/modelGovernance", () => ({
  addModelEvaluationCandidate: mocks.addCandidate, completeModelEvaluationRun: mocks.completeRun,
  invalidateModelEvaluationRun: mocks.invalidateRun, createModelEvaluationRun: mocks.createRun,
  listModelEvaluationRuns: mocks.listRuns,
  listModelApprovals: async () => ({ model_approvals: [] }),
  getModelPolicy: async () => ({ policy: { max_cost_micros_per_question: 0, max_cost_micros_per_exam: 0 } })
}));
vi.mock("./ModelApprovalWorkspace", () => ({ ModelApprovalWorkspace: () => null }));
vi.mock("./ScoringAssuranceWorkspace", () => ({ ScoringAssuranceWorkspace: () => null }));
vi.mock("./PromptVersionWorkspace", () => ({ PromptVersionWorkspace: () => null }));
vi.mock("antd", () => {
  const passthrough = ({ children }: { children?: ReactNode }) => <>{children}</>;
  const field = ({ children }: { children?: ReactNode | ((form: { getFieldValue: () => string }) => ReactNode) }) =>
    <>{typeof children === "function" ? children({ getFieldValue: () => "protocol_fixture" }) : children}</>;
  return {
    App: { useApp: () => ({ message: { success: vi.fn(), error: vi.fn() } }) },
    Button: ({ children, onClick, disabled }: { children?: ReactNode; onClick?: (event: MouseEvent<HTMLButtonElement>) => void; disabled?: boolean }) => <button type="button" onClick={onClick} disabled={disabled}>{children}</button>,
    Drawer: ({ open, title, children, extra }: { open: boolean; title: string; children?: ReactNode; extra?: ReactNode }) => open ? <aside aria-label={title}><h3>{title}</h3>{extra}{children}</aside> : null,
    Alert: ({ type, message, description }: { type: string; message: ReactNode; description?: ReactNode }) => <div data-alert-type={type}><span>{message}</span><p>{description}</p></div>,
    Form: Object.assign(passthrough, { Item: field, useForm: () => [mocks.form] }),
    Input: Object.assign(() => null, { TextArea: () => null }), InputNumber: () => null,
    Select: ({ placeholder, options, onChange }: { placeholder?: string; options?: { value: string; label: string }[]; onChange?: (value: string) => void }) => placeholder ? <select aria-label={placeholder} onChange={event => onChange?.(event.target.value)}><option value="">请选择</option>{options?.map(option => <option key={option.value} value={option.value}>{option.label}</option>)}</select> : null, Modal: ({ open, title, children, onOk, okText }: { open: boolean; title: string; children?: ReactNode; onOk: () => void; okText: string }) => open ? <section role="dialog" aria-label={title}>{children}<button onClick={onOk}>{okText}</button></section> : null, Empty: Object.assign(() => null, { PRESENTED_IMAGE_SIMPLE: "simple" }),
    Grid: { useBreakpoint: () => ({}) }, Segmented: () => null, Spin: () => null,
    Space: passthrough, Tag: passthrough,
    Tooltip: ({ title, children }: { title?: string; children?: ReactNode }) => <span title={title}>{children}</span>
  };
});

function run(overrides: Partial<EvaluationRun> = {}): EvaluationRun {
  return {
    id: "run", run_key: "batch", display_name: "数学评测", dataset_reference: "dataset", dataset_sha256: "hash",
    evidence_class: "protocol_fixture", subject: "数学", grade: "高一", question_type: "short_answer", modality: "text",
    sample_count: 2, repeat_count: 2, status: "draft", candidates: [], created_at: "", ...overrides
  };
}
function candidate(id: string, seriousErrorRate: number): EvaluationCandidate {
  return {
    id, run_id: "run", deployment_id: id, model_config_id: id, model_name: id, provider_key: "cloud", deployment_key: id,
    model_version: "v1", prompt_version: "v1", rubric_version: "v1", evaluated_samples: 2, teacher_reviewed_samples: 2,
    teacher_accepted_samples: 2, serious_error_samples: 1, evidence_valid_samples: 2, repeat_comparisons: 2,
    stable_repeat_samples: 2, p95_latency_ms: 10, total_cost_micros: 0, created_at: "",
    metrics: { teacher_acceptance_rate: 1, serious_error_rate: seriousErrorRate, evidence_validity_rate: 1, stability_rate: 1, average_cost_micros: 0 }
  };
}
const availableConfig: ManagedModelAPIConfig = {
  id: "available", tenant_id: "school", provider_key: "cloud", display_name: "可用模型", adapter_type: "openai_compatible",
  base_url: "https://example.test/v1", model_name: "model", model_version: "v1", region: "global", credential_configured: true,
  status: "active", is_default: false, last_test_status: "success", last_capability_status: "success",
  last_capability_probe_version: "structured-json-v4", config_source: "auto", created_at: "", updated_at: ""
};

beforeEach(() => {
  vi.clearAllMocks();
  mocks.form.validateFields.mockResolvedValue({ reason: "人工核对证据" });
});
afterEach(cleanup);
describe("模型评测展示", () => {
  it("候选报告只预填匹配批次和当前学校模型，切校不沿用文件指标", async () => {
    const metadata = { run_key: "batch", display_name: "数学评测", dataset_reference: "dataset", dataset_sha256: "a".repeat(64), evidence_class: "authorized_frozen_set" as const, authorization_reference: "approval-1", subject: "数学", grade: "高一", question_type: "short_answer", modality: "text" as const, sample_count: 2, repeat_count: 2, reason: "人工核对报告" };
    const data = { model_config_id: "available", prompt_version: "prompt-3", rubric_version: "rubric-4", evaluated_samples: 2, teacher_reviewed_samples: 2, teacher_accepted_samples: 1, serious_error_samples: 0, evidence_valid_samples: 2, repeat_comparisons: 2, stable_repeat_samples: 1, p95_latency_ms: 50, total_cost_micros: 1, reason: "人工核对候选" };
    const selected = run(metadata);
    const props = { runs: [selected], tenantID: "school", configs: [availableConfig], loading: false, canManage: true, onRefresh: vi.fn() };
    const view = render(<ModelEvaluationWorkspace {...props} />);
    fireEvent.click(await screen.findByRole("button", { name: "添加候选" }));
    const file = Object.assign(new File(["report"], "report.json", { type: "application/json" }), { text: async () => JSON.stringify({ ...metadata, candidates: [data], tenant_id: "untrusted" }) });
    fireEvent.change(screen.getByLabelText("读取候选报告 JSON（仅预填）"), { target: { files: [file] } });
    const selector = await screen.findByRole("combobox", { name: "选择待核对的候选指标" });
    fireEvent.change(selector, { target: { value: "available" } });
    expect(mocks.form.setFieldsValue).toHaveBeenLastCalledWith({ ...data, total_cost_micros: "0.000001" });
    expect(mocks.addCandidate).not.toHaveBeenCalled();
    view.rerender(<ModelEvaluationWorkspace {...props} tenantID="another-school" />);
    expect(screen.queryByRole("combobox", { name: "选择待核对的候选指标" })).toBeNull();
    expect(mocks.addCandidate).not.toHaveBeenCalled();
  });

  it.each<{ status: EvaluationRun["status"]; evidence: EvaluationRun["evidence_class"]; title: string; type: string }>([
    { status: "invalidated", evidence: "authorized_frozen_set", title: "这组评测证据已失效", type: "error" },
    { status: "draft", evidence: "authorized_frozen_set", title: "授权冻结集证据", type: "success" },
    { status: "draft", evidence: "protocol_fixture", title: "协议样例证据", type: "info" }
  ])("状态=$status、证据=$evidence 保留对应提示优先级", async ({ status, evidence, title, type }) => {
    render(<ModelEvaluationWorkspace runs={[run({ status, evidence_class: evidence })]} tenantID="school" configs={[]} loading={false} canManage={false} onRefresh={vi.fn()} />);
    const notice = await screen.findByText(title);
    expect(notice.closest("[data-alert-type]")?.getAttribute("data-alert-type")).toBe(type);
    const otherTitles = ["这组评测证据已失效", "授权冻结集证据", "协议样例证据"].filter((value) => value !== title);
    for (const otherTitle of otherTitles) expect(screen.queryByText(otherTitle)).toBeNull();
  });

  it("同批最小错误率仍大于零时标记相对最优，其他非零候选标记风险", async () => {
    render(<ModelEvaluationWorkspace runs={[run({ candidates: [candidate("best", 0.1), candidate("risk", 0.2)] })]} tenantID="school" configs={[]} loading={false} canManage={false} onRefresh={vi.fn()} />);
    await screen.findByRole("heading", { name: "数学评测" });
    const comparison = within(screen.getByRole("region", { name: "评测候选对比" }));
    const [best, risk] = comparison.getAllByRole("listitem");
    expect(within(best).getByText("10.0%").className).toBe("model-evaluation-best");
    expect(within(risk).getByText("20.0%").className).toBe("model-evaluation-risk");
    expect(within(best).getByText("不适用")).toBeTruthy();
  });

  it("授权冻结集展示每项候选报告指标并将证据与模型批准分开", async () => {
    const measured = {
      ...candidate("measured-model", 0.05),
      evaluated_samples: 20, teacher_reviewed_samples: 20, teacher_accepted_samples: 16,
      evidence_valid_samples: 19, repeat_comparisons: 20, stable_repeat_samples: 14,
      p95_latency_ms: 120,
      total_cost_micros: 2500000,
      metrics: {
        teacher_acceptance_rate: 0.8, serious_error_rate: 0.05, evidence_validity_rate: 0.95,
        stability_rate: 0.7, average_cost_micros: 125000,
      },
    };
    render(<ModelEvaluationWorkspace runs={[run({
      candidates: [measured], evidence_class: "authorized_frozen_set", authorization_reference: "review-1", sample_count: 20,
    })]} tenantID="school" configs={[]} loading={false} canManage onRefresh={vi.fn()} />);
    const comparison = within(await screen.findByRole("region", { name: "评测候选对比" }));
    const card = within(comparison.getByRole("listitem"));
    fireEvent.click(card.getByText("查看完整信息"));

    for (const [label, value] of [
      ["教师接受率", "80.0%"], ["严重错误率", "5.0%"], ["证据有效率", "95.0%"],
      ["稳定性", "70.0%"], ["P95 时延", "120 ms"], ["平均成本", "US$0.125"],
    ]) {
      expect(card.getByText(label).nextElementSibling?.textContent).toBe(value);
    }
    expect(comparison.getByText(/不等于模型已批准/)).toBeTruthy();
    expect(comparison.queryByRole("button", { name: /批准|晋升/ })).toBeNull();
  });

  it("候选条件满足前不能冻结，确认冻结时说明对模型批准和评分路由的影响", async () => {
    const selected = run({ candidates: [candidate("first-model", 0)] });
    const props = { tenantID: "school", configs: [availableConfig], loading: false, canManage: true, onRefresh: vi.fn() };
    const view = render(<ModelEvaluationWorkspace {...props} runs={[selected]} />);
    const freeze = await screen.findByRole("button", { name: "冻结完成" });
    expect(freeze.hasAttribute("disabled")).toBe(true);
    expect(screen.getByTitle(/至少需要两个候选.*两个学校模型/)).toBeTruthy();

    view.rerender(<ModelEvaluationWorkspace {...props} runs={[{
      ...selected, candidates: [...selected.candidates, { ...candidate("legacy", 0), model_config_id: undefined }],
    }]} />);
    expect(freeze.hasAttribute("disabled")).toBe(true);

    view.rerender(<ModelEvaluationWorkspace {...props} runs={[{
      ...selected, candidates: [...selected.candidates, candidate("second-model", 0)],
    }]} />);
    expect(freeze.hasAttribute("disabled")).toBe(false);
    fireEvent.click(freeze);
    const confirmation = within(screen.getByRole("dialog", { name: "冻结完成评测" }));
    expect(confirmation.getByText(/不会批准模型或改变评分路由/)).toBeTruthy();
    fireEvent.click(confirmation.getByRole("button", { name: "确认冻结" }));
    await waitFor(() => expect(screen.queryByRole("dialog", { name: "冻结完成评测" })).toBeNull());
    expect(mocks.completeRun).toHaveBeenCalledExactlyOnceWith("school", "run", "人工核对证据");
  });

  it("草稿候选抽屉显示原批次标题，冻结或失效后保留原操作展示边界", async () => {
    const props = { tenantID: "school", configs: [availableConfig], loading: false, canManage: true, onRefresh: vi.fn() };
    const selected = run({ candidates: [candidate("a", 0), candidate("b", 0)] });
    const view = render(<ModelEvaluationWorkspace {...props} runs={[selected]} />);
    await screen.findByRole("heading", { name: "数学评测" });
    const freeze = screen.getByRole("button", { name: "冻结完成" });
    expect(freeze.hasAttribute("disabled")).toBe(false);
    fireEvent.click(screen.getByRole("button", { name: "添加候选" }));
    expect(screen.getByRole("heading", { name: "添加候选结果 · 数学评测" })).toBeTruthy();
    view.rerender(<ModelEvaluationWorkspace {...props} runs={[{ ...selected, status: "completed" }]} />);
    expect(screen.queryByRole("button", { name: "添加候选" })).toBeNull();
    expect(screen.queryByRole("button", { name: "冻结完成" })).toBeNull();
    expect(screen.getByRole("button", { name: "标记失效" })).toBeTruthy();
    view.rerender(<ModelEvaluationWorkspace {...props} runs={[{ ...selected, status: "invalidated" }]} />);
    expect(screen.queryByRole("button", { name: "标记失效" })).toBeNull();
  });
  it.each([
    { status: "draft", canManage: false }, { status: "completed", canManage: false }, { status: "invalidated", canManage: false },
    { status: "draft", canManage: true }, { status: "completed", canManage: true }, { status: "invalidated", canManage: true },
  ] as const)("权限/状态矩阵 canManage=$canManage status=$status 保留生命周期边界", async ({ status, canManage }) => {
    render(<ModelEvaluationWorkspace runs={[run({ status, candidates: [candidate("a", 0), candidate("b", 0)] })]} tenantID="school" configs={[availableConfig]} loading={false} canManage={canManage} onRefresh={vi.fn()} />);
    await screen.findByRole("heading", { name: "数学评测" });
    expect(Boolean(screen.queryByRole("button", { name: "登记已有评测报告" }))).toBe(canManage);
    expect(Boolean(screen.queryByRole("button", { name: "添加候选" }))).toBe(canManage && status === "draft");
    expect(Boolean(screen.queryByRole("button", { name: "冻结完成" }))).toBe(canManage && status === "draft");
    expect(Boolean(screen.queryByRole("button", { name: "标记失效" }))).toBe(canManage && status !== "invalidated");
    expect(mocks.addCandidate).not.toHaveBeenCalled(); expect(mocks.completeRun).not.toHaveBeenCalled(); expect(mocks.invalidateRun).not.toHaveBeenCalled();
  });

  it.each(["permission", "completed", "invalidated"] as const)("候选抽屉打开后 $0 更新，旧保存入口不能写入", async (change) => {
    const selected = run();
    const props = { tenantID: "school", configs: [availableConfig], loading: false, canManage: true, onRefresh: vi.fn() };
    const view = render(<ModelEvaluationWorkspace {...props} runs={[selected]} />);
    await screen.findByRole("button", { name: "添加候选" });
    fireEvent.click(screen.getByRole("button", { name: "添加候选" }));
    view.rerender(<ModelEvaluationWorkspace {...props} canManage={change !== "permission"} runs={[{ ...selected, status: change === "permission" ? "draft" : change }]} />);
    fireEvent.click(screen.getByRole("button", { name: "保存候选" }));
    expect(mocks.form.validateFields).not.toHaveBeenCalled();
    expect(mocks.addCandidate).not.toHaveBeenCalled();
  });

  it("冻结确认经过异步表单校验后再次核对最新状态", async () => {
    let finishValidation!: (values: { reason: string }) => void;
    mocks.form.validateFields.mockImplementation(() => new Promise((resolve) => { finishValidation = resolve; }));
    const selected = run({ candidates: [candidate("a", 0), candidate("b", 0)] });
    const props = { tenantID: "school", configs: [availableConfig], loading: false, canManage: true, onRefresh: vi.fn() };
    const view = render(<ModelEvaluationWorkspace {...props} runs={[selected]} />);
    await screen.findByRole("button", { name: "冻结完成" });
    fireEvent.click(screen.getByRole("button", { name: "冻结完成" }));
    fireEvent.click(screen.getByRole("button", { name: "确认冻结" }));
    await waitFor(() => expect(mocks.form.validateFields).toHaveBeenCalledOnce());
    view.rerender(<ModelEvaluationWorkspace {...props} runs={[{ ...selected, status: "completed" }]} />);
    finishValidation({ reason: "批次由其他负责人冻结" });
    await waitFor(() => expect(screen.queryByRole("button", { name: "冻结完成" })).toBeNull());
    expect(mocks.completeRun).not.toHaveBeenCalled();
  });

  it("候选输入属于打开时的学校，切换学校后旧抽屉不能借新范围保存", async () => {
    const props = { configs: [availableConfig], loading: false, canManage: true, onRefresh: vi.fn(), runs: [run()] };
    const view = render(<ModelEvaluationWorkspace {...props} tenantID="school-a" />);
    await screen.findByRole("button", { name: "添加候选" });
    fireEvent.click(screen.getByRole("button", { name: "添加候选" }));
    view.rerender(<ModelEvaluationWorkspace {...props} tenantID="school-b" />);
    fireEvent.click(screen.getByRole("button", { name: "保存候选" }));
    expect(mocks.form.validateFields).not.toHaveBeenCalled();
    expect(mocks.addCandidate).not.toHaveBeenCalled();
  });

});

it("切换学校后按新学校读取批次并保存候选", async () => {
  const schoolA = run({ id: "run-a", display_name: "甲校评测" });
  const schoolB = run({ id: "run-b", display_name: "乙校评测" });
  mocks.listRuns.mockImplementation(async (tenantID: string) => ({
    evaluation_runs: [tenantID === "school-a" ? schoolA : schoolB], has_more: false, next_cursor: "",
  }));
  mocks.form.validateFields.mockResolvedValue({ reason: "乙校人工复核", model_config_id: "model-b", total_cost_micros: "0.000025" });
  const view = render(<ManagedGovernanceWorkspace tenantID="school-a" configs={[{ ...availableConfig, tenant_id: "school-a" }]} />);
  await screen.findByRole("heading", { name: "甲校评测" });

  // 学校切换后的真实子工作区必须用新学校和新批次提交，不能沿用前一个请求范围。
  view.rerender(<ManagedGovernanceWorkspace tenantID="school-b" configs={[{ ...availableConfig, id: "model-b", tenant_id: "school-b" }]} />);
  await screen.findByRole("heading", { name: "乙校评测" });
  expect(mocks.listRuns).toHaveBeenLastCalledWith("school-b", { limit: 100 });
  fireEvent.click(screen.getByRole("button", { name: "添加候选" }));
  fireEvent.click(screen.getByRole("button", { name: "保存候选" }));
  await waitFor(() => expect(mocks.addCandidate).toHaveBeenCalledExactlyOnceWith(
    "school-b", "run-b", expect.objectContaining({ model_config_id: "model-b", total_cost_micros: 25 })
  ));
});


it("统一材料入口直接带入候选汇总，保留来源与候选版本供核对", async () => {
  const material = { run: { tenant_id: "ignored", run_key: "imported", display_name: "导入汇总", dataset_reference: "source", dataset_sha256: "a".repeat(64), evidence_class: "protocol_fixture" as const, subject: "mathematics", grade: "九年级", question_type: "short_answer", modality: "text" as const, sample_count: 1, repeat_count: 1, reason: "离线报告" }, candidates: [], candidateCount: 0 };
  const received = vi.fn();
  render(<ModelEvaluationWorkspace runs={[]} tenantID="school" configs={[]} loading={false} canManage onRefresh={async () => {}} materialDelivery={{ tenantID: "school", sequence: 1, material }} onMaterialReceived={received} />);
  await screen.findByLabelText("登记已有离线评测报告");
  expect(mocks.form.setFieldsValue).toHaveBeenCalledWith(material.run);
  expect(received).toHaveBeenCalledTimes(1);
});
