import { useLayoutEffect, useRef } from "react";
import { Form } from "antd";
import type { AddModelCalibrationEvidenceRequest } from "../../api/scoringAssurance";
import { checkSchool, useAssuranceMutation } from "./assuranceQuery";
import type { CalibrationForm } from "./scoringAssuranceModel";
import { assuranceCalibrationTransitionMessage } from "./scoringAssurancePresentation";
import { useCalibrationEvidence } from "./useAssuranceEvidence";
import type { AssuranceRecords } from "./useAssuranceRecords";
import type { AssuranceWorkspace } from "./useScoringAssuranceWorkspace";

type Transition = { id: string; kind: "complete" | "approve" } | { id: string; kind: "invalidate"; reason: string };

export function useAssuranceCalibration(workspace: AssuranceWorkspace, records: AssuranceRecords) {
  const { draft, submit, run, message, api, tenantID } = workspace;
  const { selectedCalibration, setSelectedCalibrationID, loadAssurance } = records;
  const evidence = useCalibrationEvidence(workspace, selectedCalibration);
  const [calibrationForm] = Form.useForm<CalibrationForm>();
  const [evidenceForm] = Form.useForm<AddModelCalibrationEvidenceRequest>();
  const create = useAssuranceMutation(workspace, "create-calibration", async (values: CalibrationForm) => {
    const { calibration } = await api.createModelCalibration(values);
    checkSchool(tenantID, calibration);
    if (calibration.evaluation_run_id !== values.evaluation_run_id) throw new Error("返回的校准与所选评测不一致，请刷新核对。");
    return calibration;
  });
  const writeEvidence = useAssuranceMutation(workspace, "add-evidence", ({ id, values }: { id: string; values: AddModelCalibrationEvidenceRequest }) =>
    api.addModelCalibrationEvidence(id, values));
  const transition = useAssuranceMutation(workspace, "transition-calibration", (input: Transition) => {
    if (input.kind === "invalidate") return api.invalidateModelCalibration(input.id, input.reason);
    return input.kind === "complete" ? api.completeModelCalibration(input.id) : api.approveModelCalibration(input.id);
  });

  useLayoutEffect(() => {
    if (draft?.kind !== "calibration") return;
    const { source } = draft;
    calibrationForm.setFieldsValue({
      evaluation_run_id: source.id, method: "auto",
      axis: { model_reference: source.model_reference, prompt_version: source.prompt_version, rubric_version: source.rubric_version,
        subject: "mathematics", archetype: "short_constructed", slice_key: "all" },
    });
  }, [draft, calibrationForm]);

  // 每次选中都创建独立的表单归属。校验中途切到其他工件再切回，旧输入也不能提交。
  const target = useRef<{ id?: string; source?: string; status?: string }>({});
  useLayoutEffect(() => {
    if (target.current.id) evidenceForm.resetFields();
    target.current = { id: selectedCalibration?.id, source: selectedCalibration?.evaluation_run_id, status: selectedCalibration?.status };
  }, [selectedCalibration?.id, selectedCalibration?.evaluation_run_id, selectedCalibration?.status, evidenceForm]);
  // 读取被拒绝时，工作区的其他区域仍可使用，只有这份内联表单必须取消待提交的校验。
  useLayoutEffect(() => () => { target.current = {}; }, []);

  async function createCalibration() {
    await submit("calibration", calibrationForm, async (values, current, accept) => {
      const calibration = await create(values);
      if (current()) {
        accept();
        calibrationForm.resetFields();
      }
      await loadAssurance();
      if (!current()) return;
      setSelectedCalibrationID(calibration.id);
      message.success("校准草稿已创建；需要补齐对齐观察的置信度后才可完成和批准。");
    });
  }

  async function addCalibrationEvidence() {
    if (selectedCalibration?.status !== "draft" || !evidence.calibrationReady) return;
    const owner = target.current;
    await run(async current => {
      const values = await evidenceForm.validateFields().catch(() => undefined);
      if (!values || !current() || owner !== target.current) return;
      await writeEvidence({ id: selectedCalibration.id, values });
      if (!current() || owner !== target.current) return;
      evidenceForm.resetFields();
      // 写入已成功。重读失败时只重试证据查询，不能再用旧表单补发一次写入。
      const result = await evidence.retryCalibrationEvidence();
      if (!result.isSuccess || !current() || owner !== target.current) return;
      await loadAssurance();
      if (current() && owner === target.current) message.success("置信度观察已加入校准草稿。");
    });
  }

  async function transitionCalibration(kind: Transition["kind"]) {
    if (!selectedCalibration || !evidence.calibrationReady) return;
    const { id } = selectedCalibration;
    const reason = kind === "invalidate" ? window.prompt("请说明失效原因：")?.trim() : "";
    if (kind === "invalidate" && !reason) return;
    await run(async current => {
      await transition(kind === "invalidate" ? { id, kind, reason: reason ?? "" } : { id, kind });
      await loadAssurance();
      if (current() && target.current.id === id) message.success(assuranceCalibrationTransitionMessage(kind));
    });
  }

  return { ...evidence, calibrationForm, evidenceForm, createCalibration, addCalibrationEvidence, transitionCalibration };
}
