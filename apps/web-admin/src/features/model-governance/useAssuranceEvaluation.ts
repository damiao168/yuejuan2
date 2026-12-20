import { Form } from "antd";
import { useEffect, useLayoutEffect, useRef, useState } from "react";
import { useQueryClient } from "@tanstack/react-query";
import type { AddGradingEvaluationObservationRequest } from "../../api/scoringAssurance";
import { assuranceKey, checkSchool, useAssuranceMutation } from "./assuranceQuery";
import { scoringMaterialMatchesReport, type ScoringMaterial } from "./materialIntake";
import { validateObservationRow } from "./observationMaterial";
import { asErrorMessage, type EvaluationForm, type ObservationForm, type ScoringAssuranceProps } from "./scoringAssuranceModel";
import { useEvaluationEvidence } from "./useAssuranceEvidence";
import type { AssuranceRecords } from "./useAssuranceRecords";
import type { AssuranceWorkspace } from "./useScoringAssuranceWorkspace";

type Delivery = Pick<ScoringAssuranceProps, "materialDelivery" | "onMaterialReceived">;
type Transition = { id: string; kind: "complete" } | { id: string; kind: "invalidate"; reason: string };

export function useAssuranceEvaluation(workspace: AssuranceWorkspace, records: AssuranceRecords, { materialDelivery, onMaterialReceived }: Delivery) {
  const { api, tenantID, message, draft, openDraft, closeDraft, submit, run, isCurrent } = workspace;
  const { selectedEvaluation, setSelectedEvaluationID, loadAssurance } = records;
  const client = useQueryClient();
  const evidence = useEvaluationEvidence(workspace, selectedEvaluation?.id);
  const [evaluationForm] = Form.useForm<EvaluationForm>();
  const [observationForm] = Form.useForm<ObservationForm>();
  const [importText, setImportText] = useState("");
  const [importRows, setImportRows] = useState<AddGradingEvaluationObservationRequest[]>([]);
  const [importCompleted, setImportCompleted] = useState(0);
  const [importRunID, setImportRunID] = useState("");
  const [importError, setImportError] = useState("");
  const [sourceMaterial, setSourceMaterial] = useState<ScoringMaterial>();
  // 同一份入口材料只回填一次。重复执行 effect 时不能覆盖用户继续编辑的报告。
  const receivedMaterial = useRef<number | undefined>(undefined);

  const create = useAssuranceMutation(workspace, "create-evaluation", async (values: EvaluationForm) => {
    const { evaluation_run: report } = await api.createGradingEvaluation(values);
    checkSchool(tenantID, report);
    return report;
  });
  const writeObservation = useAssuranceMutation(workspace, "add-observation", ({ id, values }: { id: string; values: ObservationForm }) =>
    api.addGradingEvaluationObservation(id, values));
  const transition = useAssuranceMutation(workspace, "transition-evaluation", (input: Transition) => input.kind === "complete"
    ? api.completeGradingEvaluation(input.id) : api.invalidateGradingEvaluation(input.id, input.reason));

  useEffect(() => {
    if (!materialDelivery || materialDelivery.sequence === receivedMaterial.current || materialDelivery.tenantID !== tenantID) return;
    receivedMaterial.current = materialDelivery.sequence;
    setSourceMaterial(materialDelivery.material);
    evaluationForm.resetFields();
    evaluationForm.setFieldsValue(materialDelivery.material.evaluation);
    openDraft({ kind: "evaluation" });
    onMaterialReceived?.();
  }, [materialDelivery, tenantID, evaluationForm, onMaterialReceived, openDraft]);

  const previousRun = useRef(selectedEvaluation?.id);
  useLayoutEffect(() => {
    // 刷新可能让选择回退，或让原报告变成只读。作废旧表单也会阻止尚未完成校验的写入。
    const invalidDraft = draft?.kind === "observation" && (draft.runID !== selectedEvaluation?.id || selectedEvaluation.status !== "draft");
    if (invalidDraft) closeDraft();
    if (!invalidDraft && previousRun.current === selectedEvaluation?.id) return;
    if (previousRun.current) observationForm.resetFields();
    previousRun.current = selectedEvaluation?.id;
  }, [selectedEvaluation?.id, selectedEvaluation?.status, observationForm, draft, closeDraft]);

  function openImport() {
    if (selectedEvaluation?.status !== "draft") return;
    if (importText && importRunID !== selectedEvaluation.id) {
      message.error("另一评测的导入材料尚未清除，请先回到原评测完成或清除材料。");
      return;
    }
    if (!importText) {
      setImportRunID(selectedEvaluation.id);
      setImportRows([]);
      setImportCompleted(0);
      setImportError("");
    }
    openDraft({ kind: "import" });
  }

  const previewObservations = () => {
    try {
      const rows: unknown = JSON.parse(importText);
      if (!Array.isArray(rows) || rows.length < 1 || rows.length > 500) throw new Error("请输入1—500条JSON观察记录");
      const keys = new Set<string>();
      for (const row of rows) {
        const item = validateObservationRow(row, keys);
        // 整行通过才登记键；集合只属于本次预览，失败后的重预览不继承中途记录。
        keys.add(item.response_key);
      }
      setImportRows(rows as AddGradingEvaluationObservationRequest[]); setImportCompleted(0); setImportError("");
    } catch (reason) { setImportError(asErrorMessage(reason)); }
  };

  async function refreshReport(id: string) {
    if (!isCurrent()) return;
    // 冻结后才生成部分指标，即使选择没有变化也要重新读取本报告的证据。
    await Promise.all([
      loadAssurance(),
      client.invalidateQueries({ queryKey: assuranceKey(workspace, "evaluation-evidence", id), exact: true }),
    ]);
  }

  async function importObservations() {
    if (draft?.kind !== "import" || !importRunID || !importRows.length || importCompleted >= importRows.length) return;
    await run(async current => {
      setImportError("");
      let completed = importCompleted;
      try {
        // 服务端没有批量事务。只推进已确认的行，锁屏或切校后不得借下一次登录继续发剩余行。
        for (; completed < importRows.length; completed++) {
          if (!current()) return;
          await writeObservation({ id: importRunID, values: importRows[completed] });
          if (!current()) return;
          setImportCompleted(completed + 1);
        }
      } catch (reason) {
        if (current()) setImportError(`已保存 ${completed}/${importRows.length} 条。${asErrorMessage(reason)}；剩余内容已保留。若网络未确认回执，请先核对该答卷键，服务端会拒绝重复观察。`);
      }
      if (completed > importCompleted) await refreshReport(importRunID);
      if (current() && completed === importRows.length) message.success(`已导入 ${completed} 条脱敏观察，仍须核对后冻结评测`);
    }, draft);
  }

  async function createEvaluation() {
    await submit("evaluation", evaluationForm, async (values, current, accept) => {
      if (sourceMaterial && !scoringMaterialMatchesReport(sourceMaterial, values)) {
        message.error("材料的来源或版本已改变，请清除原材料后重新登记。");
        return;
      }
      const report = await create(values);
      if (current()) {
        accept();
        evaluationForm.resetFields();
      }
      await loadAssurance();
      if (!current()) return;
      setSelectedEvaluationID(report.id);
      if (sourceMaterial) {
        // 材料只绑定服务器刚登记的报告，不能使用列表刷新时回退选中的第一个报告。
        setImportRunID(report.id);
        setImportText(JSON.stringify(sourceMaterial.observations, null, 2));
        setImportRows(sourceMaterial.observations);
        setImportCompleted(0);
        setImportError("");
        openDraft({ kind: "import" });
        setSourceMaterial(undefined);
      }
      message.success("评分验证报告已登记；请录入或导入对齐观察，核对后再冻结。");
    });
  }

  async function addObservation() {
    if (draft?.kind !== "observation" || draft.runID !== selectedEvaluation?.id || selectedEvaluation.status !== "draft") return;
    await submit("observation", observationForm, async (values, current, accept) => {
      await writeObservation({ id: draft.runID, values });
      if (current()) {
        accept();
        observationForm.resetFields();
      }
      await refreshReport(draft.runID);
      if (current()) message.success("已记录脱敏的对齐观察，不会上传答题文本或原图。");
    });
  }

  async function transitionEvaluation(kind: Transition["kind"]) {
    if (!selectedEvaluation || !evidence.evaluationReady) return;
    const { id } = selectedEvaluation;
    const reason = kind === "invalidate" ? window.prompt("请说明失效原因（不会修改历史观察）：")?.trim() : "";
    if (kind === "invalidate" && !reason) return;
    await run(async current => {
      await transition(kind === "complete" ? { id, kind } : { id, kind, reason: reason ?? "" });
      await refreshReport(id);
      if (current() && previousRun.current === id) message.success(kind === "complete" ? "离线评测已冻结，可用于对应轴的准入证据。" : "离线评测已失效，之后不会再作为准入证据。");
    });
  }

  return {
    ...evidence, evaluationForm, observationForm, sourceMaterial, setSourceMaterial,
    importText, setImportText, importRows, setImportRows, importCompleted, setImportCompleted,
    importRunID, importError, setImportError, openImport, previewObservations, importObservations,
    createEvaluation, addObservation, transitionEvaluation,
  };
}
