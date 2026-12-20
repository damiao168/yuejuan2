// @vitest-environment jsdom
import { act, render, screen, cleanup } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { listAiGrades, type ScoringRunItem } from "../../../../api/review";
import { ImageGradingRecord, ImageGradingRecordLoader } from "./ImageGradingRecord";
import styles from "./gradingAI.module.css";

vi.mock("../../../../api/review", () => ({ listAiGrades: vi.fn() }));
vi.mock("./GradingMathMarkdown", () => ({ GradingMathMarkdown: ({ children, className }: { children: string; className?: string }) => <div className={className} data-grading-math="true">{children}</div> }));
vi.mock("./GradingAIPlanSettings", () => ({ gradingAIModeLabels: { single: "单模型评分 · 非三智能体", dual_conditional_arbiter: "双模型评分 · 超差启用第三模型" } }));
afterEach(() => {
  cleanup();
  vi.resetAllMocks();
});
const grade = {
  question_id: "q", suggested_score: 9, max_score: 10,
  raw_output: {
    schema_version: "grading-image-v3", model_version: "model-a",
    scoring_basis: { standard_answer: "[2,+∞)", rubric_points: [{ id: "p", description: "正确写出闭区间", score: 2 }] },
    observation: { members: [{ question_id: "q", presence: "present", answer: { value: "[2,+∞)" }, evidence: [{ evidence_id: "e", text: "左端为方括号" }] }] },
    judgments: [{ criterion_id: "p", status: "supported", reason: "端点2包含在区间中", evidence_ids: ["e"] }],
    reasoning_content: "PRIVATE_PROVIDER_CONTENT"
  }
};

describe("教师查看图像评分依据", () => {
  it("保留单模型实情，展示冻结标准与采分理由，不读取供应商私有思维链", () => {
    render(<ImageGradingRecord grade={grade} />);
    expect(screen.getByText("单模型评分 · 非三智能体")).toBeTruthy();
    expect(screen.getByText("正确写出闭区间")).toBeTruthy();
    expect(screen.getByText("端点2包含在区间中")).toBeTruthy();
    expect(screen.getByText("左端为方括号")).toBeTruthy();
    expect(screen.queryByText("PRIVATE_PROVIDER_CONTENT")).toBeNull();
  });
  it("识别作答、评分点、理由、证据和冻结参考资料都交给公式展示，原文保持不变", () => {
    const answer = String.raw`P=p_1p_2...p_n`;
    const point = String.raw`命中 x_1+x_2=3`;
    const reason = String.raw`因此 \frac13 是正确结果`;
    const snippet = String.raw`写出 a_n=2^n`;
    const standard = String.raw`S_n=\frac{n(n+1)}2`;
    const solution = String.raw`由 x^2+y^2=1 得解`;
    render(<ImageGradingRecord grade={{ ...grade, raw_output: {
      ...grade.raw_output,
      scoring_basis: { standard_answer: standard, solution_text: solution, rubric_points: [{ id: "p", description: point, score: 2 }] },
      observation: { members: [{ question_id: "q", presence: "present", answer: { value: answer }, evidence: [{ evidence_id: "e", text: snippet }] }] },
      judgments: [{ criterion_id: "p", status: "supported", reason, evidence_ids: ["e"] }]
    } }} />);
    for (const content of [answer, point, reason, snippet, standard, solution]) {
      expect(screen.getByText(content).getAttribute("data-grading-math")).toBe("true");
    }
    expect(screen.getByText(point).classList.contains(styles.pointTitle)).toBe(true);
  });
  it("角色部分失败时不把父候选分显示为汇总建议分", () => {
    render(<ImageGradingRecord grade={{ ...grade, raw_output: { ...grade.raw_output, panel_execution: {
      configured_mode: "dual_conditional_arbiter", decision: "teacher_review", reason_codes: ["role_failed"],
      role_results: [{ role: "primary_a", status: "succeeded", score: 9, model: { model_name: "model-a" }, raw_output: grade.raw_output }, { role: "primary_b", status: "failed", model: { model_name: "model-b" } }]
    } } }} />);
    expect(screen.getByText("未汇总，需教师处理")).toBeTruthy();
    expect(screen.getByText("本次未形成汇总分，请教师评分")).toBeTruthy();
    expect(screen.queryByText("建议分 9 / 10")).toBeNull();
  });
  it("最终零分是有效汇总，不能误判为未汇总", () => {
    render(<ImageGradingRecord grade={{ ...grade, raw_output: { ...grade.raw_output, panel_execution: { configured_mode: "dual", decision: "primary_consensus", final_score: 0, primary_threshold: 1, role_results: [] } } }} />);
    expect(screen.getByText("建议分 0 / 10")).toBeTruthy();
    expect(screen.getByText("前两模型分差未超过允许的 1 分，未调用第三模型。取 A、B 均分后向上取整。")).toBeTruthy();
    expect(screen.queryByText("未汇总，需教师处理")).toBeNull();
  });
});

const item: ScoringRunItem = {
  answer_segment_id: "segment", submission_id: "submission", submission_page_id: "page", page_no: 1,
  page_file_asset_id: "image", question_id: "q", question_no: "1", question_type: "essay",
  anonymous_code: "AN-001", normalized_bbox: { x: 0, y: 0, width: 1, height: 1 },
  state: "completed", route: "image_ai", input_version_id: "current-image", assessment_snapshot_id: "current-rubric"
};

type GradeList = Awaited<ReturnType<typeof listAiGrades>>;
function pageGrade(imageVersion: string, snapshotId: string): GradeList["grades"][number] {
  return {
    ...grade,
    id: imageVersion + snapshotId,
    tenant_id: "tenant",
    answer_segment_id: "segment",
    question_no: "1",
    question_type: "essay",
    answer_version: imageVersion,
    grader_type: "llm",
    rule_version: "fixture",
    confidence: 0.9,
    matched_points: [],
    missing_points: [],
    evidence: [],
    risk_flags: [],
    needs_human_review: true,
    auto_pass: false,
    mock: false,
    created_by: "grader",
    created_at: "2026-11-26T00:00:00Z",
    raw_output: { ...grade.raw_output, input_version_id: imageVersion, assessment_snapshot_id: snapshotId }
  };
}

describe("加载任务绑定的评分记录", () => {
  it("有任务标识时只读后端绑定的评分", async () => {
    vi.mocked(listAiGrades).mockResolvedValueOnce({ grades: [pageGrade("current-image", "current-rubric")], scoring_run_item_id: "plan-item" });
    render(<ImageGradingRecordLoader item={{ ...item, scoring_run_item_id: "plan-item" }} />);
    expect(await screen.findByText("端点2包含在区间中")).toBeTruthy();
    expect(listAiGrades).toHaveBeenCalledTimes(1);
    expect(listAiGrades).toHaveBeenCalledWith("segment", { scoring_run_item_id: "plan-item" }, expect.any(AbortSignal));
  });

  it("任务无绑定结果时保持为空，旧网关未响应绑定时报告错误", async () => {
    vi.mocked(listAiGrades)
      .mockResolvedValueOnce({ grades: [], scoring_run_item_id: "plan-item" })
      .mockResolvedValueOnce({ grades: [pageGrade("current-image", "current-rubric")] });
    const view = render(<ImageGradingRecordLoader item={{ ...item, scoring_run_item_id: "plan-item" }} />);
    expect(await screen.findByText("当前作答尚无对应的 AI 评分记录。")).toBeTruthy();
    view.rerender(<ImageGradingRecordLoader item={{ ...item, scoring_run_item_id: "other-item" }} />);
    expect(await screen.findByText("暂时无法核对这次评分任务的记录")).toBeTruthy();
    expect(listAiGrades).toHaveBeenCalledTimes(2);
    expect(screen.queryByRole("region", { name: "AI 评分记录" })).toBeNull();
  });

  it("旧任务缺少标识时提示无法核对，避免猜测历史版本", () => {
    render(<ImageGradingRecordLoader item={item} />);
    expect(screen.getByText("这项任务缺少评分关联，无法核对 AI 评分记录。")).toBeTruthy();
    expect(listAiGrades).not.toHaveBeenCalled();
  });

  it("响应的冻结版本与所选任务有出入时报告错误", async () => {
    vi.mocked(listAiGrades).mockResolvedValueOnce({ grades: [pageGrade("current-image", "old-rubric")], scoring_run_item_id: "plan-item" });
    render(<ImageGradingRecordLoader item={{ ...item, scoring_run_item_id: "plan-item" }} />);
    expect(await screen.findByText("暂时无法核对这次评分任务的记录")).toBeTruthy();
    expect(screen.queryByRole("region", { name: "AI 评分记录" })).toBeNull();
  });

  it("切换任务时取消前一请求，迟到的响应不能替换本次记录", async () => {
    let resolve!: (result: GradeList) => void;
    vi.mocked(listAiGrades).mockReturnValueOnce(new Promise(done => { resolve = done; }));
    const view = render(<ImageGradingRecordLoader item={{ ...item, scoring_run_item_id: "first" }} />);
    const signal = vi.mocked(listAiGrades).mock.calls[0][2];
    vi.mocked(listAiGrades).mockResolvedValueOnce({ grades: [], scoring_run_item_id: "second" });
    view.rerender(<ImageGradingRecordLoader item={{ ...item, scoring_run_item_id: "second" }} />);
    expect(signal?.aborted).toBe(true);
    await act(async () => resolve({ grades: [pageGrade("current-image", "current-rubric")], scoring_run_item_id: "first" }));
    expect(await screen.findByText("当前作答尚无对应的 AI 评分记录。")).toBeTruthy();
    expect(screen.queryByRole("region", { name: "AI 评分记录" })).toBeNull();
    expect(listAiGrades).toHaveBeenCalledTimes(2);
  });
});
