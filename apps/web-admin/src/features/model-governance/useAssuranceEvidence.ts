import { useEffect } from "react";
import { skipToken, useQuery } from "@tanstack/react-query";
import type { ModelCalibration } from "../../api/scoringAssurance";
import { assuranceKey, assuranceReads, AssuranceScopeError, readAssurance } from "./assuranceQuery";
import { asErrorMessage } from "./scoringAssuranceModel";
import type { AssuranceWorkspace } from "./useScoringAssuranceWorkspace";

export function useEvaluationEvidence(workspace: AssuranceWorkspace, evaluationId?: string) {
  const { api, message } = workspace;
  // 同一评测的三类资料全部返回后才能启用冻结操作。
  const evaluation = useQuery({
    ...assuranceReads,
    queryKey: assuranceKey(workspace, "evaluation-evidence", evaluationId),
    queryFn: evaluationId ? ({ signal }) => readAssurance(workspace, signal, async () => {
      const [slices, difficulty, quality] = await Promise.all([
        api.listGradingEvaluationSliceMetrics(evaluationId, signal),
        api.listGradingEvaluationResponseDifficulty(evaluationId, signal),
        api.getGradingEvaluationQualitySummary(evaluationId, signal),
      ]);
      if (slices.slice_metrics.some(item => item.run_id !== evaluationId)
        || difficulty.response_difficulty.some(item => item.run_id !== evaluationId)) {
        throw new AssuranceScopeError("评测证据与当前评测不一致，请重新读取。");
      }
      return { sliceMetrics: slices.slice_metrics, responseDifficulty: difficulty.response_difficulty, qualitySummary: quality.quality_summary };
    }) : skipToken,
  });
  // 刷新失败时旧快照不能继续作为操作依据。
  const evaluationReady = Boolean(evaluationId) && evaluation.isSuccess && !evaluation.isFetching;
  const evaluationError = evaluation.isError && !evaluation.isFetching ? asErrorMessage(evaluation.error) : undefined;
  useEffect(() => { if (evaluationError) message.error(evaluationError); }, [evaluationError, message]);

  return {
    sliceMetrics: evaluationReady ? evaluation.data?.sliceMetrics ?? [] : [],
    responseDifficulty: evaluationReady ? evaluation.data?.responseDifficulty ?? [] : [],
    qualitySummary: evaluationReady ? evaluation.data?.qualitySummary : undefined,
    evaluationReady, evaluationError,
    retryEvaluationEvidence: evaluation.refetch,
  };
}

export function useCalibrationEvidence(workspace: AssuranceWorkspace, selected?: ModelCalibration) {
  const { api, message } = workspace;
  const calibration = useQuery({
    ...assuranceReads,
    queryKey: assuranceKey(workspace, "calibration-evidence", selected?.id, selected?.evaluation_run_id),
    queryFn: selected ? ({ signal }) => readAssurance(workspace, signal, async () => {
      const { evidence } = await api.listModelCalibrationEvidence(selected.id, signal);
      if (evidence.some(item => item.calibration_id !== selected.id || item.evaluation_run_id !== selected.evaluation_run_id)) {
        throw new AssuranceScopeError("校准证据与当前工件或评测不一致，请重新读取。");
      }
      return evidence;
    }) : skipToken,
  });
  const calibrationReady = Boolean(selected) && calibration.isSuccess && !calibration.isFetching;
  const calibrationError = calibration.isError && !calibration.isFetching ? asErrorMessage(calibration.error) : undefined;
  useEffect(() => { if (calibrationError) message.error(calibrationError); }, [calibrationError, message]);

  return {
    calibrationEvidence: calibrationReady ? calibration.data ?? [] : [],
    calibrationReady, calibrationError,
    retryCalibrationEvidence: calibration.refetch,
  };
}
