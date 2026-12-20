import { useLayoutEffect, useState } from "react";
import { Form } from "antd";
import { useQuery } from "@tanstack/react-query";
import type { ReviewTask } from "@edugrade/sdk";
import type { AIHumanDisagreement, AIHumanDisagreementTaxonomy } from "../../api/scoringAssurance";
import { assuranceKey, assuranceReads, checkSchool, deniedAssurance, readAssurance, useAssuranceMutation } from "./assuranceQuery";
import { asErrorMessage } from "./scoringAssuranceModel";
import type { AssuranceWorkspace } from "./useScoringAssuranceWorkspace";

export function useAssuranceDisagreements(workspace: AssuranceWorkspace, canManage: boolean) {
  const { api, tenantID, message, draft, openDraft, closeDraft, submit } = workspace;
  const list = useQuery({
    ...assuranceReads,
    queryKey: assuranceKey(workspace, "disagreements"),
    queryFn: ({ signal }) => readAssurance(workspace, signal, async () => {
      try {
        const { disagreements } = await api.listAIHumanDisagreements({ limit: 100 }, signal);
        for (const item of disagreements) checkSchool(tenantID, item);
        return { disagreements };
      } catch (reason) {
        if (deniedAssurance(reason)) return { disagreements: [], denied: asErrorMessage(reason) };
        throw reason;
      }
    }),
  });
  const classify = useAssuranceMutation(workspace, "classify-disagreement",
    ([id, body]: Parameters<typeof api.classifyAIHumanDisagreement>) => api.classifyAIHumanDisagreement(id, body));
  const route = useAssuranceMutation(workspace, "route-disagreement",
    ([id, body]: Parameters<typeof api.routeAIHumanDisagreement>) => api.routeAIHumanDisagreement(id, body));
  const selectedDisagreement = draft?.kind === "classification" || draft?.kind === "route" ? draft.item : undefined;
  const [routeTask, setRouteTask] = useState<ReviewTask>();
  const [classificationForm] = Form.useForm<{ taxonomy: AIHumanDisagreementTaxonomy; notes?: string }>();
  const [routeForm] = Form.useForm<{ review_task_id: string }>();

  useLayoutEffect(() => {
    if (list.data?.denied && selectedDisagreement) {
      closeDraft();
      setRouteTask(undefined);
      classificationForm.resetFields();
      routeForm.resetFields();
    }
  }, [list.data?.denied, selectedDisagreement, closeDraft, classificationForm, routeForm]);

  function onClassify(item: AIHumanDisagreement) {
    if (!canManage) return;
    classificationForm.setFieldsValue({ taxonomy: item.taxonomy ?? "ai_scoring_error", notes: item.notes });
    openDraft({ kind: "classification", item });
  }

  function onRoute(item: AIHumanDisagreement) {
    if (!canManage) return;
    setRouteTask(undefined);
    routeForm.resetFields();
    openDraft({ kind: "route", item });
  }

  async function loadDisagreements() {
    if (workspace.isCurrent()) await list.refetch();
  }

  async function submitClassification() {
    if (!canManage || !selectedDisagreement) return;
    await submit("classification", classificationForm, async (values, current, accept) => {
      // 提交使用打开分类时的分歧版本，刷新后的列表不能替代这个修订号。
      await classify([selectedDisagreement.id, { ...values, expected_revision: selectedDisagreement.revision }]);
      accept();
      await loadDisagreements();
      if (current()) message.success("已记录人工分类；它不会自动更改分数或认定责任。");
    });
  }

  async function submitRoute() {
    if (!canManage || !selectedDisagreement) return;
    await submit("route", routeForm, async (values, current, accept) => {
      if (!routeTask || values.review_task_id !== routeTask.id || routeTask.tenant_id !== tenantID
        || routeTask.exam_id !== selectedDisagreement.exam_id || routeTask.question_id !== selectedDisagreement.question_id
        || routeTask.submission_id !== selectedDisagreement.submission_id || routeTask.answer_segment_id !== selectedDisagreement.answer_segment_id) {
        message.error("请从当前学校同题同答卷的授权任务中选择并核对后再关联");
        return;
      }
      await route([selectedDisagreement.id, { ...values, expected_revision: selectedDisagreement.revision }]);
      accept();
      await loadDisagreements();
      if (current()) message.success("分歧已关联人工阅卷任务；不会创建或直接修改最终成绩。");
    });
  }

  const disagreements = list.data?.disagreements ?? [];
  return {
    disagreements, severeCount: disagreements.filter(item => item.severity === "severe" && item.status === "needs_review").length,
    disagreementLoading: list.isFetching,
    disagreementError: list.isError && !list.isFetching ? asErrorMessage(list.error) : list.data?.denied,
    selectedDisagreement, routeTask, setRouteTask, classificationForm, routeForm,
    onClassify, onRoute, loadDisagreements, submitClassification, submitRoute,
  };
}
