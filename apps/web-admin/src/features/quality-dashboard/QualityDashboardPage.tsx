import { primitiveDisplayValue } from "../../utils/displayValue";
import { assessmentArchetypeLabel } from "../../constants/assessmentLabels";
import { useRef, useState } from "react";
import { skipToken, useQuery } from "@tanstack/react-query";
import { Alert, App, Button, DatePicker, Descriptions, Drawer, Empty, Form, InputNumber, Select, Space, Switch, Table, Tag } from "antd";
import { RefreshCw } from "lucide-react";
import type { Dayjs } from "dayjs";
import { getExamQualityDashboard, type QualityDashboard } from "../../api/qualityDashboard";
import { ApiClientError, getUserErrorMessage } from "../../api/client";
import { createBackmarkBatch, previewBackmarkBatch, type BackmarkPolicy, type BackmarkPreview, type BackmarkSelector } from "../../api/backmark";
import type { GradingQualityIncident } from "../../api/graderDrift";
import { useAuth } from "../../auth/AuthContext";
import { sessionAuthorizationKey } from "../../auth/session";
import { ErrorState, LoadingState } from "../../components/common/PageState";
import { BackmarkBatchHistory, BackmarkSummaryContent, QualityDashboardOverview, workflowActorLabel, workflowActorOptions } from "./QualityDashboardViews";
import { GoldPaperManagerDrawer } from "../gold-papers";
import { CalibrationDrawer } from "../calibration";
import { AnswerGroupingDrawer } from "../answer-groups";
import { RegradeJobsPanel } from "../score-management/components/RegradeJobsPanel";
import { routeSearchParams } from "../../router/query";
import { useBusinessCommandSession } from "../../query/useBusinessCommandSession";
import { qualityAccessDenied, useQualityIncidents } from "./useQualityIncidents";
import { useBackmarkSummary } from "./useBackmarkSummary";
import { useSeedPolicyDrawer, type SeedPolicyFields } from "./useSeedPolicyDrawer";

function errorMessage(error: unknown) {
  return getUserErrorMessage(error, "质量看板暂时无法加载，请稍后重试");
}

const qualityIncidentLabels: Record<string, string> = {
  grader_bias_high: "评分持续偏高", grader_bias_low: "评分持续偏低",
  high_inconsistency: "评分差异较大", severe_seed_failure: "盲测出现严重评分差异",
  rubric_disagreement_spike: "评分点判断差异增多", suspicious_speed: "阅卷速度需要核查"
};

function incidentTypeLabel(type: string) { return qualityIncidentLabels[type] ?? "其他评分质量异常"; }
function incidentTime(value: string) {
  const date = new Date(value);
  return Number.isNaN(date.getTime()) ? "发生时间未提供" : date.toLocaleString("zh-CN", { hour12: false });
}

function backmarkPreviewTimeRange({ time_range: range, school_timezone: timeZone }: BackmarkPreview) {
  // 缺少任一时间端点时沿用空结果提示，不能拼出不完整的预览范围。
  if (!range.from || !range.to) return "无匹配记录";
  const [from, to] = [new Date(range.from), new Date(range.to)];
  try {
    const formatter = new Intl.DateTimeFormat("zh-CN", { dateStyle: "short", timeStyle: "medium", hour12: false, timeZone });
    return `${formatter.format(from)} 至 ${formatter.format(to)}`;
  } catch {
    // 浏览器时区数据可能缺少服务端使用的名称，显式展示原始时刻以免错标为学校时间。
    return `${range.from} 至 ${range.to}`;
  }
}

type QualityDashboardProps = { examId: string; canManage?: boolean; canManageScores?: boolean; currentUserId?: string; onNavigate?: (path: string) => void };

export function QualityDashboardPage(props: Readonly<QualityDashboardProps>) {
  const { user } = useAuth();
  const session = useBusinessCommandSession();
  if (session.scope !== `${user.tenant}:${user.id}`) return null;
  // 重登、撤权或切换考试时一并卸载抽屉和表单，避免沿用上一范围预选的事件与教师。
  const authorization = JSON.stringify([sessionAuthorizationKey(user), session.generation, Boolean(props.canManage)]);
  return <QualityDashboardWorkspace key={JSON.stringify([authorization, props.examId])} {...props} authorization={authorization} />;
}

type WorkspaceProps = QualityDashboardProps & { authorization: string };

function QualityDashboardWorkspace(props: Readonly<WorkspaceProps>) {
  const { authorization, examId } = props;
  // 看板内容取决于考试与当前授权。换授权时不得显示刚才读取的考试投影。
  const dashboardQuery = useQuery({
    queryKey: ["quality-dashboard", authorization, examId],
    queryFn: examId ? async ({ signal }) => {
      const { dashboard } = await getExamQualityDashboard(examId, signal);
      if (dashboard.exam_id !== examId) throw new Error("质量看板与当前考试不一致，请刷新重试");
      return dashboard;
    } : skipToken,
    staleTime: 0,
    gcTime: 0,
    retry: false,
    refetchOnReconnect: false
  });
  const { data, isFetching: loading, refetch: load } = dashboardQuery;
  const error = dashboardQuery.isError && !loading ? errorMessage(dashboardQuery.error) : undefined;
  // 暂时性失败允许保留本场投影。拒绝访问时立即卸载所有操作，重试期间也不能重现旧表单。
  if (!data || qualityAccessDenied(dashboardQuery.error)) {
    if (loading) return <LoadingState label="正在加载评分质量" />;
    if (error) return <ErrorState message={error} onRetry={() => void load()} />;
    return <Empty description="暂无质量数据" />;
  }
  return <QualityDashboardContent {...props} data={data} error={error} load={load} />;
}

function QualityDashboardContent({ authorization, examId, canManage = false, canManageScores = false, currentUserId, onNavigate, data, error, load }: Readonly<WorkspaceProps & { data: QualityDashboard; error?: string; load: () => void }>) {
  const { message } = App.useApp();
  const events = useQualityIncidents(authorization, examId, canManage);
  const { backmarkLoading, reviewers: backmarkReviewers } = events;
  const [backmarkQuestionId, setBackmarkQuestionId] = useState("");
  const [backmarkPreview, setBackmarkPreview] = useState<BackmarkPreview>();
  const backmarkPreviewRevision = useRef(0);
  const creating = useRef(false);
  const [submitting, setSubmitting] = useState(false);
  const [materialAction, setMaterialAction] = useState<{ type: "gold" | "calibration" | "groups"; questionId: string }>();
  const [backmarkForm] = Form.useForm<{
    question_id: string; source_incident_id: string; reassigned_to: string; disposition: BackmarkPolicy["disposition"]; arbitration_delta: number;
    date_range?: [Dayjs, Dayjs]; score_min?: number; score_max?: number; grader_id?: string;
  }>();
  const [policyForm] = Form.useForm<SeedPolicyFields>();
  const seed = useSeedPolicyDrawer({ authorization, examId, canManage, form: policyForm, onSaved: () => void load() });

  const questionLabels = Object.fromEntries(data.questions.map((row) => [row.question.id, row.question.question_no]));
  const summary = useBackmarkSummary({ authorization, examId, canManage, current: events.current, questionLabels });

  const openSeed = () => {
    const questionId = seed.questionId || data.questions[0]?.question.id;
    if (questionId) seed.select(questionId);
  };

  const openBackmark = (initial?: Partial<ReturnType<typeof backmarkForm.getFieldsValue>>) => {
    if (!canManage || !examId) return;
    invalidateBackmarkPreview();
    if (!events.backmarkOpen) {
      const questionId = initial?.question_id || backmarkQuestionId || data.questions[0]?.question.id || "";
      setBackmarkQuestionId(questionId);
      backmarkForm.setFieldsValue({ question_id: questionId, source_incident_id: undefined, disposition: "arbitrate", arbitration_delta: 1, ...initial });
    }
    events.show("backmark");
  };
  const closeBackmark = () => {
    invalidateBackmarkPreview();
    events.show();
  };
  const selectorFromForm = (values: ReturnType<typeof backmarkForm.getFieldsValue>): BackmarkSelector => ({
    // 日期控件只提供日历日期，预览与创建都由服务端按学校时区解释。
    school_date_range: values.date_range ? { from: values.date_range[0].format("YYYY-MM-DD"), to: values.date_range[1].format("YYYY-MM-DD") } : undefined,
    grader_id: values.grader_id?.trim() || undefined,
    score_band: values.score_min === undefined && values.score_max === undefined ? undefined : { min: values.score_min, max: values.score_max }
  });
  const previewBackmark = async () => {
    if (!events.assignmentCurrent()) return;
    invalidateBackmarkPreview();
    const revision = backmarkPreviewRevision.current;
    try {
      const values = await backmarkForm.validateFields(["question_id", "date_range", "score_min", "score_max", "grader_id"]);
      if (revision !== backmarkPreviewRevision.current || !events.assignmentCurrent()) return;
      const response = await previewBackmarkBatch(examId, values.question_id, selectorFromForm(values));
      if (revision !== backmarkPreviewRevision.current || !events.assignmentCurrent()) return;
      setBackmarkQuestionId(values.question_id);
      setBackmarkPreview(response.preview);
      if (response.preview.affected_count === 0) message.warning("当前筛选没有匹配已完成的阅卷任务");
    } catch (reason) {
      if (revision === backmarkPreviewRevision.current && events.assignmentCurrent() && reason instanceof Error) {
        message.error(getUserErrorMessage(reason, "回标预览失败，请稍后重试"));
      }
    }
  };
  const createBackmark = async () => {
    if (creating.current || !events.assignmentCurrent() || !backmarkPreview?.affected_count || !backmarkPreview.selector_hash) return;
    // 同一预览可触发多次点击，必须在异步校验前占用，直至本次请求结束。
    creating.current = true;
    setSubmitting(true);
    const preview = backmarkPreview;
    const revision = backmarkPreviewRevision.current;
    try {
      const values = await backmarkForm.validateFields();
      if (revision !== backmarkPreviewRevision.current || !events.assignmentCurrent()) return;
      if (!events.sources.some(item => item.id === values.source_incident_id && item.question_id === values.question_id)) {
        message.error("请重新选择本题的开放质量事件");
        return;
      }
      const recipient = backmarkReviewers.find((user) => user.id === values.reassigned_to && user.username?.trim());
      if (!recipient) { message.error("无法核对接手教师账号，请重新读取人员目录后选择。"); return; }
      // 提交预览的范围哈希，由服务端识别预览后已变化的任务集合。
      const response = await createBackmarkBatch(examId, values.question_id, {
        selector_hash: preview.selector_hash,
        source_incident_id: values.source_incident_id.trim(), selector: selectorFromForm(values), reassigned_to: values.reassigned_to,
        policy: { disposition: values.disposition, arbitration_delta: values.disposition === "arbitrate" ? values.arbitration_delta : 0 }
      });
      if (!events.current()) return;
      const created = response.backmark.batch;
      if (created.exam_id !== examId || created.question_id !== values.question_id) {
        throw new Error("返回的回标批次与当前考试或题目不一致，请刷新核对");
      }
      events.refreshBatchHistory();
      // 服务端已接收的写入仍需刷新历史；旧请求不能清掉重开抽屉后生成的新预览。
      if (revision !== backmarkPreviewRevision.current || !events.assignmentCurrent()) return;
      invalidateBackmarkPreview();
      message.success(`${questionLabels[values.question_id] || "题号待核对"}：已创建 ${response.backmark.batch.affected_count} 份独立回标任务，接手教师：${workflowActorLabel(recipient)}`);
    } catch (reason) {
      if (revision !== backmarkPreviewRevision.current || !events.assignmentCurrent()) return;
      if (reason instanceof ApiClientError && reason.code === "backmark_preview_stale") invalidateBackmarkPreview();
      if (reason instanceof Error) message.error(getUserErrorMessage(reason, "创建回标失败，请核对批次记录"));
    } finally {
      creating.current = false;
      if (events.current()) setSubmitting(false);
    }
  };
  // 筛选变化立即淘汰在途预览；请求返回和表单校验结束都需核对同一代次。
  function invalidateBackmarkPreview() {
    backmarkPreviewRevision.current += 1;
    setBackmarkPreview(undefined);
  }
  const openIncidents = () => {
    invalidateBackmarkPreview();
    events.show("list");
  };
  const startBackmarkFromIncident = (incident: GradingQualityIncident) => {
    openBackmark({
      question_id: incident.question_id,
      source_incident_id: incident.id,
      grader_id: incident.grader_id,
      date_range: undefined,
      disposition: incident.severity === "critical" ? "regrade" : "arbitrate",
      arbitration_delta: 1
    });
  };
  const handleFinding = (code: string, questionId: string) => {
    if (!canManage) return;
    if (code.startsWith("gold_")) setMaterialAction({ type: "gold", questionId });
    else if (code.startsWith("calibration_")) setMaterialAction({ type: "calibration", questionId });
    else if (code.startsWith("answer_group_")) setMaterialAction({ type: "groups", questionId });
    else if (code.startsWith("seed_")) seed.select(questionId);
    else if (code.startsWith("quality_incident_")) openIncidents();
    else if (code === "backmark_pending") openBackmark({ question_id: questionId });
  };

  // ?regrade=<jobId> 滚动到复评面板并高亮该任务；?regrade 不带值时只滚动到面板。
  const linkedRegrade = routeSearchParams();
  const focusedRegradeId = linkedRegrade.has("regrade") ? linkedRegrade.get("regrade")?.trim() ?? "" : undefined;

  return (
    <section className="page-stack">
      <QualityDashboardOverview data={data} error={error} canManage={canManage} onSeed={openSeed} onIncidents={openIncidents} onBackmark={() => openBackmark()} onRefresh={() => void load()} onRecompute={events.refreshQuestionDrift} onHandleFinding={handleFinding} />
      {materialAction?.type === "gold" ? <GoldPaperManagerDrawer open examId={examId} questionId={materialAction.questionId} onClose={() => { setMaterialAction(undefined); void load(); }} /> : null}
      {materialAction?.type === "calibration" ? <CalibrationDrawer open examId={examId} questionId={materialAction.questionId} graderId={currentUserId} canManagePolicy={canManage} questionDefaults={(() => { const question = data.questions.find(row => row.question.id === materialAction.questionId)?.question; return question ? { questionId: question.id, archetypeCode: question.archetype_code, maxScore: question.max_score } : undefined; })()} onClose={() => { setMaterialAction(undefined); void load(); }} /> : null}
      {materialAction?.type === "groups" ? <AnswerGroupingDrawer open examId={examId} initialQuestionId={materialAction.questionId} availableQuestions={data.questions.map(row => ({ id: row.question.id, question_no: row.question.question_no, question_type: row.question.archetype_code }))} canManage={canManage} canReadReview={canManage} onNavigate={onNavigate} onClose={() => { setMaterialAction(undefined); void load(); }} /> : null}
      {onNavigate ? <Button onClick={() => onNavigate(`/exams/${encodeURIComponent(examId)}/grading`)}>前往本场阅卷工作区</Button> : null}
      {/* 复评任务接口要 review:manage，成绩和发布版本读取要 score:manage；缺一项就不挂载面板。 */}
      {canManage && canManageScores ? <RegradeJobsPanel key={examId} examId={examId} focusedRegradeId={focusedRegradeId} onNavigate={onNavigate} /> : null}
      <Drawer title="盲测策略" width={520} open={seed.open} onClose={seed.close} extra={canManage ? <Button type="primary" disabled={!seed.ready || seed.loading} loading={seed.loading} onClick={() => void seed.save()}>{seed.policy?.needs_confirmation ? "保存并重新确认" : "保存"}</Button> : null}>
        {seed.readError ? <Alert type="error" showIcon message="当前题目的盲测策略读取失败，暂不能保存" description={seed.readError} action={<Button onClick={() => seed.select(seed.questionId)}>重新读取盲测策略</Button>} /> : null}
        {seed.policy?.needs_confirmation ? <Alert type="warning" showIcon message={seed.policy.confirmation_reason === "gold_set_missing"
          ? "缺少可用盲投标准卷，本题暂不插入盲测；请补齐标准卷后保存重新确认，普通阅卷可继续。"
          : "盲投标准卷已变化，本题暂不插入盲测；请核对策略后保存重新确认，普通阅卷可继续。"} /> : null}
        <Form form={policyForm} layout="vertical" disabled={!canManage || seed.loading}>
          <Form.Item label="题目" required>
            <Select value={seed.questionId} options={data.questions.map((item) => ({ value: item.question.id, label: `${item.question.question_no} · ${assessmentArchetypeLabel(item.question.archetype_code)}` }))} onChange={seed.select} />
          </Form.Item>
          <Form.Item name="rate" label="抽样比例" extra="例如 10% 表示约每 10 份正常阅卷插入 1 份；实际间隔仍受下方范围约束。" getValueProps={value => ({ value: typeof value === "number" ? Number((value * 100).toFixed(3)) : value })} normalize={value => typeof value === "number" ? value / 100 : value} rules={[{ required: true, message: "请输入抽样比例" }]}><InputNumber disabled={!seed.ready || !canManage || seed.loading} min={0.1} max={100} step={1} precision={1} suffix="%" style={{ width: "100%" }} /></Form.Item>
          <Form.Item name="min_interval" label="最小间隔（正常阅卷题数）" rules={[{ required: true }]}><InputNumber disabled={!seed.ready || !canManage || seed.loading} min={1} max={100000} style={{ width: "100%" }} /></Form.Item>
          <Form.Item name="max_interval" label="最大间隔（正常阅卷题数）" rules={[{ required: true }]}><InputNumber disabled={!seed.ready || !canManage || seed.loading} min={1} max={100000} style={{ width: "100%" }} /></Form.Item>
          <Form.Item name="enabled" label="启用盲测" valuePropName="checked"><Switch disabled={!seed.ready || !canManage || seed.loading} /></Form.Item>
        </Form>
        <Alert type="info" showIcon message="盲测题通过正常阅卷入口呈现；阅卷员不会看到标准卷答案或参考分。" />
      </Drawer>
      <Drawer title="创建回标批次" width={720} open={events.backmarkOpen} onClose={closeBackmark} extra={<Button icon={<RefreshCw size={15} />} loading={backmarkLoading} onClick={() => openBackmark()}>刷新</Button>}>
        <Alert type="info" showIcon message="独立回标不会直接改分" description="先确认影响范围，再分配给非原阅卷人独立评分；差异只进入后续仲裁或重评流程。" />
        {events.sourceError ? <Alert type="error" showIcon message="回标交接资料读取失败" description={events.sourceError} /> : null}
        <Form form={backmarkForm} layout="vertical" disabled={backmarkLoading || !events.sourceReady} initialValues={{ disposition: "arbitrate", arbitration_delta: 1 }} onValuesChange={(changed) => {
          if (["question_id", "date_range", "score_min", "score_max", "grader_id"].some((field) => field in changed)) invalidateBackmarkPreview();
          if ("question_id" in changed) backmarkForm.setFieldsValue({ source_incident_id: undefined });
        }}>
          <Form.Item name="question_id" label="题目" rules={[{ required: true, message: "请选择题目" }]}><Select options={data.questions.map((item) => ({ value: item.question.id, label: `${item.question.question_no} · ${assessmentArchetypeLabel(item.question.archetype_code)}` }))} /></Form.Item>
          <Form.Item name="date_range" label="完成阅卷日期（按学校时区，可选）"><DatePicker.RangePicker style={{ width: "100%" }} /></Form.Item>
          <Space.Compact block>
            <Form.Item name="score_min" label="原分下限" style={{ flex: 1 }}><InputNumber min={0} style={{ width: "100%" }} /></Form.Item>
            <Form.Item name="score_max" label="原分上限" style={{ flex: 1 }}><InputNumber min={0} style={{ width: "100%" }} /></Form.Item>
          </Space.Compact>
          <Form.Item name="grader_id" label="原阅卷教师（可选）"><Select allowClear showSearch optionFilterProp="label" options={workflowActorOptions(backmarkReviewers)} placeholder="全部原阅卷教师" /></Form.Item>
          <Button onClick={() => void previewBackmark()} disabled={!events.sourceReady} loading={backmarkLoading}>预览影响范围</Button>
          {backmarkPreview ? <Descriptions className="backmark-preview" size="small" bordered column={1} items={[
            { key: "count", label: "受影响任务", children: `${backmarkPreview.affected_count} 份` },
            { key: "time", label: backmarkPreview.school_timezone ? "完成时间（学校时区）" : "完成时间", children: backmarkPreviewTimeRange(backmarkPreview) },
            { key: "band", label: "原分分布", children: backmarkPreview.score_bands.map((item) => `${item.score}分 · ${item.count}份`).join("，") || "无" }
          ]} /> : null}
          {backmarkPreview && backmarkPreview.affected_count > 1000 ? <Alert type="warning" showIcon message="单个回标批次最多分配 1000 份答卷，请缩小范围后重新预览。" /> : null}
          <Form.Item noStyle shouldUpdate={(previous, current) => previous.question_id !== current.question_id}>{({ getFieldValue }) => <Form.Item name="source_incident_id" label="来源质量事件" rules={[{ required: true, message: "请选择触发回标的质量事件" }]}><Select showSearch optionFilterProp="label" options={events.sources.filter(incident => incident.question_id === getFieldValue("question_id")).map(incident => ({ value: incident.id, label: `${data.questions.find(item => item.question.id === incident.question_id)?.question.question_no ?? "题号暂不可读"} · ${incident.severity === "critical" ? "严重" : "警告"} · ${incidentTypeLabel(incident.type)} · ${primitiveDisplayValue(incident.metric_snapshot.sample_count, "未知")}份样本 · ${incidentTime(incident.created_at)}` }))} placeholder="选择本题实际开放事件" /></Form.Item>}</Form.Item>
          {events.sourceReady && !events.sources.length ? <Alert type="info" showIcon message="当前没有开放质量事件" description="先在质量事件中核查信号，再从真实事件发起独立回标。" action={<Button onClick={openIncidents}>查看质量事件</Button>} /> : null}
          <Form.Item name="reassigned_to" label="指定回标阅卷员" rules={[{ required: true, message: "请选择非原阅卷人" }]}><Select showSearch optionFilterProp="label" options={workflowActorOptions(backmarkReviewers)} placeholder="选择一名阅卷员" /></Form.Item>
          <Form.Item name="disposition" label="出现差异后的去向"><Select options={[{ value: "confirm", label: "记录差异，待人工确认" }, { value: "arbitrate", label: "达到阈值进入仲裁" }, { value: "regrade", label: "进入题目重评流程" }]} /></Form.Item>
          <Form.Item noStyle shouldUpdate={(previous, current) => previous.disposition !== current.disposition}>{({ getFieldValue }) => getFieldValue("disposition") === "arbitrate" ? <Form.Item name="arbitration_delta" label="仲裁分差阈值" rules={[{ required: true }]}><InputNumber min={0} style={{ width: "100%" }} /></Form.Item> : null}</Form.Item>
          <Form.Item noStyle shouldUpdate>{({ getFieldValue }) => getFieldValue("reassigned_to") ? <Alert type="info" showIcon message="确认回标交接" description={`${questionLabels[getFieldValue("question_id")] || "题号待核对"}；接手教师：${workflowActorLabel(backmarkReviewers.find((user) => user.id === getFieldValue("reassigned_to")))}；分配范围以当前影响预览为准。`} /> : null}</Form.Item>
        </Form>
        <Space>
          <Button onClick={closeBackmark}>取消</Button>
          <Button
            type="primary"
            aria-label="创建并分配回标"
            aria-busy={backmarkLoading || submitting}
            disabled={!events.sourceReady || !events.sources.length || !backmarkPreview?.affected_count || !backmarkPreview.selector_hash}
            loading={backmarkLoading || submitting}
            onClick={() => void createBackmark()}
          >创建并分配回标</Button>
        </Space>
        {events.batchError ? <Alert type="error" showIcon message={events.batchError} /> : null}
        <BackmarkBatchHistory batches={events.batches} questionLabels={questionLabels} nextCursor={events.batchCursor} loading={backmarkLoading} onLoadMore={() => void events.loadMoreBatches()} onSummary={summary.show} />
      </Drawer>
      <Drawer title="回标差异与复评交接" width={760} open={summary.open} onClose={summary.close} extra={<Button loading={summary.loading} disabled={!summary.open} onClick={summary.refresh}>刷新</Button>}>
        <BackmarkSummaryContent {...summary.content} />
      </Drawer>
      <Drawer title="阅卷质量事件" width={760} open={events.listOpen} onClose={() => events.show()} extra={<Button icon={<RefreshCw size={15} />} loading={events.loading} disabled={events.resolving} onClick={openIncidents}>刷新</Button>}>
        <Alert type="info" showIcon message="仅展示汇总质量信号" description="不会展示标准卷答案、学生答卷或教师私密评分。可从事件创建独立回标，或在处置完成后关闭事件。" />
        {events.listError ? <Alert type="error" showIcon message={events.listError} /> : null}
        <Table className="dense-data-table" size="small" rowKey="id" loading={events.loading} pagination={false} dataSource={events.rows} columns={[
          { title: "题目", dataIndex: "question_id", render: (value: string) => data.questions.find(item => item.question.id === value)?.question.question_no ?? "题号暂不可读" },
          { title: "类型", dataIndex: "type", render: (value: string) => <Tag>{incidentTypeLabel(value)}</Tag> },
          { title: "阅卷教师", dataIndex: "grader_id", render: (value: string) => { const teacher = events.reviewers.find(item => item.id === value); return teacher ? `${teacher.display_name || teacher.username}（账号：${teacher.username}）` : "教师姓名暂不可读"; } },
          { title: "发生时间", dataIndex: "created_at", render: incidentTime },
          { title: "级别", dataIndex: "severity", render: (value: string) => <Tag color={value === "critical" ? "error" : "warning"}>{value === "critical" ? "严重" : "警告"}</Tag> },
          { title: "样本", dataIndex: "metric_snapshot", render: (value: Record<string, unknown>) => typeof value.sample_count === "number" ? `${value.sample_count} 份` : "-" },
          { title: "操作", key: "actions", render: (_, incident: GradingQualityIncident) => <Space><Button type="link" size="small" disabled={events.resolving} onClick={() => startBackmarkFromIncident(incident)}>创建回标</Button><Button type="link" size="small" disabled={events.resolving} onClick={() => events.resolveIncident(incident.id)}>关闭</Button></Space> }
        ]} locale={{ emptyText: events.listError || events.loading ? null : "当前没有开放的质量事件" }} />
        {events.hasMore ? <Button loading={events.loading} disabled={events.resolving} onClick={() => void events.loadMore()}>加载更多质量事件</Button> : null}
      </Drawer>
    </section>
  );
}
