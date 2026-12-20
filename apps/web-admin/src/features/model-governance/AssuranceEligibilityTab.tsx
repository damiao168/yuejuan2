import { Alert, Button, Drawer, Form, InputNumber, Select, Space } from "antd";
import { eligibilityArchetypes as archetypeOptions, eligibilityRisks, eligibilityScopeLabel, eligibilityStages, isCompleteEligibilitySelection, eligibilitySubjects as subjectOptions } from "./eligibilityScope";
import { scoringModeOptions } from "./assuranceOptions";
import { DecisionLookup } from "./DecisionLookup";
import type { ScoringAssuranceProps } from "./scoringAssuranceModel";
import { EligibilityPolicyPanel } from "./ScoringAssuranceViews";
import { useEligibilityPolicy } from "./useEligibilityPolicy";
import type { AssuranceWorkspace } from "./useScoringAssuranceWorkspace";

export function AssuranceEligibilityTab({ workspace, canManageEligibility, initialAxis }: Pick<ScoringAssuranceProps, "canManageEligibility" | "initialAxis"> & { workspace: AssuranceWorkspace }) {
  const { tenantID, closeDraft } = workspace;
  const { axis, changeAxis, policy, policyReadState, policyError, policyLoading, policyDrawerOpen, policySaving,
    policyForm, loadPolicy, openPolicyEditor, savePolicy } = useEligibilityPolicy(workspace, canManageEligibility, initialAxis);

  return (
    <>
      <EligibilityPolicyPanel axis={axis} onAxisChange={changeAxis} policy={policy} policyLoading={policyLoading}
        selectionLocked={policyDrawerOpen || policySaving} selectionComplete={isCompleteEligibilitySelection(axis)} canEditPolicy={["loaded", "missing"].includes(policyReadState)}
        policyError={policyError} canManageEligibility={canManageEligibility} subjectOptions={subjectOptions} archetypeOptions={archetypeOptions}
        loadPolicy={loadPolicy} openPolicyEditor={openPolicyEditor}><DecisionLookup canRead tenantID={tenantID} /></EligibilityPolicyPanel>
      <Drawer title="维护题型准入策略" width={560} open={policyDrawerOpen} closable={!policySaving} maskClosable={!policySaving} keyboard={!policySaving} onClose={() => { if (!policySaving) closeDraft(); }} extra={<Button type="primary" loading={policySaving} onClick={() => void savePolicy()}>保存新版本</Button>}>
        <p>当前维护范围：{eligibilityScopeLabel(axis)}。需要维护其他范围时，请先关闭并在页面重新选择和查询。</p>
        <Alert type="warning" showIcon message="此处只配置是否允许调用 AI，不授予模型最终分数权。R3 长作答禁止配置为 AI 快速确认或规则自动。" />
        <Form form={policyForm} layout="vertical" style={{ marginTop: 16 }}>
          <Space.Compact block><Form.Item name="subject_code" label="学科" rules={[{ required: true }]} style={{ width: "25%" }}><Select disabled options={subjectOptions} /></Form.Item><Form.Item name="education_stage" label="学段" rules={[{ required: true }]} style={{ width: "25%" }}><Select disabled options={eligibilityStages} /></Form.Item><Form.Item name="risk_tier" label="风险" rules={[{ required: true }]} style={{ width: "20%" }}><Select disabled options={eligibilityRisks} /></Form.Item></Space.Compact>
          <Form.Item name="archetype_code" label="题型" rules={[{ required: true }]}><Select disabled options={archetypeOptions} /></Form.Item>
          <Space.Compact block><Form.Item name="min_ocr_quality" label="最低 OCR 质量" rules={[{ required: true }]} style={{ width: "33%" }}><InputNumber min={0} max={1} step={0.01} style={{ width: "100%" }} /></Form.Item><Form.Item name="min_parser_quality" label="最低解析质量" rules={[{ required: true }]} style={{ width: "33%" }}><InputNumber min={0} max={1} step={0.01} style={{ width: "100%" }} /></Form.Item><Form.Item name="min_eval_n" label="最低评测样本" rules={[{ required: true }]} style={{ width: "34%" }}><InputNumber min={1} precision={0} style={{ width: "100%" }} /></Form.Item></Space.Compact>
          <Form.Item name="max_severe_error_rate" label="最大严重误差率" rules={[{ required: true }]}><InputNumber min={0} max={1} step={0.005} style={{ width: "100%" }} /></Form.Item>
          <Form.Item name="allowed_modes" label="允许评分模式" rules={[{ required: true }]}><Select mode="multiple" options={scoringModeOptions} /></Form.Item>
          <Form.Item name="status" label="状态" rules={[{ required: true }]}><Select options={[{ value: "active", label: "启用" }, { value: "disabled", label: "停用" }]} /></Form.Item>
          <Form.Item name="expected_version" hidden><InputNumber /></Form.Item>
        </Form>
      </Drawer>
    </>
  );
}
