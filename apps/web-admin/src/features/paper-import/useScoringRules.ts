import { useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import { skipToken, useQuery } from "@tanstack/react-query";
import { App } from "antd";
import { isBusinessCommandSessionCurrent } from "../../api/businessCommand";
import { getUserErrorMessage } from "../../api/client";
import {
  createScoringRule,
  listScoringRules,
  publishScoringRule,
  updateScoringRule,
  type Question
} from "../../api/papers";
import { useAuth } from "../../auth/AuthContext";
import { sessionAuthorizationKey } from "../../auth/session";
import { useBusinessCommandSession } from "../../query/useBusinessCommandSession";
import { usesLegacyMultipleChoiceScoring, withMultipleChoiceScoreDefaults } from "./multipleChoiceScoring";

type ScoringRules = Awaited<ReturnType<typeof listScoringRules>>["scoring_rules"];

function isScoringRuleConfigKeyApplicable(type: string, key: string, config: Record<string, unknown>) {
  if (type === "multiple_choice") return (usesLegacyMultipleChoiceScoring(config)
    ? ["score_per_correct_option", "wrong_option_penalty", "minimum_score"]
    : ["partial_score", "wrong_answer_score"]).includes(key);
  if (type === "numeric") return ["absolute", "relative"].includes(key);
  return false;
}

function editableScoringRuleConfig(question: Question, type: string, config?: Record<string, unknown>) {
  if (type === "numeric") {
    const tolerance = question.answer_key?.tolerance;
    return config ?? (tolerance && typeof tolerance === "object" && !Array.isArray(tolerance) ? { ...tolerance as Record<string, unknown> } : {});
  }
  if (type !== "multiple_choice") return config ?? {};
  const tolerance = question.answer_key?.tolerance;
  // 已有评分规则优先；只有尚无规则的多选题才沿用答案容差中的历史政策。
  const inherited = config ?? (tolerance && typeof tolerance === "object" && !Array.isArray(tolerance) ? tolerance as Record<string, unknown> : {});
  return withMultipleChoiceScoreDefaults(inherited);
}

export function useScoringRules({
  selectedExamId,
  canManage,
  selectedQuestion,
  objectiveRuleType,
  preserveUnsaved = false,
  onChanged
}: {
  selectedExamId: string;
  canManage: boolean;
  selectedQuestion: Question | null;
  objectiveRuleType: string;
  preserveUnsaved?: boolean;
  onChanged?: () => void;
}) {
  const { message } = App.useApp();
  const { user } = useAuth();
  const authorization = sessionAuthorizationKey(user);
  const session = useBusinessCommandSession();
  const [attempt, setAttempt] = useState(0);
  // 切换考试时，题目列表可能仍属于上一场。等两者一致再读，空题目只用于新建。
  const inScope = session.scope === `${user.tenant}:${user.id}` && Boolean(selectedExamId)
    && (!selectedQuestion || selectedQuestion.exam_id === selectedExamId);
  const questionId = selectedQuestion?.id;
  const scope = useMemo(() => ({ authorization, session, selectedExamId, questionId, objectiveRuleType, canManage, inScope, attempt }),
    [authorization, session, selectedExamId, questionId, objectiveRuleType, canManage, inScope, attempt]);
  const needsRead = Boolean(questionId && objectiveRuleType);
  const read = useQuery({
    queryKey: ["paper-scoring-rules", scope],
    queryFn: inScope && questionId && objectiveRuleType ? async ({ signal }) => {
      const { scoring_rules } = await listScoringRules(questionId, signal);
      if (scoring_rules.some(rule => rule.question_id !== questionId)) throw new Error("评分规则与当前题目不一致，请重新读取");
      return scoring_rules;
    } : skipToken,
    staleTime: 0, gcTime: 0, retry: false, networkMode: "always",
    refetchOnWindowFocus: false, refetchOnReconnect: false
  });

  // 查询保存服务器快照。编辑时连同原修订号一起固定，不能把后台读到的新版本套在旧输入上。
  const [edit, setEdit] = useState<{ scope: typeof scope; rules: ScoringRules; config: Record<string, unknown>; dirty: boolean }>();
  const local = edit?.scope === scope ? edit : undefined;
  const scoringRuleDirty = Boolean(local?.dirty);
  const scoringRulesLoading = inScope && needsRead && !local && read.isFetching;
  const scoringRulesError = inScope && needsRead && !local && read.isError && !read.isFetching
    ? getUserErrorMessage(read.error, "评分规则读取失败，请重新读取后保存") : null;
  const scoringRulesReadable = inScope && (!needsRead || Boolean(local) || (read.isSuccess && !read.isFetching));
  const scoringRules = local?.rules ?? (scoringRulesReadable ? read.data : undefined) ?? [];
  const editable = scoringRules.find(rule => rule.status === "draft") ?? scoringRules.find(rule => rule.status === "published");
  const scoringRuleConfig = local?.config ?? (selectedQuestion && objectiveRuleType && scoringRulesReadable
    ? editableScoringRuleConfig(selectedQuestion, objectiveRuleType, editable?.config) : {});

  const [savingScope, setSavingScope] = useState<typeof scope>();
  const savingScoringRule = savingScope === scope;
  const saveInFlight = useRef<typeof scope | undefined>(undefined);
  const activeScope = useRef<typeof scope | undefined>(undefined);
  // 对象身份区分先离开再返回同一题的两轮操作。卸载或切换会话后，旧保存不能继续发布。
  useLayoutEffect(() => {
    activeScope.current = scope;
    return () => { activeScope.current = undefined; };
  }, [scope]);
  const isCurrent = () => activeScope.current === scope && isBusinessCommandSessionCurrent(session);
  const previous = useRef({ scope, selectedQuestion, preserveUnsaved });
  useLayoutEffect(() => {
    const last = previous.current;
    previous.current = { scope, selectedQuestion, preserveUnsaved };
    if (last.scope !== scope) {
      setEdit(undefined);
      return;
    }
    // 整题保存期间可能多次替换题目对象。等统一刷新完成再读规则，仍有本区草稿时继续保留。
    if (!preserveUnsaved && !scoringRuleDirty && !savingScoringRule && (last.selectedQuestion !== selectedQuestion || last.preserveUnsaved)) {
      setAttempt(value => value + 1);
    }
  }, [scope, selectedQuestion, preserveUnsaved, scoringRuleDirty, savingScoringRule]);

  useEffect(() => {
    if (scoringRulesError) message.error(scoringRulesError);
  }, [message, scoringRulesError]);

  const setRuleConfig = (key: string, value: unknown) => {
    if (!canManage || !isCurrent() || !scoringRulesReadable || saveInFlight.current === scope) return;
    setEdit(current => ({
      scope, rules: scoringRules, dirty: true,
      config: { ...(current?.scope === scope ? current.config : scoringRuleConfig), [key]: value }
    }));
  };

  const prepareScoringRuleSave = (score = selectedQuestion?.score, type = objectiveRuleType) => {
    if (!canManage || !isCurrent() || !scoringRulesReadable) throw new Error("请先成功读取当前题目的评分规则，再保存修改");
    if (!type || !score || !Number.isFinite(score) || score <= 0) throw new Error("请先核对本题题型和分值");
    const config = type === "multiple_choice" ? withMultipleChoiceScoreDefaults(scoringRuleConfig) : scoringRuleConfig;
    for (const [key, label, maximum] of [
      ["partial_score", "少选且无错选得分", score], ["wrong_answer_score", "有错选得分", score],
      ["score_per_correct_option", "正确选项分值", score], ["wrong_option_penalty", "错误选项扣分", score], ["minimum_score", "最低得分", score],
      ["absolute", "绝对误差", Number.POSITIVE_INFINITY], ["relative", "相对误差", 1]
    ] as const) {
      if (!isScoringRuleConfigKeyApplicable(type, key, config)) continue;
      if (config[key] === undefined) continue;
      const value = Number(config[key]);
      const invalidFixedScore = (key === "partial_score" || key === "wrong_answer_score") && typeof config[key] !== "number";
      if (invalidFixedScore || !Number.isFinite(value) || value < 0 || value > maximum) throw new Error(`${label}不在本次题目分值允许的范围内，请核对评分配置`);
    }
    return { type, questionId: selectedQuestion?.id ?? null, scopeKey: scope, config: structuredClone({ ...config, max_score: score }), draft: type === objectiveRuleType ? scoringRules.find((rule) => rule.status === "draft") : undefined };
  };

  const persistScoringRuleSave = async (questionId: string, prepared: ReturnType<typeof prepareScoringRuleSave>, publish: boolean, options: { notify?: boolean; reload?: boolean } = {}) => {
    // 写入由当前操作直接发起，不离线排队或重试。ref 在首个 await 前阻止重复提交。
    if (saveInFlight.current === scope) return false;
    if (!canManage || !isCurrent() || !scoringRulesReadable || scope !== prepared.scopeKey || (prepared.questionId && prepared.questionId !== questionId) || (prepared.draft && prepared.draft.question_id !== questionId)) throw new Error("评分规则所属题目已变化，请重新读取当前题目后保存");
    saveInFlight.current = scope; setSavingScope(scope);
    try {
      const draftScoringRule = prepared.draft;
      const saved = draftScoringRule
        ? (await updateScoringRule(draftScoringRule.id, prepared.config, draftScoringRule.revision)).scoring_rule
        : (await createScoringRule(questionId, prepared.type, prepared.config)).scoring_rule;
      if (!isCurrent()) return false;
      if (saved.question_id !== questionId) throw new Error("评分规则保存回执与当前题目不一致");
      // 先保留已保存草稿的版本与修订号；后续发布/读取失败重试时不得再创建另一份草稿。
      const rules = [saved, ...scoringRules.filter(rule => rule.id !== saved.id)];
      setEdit({ scope, rules, config: scoringRuleConfig, dirty: scoringRuleDirty });
      if (publish) {
        await publishScoringRule(saved.id);
        if (!isCurrent()) return false;
        if (options.notify !== false) message.success("评分规则已发布并锁定版本");
      } else if (options.notify !== false) {
        message.success("评分规则草稿已保存");
      }
      if (options.reload === false && !publish) {
        // 整题保存已取得写入回执，无需把随后读取失败误报为未保存；最终统一刷新负责读取。
        setEdit({ scope, rules, config: prepared.config, dirty: false });
        return true;
      }
      await read.refetch({ throwOnError: true });
      if (!isCurrent()) return false;
      setEdit(undefined);
      if (options.notify !== false) onChanged?.();
      return true;
    } catch (error) {
      if (!isCurrent()) return false;
      throw error;
    } finally {
      // 旧请求结束时不能解除新题目的保存锁。
      if (saveInFlight.current === scope) { saveInFlight.current = undefined; setSavingScope(undefined); }
    }
  };
  const saveScoringRule = async (publish: boolean) => {
    try {
      if (!selectedQuestion || !objectiveRuleType) return false;
      return await persistScoringRuleSave(selectedQuestion.id, prepareScoringRuleSave(), publish);
    } catch (error) { if (isCurrent()) message.error(getUserErrorMessage(error, "评分规则暂不可保存")); return false; }
  };

  return {
    scoringRules,
    scoringRuleConfig,
    scoringRuleDirty,
    scoringRulesLoading,
    scoringRulesError,
    scoringRulesReadable,
    reloadScoringRules: () => {
      if (isCurrent() && !scoringRuleDirty && !preserveUnsaved && !savingScoringRule) setAttempt(value => value + 1);
    },
    discardScoringRuleDraft: () => {
      if (isCurrent() && scoringRuleDirty && !savingScoringRule) setAttempt(value => value + 1);
    },
    savingScoringRule,
    draftScoringRule: scoringRules.find((rule) => rule.status === "draft"),
    publishedScoringRule: scoringRules.find((rule) => rule.status === "published"),
    setRuleConfig,
    saveScoringRule,
    prepareScoringRuleSave,
    persistScoringRuleSave
  };
}
