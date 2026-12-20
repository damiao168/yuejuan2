// @vitest-environment jsdom
import { act, cleanup, renderHook, waitFor } from "@testing-library/react";
import { onlineManager } from "@tanstack/react-query";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { setBusinessCommandScope } from "../../api/businessCommand";
import type { Question } from "../../api/papers";
import { scoringUser, startScoringTestSession } from "./scoringRulesTestSession";
import { useScoringRules } from "./useScoringRules";

const api = vi.hoisted(() => ({
  list: vi.fn(), create: vi.fn(), update: vi.fn(), publish: vi.fn(),
  message: { success: vi.fn(), error: vi.fn() }
}));
vi.mock("../../api/papers", () => ({ listScoringRules: api.list, createScoringRule: api.create, updateScoringRule: api.update, publishScoringRule: api.publish }));
vi.mock("antd", () => ({ App: { useApp: () => ({ message: api.message }) } }));

const question: Question = {
  id: "question-44", tenant_id: "synthetic-school", exam_id: "exam-44", question_no: "1", question_type: "numeric",
  score: 5, stem: "synthetic numeric question", options: [], knowledge_points: [], sort_order: 1, status: "draft"
};
const scope = { selectedExamId: question.exam_id, canManage: true };
let session: ReturnType<typeof startScoringTestSession>;

beforeEach(() => {
  vi.resetAllMocks();
  session = startScoringTestSession();
  api.list.mockResolvedValue({ scoring_rules: [{ id: "published-44", question_id: question.id, status: "published", revision: 1, config: { loaded: true } }] });
});
afterEach(() => { cleanup(); session.clear(); onlineManager.setOnline(true); });

it("新多选规则默认少选与错选均为0，编辑后的固定分真正写入评分规则", async () => {
  api.list.mockResolvedValue({ scoring_rules: [] });
  const multiple = { ...question, question_type: "multiple_choice" };
  const { result } = renderHook(() => useScoringRules({ ...scope, selectedQuestion: multiple, objectiveRuleType: "multiple_choice" }), { wrapper: session.Provider });
  await waitFor(() => expect(result.current.scoringRulesReadable).toBe(true));
  expect(result.current.scoringRuleConfig).toEqual({ partial_score: 0, wrong_answer_score: 0 });
  act(() => { result.current.setRuleConfig("partial_score", 2); result.current.setRuleConfig("wrong_answer_score", 1); });
  const prepared = result.current.prepareScoringRuleSave();
  api.create.mockResolvedValue({ scoring_rule: { id: "fixed-rule", question_id: multiple.id, status: "draft", revision: 1, config: prepared.config } });
  await act(async () => { await result.current.persistScoringRuleSave(multiple.id, prepared, false, { notify: false, reload: false }); });
  expect(api.create).toHaveBeenCalledWith(multiple.id, "multiple_choice", { max_score: 5, partial_score: 2, wrong_answer_score: 1 });
});

it("仅答案容差有历史多选政策时保留旧语义，明确切换后才保存固定得分", async () => {
  api.list.mockResolvedValue({ scoring_rules: [] });
  const legacy = { allow_partial: true, score_per_correct_option: 1, wrong_option_penalty: 2, minimum_score: 0 };
  const multiple = { ...question, question_type: "multiple_choice", answer_key: { id: "answer", question_id: question.id, answer_version: "1", standard_answer: ["A", "B"], equivalent_answers: [], tolerance: legacy } };
  const { result } = renderHook(() => useScoringRules({ ...scope, selectedQuestion: multiple, objectiveRuleType: "multiple_choice" }), { wrapper: session.Provider });
  await waitFor(() => expect(result.current.scoringRulesReadable).toBe(true));
  expect(result.current.scoringRuleConfig).toEqual(legacy);
  expect(result.current.prepareScoringRuleSave().config).toEqual({ ...legacy, max_score: 5 });
  act(() => { result.current.setRuleConfig("partial_score", 2); result.current.setRuleConfig("wrong_answer_score", 0); });
  expect(result.current.prepareScoringRuleSave().config).toEqual({ ...legacy, max_score: 5, partial_score: 2, wrong_answer_score: 0 });
  expect(multiple.answer_key.tolerance).toEqual(legacy);
});

it.each(["partial_score", "wrong_answer_score"])("多选固定分%s不能超出当前题目分值", async (key) => {
  api.list.mockResolvedValue({ scoring_rules: [] });
  const multiple = { ...question, question_type: "multiple_choice" };
  const { result } = renderHook(() => useScoringRules({ ...scope, selectedQuestion: multiple, objectiveRuleType: "multiple_choice" }), { wrapper: session.Provider });
  await waitFor(() => expect(result.current.scoringRulesReadable).toBe(true));
  for (const invalid of [-1, 5.01, Number.NaN, null, "2"]) {
    act(() => result.current.setRuleConfig(key, invalid));
    expect(() => result.current.prepareScoringRuleSave()).toThrow("不在本次题目分值允许的范围内");
  }
  expect(api.create).not.toHaveBeenCalled();
});

it("numeric 只校验误差字段，保留其他评分配置并拒绝超界相对误差", async () => {
  const { result } = renderHook(() => useScoringRules({ ...scope, selectedQuestion: question, objectiveRuleType: "numeric" }), { wrapper: session.Provider });
  await waitFor(() => expect(result.current.scoringRuleConfig.loaded).toBe(true));
  act(() => {
    result.current.setRuleConfig("wrong_option_penalty", 999);
    result.current.setRuleConfig("absolute", 0.5);
    result.current.setRuleConfig("relative", 1);
  });
  const prepared = result.current.prepareScoringRuleSave();
  expect(prepared.config).toMatchObject({ max_score: 5, wrong_option_penalty: 999, absolute: 0.5, relative: 1 });
  expect(prepared.draft).toBeUndefined();
  act(() => result.current.setRuleConfig("relative", 1.1));
  expect(() => result.current.prepareScoringRuleSave()).toThrow("相对误差不在本次题目分值允许的范围内，请核对评分配置");
  expect(api.create).not.toHaveBeenCalled();
});

it("评分写入失败保留原异常并释放保存锁，再次保存能完成草稿写入", async () => {
  const { result } = renderHook(() => useScoringRules({ ...scope, selectedQuestion: question, objectiveRuleType: "numeric" }), { wrapper: session.Provider });
  await waitFor(() => expect(result.current.scoringRuleConfig.loaded).toBe(true));
  const prepared = result.current.prepareScoringRuleSave();
  const cause = new Error("synthetic scoring write failure");
  let rejectWrite!: (cause: unknown) => void;
  api.create.mockReturnValueOnce(new Promise((_resolve, reject) => { rejectWrite = reject; }));
  let pending!: Promise<boolean>;
  act(() => { pending = result.current.persistScoringRuleSave(question.id, prepared, false, { notify: false, reload: false }); });
  expect(result.current.savingScoringRule).toBe(true);
  await act(async () => {
    expect(await result.current.persistScoringRuleSave(question.id, prepared, false, { notify: false, reload: false })).toBe(false);
  });
  expect(api.create).toHaveBeenCalledTimes(1);

  // 首次请求未完成时阻止重入；收到拒绝后，同一真实入口必须解除锁并允许重试。
  const rejected = expect(pending).rejects.toBe(cause);
  await act(async () => { rejectWrite(cause); await rejected; });
  expect(result.current.savingScoringRule).toBe(false);
  api.create.mockResolvedValueOnce({ scoring_rule: { id: "retry-44", question_id: question.id, status: "draft", revision: 1, config: prepared.config } });
  await act(async () => {
    expect(await result.current.persistScoringRuleSave(question.id, prepared, false, { notify: false, reload: false })).toBe(true);
  });
  expect(api.create).toHaveBeenCalledTimes(2);
  expect(result.current.draftScoringRule?.id).toBe("retry-44");
  expect(result.current.savingScoringRule).toBe(false);
  expect(result.current.scoringRuleDirty).toBe(false);
  expect(api.publish).not.toHaveBeenCalled();
});


it("换题读取失败不能保存上一题草稿，成功重读后只更新当前题规则", async () => {
  const other = { ...question, id: "other-question", score: 9 };
  api.list.mockResolvedValueOnce({ scoring_rules: [{ id: "rule-A", question_id: question.id, status: "draft", revision: 2, config: { absolute: .1 } }] });
  const { result, rerender } = renderHook(({ selected }) => useScoringRules({ ...scope, selectedQuestion: selected, objectiveRuleType: "numeric" }), { wrapper: session.Provider, initialProps: { selected: question } });
  await waitFor(() => expect(result.current.scoringRulesReadable).toBe(true));
  const previous = result.current.prepareScoringRuleSave();
  api.list.mockRejectedValueOnce(new Error("B read failed")); rerender({ selected: other });
  await waitFor(() => expect(result.current.scoringRulesError).toContain("评分规则读取失败"));
  expect(result.current.scoringRules).toEqual([]); expect(result.current.scoringRuleConfig).toEqual({});
  expect(() => result.current.prepareScoringRuleSave()).toThrow("成功读取");
  await expect(result.current.persistScoringRuleSave(other.id, previous, false)).rejects.toThrow("所属题目已变化");
  expect(api.update).not.toHaveBeenCalled(); expect(api.create).not.toHaveBeenCalled();
  const target = { id: "rule-B", question_id: other.id, status: "draft", revision: 4, config: { absolute: .25 } };
  api.list.mockResolvedValue({ scoring_rules: [target] }); act(() => result.current.reloadScoringRules());
  await waitFor(() => expect(result.current.scoringRulesReadable).toBe(true));
  api.update.mockResolvedValue({ scoring_rule: { ...target, revision: 5 } });
  await act(async () => { await result.current.persistScoringRuleSave(other.id, result.current.prepareScoringRuleSave(), false, { reload: false }); });
  expect(api.update).toHaveBeenCalledWith("rule-B", { absolute: .25, max_score: 9 }, 4);
});

it("切题后迟到的规则写入回执不能回填到当前题", async () => {
  api.list.mockResolvedValue({ scoring_rules: [] });
  const { result, rerender } = renderHook(({ selected }) => useScoringRules({ ...scope, selectedQuestion: selected, objectiveRuleType: "numeric" }), { wrapper: session.Provider, initialProps: { selected: question } });
  await waitFor(() => expect(result.current.scoringRulesReadable).toBe(true));
  let release!: (value: unknown) => void; api.create.mockReturnValue(new Promise(resolve => { release = resolve; }));
  let saving!: Promise<boolean>; act(() => { saving = result.current.persistScoringRuleSave(question.id, result.current.prepareScoringRuleSave(), false); });
  const other = { ...question, id: "other-question" }; rerender({ selected: other });
  await waitFor(() => expect(result.current.scoringRulesReadable).toBe(true));
  await act(async () => { release({ scoring_rule: { id: "rule-A", question_id: question.id, status: "draft", revision: 1, config: {} } }); await saving; });
  expect(result.current.scoringRules).toEqual([]); expect(api.publish).not.toHaveBeenCalled();
});

it("切换考试取消旧规则读取，旧题列表尚未替换时不取数，迟到结果不能覆盖新场同编号的题", async () => {
  let finish!: (value: unknown) => void;
  api.list.mockReturnValueOnce(new Promise(resolve => { finish = resolve; }));
  const { result, rerender } = renderHook(({ selectedExamId, selectedQuestion }) =>
    useScoringRules({ selectedExamId, selectedQuestion, canManage: true, objectiveRuleType: "numeric" }),
  { wrapper: session.Provider, initialProps: { selectedExamId: question.exam_id, selectedQuestion: question } });
  const signal = api.list.mock.calls[0][1] as AbortSignal;
  expect(signal.aborted).toBe(false);
  rerender({ selectedExamId: "exam-B", selectedQuestion: question });
  expect(signal.aborted).toBe(true);
  expect(result.current.scoringRulesReadable).toBe(false);
  expect(api.list).toHaveBeenCalledTimes(1);
  rerender({ selectedExamId: "exam-B", selectedQuestion: { ...question, exam_id: "exam-B" } });
  await waitFor(() => expect(result.current.scoringRulesReadable).toBe(true));
  await act(async () => finish({ scoring_rules: [{ id: "old", question_id: question.id, status: "draft", config: { absolute: 8 } }] }));
  expect(result.current.scoringRuleConfig).toEqual({ loaded: true });
  expect(result.current.draftScoringRule).toBeUndefined();
  expect(api.message.error).not.toHaveBeenCalled();
});

it("同账号授权范围变化清除本地草稿并重读，撤销管理权限后拒绝旧保存", async () => {
  let user = scoringUser;
  const { result, rerender } = renderHook(({ canManage }) =>
    useScoringRules({ ...scope, selectedQuestion: question, objectiveRuleType: "numeric", canManage }),
  { wrapper: ({ children }) => <session.Provider user={user}>{children}</session.Provider>, initialProps: { canManage: true } });
  await waitFor(() => expect(result.current.scoringRulesReadable).toBe(true));
  act(() => result.current.setRuleConfig("absolute", 2));
  const previous = result.current;
  const prepared = previous.prepareScoringRuleSave();
  user = { ...user, organizationScope: { ...user.organizationScope, schoolIds: ["school-B"] } };
  rerender({ canManage: true });
  expect(result.current.scoringRuleDirty).toBe(false);
  expect(result.current.scoringRuleConfig).toEqual({});
  await waitFor(() => expect(result.current.scoringRulesReadable).toBe(true));
  expect(api.list).toHaveBeenCalledTimes(2);
  await expect(previous.persistScoringRuleSave(question.id, prepared, false)).rejects.toThrow("所属题目已变化");
  rerender({ canManage: false });
  await waitFor(() => expect(result.current.scoringRulesReadable).toBe(true));
  expect(() => result.current.prepareScoringRuleSave()).toThrow();
  expect(api.create).not.toHaveBeenCalled();
});

it("重登同一账号时，旧草稿即使写入成功也不得继续发布或回填", async () => {
  let finish!: (value: unknown) => void;
  api.create.mockReturnValueOnce(new Promise(resolve => { finish = resolve; }));
  const { result } = renderHook(() => useScoringRules({ ...scope, selectedQuestion: question, objectiveRuleType: "numeric" }), { wrapper: session.Provider });
  await waitFor(() => expect(result.current.scoringRulesReadable).toBe(true));
  let saving!: Promise<boolean>;
  act(() => { saving = result.current.saveScoringRule(true); });
  act(() => setBusinessCommandScope("", ""));
  expect(result.current.scoringRules).toEqual([]);
  expect(api.list).toHaveBeenCalledTimes(1);
  act(() => setBusinessCommandScope(scoringUser.tenant, scoringUser.id));
  await waitFor(() => expect(result.current.scoringRulesReadable).toBe(true));
  await act(async () => {
    finish({ scoring_rule: { id: "old", question_id: question.id, status: "draft", revision: 1 } });
    expect(await saving).toBe(false);
  });
  expect(api.list).toHaveBeenCalledTimes(2);
  expect(api.publish).not.toHaveBeenCalled();
  expect(api.message.success).not.toHaveBeenCalled();
  expect(result.current.draftScoringRule).toBeUndefined();
});

it("同题刷新保留未保存输入和编辑时修订，放弃后重新读取最新版本", async () => {
  const draft = { id: "rule", question_id: question.id, status: "draft", revision: 2, config: { absolute: 0.2 } };
  api.list.mockResolvedValueOnce({ scoring_rules: [draft] })
    .mockResolvedValue({ scoring_rules: [{ ...draft, revision: 3, config: { absolute: 0.3 } }] });
  const { result, rerender } = renderHook(({ selectedQuestion, preserveUnsaved }) =>
    useScoringRules({ ...scope, selectedQuestion, objectiveRuleType: "numeric", preserveUnsaved }),
  { wrapper: session.Provider, initialProps: { selectedQuestion: question, preserveUnsaved: false } });
  await waitFor(() => expect(result.current.scoringRulesReadable).toBe(true));
  act(() => result.current.setRuleConfig("absolute", 1));
  const updated = { ...question, stem: "新题干" };
  rerender({ selectedQuestion: updated, preserveUnsaved: true });
  rerender({ selectedQuestion: updated, preserveUnsaved: false });
  expect(api.list).toHaveBeenCalledTimes(1);
  // 模拟其他组件使相同查询失效。已读到的新修订不能成为这份旧草稿的写入依据。
  await act(async () => { await session.client.invalidateQueries(); });
  expect(api.list).toHaveBeenCalledTimes(2);
  expect(result.current.prepareScoringRuleSave()).toMatchObject({ config: { absolute: 1 }, draft: { revision: 2 } });
  act(() => result.current.discardScoringRuleDraft());
  await waitFor(() => expect(result.current.scoringRuleConfig).toEqual({ absolute: 0.3 }));
  expect(result.current.draftScoringRule?.revision).toBe(3);
  expect(result.current.scoringRuleDirty).toBe(false);
  expect(api.list).toHaveBeenCalledTimes(3);
});

it("草稿写入成功后回读失败，重试沿用已保存修订并在回读成功后清除编辑状态", async () => {
  const saved = { id: "created", question_id: question.id, status: "draft", revision: 1, config: { absolute: 1 } };
  const next = { ...saved, revision: 2 };
  api.list.mockResolvedValueOnce({ scoring_rules: [] }).mockRejectedValueOnce(new Error("读取中断")).mockResolvedValueOnce({ scoring_rules: [next] });
  api.create.mockResolvedValue({ scoring_rule: saved });
  api.update.mockResolvedValue({ scoring_rule: next });
  const onChanged = vi.fn();
  const { result } = renderHook(() => useScoringRules({ ...scope, selectedQuestion: question, objectiveRuleType: "numeric", onChanged }), { wrapper: session.Provider });
  await waitFor(() => expect(result.current.scoringRulesReadable).toBe(true));
  act(() => result.current.setRuleConfig("absolute", 1));
  await act(async () => { expect(await result.current.saveScoringRule(false)).toBe(false); });
  expect(result.current.draftScoringRule).toEqual(saved);
  expect(result.current.scoringRuleDirty).toBe(true);
  expect(onChanged).not.toHaveBeenCalled();
  await act(async () => { expect(await result.current.saveScoringRule(false)).toBe(true); });
  expect(api.create).toHaveBeenCalledTimes(1);
  expect(api.update).toHaveBeenCalledExactlyOnceWith(saved.id, { absolute: 1, max_score: 5 }, 1);
  expect(result.current.draftScoringRule).toEqual(next);
  expect(result.current.scoringRuleDirty).toBe(false);
  expect(onChanged).toHaveBeenCalledTimes(1);
});

it("离线提交立即报告失败，恢复网络不能自动重放写入或发布", async () => {
  const { result } = renderHook(() => useScoringRules({ ...scope, selectedQuestion: question, objectiveRuleType: "numeric" }), { wrapper: session.Provider });
  await waitFor(() => expect(result.current.scoringRulesReadable).toBe(true));
  act(() => result.current.setRuleConfig("absolute", 1));
  onlineManager.setOnline(false);
  api.create.mockRejectedValue(new Error("离线"));
  await act(async () => { expect(await result.current.saveScoringRule(true)).toBe(false); });
  expect(api.create).toHaveBeenCalledTimes(1);
  await act(async () => onlineManager.setOnline(true));
  expect(api.create).toHaveBeenCalledTimes(1);
  expect(api.publish).not.toHaveBeenCalled();
  expect(result.current.scoringRuleDirty).toBe(true);
  expect(result.current.scoringRuleConfig.absolute).toBe(1);
});
