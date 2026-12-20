// @vitest-environment jsdom
import { act, useCallback, useEffect, useMemo, useRef, useState } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { setBusinessCommandScope } from "../../../../api/businessCommand";
import { createReviewTaskContextScope, reviewTaskContextKeys } from "../../../../query/reviewTaskContext";
import type { AiGrade, ReviewTask } from "../../../../api/review";
import { createDraftSnapshot, createInitialDraft, fallbackSnapshot } from "../gradingWorkbench.model";
import type { PrefetchedTaskBundle, ScoreDraft, WorkbenchContext } from "../gradingWorkbench.types";
import type { DraftConflictResolution } from "../draftConflict";
import { useGradingReviewActions, type UseGradingReviewActionsOptions } from "./useGradingReviewActions";

const mocks = vi.hoisted(() => ({
  submitHumanGrade: vi.fn(), removeQueries: vi.fn(), removeFallback: vi.fn(),
  refreshAggregate: vi.fn(), loadSummary: vi.fn(), invalidateViewer: vi.fn(),
  resetShortcuts: vi.fn(), nominate: vi.fn(), contextLoads: vi.fn(), loadMore: vi.fn(),
  returnReviewTask: vi.fn(), confirm: vi.fn(), refreshCurrent: vi.fn(), mathRefresh: vi.fn(),
  rememberCurrent: vi.fn(), loadTaskContext: vi.fn(), runAction: vi.fn(), error: vi.fn(), info: vi.fn(), warning: vi.fn()
}));
vi.mock("antd", () => ({ App: { useApp: () => ({ modal: { confirm: mocks.confirm } }) } }));
vi.mock("../../../../api/review", () => ({ submitHumanGrade: mocks.submitHumanGrade, returnReviewTask: mocks.returnReviewTask }));
vi.mock("../../../../auth/reviewDraftFallback", () => ({
  removeReviewDraftFallback: mocks.removeFallback, loadReviewDraftFallback: vi.fn(), saveReviewDraftFallback: vi.fn()
}));
vi.mock("../gradingTaskContext", () => ({ loadTaskContext: mocks.loadTaskContext }));

function task(id: string): ReviewTask {
  return { id, tenant_id: "tenant", status: "in_progress", assigned_to: "teacher" } as ReviewTask;
}

function context(id: string, revision = 3): WorkbenchContext {
  return {
    task: task(id),
    reviewContext: { expected_revision: revision, draft: null } as WorkbenchContext["reviewContext"],
    pages: [], ocrTasks: [], ocrResults: [], aiGrades: [], warnings: [], ocrText: "", segmentImageUrl: ""
  };
}

describe("grading review submission lifecycle", () => {
  let root: Root;
  let queryClient: QueryClient;
  let finishSubmit: (value: unknown) => void;
  let current: {
    selectedTaskId: string; ctx: WorkbenchContext | null;
    draft: ReturnType<typeof createInitialDraft>; tasks: ReviewTask[];
    hydrated: boolean; saveStatus: string; draftConflict: DraftConflictResolution | null; resolvingConflict: boolean; mathRequesting: boolean;
  };
  let selectTask: (id: string) => void;
  let switchUser: (id: string) => void;
  let switchExam: (id: string) => void;
  let changeOriginalImagePermission: (allowed: boolean) => void;
  let submitGrade: (nominate?: boolean) => Promise<boolean>;
  let actions: ReturnType<typeof useGradingReviewActions>;
  let refs: Pick<UseGradingReviewActionsOptions, "contextRequestRef" | "lastSavedDraft" | "prefetchedTaskRef" | "pendingNextRef" | "suppressAutoSelectRef">;

  beforeEach(() => {
    vi.clearAllMocks();
    setBusinessCommandScope("tenant", "teacher");
    queryClient = new QueryClient();
    vi.spyOn(queryClient, "removeQueries").mockImplementation(mocks.removeQueries);
    Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true });
    mocks.submitHumanGrade.mockImplementation(() => new Promise((resolve) => { finishSubmit = resolve; }));
    mocks.refreshAggregate.mockResolvedValue(undefined);
    mocks.loadSummary.mockResolvedValue(undefined);
    mocks.loadMore.mockResolvedValue([]);
    mocks.returnReviewTask.mockReset().mockResolvedValue(undefined);
    mocks.refreshCurrent.mockReset().mockResolvedValue(undefined);
    mocks.mathRefresh.mockReset().mockResolvedValue(null);
    mocks.loadTaskContext.mockReset();
    mocks.runAction.mockReset().mockImplementation(async (_key: string, action: () => Promise<void>) => { await action(); });
    root = createRoot(document.createElement("div"));
  });

  afterEach(async () => { await act(async () => { root.unmount(); }); });

  async function mount({ nextTask = task("B"), hasMoreTasks = false, subjectCode = "chinese", suggestedText = false, imageGrade, staleImageBinding = false, restoredDraft }: { nextTask?: ReviewTask | null; hasMoreTasks?: boolean; subjectCode?: string; suggestedText?: boolean; imageGrade?: AiGrade; staleImageBinding?: boolean; restoredDraft?: ScoreDraft } = {}) {
    function Harness() {
      const [selectedTaskId, setSelectedTaskId] = useState("A");
      const [currentUserId, setUser] = useState("teacher");
      const [examId, setExamId] = useState("exam-A");
      const [allowOriginalImage, setAllowOriginalImage] = useState(false);
      const queryScope = useMemo(() => createReviewTaskContextScope(examId, allowOriginalImage), [examId, allowOriginalImage]);
      const activeScope = useRef(queryScope);
      activeScope.current = queryScope;
      const isCurrentScope = useCallback(() => activeScope.current === queryScope, [queryScope]);
      const [ctx, setCtx] = useState<WorkbenchContext | null>(null);
      const [draft, setDraft] = useState(createInitialDraft(null));
      const [tasks, setTasks] = useState([task("A"), task("B"), task("C")]);
      const [hydrated, setHydrated] = useState(false);
      const [saveStatus, setSaveStatus] = useState<"idle" | "saved">("idle");
      const [draftConflict, setDraftConflict] = useState<DraftConflictResolution | null>(null);
      const [resolvingConflict, setResolvingConflict] = useState(false);
      const [mathRequesting, setMathRequesting] = useState(false);
      const mathActionLock = useRef(false);
      const liveDraft = useRef(draft);
      liveDraft.current = draft;
      const conflictServerContext = useRef<WorkbenchContext | null>(null);
      const activeTask = useRef(selectedTaskId);
      const activeUserId = useRef(currentUserId);
      activeTask.current = selectedTaskId;
      activeUserId.current = currentUserId;
      const contextRequestRef = useRef(0);
      const lastSavedDraft = useRef("");
      const prefetchedTaskRef = useRef(new Map<string, Promise<PrefetchedTaskBundle>>([
        ["A", Promise.resolve({} as PrefetchedTaskBundle)], ["C", Promise.resolve({} as PrefetchedTaskBundle)]
      ]));
      const pendingNextRef = useRef<string | null>(null);
      const suppressAutoSelectRef = useRef(false);
      // 与真实工作台中稳定的上下文加载器和选中 ID 的 effect 一致。
      // 再次选择相同的 B 值，无法修复被 A 响应清空的上下文。
      const loadContext = useCallback((id: string) => {
        mocks.contextLoads(id);
        contextRequestRef.current += 1;
        const loaded = id ? context(id) : null;
        if (loaded && imageGrade) {
          Object.assign(loaded.task, { answer_segment_id: "segment-A", question_id: "question-A", grade_round: "single" });
          Object.assign(loaded.reviewContext, {
            question: { id: "question-A", score: 10 }, frozen_rubric: { version: "rubric-v1" },
            question_snapshot: { id: "snapshot-A", risk_tier: "R2", scoring_policy_snapshot: { mode: "AI_ASSIST" } },
            ai_second_opinion: { available: true, score_prefill_allowed: true, metadata: { ...imageGrade, input_binding: {
              input_mode: "image", input_protocol: "grading-image-v3", input_version_id: staleImageBinding ? "new-input" : "image-input",
              subjective_run_id: "run-A", crop_sha256: "a".repeat(64), answer_segment_id: "segment-A", question_id: "question-A", assessment_snapshot_id: "snapshot-A"
            } } }
          });
        }
        setCtx(loaded);
        setDraft(restoredDraft ?? { ...createInitialDraft(null), score: 6, comments: `${id} feedback` });
        setHydrated(true);
        setSaveStatus("saved");
        lastSavedDraft.current = `${id} snapshot`;
      }, []);
      useEffect(() => { loadContext(selectedTaskId); }, [loadContext, selectedTaskId]);
      const options = {
        queryScope, isCurrentScope,
        ctx, setCtx, draft, setDraft, canSubmit: true, maxScore: 10, rubricPoints: [],
        canReturn: true, canEditDraft: true, canAdoptAiScore: true, canViewOriginalImage: allowOriginalImage,
        selectedGrade: imageGrade ?? { suggested_score: 9, answer_segment_id: "segment-A", math_artifact_id: "artifact-A", math_artifact_version: 2, math_correction_revision: 0,
          math_scoring_version: "math-rubric-score-v1", rubric_version: "rubric-v1", status: "succeeded", delivery_mode: "teacher_suggestion", needs_human_review: true, max_score: 10, mock: false,
          ...(suggestedText ? { student_feedback: "AI 学生反馈", teacher_note: "AI 内部备注" } : {}) } as AiGrade,
        subjectCode, mathActionLock, liveDraft, math: { refresh: mocks.mathRefresh, dirty: false }, setMathRequesting,
        draftConflict, setDraftConflict, setResolvingConflict, conflictServerContext,
        viewerMode: "segment", scale: 1, rotation: 0, offset: { x: 0, y: 0 }, autoFit: true,
        nextTask: nextTask ?? undefined, currentUserId, selectedTaskId, hasMoreTasks,
        canManageTasks: false, activeTask, activeUserId, contextRequestRef, lastSavedDraft,
        prefetchedTaskRef, pendingNextRef, suppressAutoSelectRef, setSelectedTaskId, setTasks,
        setDraftHydrated: setHydrated, setDraftSaveStatus: setSaveStatus,
        setGoldPaperCandidate: mocks.nominate, invalidateViewerContent: mocks.invalidateViewer,
        scoreShortcuts: { reset: mocks.resetShortcuts, rememberCurrent: mocks.rememberCurrent }, refreshTaskAggregate: mocks.refreshAggregate,
        loadMoreTasks: mocks.loadMore, examScoring: { loadSummary: mocks.loadSummary },
        refreshCurrent: mocks.refreshCurrent, runAction: mocks.runAction,
        notify: { error: mocks.error, info: mocks.info, warning: mocks.warning }
      } as unknown as UseGradingReviewActionsOptions;
      actions = useGradingReviewActions(options);
      submitGrade = actions.submitGrade;
      selectTask = setSelectedTaskId;
      switchUser = setUser;
      switchExam = setExamId;
      changeOriginalImagePermission = setAllowOriginalImage;
      refs = { contextRequestRef, lastSavedDraft, prefetchedTaskRef, pendingNextRef, suppressAutoSelectRef };
      current = { selectedTaskId, ctx, draft, tasks, hydrated, saveStatus, draftConflict, resolvingConflict, mathRequesting };
      return null;
    }
    await act(async () => { root.render(<QueryClientProvider client={queryClient}><Harness /></QueryClientProvider>); });
  }

  it("采纳分数保留存量评语与备注，不再提供采用 AI 评语动作", async () => {
    await mount({ suggestedText: true });
    await act(async () => { await actions.adoptAiScore(); });
    expect(current.draft.score).toBe(9);
    expect(current.draft.studentFeedback).toBe("");
    expect(current.draft.privateNote).toBe("");
    expect(current.draft.comments).toBe("A feedback");
    expect(actions).not.toHaveProperty("adoptAiFeedback");
  });

  it("采纳事实随草稿序列化和重开恢复，不能因 hook 重建而变成未采纳", async () => {
    const model = { id: "current-model", grader_type: "llm_subjective", suggested_score: 9, max_score: 10,
      status: "succeeded", mock: false, delivery_mode: "teacher_suggestion" } as AiGrade;
    await mount({ imageGrade: model });
    await act(async () => { await actions.adoptAiScore(); });
    const saved = JSON.parse(JSON.stringify(createDraftSnapshot(current.draft, "segment", 1, 0, { x: 0, y: 0 }, true)));
    const restored = fallbackSnapshot(saved, createInitialDraft(null))!;
    await act(async () => { root.unmount(); });
    root = createRoot(document.createElement("div"));
    await mount({ imageGrade: model, restoredDraft: restored.draft });
    mocks.submitHumanGrade.mockResolvedValueOnce({ human_grade: { id: "final", score: 9 } });
    await act(async () => { await actions.submitGrade(); });
    expect(mocks.submitHumanGrade.mock.calls[0][1].ai_adoption).toEqual({ ai_grade_id: model.id, accepted: true });
  });

  it.each(["unknown", "new_model", "other_task", "manual_old_model", "legacy_manual"])("%s 草稿不补造当前建议的采纳决定", async (kind) => {
    const model = { id: "current-model", grader_type: "llm_subjective", suggested_score: 9, max_score: 10,
      status: "succeeded", mock: false, delivery_mode: "teacher_suggestion" } as AiGrade;
    const restoredDraft: ScoreDraft = { ...createInitialDraft(null), score: 9,
      ...(kind === "unknown" ? {} : { aiAdoption: kind === "legacy_manual" ? null : { taskId: kind === "other_task" ? "other" : "A",
        aiGradeId: ["new_model", "manual_old_model"].includes(kind) ? "old-model" : model.id, suggestedScore: 9, accepted: kind !== "manual_old_model" } }) };
    await mount({ imageGrade: model, restoredDraft });
    mocks.submitHumanGrade.mockResolvedValueOnce({ human_grade: { id: "final", score: 9 } });
    await act(async () => { await actions.submitGrade(); });
    expect(mocks.submitHumanGrade.mock.calls[0][1]).not.toHaveProperty("ai_adoption");
  });

  it("绑定当前建议的手工评分恢复后仍明确记录未采纳，即使最终总分与建议相同", async () => {
    const model = { id: "current-model", grader_type: "llm_subjective", suggested_score: 9, max_score: 10,
      status: "succeeded", mock: false, delivery_mode: "teacher_suggestion" } as AiGrade;
    await mount({ imageGrade: model, restoredDraft: { ...createInitialDraft(null), score: 9,
      aiAdoption: { taskId: "A", aiGradeId: model.id, suggestedScore: 9, accepted: false } } });
    mocks.submitHumanGrade.mockResolvedValueOnce({ human_grade: { id: "final", score: 9 } });
    await act(async () => { await actions.submitGrade(); });
    expect(mocks.submitHumanGrade.mock.calls[0][1].ai_adoption).toEqual({ ai_grade_id: model.id, accepted: false });
  });

  it.each([0, 9])("当前图像数学建议 %s 分直接采纳，不再要求旧版数学工件", async score => {
    const imageGrade = { id: "image-grade", suggested_score: score, max_score: 10, answer_segment_id: "segment-A", question_id: "question-A",
      answer_version: "image-input", rubric_version: "rubric-v1", status: "succeeded", delivery_mode: "teacher_suggestion", needs_human_review: true, mock: false,
      raw_output: { schema_version: "grading-image-v3", input_version_id: "image-input", assessment_snapshot_id: "snapshot-A",
        observation: { input_version_id: "image-input", crop_sha256: "a".repeat(64), members: [{ question_id: "question-A" }] } } } as unknown as AiGrade;
    await mount({ subjectCode: "mathematics", imageGrade });
    await act(async () => { await actions.adoptAiScore(); });
    expect(current.draft.score).toBe(score);
    expect(mocks.mathRefresh).not.toHaveBeenCalled();
    expect(mocks.confirm).not.toHaveBeenCalled();
    expect(current.draft.comments).toBe("A feedback");
  });

  it("图像建议输入版本已变化时仍不可采纳", async () => {
    const imageGrade = { id: "image-grade", suggested_score: 9, max_score: 10, answer_segment_id: "segment-A", question_id: "question-A",
      answer_version: "image-input", rubric_version: "rubric-v1", status: "succeeded", delivery_mode: "teacher_suggestion", needs_human_review: true, mock: false,
      raw_output: { schema_version: "grading-image-v3", input_version_id: "image-input", assessment_snapshot_id: "snapshot-A",
        observation: { input_version_id: "image-input", crop_sha256: "a".repeat(64), members: [{ question_id: "question-A" }] } } } as unknown as AiGrade;
    await mount({ subjectCode: "mathematics", imageGrade, staleImageBinding: true });
    await act(async () => { await actions.adoptAiScore(); });
    expect(current.draft.score).toBe(6);
    expect(mocks.rememberCurrent).not.toHaveBeenCalled();
    expect(mocks.mathRefresh).not.toHaveBeenCalled();
  });

  for (const destination of ["C", "B"]) {
    it(`preserves the loaded ${destination} editor when an earlier A submission finishes`, async () => {
      await mount();
      const pending = submitGrade(true);
      expect(mocks.submitHumanGrade).toHaveBeenCalledWith("A", expect.objectContaining({ score: 6, expected_revision: 3 }), "tenant");
      await act(async () => { selectTask(destination); });
      const previousContext = current.ctx;
      const previousDraft = current.draft;
      const previousGeneration = refs.contextRequestRef.current;
      await act(async () => { finishSubmit({ human_grade: { id: "grade-A" } }); await pending; });
      expect(current.selectedTaskId).toBe(destination);
      expect(current.ctx).toBe(previousContext);
      expect(current.draft).toBe(previousDraft);
      expect(current.hydrated).toBe(true);
      expect(current.saveStatus).toBe("saved");
      expect(refs.contextRequestRef.current).toBe(previousGeneration);
      expect(refs.lastSavedDraft.current).toBe(`${destination} snapshot`);
      expect(mocks.invalidateViewer).not.toHaveBeenCalled();
      expect(mocks.resetShortcuts).not.toHaveBeenCalled();
      expect(mocks.nominate).not.toHaveBeenCalled();
      expect(current.tasks.find((item) => item.id === "A")?.status).toBe("submitted");
      expect(mocks.removeQueries).toHaveBeenCalledWith({ queryKey: reviewTaskContextKeys.task(createReviewTaskContextScope("exam-A"), "A") });
      expect(mocks.removeFallback).toHaveBeenCalledWith("teacher", "A");
      expect(refs.prefetchedTaskRef.current.has("A")).toBe(false);
      expect(refs.prefetchedTaskRef.current.has("C")).toBe(true);
      expect(mocks.refreshAggregate).toHaveBeenCalledTimes(1);
      expect(mocks.loadSummary).toHaveBeenCalledTimes(1);
      await act(async () => { selectTask(destination); });
      expect(current.ctx).toBe(previousContext);
      expect(mocks.contextLoads.mock.calls.map(([id]) => id)).toEqual(["A", destination]);
    });
  }

  it("does not touch another user's cache, queue, editor, or nomination", async () => {
    await mount();
    const pending = submitGrade(true);
    await act(async () => { switchUser("another-teacher"); });
    const before = current;
    await act(async () => { finishSubmit({ human_grade: { id: "grade-A" } }); await pending; });
    expect(current).toBe(before);
    expect(mocks.removeFallback).not.toHaveBeenCalled();
    expect(mocks.removeQueries).not.toHaveBeenCalled();
    expect(refs.prefetchedTaskRef.current.has("A")).toBe(true);
    expect(mocks.refreshAggregate).not.toHaveBeenCalled();
    expect(mocks.loadSummary).not.toHaveBeenCalled();
    expect(mocks.nominate).not.toHaveBeenCalled();
  });

  it("keeps the submitted answer open and nominates without advancing", async () => {
    await mount();
    const pending = submitGrade(true);
    await act(async () => { finishSubmit({ human_grade: { id: "grade-A" } }); await pending; });
    expect(current.selectedTaskId).toBe("A");
    expect(current.ctx?.task.id).toBe("A");
    expect(current.ctx?.task.status).toBe("submitted");
    expect(mocks.invalidateViewer).not.toHaveBeenCalled();
    expect(mocks.resetShortcuts).not.toHaveBeenCalled();
    expect(mocks.nominate).toHaveBeenCalledWith(expect.objectContaining({ sourceGradeId: "grade-A", referenceScore: 6 }));
  });

  it("教师显式提交只传最终分，不伪造隐藏的采分点，调用方确认成功后再切题", async () => {
    await mount();
    const pending = actions.submitGrade();
    await act(async () => { finishSubmit({ human_grade: { id: "grade-A", score: 6 } }); await pending; });
    expect(mocks.submitHumanGrade).toHaveBeenCalledWith("A", expect.objectContaining({ score_only: true, score: 6, rubric_selections: [] }), "tenant");
    expect(mocks.submitHumanGrade.mock.calls[0][1]).not.toHaveProperty("auto_submit");
    expect(current.selectedTaskId).toBe("A");
    expect(current.ctx?.task.status).toBe("submitted");
  });

  it("只返回任务回执的交分也能完成本地状态，且不会提名不存在的学生成绩", async () => {
    await mount();
    const pending = actions.submitGrade(true);
    await act(async () => {
      finishSubmit({ task: { id: "A", status: "submitted", revision: 4 } });
      await pending;
    });
    expect(current.ctx?.task.assigned_to).toBe("teacher");
    expect(current.ctx?.reviewContext.task).toEqual(current.ctx?.task);
    expect(current.ctx?.task.status).toBe("submitted");
    expect(current.ctx?.reviewContext.expected_revision).toBe(4);
    expect(current.draft.score).toBe(6);
    expect(current.saveStatus).toBe("saved");
    expect(mocks.nominate).not.toHaveBeenCalled();
    expect(mocks.refreshAggregate).toHaveBeenCalledOnce();
  });

  it("does not queue a later page or suppress selection after the user leaves A", async () => {
    await mount({ nextTask: null, hasMoreTasks: true });
    const pending = submitGrade();
    await act(async () => { selectTask("C"); });
    await act(async () => { finishSubmit({ human_grade: { id: "grade-A" } }); await pending; });
    expect(mocks.loadMore).not.toHaveBeenCalled();
    expect(refs.pendingNextRef.current).toBeNull();
    expect(refs.suppressAutoSelectRef.current).toBe(false);
    expect(current.ctx?.task.id).toBe("C");
  });

  it.each(["exam", "original-image permission"])("ignores a same-user submission after changing %s scope", async (change) => {
    await mount();
    const pending = submitGrade(true);
    await act(async () => {
      if (change === "exam") switchExam("exam-B");
      else changeOriginalImagePermission(true);
    });
    const before = current;
    await act(async () => { finishSubmit({ human_grade: { id: "grade-A" } }); await pending; });

    expect(current).toBe(before);
    expect(mocks.removeFallback).not.toHaveBeenCalled();
    expect(mocks.removeQueries).not.toHaveBeenCalled();
    expect(refs.prefetchedTaskRef.current.has("A")).toBe(true);
    expect(mocks.refreshAggregate).not.toHaveBeenCalled();
    expect(mocks.loadSummary).not.toHaveBeenCalled();
    expect(mocks.nominate).not.toHaveBeenCalled();
  });


});
