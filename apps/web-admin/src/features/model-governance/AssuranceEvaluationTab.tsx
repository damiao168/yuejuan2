import type { ReactNode } from "react";
import { Alert, Button, Card, Divider, Drawer, Empty, Form, Input, InputNumber, Select, Space, Table, Tag, Typography, type TableColumnsType } from "antd";
import { FlaskConical, RefreshCw } from "lucide-react";
import type { GradingEvaluationRun } from "../../api/scoringAssurance";
import { downloadGovernanceMaterial, observationExample } from "./governanceMaterials";
import type { ScoringAssuranceProps } from "./scoringAssuranceModel";
import { assuranceErrorSourceOptions as errorSourceOptions, assuranceEvaluationStatusColor, assuranceEvaluationStatusLabel } from "./scoringAssurancePresentation";
import { EvaluationDetail } from "./ScoringAssuranceViews";
import { useAssuranceEvaluation } from "./useAssuranceEvaluation";
import type { AssuranceRecords } from "./useAssuranceRecords";
import type { AssuranceWorkspace } from "./useScoringAssuranceWorkspace";

type Props = Pick<ScoringAssuranceProps, "materialDelivery" | "onMaterialReceived"> & {
  workspace: AssuranceWorkspace; records: AssuranceRecords; children: ReactNode;
};

export function AssuranceEvaluationTab({ workspace, records, children, ...delivery }: Props) {
  const { actioning, draft, openDraft, closeDraft } = workspace;
  const { selectedEvaluation, setSelectedEvaluationID, evaluationRuns, assuranceLoading, assuranceError, loadAssurance } = records;
  const { evaluationReady, evaluationError, retryEvaluationEvidence, sliceMetrics, responseDifficulty, qualitySummary,
    evaluationForm, observationForm, sourceMaterial, setSourceMaterial, importText, setImportText, importRows, setImportRows,
    importCompleted, setImportCompleted, importRunID, importError, setImportError, openImport, previewObservations, importObservations,
    createEvaluation, addObservation, transitionEvaluation } = useAssuranceEvaluation(workspace, records, delivery);

  const evaluationColumns: TableColumnsType<GradingEvaluationRun> = [
    { title: "评测", render: (_value, item) => <Space direction="vertical" size={0}><strong>{item.display_name}</strong><Typography.Text type="secondary">{item.key}</Typography.Text></Space> },
    { title: "模型 / Prompt / Rubric", render: (_value, item) => <Space direction="vertical" size={0}><span>{item.model_reference}</span><Typography.Text type="secondary">{item.prompt_version} · {item.rubric_version}</Typography.Text></Space> },
    { title: "对齐观察", dataIndex: "observation_count", width: 100 },
    { title: "状态", dataIndex: "status", width: 105, render: (value) => <Tag color={assuranceEvaluationStatusColor(value)}>{assuranceEvaluationStatusLabel(value)}</Tag> },
    { title: "操作", width: 90, render: (_value, item) => <Button type={item.id === selectedEvaluation?.id ? "primary" : "link"} size="small" onClick={() => setSelectedEvaluationID(item.id)}>查看</Button> }
  ];

  return (
    <>
      <Card size="small" title={<Space><FlaskConical size={17} />已有评分报告与置信度校准</Space>} extra={<Space><Button icon={<RefreshCw size={15} />} loading={assuranceLoading} onClick={() => void loadAssurance()}>刷新</Button><Button type="primary" onClick={() => openDraft({ kind: "evaluation" })}>登记评分验证报告</Button></Space>}>
        <p>评测负责人先完成离线评分及人工真值核验，再登记版本轴和对齐记录。此处不运行模型；冻结证据与配置准入是后续步骤。</p>
        <Space wrap><Button onClick={() => downloadGovernanceMaterial("脱敏对齐评分记录模板.json", observationExample)}>下载对齐记录模板</Button><Button disabled={selectedEvaluation?.status !== "draft" || actioning} onClick={openImport}>导入对齐评分记录</Button></Space>
        {assuranceError ? <Alert showIcon type="error" message="加载评分保障证据失败" description={assuranceError} action={<Button onClick={() => void loadAssurance()}>重试</Button>} /> : null}
        <Table className="dense-data-table" rowKey="id" size="small" pagination={false} columns={evaluationColumns} dataSource={evaluationRuns} locale={{ emptyText: <Empty description="尚无离线评测" image={Empty.PRESENTED_IMAGE_SIMPLE} /> }} />
        {selectedEvaluation && !evaluationReady ? <Alert showIcon type={evaluationError ? "error" : "info"} message={evaluationError ?? "正在读取当前评测证据"} action={evaluationError ? <Button onClick={() => void retryEvaluationEvidence()}>重试评测证据</Button> : undefined} /> : null}
        <EvaluationDetail selectedEvaluation={selectedEvaluation} actioning={actioning} evidenceReady={evaluationReady} qualitySummary={evaluationReady ? qualitySummary : undefined}
          sliceMetrics={evaluationReady ? sliceMetrics : []} responseDifficulty={evaluationReady ? responseDifficulty : []} onOpenObservation={() => selectedEvaluation && openDraft({ kind: "observation", runID: selectedEvaluation.id })}
          transitionEvaluation={transitionEvaluation} onCreateCalibration={() => selectedEvaluation && openDraft({ kind: "calibration", source: selectedEvaluation })} />

      <Drawer title="登记已有评分验证报告" width={620} open={draft?.kind === "evaluation"} onClose={closeDraft} extra={<Button type="primary" loading={actioning} onClick={() => void createEvaluation()}>登记报告</Button>}>
        <Alert type="info" showIcon message="仅登记已授权的脱敏数据集引用和版本轴" description="评测不会在浏览器中调用模型，也不接收学生答案、原图或标准卷解析。" />
        {sourceMaterial ? <p>已带入 {sourceMaterial.observations.length} 条逐卷记录。<Button disabled={actioning} onClick={() => setSourceMaterial(undefined)}>清除原材料</Button></p> : null}
        <Form form={evaluationForm} layout="vertical" style={{ marginTop: 16 }}>
          <Form.Item name="key" label="评测键" rules={[{ required: true, pattern: /^[a-z0-9][a-z0-9._-]{0,127}$/ }]}><Input placeholder="math-r2-v1" /></Form.Item>
          <Form.Item name="display_name" label="名称" rules={[{ required: true }]}><Input /></Form.Item>
          <Form.Item name="model_reference" label="模型版本" rules={[{ required: true }]}><Input /></Form.Item>
          <Space.Compact block><Form.Item name="prompt_version" label="提示词版本" rules={[{ required: true }]} style={{ width: "50%" }}><Input /></Form.Item><Form.Item name="rubric_version" label="评分细则版本" rules={[{ required: true }]} style={{ width: "50%" }}><Input /></Form.Item></Space.Compact>
          <Form.Item name="dataset_reference" label="脱敏数据集引用" rules={[{ required: true, pattern: /^[a-z0-9][a-z0-9._-]{0,127}$/ }]}><Input /></Form.Item>
          <Form.Item name="dataset_sha256" label="数据集 SHA-256" rules={[{ required: true, pattern: /^[a-f0-9]{64}$/ }]}><Input /></Form.Item>
        </Form>
      </Drawer>

      <Drawer title="导入脱敏对齐评分记录" width={680} open={draft?.kind === "import"} closable={!actioning} maskClosable={!actioning} onClose={() => { if (!actioning) closeDraft(); }}>
        <p>关闭后材料仍留在本学校工作区，再次打开可继续；离开学校前请复制备份。清除材料不会删除已保存的观察。</p>
        <Button disabled={actioning} onClick={() => { setImportText(""); setImportRows([]); setImportCompleted(0); setImportError(""); closeDraft(); }}>清除本次导入材料</Button>
        <Alert type="info" showIcon message="仅导入已完成评分的脱敏记录，不调用模型" description={`目标报告：${evaluationRuns.find((run) => run.id === importRunID)?.display_name ?? importRunID}。逐条保存，没有批量回滚；真实字段和权限由服务端再次校验。`} />
        <label>JSON 观察记录<Input.TextArea rows={10} value={importText} disabled={actioning || importCompleted > 0} onChange={(event) => { setImportText(event.target.value); setImportRows([]); }} /></label>
        <Button disabled={actioning || importCompleted > 0} onClick={previewObservations}>校验并预览</Button>
        {importRows.length ? <><p>共 {importRows.length} 条，已保存 {importCompleted} 条。首条：{importRows[0].response_key}，参考 {importRows[0].reference_score} / 模型 {importRows[0].model_score}。</p><Button type="primary" loading={actioning} disabled={importCompleted === importRows.length} onClick={() => void importObservations()}>{importCompleted ? "继续保存剩余记录" : "确认导入"}</Button></> : null}
        {importError ? <Alert type="error" showIcon message={importError} /> : null}
      </Drawer>

      <Drawer title="录入对齐观察" width={650} open={draft?.kind === "observation"} onClose={closeDraft} extra={<Button type="primary" loading={actioning} onClick={() => void addObservation()}>保存观察</Button>}>
        <Alert type="info" showIcon message="只记录脱敏键、指纹、切片标签与对齐分数" description="系统不接收答题文本、图片或标准卷解析内容。" />
        <Form form={observationForm} layout="vertical" style={{ marginTop: 16 }} initialValues={{ reference_kind: "gold", ocr_quality: "high", answer_length: "medium", rubric_complexity: "medium", error_source: "none", needs_human_review: false, reference_reviewer_count: 1, reference_adjudicated: false }}>
          <Space.Compact block><Form.Item name="response_key" label="脱敏答卷键" rules={[{ required: true, pattern: /^[a-z0-9][a-z0-9._-]{0,127}$/ }]} style={{ width: "50%" }}><Input /></Form.Item><Form.Item name="response_fingerprint" label="答卷指纹 SHA-256" rules={[{ required: true, pattern: /^[a-f0-9]{64}$/ }]} style={{ width: "50%" }}><Input /></Form.Item></Space.Compact>
          <Space.Compact block><Form.Item name="reference_kind" label="参考来源" rules={[{ required: true }]} style={{ width: "33%" }}><Select options={[{ value: "gold", label: "标准卷" }, { value: "human_adjudicated", label: "双人裁决" }]} onChange={(value) => observationForm.setFieldsValue(value === "human_adjudicated" ? { reference_reviewer_count: 2, reference_adjudicated: true } : { reference_reviewer_count: 1, reference_adjudicated: false })} /></Form.Item><Form.Item name="subject" label="学科切片" rules={[{ required: true, pattern: /^[a-z0-9][a-z0-9._-]{0,127}$/ }]} style={{ width: "33%" }}><Input placeholder="mathematics" /></Form.Item><Form.Item name="archetype" label="题型切片" rules={[{ required: true, pattern: /^[a-z0-9][a-z0-9._-]{0,127}$/ }]} style={{ width: "34%" }}><Input placeholder="structured_steps" /></Form.Item></Space.Compact>
          <Space.Compact block><Form.Item name="ocr_quality" label="OCR 质量" rules={[{ required: true }]} style={{ width: "33%" }}><Select options={[{ value: "high", label: "高" }, { value: "medium", label: "中" }, { value: "low", label: "低" }, { value: "unknown", label: "未知" }]} /></Form.Item><Form.Item name="answer_length" label="答案长度" rules={[{ required: true }]} style={{ width: "33%" }}><Select options={[{ value: "short", label: "短" }, { value: "medium", label: "中" }, { value: "long", label: "长" }, { value: "unknown", label: "未知" }]} /></Form.Item><Form.Item name="rubric_complexity" label="细则复杂度" rules={[{ required: true }]} style={{ width: "34%" }}><Select options={[{ value: "low", label: "低" }, { value: "medium", label: "中" }, { value: "high", label: "高" }, { value: "unknown", label: "未知" }]} /></Form.Item></Space.Compact>
          <Space.Compact block><Form.Item name="reference_score" label="参考分" rules={[{ required: true }]} style={{ width: "33%" }}><InputNumber min={0} style={{ width: "100%" }} /></Form.Item><Form.Item name="model_score" label="模型分" rules={[{ required: true }]} style={{ width: "33%" }}><InputNumber min={0} style={{ width: "100%" }} /></Form.Item><Form.Item name="max_score" label="满分" rules={[{ required: true }]} style={{ width: "34%" }}><InputNumber min={0.1} style={{ width: "100%" }} /></Form.Item></Space.Compact>
          <Divider titlePlacement="left">链路证据（按实际采集填写）</Divider>
          <Space.Compact block><Form.Item name="page_match_correct" label="页面匹配正确" style={{ width: "33%" }}><Select allowClear options={[{ value: true, label: "正确" }, { value: false, label: "错误" }]} /></Form.Item><Form.Item name="crop_iou" label="Crop IoU" style={{ width: "33%" }}><InputNumber min={0} max={1} step={0.01} style={{ width: "100%" }} /></Form.Item><Form.Item name="transcription_cer" label="转录 CER" style={{ width: "34%" }}><InputNumber min={0} max={1} step={0.01} style={{ width: "100%" }} /></Form.Item></Space.Compact>
          <Space.Compact block><Form.Item name="formula_exact" label="公式精确识别" style={{ width: "33%" }}><Select allowClear options={[{ value: true, label: "精确" }, { value: false, label: "错误" }]} /></Form.Item><Form.Item name="rubric_criterion_agreement" label="Rubric 评分点一致率" style={{ width: "33%" }}><InputNumber min={0} max={1} step={0.01} style={{ width: "100%" }} /></Form.Item><Form.Item name="error_source" label="首要错误来源" rules={[{ required: true }]} style={{ width: "34%" }}><Select options={errorSourceOptions} /></Form.Item></Space.Compact>
          <Space.Compact block><Form.Item name="needs_human_review" label="已路由人工" rules={[{ required: true }]} style={{ width: "33%" }}><Select options={[{ value: false, label: "否" }, { value: true, label: "是" }]} /></Form.Item><Form.Item name="reference_reviewer_count" label="真值复核人数" rules={[{ required: true }]} style={{ width: "33%" }}><InputNumber min={1} precision={0} style={{ width: "100%" }} /></Form.Item><Form.Item name="reference_adjudicated" label="已完成裁决" rules={[{ required: true }]} style={{ width: "34%" }}><Select options={[{ value: false, label: "否" }, { value: true, label: "是" }]} /></Form.Item></Space.Compact>
        </Form>
      </Drawer>
        {children}
      </Card>
    </>
  );
}
