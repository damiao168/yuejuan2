import { useEffect, useLayoutEffect, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import type { GradingEvaluationRun, ModelCalibration } from "../../api/scoringAssurance";
import { assuranceKey, assuranceReads, checkSchool, deniedAssurance, readAssurance } from "./assuranceQuery";
import { asErrorMessage } from "./scoringAssuranceModel";
import type { AssuranceWorkspace } from "./useScoringAssuranceWorkspace";

const emptyEvaluations: GradingEvaluationRun[] = [];
const emptyCalibrations: ModelCalibration[] = [];
export type AssuranceRecords = ReturnType<typeof useAssuranceRecords>;

export function useAssuranceRecords(workspace: AssuranceWorkspace) {
  const { api, tenantID, discardReportDraft } = workspace;
  const client = useQueryClient();
  const queryKey = assuranceKey(workspace, "records");
  const records = useQuery({
    ...assuranceReads,
    queryKey,
    queryFn: ({ signal }) => readAssurance(workspace, signal, async () => {
      try {
        // 两个列表作为一个视图更新，选中的评测和校准从同一批响应确定。
        const [evaluations, calibrations] = await Promise.all([api.listGradingEvaluations(signal), api.listModelCalibrations(signal)]);
        for (const item of [...evaluations.evaluation_runs, ...calibrations.calibrations]) checkSchool(tenantID, item);
        return { evaluations: evaluations.evaluation_runs, calibrations: calibrations.calibrations };
      } catch (reason) {
        // 被拒绝或返回其他学校数据时覆盖旧快照，随后断网也不能再显示旧学校的工件。
        if (deniedAssurance(reason)) return { denied: asErrorMessage(reason) };
        throw reason;
      }
    }),
  });
  const evaluationRuns = records.data?.evaluations ?? emptyEvaluations;
  const calibrations = records.data?.calibrations ?? emptyCalibrations;
  const [evaluationID, setSelectedEvaluationID] = useState<string>();
  const [calibrationID, setSelectedCalibrationID] = useState<string>();
  const selectedEvaluation = evaluationRuns.find(item => item.id === evaluationID) ?? evaluationRuns[0];
  const selectedCalibration = calibrations.find(item => item.id === calibrationID) ?? calibrations[0];

  useLayoutEffect(() => {
    if (records.data?.denied) discardReportDraft();
  }, [records.data?.denied, discardReportDraft]);

  useEffect(() => {
    // 同范围刷新优先保留选中项，消失时回退首项。更换授权或学校会重建整个工作区。
    setSelectedEvaluationID(selectedEvaluation?.id);
    setSelectedCalibrationID(selectedCalibration?.id);
  }, [selectedEvaluation?.id, selectedCalibration?.id]);

  return {
    evaluationRuns, calibrations, selectedEvaluation, selectedCalibration,
    setSelectedEvaluationID, setSelectedCalibrationID,
    assuranceLoading: records.isFetching,
    denied: records.data?.denied,
    assuranceError: records.isError && !records.isFetching ? asErrorMessage(records.error) : undefined,
    loadAssurance: async () => {
      if (!workspace.isCurrent()) return;
      // 登记时首屏可能尚未返回。先取消它，避免把尚未包含新报告的首页当作保存后刷新。
      await client.cancelQueries({ queryKey, exact: true });
      if (!workspace.isCurrent()) return;
      await client.invalidateQueries({ queryKey, exact: true });
      // 刷新完成和 React 提交渲染之间，登记操作可能已经准备打开导入抽屉。
      if (workspace.isCurrent() && client.getQueryData<typeof records.data>(queryKey)?.denied) discardReportDraft();
    },
  };
}
