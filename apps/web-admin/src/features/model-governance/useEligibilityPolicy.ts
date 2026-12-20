import { useState } from "react";
import { skipToken, useQuery, useQueryClient } from "@tanstack/react-query";
import { Form } from "antd";
import type { AIEligibilityPolicy } from "../../api/scoringAssurance";
import { assuranceKey, assuranceReads, checkSchool, readAssurance, useAssuranceMutation } from "./assuranceQuery";
import { isCompleteEligibilitySelection, type EligibilitySelection } from "./eligibilityScope";
import { asErrorMessage, defaultPolicy, isNotFound, type PolicyForm } from "./scoringAssuranceModel";
import type { AssuranceWorkspace } from "./useScoringAssuranceWorkspace";

function checkPolicyAxis(policy: AIEligibilityPolicy, axis: EligibilitySelection) {
  if (policy.subject_code !== axis.subject_code || policy.education_stage !== axis.education_stage
    || policy.archetype_code !== axis.archetype_code || policy.risk_tier !== axis.risk_tier) {
    throw new Error("返回的策略范围与当前选择不一致，请重新读取当前范围。");
  }
  return policy;
}

export function useEligibilityPolicy(workspace: AssuranceWorkspace, canManage: boolean, initialAxis?: EligibilitySelection) {
  const { api, message, tenantID, actioning, draft, openDraft, submit } = workspace;
  const client = useQueryClient();
  const [axis, setAxis] = useState<EligibilitySelection>(initialAxis ?? {});
  const queryKey = assuranceKey(workspace, "eligibility-policy", axis);
  const policyDrawerOpen = draft?.kind === "policy";
  const [policyForm] = Form.useForm<PolicyForm>();
  const read = useQuery({
    ...assuranceReads,
    queryKey,
    queryFn: isCompleteEligibilitySelection(axis) ? ({ signal }) => readAssurance(workspace, signal, async () => {
      try {
        const { policy } = await api.getAIEligibilityPolicy(axis, signal);
        checkSchool(tenantID, policy);
        return checkPolicyAxis(policy, axis);
      } catch (error) {
        // 未配置允许以版本 0 创建，读取失败必须保持不可写。
        if (isNotFound(error)) return null;
        throw error;
      }
    }) : skipToken,
  });
  const update = useAssuranceMutation(workspace, "update-policy", async (values: PolicyForm) => {
    const { policy } = await api.putAIEligibilityPolicy(values);
    checkSchool(tenantID, policy);
    return checkPolicyAxis(policy, values);
  });

  const policyReadState = read.isFetching ? "idle" : read.isError ? "error"
    : read.isSuccess ? (read.data === null ? "missing" : "loaded") : "idle";
  const policy = policyReadState === "loaded" ? read.data ?? undefined : undefined;
  const policyError = policyReadState === "missing" ? "该学科、学段、题型与风险级别尚未配置准入策略；评分链路会保守转人工。"
    : policyReadState === "error" ? asErrorMessage(read.error) : undefined;

  function changeAxis(next: EligibilitySelection) {
    if (!policyDrawerOpen && !actioning) setAxis(next);
  }

  function openPolicyEditor() {
    if (!canManage || !isCompleteEligibilitySelection(axis) || (policyReadState !== "loaded" && policyReadState !== "missing")) return;
    const version = policy?.version ?? 0;
    policyForm.setFieldsValue(policy ? {
      ...axis,
      min_ocr_quality: policy.min_ocr_quality,
      min_parser_quality: policy.min_parser_quality,
      min_eval_n: policy.min_eval_n,
      max_severe_error_rate: policy.max_severe_error_rate,
      allowed_modes: policy.allowed_modes,
      status: policy.status,
      expected_version: version,
    } : defaultPolicy(axis));
    openDraft({ kind: "policy", version });
  }

  async function savePolicy() {
    if (!canManage || draft?.kind !== "policy" || !isCompleteEligibilitySelection(axis)) return;
    await submit("policy", policyForm, async (form, current, accept) => {
      // 只用打开草稿时核对过的修订号，后台刷新不能替换它。
      const saved = await update({ ...form, ...axis, expected_version: draft.version });
      if (!current()) return;
      await client.cancelQueries({ queryKey, exact: true });
      if (!current()) return;
      client.setQueryData(queryKey, saved);
      accept();
      message.success("题型准入策略已保存为新版本；未满足条件的答卷仍会转人工。");
    });
  }

  return {
    axis, changeAxis, policy, policyReadState, policyError, policyLoading: read.isFetching,
    policyDrawerOpen, policySaving: actioning, policyForm,
    loadPolicy: async () => { if (isCompleteEligibilitySelection(axis)) await read.refetch(); },
    openPolicyEditor, savePolicy,
  };
}
