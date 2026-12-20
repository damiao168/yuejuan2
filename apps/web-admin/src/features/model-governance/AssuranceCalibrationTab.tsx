import { Alert, Button, Divider, Drawer, Form, Input, Select, Space, Table, Tag, Typography, type TableColumnsType } from "antd";
import type { ModelCalibration } from "../../api/scoringAssurance";
import { assuranceCalibrationStatusColor, assuranceCalibrationStatusLabel } from "./scoringAssurancePresentation";
import { CalibrationDetail } from "./ScoringAssuranceViews";
import { useAssuranceCalibration } from "./useAssuranceCalibration";
import type { AssuranceRecords } from "./useAssuranceRecords";
import type { AssuranceWorkspace } from "./useScoringAssuranceWorkspace";

export function AssuranceCalibrationTab({ workspace, records }: Readonly<{ workspace: AssuranceWorkspace; records: AssuranceRecords }>) {
  const { actioning, draft, closeDraft } = workspace;
  const { selectedCalibration, setSelectedCalibrationID, calibrations, evaluationRuns } = records;
  const { calibrationReady, calibrationEvidence, calibrationError, retryCalibrationEvidence, calibrationForm,
    evidenceForm, createCalibration, transitionCalibration, addCalibrationEvidence } = useAssuranceCalibration(workspace, records);
  const calibrationColumns: TableColumnsType<ModelCalibration> = [
    { title: "校准", render: (_value, item) => <Space direction="vertical" size={0}><strong>{item.key}</strong><Typography.Text type="secondary">{item.axis.subject} · {item.axis.archetype} · {item.axis.slice_key}</Typography.Text></Space> },
    { title: "版本轴", render: (_value, item) => <Typography.Text>{item.axis.model_reference}<br />{item.axis.prompt_version} · {item.axis.rubric_version}</Typography.Text> },
    { title: "样本", dataIndex: "calibration_n", width: 76 },
    { title: "状态", dataIndex: "status", width: 105, render: (value) => <Tag color={assuranceCalibrationStatusColor(value)}>{assuranceCalibrationStatusLabel(value)}</Tag> },
    { title: "操作", width: 90, render: (_value, item) => <Button type={item.id === selectedCalibration?.id ? "primary" : "link"} size="small" onClick={() => setSelectedCalibrationID(item.id)}>查看</Button> }
  ];

  return (
    <>
      <Divider titlePlacement="left">校准工件</Divider>
      <Table className="dense-data-table" rowKey="id" size="small" pagination={false} columns={calibrationColumns} dataSource={calibrations} locale={{ emptyText: "尚无校准工件" }} />
      {selectedCalibration && !calibrationReady ? <Alert showIcon type={calibrationError ? "error" : "info"} message={calibrationError ?? "正在读取当前校准证据"} action={calibrationError ? <Button onClick={() => void retryCalibrationEvidence()}>重试校准证据</Button> : undefined} /> : null}
      <CalibrationDetail selectedCalibration={selectedCalibration} calibrationEvidence={calibrationReady ? calibrationEvidence : []} actioning={actioning} evidenceReady={calibrationReady}
        evidenceForm={evidenceForm} transitionCalibration={transitionCalibration} addCalibrationEvidence={addCalibrationEvidence} />

      <Drawer title="从已冻结评测创建校准" width={620} open={draft?.kind === "calibration"} onClose={closeDraft} extra={<Button type="primary" loading={actioning} onClick={() => void createCalibration()}>创建草稿</Button>}>
        <Form form={calibrationForm} layout="vertical">
          <Form.Item name="key" label="校准键" rules={[{ required: true, pattern: /^[a-z0-9][a-z0-9._-]{0,127}$/ }]}><Input placeholder="math-r2-confidence-v1" /></Form.Item>
          <Form.Item name="evaluation_run_id" label="已冻结评测" rules={[{ required: true }]}><Select options={evaluationRuns.filter((item) => item.status === "completed").map((item) => ({ value: item.id, label: `${item.display_name} · ${item.model_reference}` }))} /></Form.Item>
          <Form.Item name={["axis", "model_reference"]} label="模型版本" rules={[{ required: true }]}><Input /></Form.Item>
          <Space.Compact block><Form.Item name={["axis", "prompt_version"]} label="提示词版本" rules={[{ required: true }]} style={{ width: "50%" }}><Input /></Form.Item><Form.Item name={["axis", "rubric_version"]} label="评分细则版本" rules={[{ required: true }]} style={{ width: "50%" }}><Input /></Form.Item></Space.Compact>
          <Space.Compact block><Form.Item name={["axis", "subject"]} label="学科" rules={[{ required: true, pattern: /^[a-z0-9][a-z0-9._-]{0,127}$/ }]} style={{ width: "34%" }}><Input /></Form.Item><Form.Item name={["axis", "archetype"]} label="题型" rules={[{ required: true, pattern: /^[a-z0-9][a-z0-9._-]{0,127}$/ }]} style={{ width: "33%" }}><Input /></Form.Item><Form.Item name={["axis", "slice_key"]} label="切片" rules={[{ required: true }]} style={{ width: "33%" }}><Input placeholder="all" /></Form.Item></Space.Compact>
          <Form.Item name="method" label="校准方法" rules={[{ required: true }]}><Select options={["auto", "isotonic", "logistic", "conformal"].map((value) => ({ value, label: value }))} /></Form.Item>
        </Form>
      </Drawer>
    </>
  );
}
