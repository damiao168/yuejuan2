import { Alert, App, Button, Segmented, Select, Space, Tag, type TableColumnsType } from "antd";
import { Download, RefreshCw } from "lucide-react";
import { useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { Bar, BarChart, CartesianGrid, Tooltip as ChartTooltip, Line, LineChart, ResponsiveContainer, XAxis, YAxis } from "recharts";
import { AsyncExportTerminalError, type AsyncExportAttempt } from "../../api/asyncExport";
import { getBusinessCommandSession } from "../../api/businessCommand";
import { ApiClientError, getUserErrorMessage } from "../../api/client";
import { listAllExams } from "../../api/exams";
import { exportLearningReportAsync, getGradingQualityReport, getReportOverview, listClassReports, listQuestionReports, type ClassComparison, type ClassReport, type QuestionAnalysis, } from "../../api/reports";
import { useAuth } from "../../auth/AuthContext";
import { sessionAuthorizationKey } from "../../auth/session";
import { EmptyState, LoadingState } from "../../components/common/PageState";
import { ResponsiveTable } from "../../components/common/ResponsiveTable";
import { usePageLoading } from "../../components/common/pageReadiness";
import { examSubjectLabel } from "../../constants/examStatus";
import { chartAmber, chartBlue, chartCyan, chartGreen, ChartPanel, chartRed, ClassMetric, LearningReportNotices, renderClassComparisonChart } from "./learningReportCharts";
import { aggregateKnowledge, flattenErrors, formatMetric, formatPercent, formatScore, metricDetail, percentValue, questionTypeLabels, type ErrorRow } from "./learningReports.model";

interface LearningReportsPageProps {
  canRead: boolean;
  canExport: boolean;
  initialExamId?: string;
}
type ReportPart = "overview" | "classes" | "questions" | "quality";
const reportPartLabels: Record<ReportPart, string> = { overview: "总览", classes: "班级报告", questions: "题目报告", quality: "阅卷质量" };
const reportReadOptions = { staleTime: 0, gcTime: 0, retry: false, refetchOnWindowFocus: false, refetchOnReconnect: false } as const;
const emptyClassReports: ClassReport[] = [];
const emptyQuestions: QuestionAnalysis[] = [];

function formatError(error: unknown) {
  if (error instanceof ApiClientError) {
    console.error("请求失败", error.status, error.code, error.message);
    return getUserErrorMessage(error, "操作失败，请稍后重试");
  }
  return getUserErrorMessage(error, "操作失败，请稍后重试");
}

function saveBlob(blob: Blob, filename: string) {
  const url = URL.createObjectURL(blob);
  const link = document.createElement("a");
  link.href = url;
  link.download = filename;
  document.body.appendChild(link);
  link.click();
  link.remove();
  URL.revokeObjectURL(url);
}

export function LearningReportsPage(props: Readonly<LearningReportsPageProps>) {
  const { user } = useAuth();
  const authorization = sessionAuthorizationKey(user);
  // 同一账号的学校范围也会变化。切换授权时丢弃页面选择和导出尝试。
  return <LearningReportWorkspace key={authorization} {...props} authorization={authorization} />;
}

function LearningReportWorkspace({ canRead, canExport, initialExamId = "", authorization }: Readonly<LearningReportsPageProps & { authorization: string }>) {
  const { message } = App.useApp();
  const client = useQueryClient();
  const scopeKey = ["learning-reports", authorization] as const;
  const catalog = useQuery({ ...reportReadOptions, queryKey: [...scopeKey, "catalog"], queryFn: ({ signal }) => listAllExams({}, signal) });
  const exams = catalog.isError ? [] : catalog.data?.exams ?? [];
  const routeVisit = useMemo(() => ({ initialExamId }), [initialExamId]);
  const [selection, setSelection] = useState<{ visit: typeof routeVisit; examId: string }>();
  const requestedExamId = selection?.visit === routeVisit ? selection.examId : initialExamId;
  const selectedExam = exams.find(exam => exam.id === requestedExamId) ?? exams[0];
  const selectedExamId = selectedExam?.id ?? "";
  // 目录有独立权限。失去报表权限时切换键，让旧报表请求和缓存都不再被观察。
  const reportExamId = canRead ? selectedExamId : "";
  const partsKey = [...scopeKey, "parts", reportExamId] as const;
  const options = { ...reportReadOptions, enabled: Boolean(reportExamId) };
  const overviewQuery = useQuery({ ...options, queryKey: [...partsKey, "overview"], queryFn: async ({ signal }) => (await getReportOverview(reportExamId, signal)).overview });
  const classesQuery = useQuery({ ...options, queryKey: [...partsKey, "classes"], queryFn: async ({ signal }) => (await listClassReports(reportExamId, signal)).classes });
  const questionsQuery = useQuery({ ...options, queryKey: [...partsKey, "questions"], queryFn: async ({ signal }) => (await listQuestionReports(reportExamId, signal)).questions });
  const qualityQuery = useQuery({ ...options, queryKey: [...partsKey, "quality"], queryFn: async ({ signal }) => (await getGradingQualityReport(reportExamId, signal)).grading_quality });
  const parts = { overview: overviewQuery, classes: classesQuery, questions: questionsQuery, quality: qualityQuery };
  // 四项读取使用同一报表权限和发布指针。权限拒绝或发布快照已不可读时，不能继续展示旧数据或下载。
  const partErrors = Object.values(parts).map(part => part.error);
  const denied = partErrors.some(error => error instanceof ApiClientError && [401, 403].includes(error.status));
  const releaseUnavailable = partErrors.some(error => error instanceof ApiClientError && error.status === 404 && error.code === "report_resource_not_found");
  const canShowReports = canRead && !denied && !releaseUnavailable;
  const overview = canShowReports ? overviewQuery.data : undefined;
  const classReports = (canShowReports ? classesQuery.data : undefined) ?? emptyClassReports;
  const questions = (canShowReports ? questionsQuery.data : undefined) ?? emptyQuestions;
  const quality = canShowReports ? qualityQuery.data : undefined;
  const loadingExams = catalog.isPending || catalog.isFetching;
  const loadingReports = Boolean(reportExamId) && canShowReports && Object.values(parts).some(part => part.isPending || part.isFetching);
  // 目录返回后才会读取所选考试；没有读取权限时允许路由直接显示权限提示。
  usePageLoading(canShowReports && (loadingExams || loadingReports));
  const error = catalog.isError ? formatError(catalog.error) : null;
  const reportErrors = canRead && !denied ? Object.entries(parts).flatMap(([part, query]) => query.isError ? [[part as ReportPart, formatError(query.error)] as const] : []) : [];
  const [exporting, setExporting] = useState(false);
  const [lastExport, setLastExport] = useState<{ filename?: string; watermark?: string } | null>(null);
  const exportScopeRef = useRef<{ examId: string; controller?: AbortController; attempt?: AsyncExportAttempt } | null>(null);
  const [view, setView] = useState<"overview" | "questions" | "classes" | "quality">("overview");
  const [classMetric, setClassMetric] = useState<ClassMetric>("average");
  const [optionQuestionId, setOptionQuestionId] = useState("first-four");
  const examVisit = useMemo(() => ({ selectedExamId, canRead }), [selectedExamId, canRead]);
  const activeVisit = useRef<typeof examVisit | null>(null);
  useLayoutEffect(() => {
    activeVisit.current = examVisit;
    return () => { activeVisit.current = null; };
  }, [examVisit]);

  const isEmptyReport = Boolean(overview?.empty?.empty);
  const canExportReport = canShowReports && canExport && Boolean(selectedExamId) && Boolean(overview) && !isEmptyReport;

  const classComparisonData = useMemo(() => {
    const source: ClassComparison[] =
      overview?.class_comparisons?.length
        ? overview.class_comparisons
        : classReports.map((item) => ({
            class_id: item.class_id,
            class_name: item.class_name,
            student_count: item.student_count,
            average: item.stats.average,
            median: item.stats.median,
            pass_rate: item.stats.pass_rate,
            excellent_rate: item.stats.excellent_rate
          }));
    return source.map((item) => ({
      name: item.class_name || item.class_id,
      average: item.average,
      median: item.median,
      passRate: percentValue(item.pass_rate),
      excellentRate: percentValue(item.excellent_rate),
      studentCount: item.student_count
    }));
  }, [classReports, overview]);

  const distributionData = useMemo(
    () =>
      (overview?.stats.distribution ?? []).map((item) => ({
        name: item.label,
        count: item.count,
        range: `${item.min}-${item.max}`
      })),
    [overview]
  );

  const questionScoreData = useMemo(
    () =>
      questions.map((item) => ({
        name: item.question_no,
        scoreRate: percentValue(item.score_rate),
        correctRate: percentValue(item.correct_rate),
        discrimination: item.discrimination
      })),
    [questions]
  );

  const knowledgeData = useMemo(() => aggregateKnowledge(classReports), [classReports]);
  const errorRows = useMemo(() => flattenErrors(questions, classReports), [classReports, questions]);
  const allObjectiveQuestions = useMemo(() => questions.filter((item) => (item.option_distribution?.length ?? 0) > 0), [questions]);
  const objectiveQuestions = useMemo(() => {
    if (optionQuestionId === "all") return allObjectiveQuestions;
    if (optionQuestionId === "first-four") return allObjectiveQuestions.slice(0, 4);
    return allObjectiveQuestions.filter(item => item.question_id === optionQuestionId);
  }, [allObjectiveQuestions, optionQuestionId]);
  // biome-ignore lint/correctness/useExhaustiveDependencies: 换考试重置选项分析范围，不能沿用上一场的题目 ID。
  useEffect(() => { setOptionQuestionId("first-four"); }, [selectedExamId]);

  // 样本不足时隐藏该指标；缺少统计依据不能显示成真实的 0%，否则会误导学习判断。
  const qualityData = useMemo(() => {
    if (!quality) {
      return [];
    }
    return [
      { name: "AI采纳", value: quality.ai_adoption_rate.available ? percentValue(quality.ai_adoption_rate.value) : 0, available: quality.ai_adoption_rate.available },
      {
        name: "人工改分",
        value: quality.human_modification_rate.available ? percentValue(quality.human_modification_rate.value) : 0,
        available: quality.human_modification_rate.available
      },
      { name: "识别失败", value: quality.ocr_failure_rate.available ? percentValue(quality.ocr_failure_rate.value) : 0, available: quality.ocr_failure_rate.available }
    ].filter((item) => item.available);
  }, [quality]);

  const questionColumns = useMemo<TableColumnsType<QuestionAnalysis>>(
    () => [
      { title: "题号", dataIndex: "question_no", width: 80 },
      {
        title: "题型",
        dataIndex: "question_type",
        width: 110,
        render: (value: string) => <span title={value}>{questionTypeLabels[value] ?? "其他题型"}</span>
      },
      { title: "得分率", dataIndex: "score_rate", width: 90, render: (value: number) => formatPercent(value) },
      { title: "区分度", dataIndex: "discrimination", width: 90, render: (value: number) => formatScore(value) },
      {
        title: "知识点",
        dataIndex: "knowledge_points",
        render: (value: string[]) => (value?.length ? value.map((item) => <Tag key={item}>{item}</Tag>) : <span className="muted">未标注</span>)
      }
    ],
    []
  );

  const classColumns = useMemo<TableColumnsType<ClassReport>>(
    () => [
      { title: "班级", dataIndex: "class_name" },
      { title: "人数", dataIndex: "student_count", width: 80 },
      { title: "平均分", dataIndex: ["stats", "average"], width: 90, render: (value: number) => formatScore(value) },
      { title: "中位数", dataIndex: ["stats", "median"], width: 90, render: (value: number) => formatScore(value) },
      { title: "及格率", dataIndex: ["stats", "pass_rate"], width: 90, render: (value: number) => formatPercent(value) },
      { title: "优秀率", dataIndex: ["stats", "excellent_rate"], width: 90, render: (value: number) => formatPercent(value) }
    ],
    []
  );

  const errorColumns = useMemo<TableColumnsType<ErrorRow>>(
    () => [
      { title: "题号", dataIndex: "question_no", width: 80 },
      { title: "来源", dataIndex: "source", width: 110 },
      { title: "错误线索", dataIndex: "text" },
      { title: "次数", dataIndex: "count", width: 80 },
      { title: "得分率", dataIndex: "score_rate", width: 90, render: (value?: number) => formatPercent(value) }
    ],
    []
  );

  useLayoutEffect(() => {
    // 权限或考试改变时立即取消本地下载等待。后台已受理的任务仍由服务端继续处理。
    const resetExport = () => {
      exportScopeRef.current?.controller?.abort();
      exportScopeRef.current = canShowReports && canExport && selectedExamId ? { examId: selectedExamId } : null;
      setExporting(false);
      setLastExport(null);
    };
    resetExport();
    window.addEventListener("business-command-scope-changed", resetExport);
    return () => {
      exportScopeRef.current?.controller?.abort();
      exportScopeRef.current = null;
      window.removeEventListener("business-command-scope-changed", resetExport);
    };
  }, [canExport, canShowReports, selectedExamId]);

  const refresh = async () => {
    const updated = await catalog.refetch();
    // 目录刷新尚未返回时可以换考，旧操作不能抢占新考试的请求，即使用户后来返回原考试。
    if (!reportExamId || activeVisit.current !== examVisit || updated.isError || !updated.data?.exams.some(exam => exam.id === reportExamId)) {
      return;
    }
    const filters = { queryKey: partsKey, type: "active" as const };
    if (denied || releaseUnavailable) await client.resetQueries(filters);
    else await client.refetchQueries(filters);
  };

  const exportReport = async () => {
    const scope = exportScopeRef.current;
    if (!canExportReport || !scope || scope.examId !== selectedExamId || scope.controller) return;
    const session = getBusinessCommandSession();
    const controller = new AbortController();
    scope.controller = controller;
    scope.attempt ??= { idempotencyKey: crypto.randomUUID() };
    const isCurrent = () => scope === exportScopeRef.current && session === getBusinessCommandSession() &&
      activeVisit.current === examVisit && !controller.signal.aborted;
    setExporting(true);
    try {
      const result = await exportLearningReportAsync(scope.examId, scope.attempt, controller.signal);
      if (!isCurrent()) return;
      const filename = result.filename ?? `exam-${scope.examId}-report.csv`;
      saveBlob(result.blob, filename);
      scope.attempt = undefined;
      setLastExport({ filename, watermark: result.watermark });
      message.success(`学情报告已导出（文件：${filename}）`);
    } catch (currentError) {
      if (!isCurrent()) return;
      if (currentError instanceof AsyncExportTerminalError) scope.attempt = undefined;
      message.error(formatError(currentError));
    } finally {
      scope.controller = undefined;
      if (isCurrent()) setExporting(false);
    }
  };

  const stats = overview?.stats;
  const kpis = [
    { label: "参考人数", value: overview ? String(overview.student_count) : "-" },
    { label: "平均分", value: formatScore(stats?.average) },
    { label: "最高分", value: formatScore(stats?.highest) },
    { label: "最低分", value: formatScore(stats?.lowest) },
    { label: "及格率", value: formatPercent(stats?.pass_rate) },
    { label: "优秀率", value: formatPercent(stats?.excellent_rate) }
  ];

  return (
    <div className="reports-shell">
      <section className="reports-topbar">
        <div>
          <Space align="center" wrap>
            <h1>学情报告</h1>
          </Space>
          <p>先看整体成绩，再定位低分题、薄弱知识点和班级差异。</p>
        </div>
        <Space wrap>
          <Select
            className="reports-exam-select"
            placeholder="选择考试"
            value={selectedExamId || undefined}
            options={exams.map((exam) => ({ value: exam.id, label: `${exam.name} · ${examSubjectLabel(exam.subject)}` }))}
            loading={loadingExams}
            onChange={(examId) => setSelection({ visit: routeVisit, examId })}
          />
          <Button icon={<RefreshCw size={16} />} onClick={refresh} loading={loadingExams || loadingReports}>
            刷新
          </Button>
          <Button type="primary" icon={<Download size={16} />} disabled={!canExportReport} loading={exporting} onClick={exportReport}>
            导出本场学情报告 CSV
          </Button>
        </Space>
      </section>

      {lastExport?.watermark ? <p className="muted reports-watermark-note">最近导出水印编号：{lastExport.watermark}</p> : null}

      <LearningReportNotices canRead={canRead && !denied} error={error} empty={overview?.empty} onRetry={refresh} />
      {reportErrors.map(([part, failure]) => <Alert key={part} type="warning" showIcon title={`${reportPartLabels[part]}暂时无法更新`} description={<><p>{failure}</p><p>{releaseUnavailable ? "当前发布快照暂不可读，请刷新后重试。" : "本次结果尚未取得；本区域已有结果可能已过时。"}</p></>} action={<Button loading={loadingReports} onClick={() => void (releaseUnavailable ? refresh() : parts[part].refetch())}>重试{reportPartLabels[part]}</Button>} />)}

      <div className="reports-view-nav"><Segmented aria-label="报告视图" value={view} options={[{ value: "overview", label: "总览" }, { value: "questions", label: "题目" }, { value: "classes", label: "班级" }, { value: "quality", label: "阅卷质量" }]} onChange={(next) => setView(next as typeof view)} /></div>
      {view === "overview" ? <section className="reports-kpi-strip">
        {kpis.map((item) => (
          <div key={item.label}>
            <span>{item.label}</span>
            <strong>{item.value}</strong>
          </div>
        ))}
      </section> : null}

      {loadingReports ? (
        <LoadingState label="正在读取学情报告" />
      ) : (
        <section className="reports-grid" data-view={view}>
          <ChartPanel className="reports-wide reports-view-overview" title="分数分布" description={selectedExam ? selectedExam.name : "未选择考试"} empty={distributionData.length === 0} emptyTitle="暂无分数分布">
            <ResponsiveContainer width="100%" height={260}>
              <BarChart data={distributionData}>
                <CartesianGrid strokeDasharray="3 3" vertical={false} />
                <XAxis dataKey="name" />
                <YAxis allowDecimals={false} />
                <ChartTooltip />
                <Bar dataKey="count" name="人数" fill={chartBlue} radius={[4, 4, 0, 0]} />
              </BarChart>
            </ResponsiveContainer>
          </ChartPanel>

          {renderClassComparisonChart(classMetric, classComparisonData, setClassMetric)}

          <ChartPanel className="reports-view-overview reports-view-questions" title="题目得分率" description="得分率越高，整体作答越容易；正确率按获得该题满分的答卷统计。" empty={questionScoreData.length === 0} emptyTitle="暂无题目得分率">
            <ResponsiveContainer width="100%" height={260}>
              <LineChart data={questionScoreData}>
                <CartesianGrid strokeDasharray="3 3" vertical={false} />
                <XAxis dataKey="name" />
                <YAxis domain={[0, 100]} />
                <ChartTooltip />
                <Line type="monotone" dataKey="scoreRate" name="得分率%" stroke={chartBlue} strokeWidth={2} dot={{ r: 3 }} />
                <Line type="monotone" dataKey="correctRate" name="正确率%" stroke={chartGreen} strokeWidth={2} dot={{ r: 3 }} />
              </LineChart>
            </ResponsiveContainer>
          </ChartPanel>

          <ChartPanel className="reports-view-overview" title="知识点掌握率" description="各班薄弱知识点汇总，掌握率最低的排在前面。" empty={knowledgeData.length === 0} emptyTitle="暂无知识点数据">
            <ResponsiveContainer width="100%" height={260}>
              <BarChart data={knowledgeData.map((item) => ({ name: item.knowledge_point, mastery: percentValue(item.mastery_rate), questions: item.question_count }))}>
                <CartesianGrid strokeDasharray="3 3" vertical={false} />
                <XAxis dataKey="name" interval={0} tick={{ fontSize: 11 }} />
                <YAxis domain={[0, 100]} />
                <ChartTooltip />
                <Bar dataKey="mastery" name="掌握率%" fill={chartCyan} radius={[4, 4, 0, 0]} />
              </BarChart>
            </ResponsiveContainer>
          </ChartPanel>

          <section className="reports-panel reports-wide grading-quality-report-panel reports-view-quality">
            <div className="panel-head">
              <div>
                <h2>阅卷质量分析</h2>
                <p>基于本次阅卷过程统计，数据不足的指标不显示。</p>
              </div>
            </div>
            {!quality && qualityQuery.isError ? <p>阅卷质量尚未读取成功，请使用上方重试入口。</p> : !quality ? (
              <EmptyState title="暂无阅卷质量" description="暂无阅卷质量数据。" />
            ) : (
              <>
                <div className="reports-quality-strip">
                  <div>
                    <span>AI 采纳率</span>
                    <strong>{formatMetric(quality.ai_adoption_rate)}</strong>
                    <small>{quality.ai_adoption_rate.available ? `${metricDetail(quality.ai_adoption_rate)} 份已记录选择` : "暂无可核实的教师采纳记录"}</small>
                  </div>
                  <div>
                    <span>人工改分率</span>
                    <strong>{formatMetric(quality.human_modification_rate)}</strong>
                    <small>{metricDetail(quality.human_modification_rate)}</small>
                  </div>
                  <div>
                    <span>平均双评分差</span>
                    <strong>{formatMetric(quality.average_double_mark_diff, "score")}</strong>
                    <small>{metricDetail(quality.average_double_mark_diff)}</small>
                  </div>
                  <div>
                    <span>仲裁数量</span>
                    <strong>{quality.arbitration_count}</strong>
                    <small>共 {quality.double_mark_session_count} 份双评试卷</small>
                  </div>
                  <div>
                    <span>识别失败率</span>
                    <strong>{formatMetric(quality.ocr_failure_rate)}</strong>
                    <small>{metricDetail(quality.ocr_failure_rate)}</small>
                  </div>
                </div>
                {qualityData.length === 0 ? (
                  <EmptyState title="暂无法绘制质量图表" description="阅卷数据样本不足，指标暂不展示。" />
                ) : (
                  <div className="reports-chart compact">
                    <ResponsiveContainer width="100%" height={180}>
                      <BarChart data={qualityData}>
                        <CartesianGrid strokeDasharray="3 3" vertical={false} />
                        <XAxis dataKey="name" />
                        <YAxis domain={[0, 100]} />
                        <ChartTooltip />
                        <Bar dataKey="value" name="比例%" fill={chartAmber} radius={[4, 4, 0, 0]} />
                      </BarChart>
                    </ResponsiveContainer>
                  </div>
                )}
              </>
            )}
          </section>

          <ChartPanel className="reports-view-questions" title="题目区分度" description="区分度为总分高低两组的本题得分率之差，范围 -1 至 1；负值表示低分组在本题得分率更高，需结合题目与样本复核。" empty={questionScoreData.length === 0} emptyTitle="暂无题目质量">
            <ResponsiveContainer width="100%" height={260}>
              <LineChart data={questionScoreData}>
                <CartesianGrid strokeDasharray="3 3" vertical={false} />
                <XAxis dataKey="name" />
                <YAxis domain={[-1, 1]} />
                <ChartTooltip />
                <Line type="monotone" dataKey="discrimination" name="区分度" stroke={chartRed} strokeWidth={2} dot={{ r: 3 }} />
              </LineChart>
            </ResponsiveContainer>
          </ChartPanel>

          <section className="reports-panel reports-view-questions">
            <div className="panel-head">
              <div>
                <h2>客观题选项分布</h2>
                <p>统计客观题各选项的作答人数。当前显示 {objectiveQuestions.length} / {allObjectiveQuestions.length} 题。</p>
              </div>
              <Select aria-label="选项分布题目范围" showSearch optionFilterProp="label" style={{ minWidth: 220 }} value={optionQuestionId} onChange={setOptionQuestionId} options={[{ value: "first-four", label: "前 4 道客观题" }, { value: "all", label: `全部 ${allObjectiveQuestions.length} 道客观题` }, ...allObjectiveQuestions.map(item => ({ value: item.question_id, label: `第 ${item.question_no} 题` }))]} />
            </div>
            {objectiveQuestions.length === 0 ? (
              <EmptyState title="暂无选项分布" description="该考试没有客观题或选项作答数据。" />
            ) : (
              <div className="reports-option-list">
                {objectiveQuestions.map((question) => {
                  const total = (question.option_distribution ?? []).reduce((sum, item) => sum + item.count, 0);
                  return (
                    <div className="reports-option-block" key={question.question_id}>
                      <div>
                        <strong>{question.question_no}</strong>
                        <span title={question.question_type}>{questionTypeLabels[question.question_type] ?? "其他题型"}</span>
                      </div>
                      {(question.option_distribution ?? []).map((item) => (
                        <div className="reports-option-row" key={`${question.question_id}-${item.option}`}>
                          <span>{item.option}</span>
                          <div>
                            <i style={{ width: `${total > 0 ? (item.count / total) * 100 : 0}%` }} />
                          </div>
                          <em>{item.count}</em>
                        </div>
                      ))}
                    </div>
                  );
                })}
              </div>
            )}
          </section>

          <section className="reports-panel reports-wide reports-view-questions">
            <div className="panel-head">
              <div>
                <h2>题目明细</h2>
                <p>{questions.length} 道题目分析</p>
              </div>
            </div>
            <ResponsiveTable
              className="dense-data-table"
              rowKey="question_id"
              size="small"
              columns={questionColumns}
              dataSource={questions}
              pagination={{ pageSize: 6 }}
              locale={{ emptyText: <EmptyState title="暂无题目明细" description="暂无题目分析数据。" /> }}
            />
          </section>

          <section className="reports-panel reports-view-classes">
            <div className="panel-head">
              <div>
                <h2>班级明细</h2>
                <p>{classReports.length} 个班级报告</p>
              </div>
            </div>
            <ResponsiveTable
              className="dense-data-table"
              rowKey="class_id"
              size="small"
              columns={classColumns}
              dataSource={classReports}
              pagination={false}
              locale={{ emptyText: <EmptyState title="暂无班级明细" description="暂无班级报告数据。" /> }}
            />
          </section>

          <section className="reports-panel reports-view-overview">
            <div className="panel-head">
              <div>
                <h2>高频错误</h2>
                <p>来自题目错误线索或班级高频错题。</p>
              </div>
            </div>
            <ResponsiveTable
              className="dense-data-table"
              rowKey="key"
              size="small"
              columns={errorColumns}
              dataSource={errorRows}
              pagination={false}
              locale={{ emptyText: <EmptyState title="暂无高频错误" description="暂无高频错误数据。" /> }}
            />
          </section>
        </section>
      )}
    </div>
  );
}
