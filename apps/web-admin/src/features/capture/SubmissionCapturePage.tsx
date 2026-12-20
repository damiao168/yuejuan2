import { useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import { useInfiniteQuery, useQuery, useQueryClient, type InfiniteData } from "@tanstack/react-query";
import {
  Alert,
  App,
  Button,
  Drawer,
  Input,
  Select,
  Space,
} from "antd";
import {
  FileUp,
  RefreshCw,
  Search,
} from "lucide-react";
import { downloadFileBlob, uploadFile } from "../../api/files";
import { listExams } from "../../api/exams";
import { ApiClientError } from "../../api/client";
import { useAuth } from "../../auth/AuthContext";
import { sessionAuthorizationKey } from "../../auth/session";
import {
  getSubmission,
  listOcrTasks,
  replaceSubmissionPage,
  type Submission,
  type SubmissionPage
} from "../../api/submissions";
import { ProcessingOperationsPanel } from "./processing/ProcessingOperationsPanel";
import { FilterBar, PageHeader } from "@edugrade/ui";
import { hashQueryParam } from "../../router/query";
import { ExclusiveCommandGate, LatestRequestGate, runCaptureCommand } from "./captureWorkflow";
import { captureSubmissionColumns, capturePageColumns, captureOcrTaskColumns } from "./submissionColumns";
import { SubmissionCaptureSummary } from "./SubmissionCaptureSummary";
import {
  qualityFilterOptions,
  formatError,
  processingState,
  derivedIssues,
  matchesQualityFilter,
  type Filters
} from "./submissionPresentation";
import {
  buildSubmissionView,
  loadCapturePage,
  loadNextCapturePage,
  type CapturePage,
  type SubmissionView
} from "./captureQueries";
import {
  CaptureRecords,
  SubmissionOcrDetails,
  SubmissionPageDetails,
  type OcrDrawerState,
  type PreviewState,
} from "./SubmissionCaptureViews";

type SubmissionCaptureProps = Readonly<{
  canManage: boolean;
  canManageProcessing?: boolean;
  canReadStudentNames: boolean;
  initialExamId?: string;
  onNavigate?: (path: string) => void;
}>;

const readOptions = { staleTime: 0, gcTime: 0, retry: false, refetchOnWindowFocus: false, refetchOnReconnect: false } as const;

export function SubmissionCapturePage(props: SubmissionCaptureProps) {
  const { user } = useAuth();
  const authorization = sessionAuthorizationKey(user);
  // 学校范围随会话授权变化。重建本页才能同时清除旧抽屉、命令回执和本地预览。
  return <SubmissionCaptureWorkspace key={authorization} {...props} authorization={authorization} />;
}

function SubmissionCaptureWorkspace({
  canManage,
  canManageProcessing = canManage,
  canReadStudentNames,
  initialExamId = "",
  onNavigate,
  authorization
}: SubmissionCaptureProps & { authorization: string }) {
  const { message } = App.useApp();
  const client = useQueryClient();
  const canWrite = canManage;
  const [filters, setFilters] = useState<Filters>(() => {
    const issue = hashQueryParam("issue");
    return { search: "", quality: "all", issue: ["failed", "unmatched", "quality"].includes(issue) ? issue as Filters["issue"] : "all" };
  });
  const [selection, setSelection] = useState<{ routeExamId: string; examId: string }>();
  const examQuery = useQuery({
    ...readOptions,
    queryKey: ["submission-capture", authorization, "catalog"],
    queryFn: ({ signal }) => listExams({}, signal),
  });
  const exams = examQuery.isError ? [] : examQuery.data?.exams ?? [];
  const intendedExamId = selection?.routeExamId === initialExamId ? selection.examId : initialExamId;
  const selectedExam = exams.find(exam => exam.id === intendedExamId) ?? exams[0];
  const selectedExamId = selectedExam?.id ?? "";
  const captureKey = ["submission-capture", authorization, "list", selectedExamId, canReadStudentNames] as const;
  const capture = useInfiniteQuery({
    ...readOptions,
    queryKey: captureKey,
    enabled: Boolean(selectedExamId) && !examQuery.isFetching,
    initialPageParam: "",
    queryFn: ({ pageParam, signal }) => pageParam
      ? loadNextCapturePage(selectedExamId, pageParam, canReadStudentNames, undefined, signal)
      : loadCapturePage(selectedExamId, canReadStudentNames, undefined, signal),
    getNextPageParam: (last, _pages, _param, used) => last.hasMore && last.nextCursor && !used.includes(last.nextCursor) ? last.nextCursor : undefined,
  });
  const accessDenied = capture.error instanceof ApiClientError && [401, 403].includes(capture.error.status);
  const captureError = capture.isError && (!capture.isFetchNextPageError || accessDenied) ? formatError(capture.error) : null;
  const { rows, studentById } = useMemo(() => {
    const bySubmission = new Map<string, SubmissionView>();
    const byStudent = new Map<string, CapturePage["students"][number]>();
    for (const page of captureError ? [] : capture.data?.pages ?? []) {
      page.rows.forEach(row => bySubmission.set(row.submission.id, row));
      page.students.forEach(student => byStudent.set(student.id, student));
    }
    return { rows: [...bySubmission.values()], studentById: byStudent };
  }, [capture.data, captureError]);
  const loading = examQuery.isPending || examQuery.isFetching;
  const captureLoading = Boolean(selectedExamId) && (capture.isPending || (capture.isFetching && !capture.isFetchingNextPage));
  const error = examQuery.isError ? formatError(examQuery.error) : null;
  const studentLookupError = !captureError && capture.data?.pages[0]?.studentLookupError;
  const captureScope = JSON.stringify([selectedExamId, canReadStudentNames, Boolean(captureError)]);
  // 往返同一考试仍是一次新操作。令牌只在本次进入和对应权限保持不变时有效。
  const viewContext = useMemo(() => ({ scope: captureScope }), [captureScope]);
  const writeContext = useMemo(() => ({ viewContext, canWrite }), [viewContext, canWrite]);
  const committed = useRef<{ view: typeof viewContext; write: typeof writeContext } | null>(null);
  useLayoutEffect(() => {
    committed.current = { view: viewContext, write: writeContext };
    return () => { committed.current = null; };
  }, [viewContext, writeContext]);
  const [action, setAction] = useState<{ context: typeof writeContext; key: string } | null>(null);
  const actioning = action?.context === writeContext ? action.key : null;
  const [pageDrawer, setPageDrawer] = useState<SubmissionView | null>(null);
  const [preview, setPreview] = useState<PreviewState | null>(null);
  const [previewLoading, setPreviewLoading] = useState(false);
  const [ocrDrawer, setOcrDrawer] = useState<OcrDrawerState | null>(null);
  // 同一事件的第二次点击可能先于抽屉重绘。记录正在打开的答卷，避免重复取消并发出同一个读取。
  const pageDetailId = useRef<string | null>(null);
  const ocrDetailId = useRef<string | null>(null);
  // 查询缓存管理服务端状态；请求代次只约束抽屉与预览的回填时序。
  const pageRequestRef = useRef(new LatestRequestGate());
  const ocrRequestRef = useRef(new LatestRequestGate());
  const previewRequestRef = useRef(new LatestRequestGate());
  const commandGateRef = useRef(new ExclusiveCommandGate());
  const previousScope = useRef(captureScope);
  useLayoutEffect(() => {
    if (previousScope.current !== captureScope) {
      previousScope.current = captureScope;
      setPageDrawer(null);
      setOcrDrawer(null);
      setPreview(null);
      setPreviewLoading(false);
    }
    return () => {
      pageRequestRef.current.invalidate();
      ocrRequestRef.current.invalidate();
      previewRequestRef.current.invalidate();
      pageDetailId.current = null;
      ocrDetailId.current = null;
      void client.cancelQueries({ queryKey: ["submission-capture", authorization, "detail", captureScope] });
    };
  }, [authorization, captureScope, client]);

  const loadExams = async () => { await examQuery.refetch(); };

  const loadCaptureData = async (examId: string) => {
    if (examId && examId === selectedExamId) await client.resetQueries({ queryKey: captureKey, exact: true });
  };

  const loadMoreSubmissions = async () => {
    if (!capture.hasNextPage || capture.isFetching) return;
    const result = await capture.fetchNextPage({ cancelRefetch: false });
    if (committed.current?.view === viewContext && result.isFetchNextPageError) message.error(formatError(result.error));
  };

  const detailKey = (kind: "pages" | "ocr" | "replace") => ["submission-capture", authorization, "detail", captureScope, kind] as const;
  const readDetail = (kind: "pages" | "ocr", submission: Submission) => client.fetchQuery({
    ...readOptions,
    queryKey: [...detailKey(kind), submission.id],
    queryFn: ({ signal }) => buildSubmissionView(submission, formatError, undefined, signal)
  });

  const replaceRow = (view: SubmissionView) => {
    if (client.getQueryState(captureKey)?.status !== "success") return;
    client.setQueryData<InfiniteData<CapturePage, string>>(captureKey, existing => existing && ({
      ...existing,
      pages: existing.pages.map(page => ({
        ...page,
        rows: page.rows.map(row => row.submission.id === view.submission.id && row.submission.revision <= view.submission.revision ? view : row)
      }))
    }));
  };

  useEffect(() => {
    return () => {
      if (preview?.url) {
        URL.revokeObjectURL(preview.url);
      }
    };
  }, [preview?.url]);

  const refreshSingle = async (submissionId: string) => {
    if (committed.current?.write !== writeContext) return;
    const view = await client.fetchQuery({
      ...readOptions,
      queryKey: [...detailKey("replace"), submissionId],
      queryFn: async ({ signal }) => {
        const { submission } = await getSubmission(submissionId, signal);
        if (submission.id !== submissionId || submission.exam_id !== selectedExamId) throw new Error("返回的答卷与当前考试不一致，请刷新后重试。");
        return buildSubmissionView(submission, formatError, undefined, signal);
      }
    });
    if (committed.current?.write !== writeContext) return;
    replaceRow(view);
    setPageDrawer((current) => current?.submission.id === submissionId && current.submission.revision <= view.submission.revision ? view : current);
    setOcrDrawer((current) => current?.row.submission.id === submissionId && current.row.submission.revision <= view.submission.revision ? { ...current, row: view } : current);
  };

  const filteredRows = useMemo(() => {
    const keyword = filters.search.trim().toLowerCase();
    return rows.filter((row) => {
      const student = row.submission.student_id ? studentById.get(row.submission.student_id) : undefined;
      const keywordMatched =
        !keyword ||
        row.submission.id.toLowerCase().includes(keyword) ||
        (row.submission.candidate_no ?? "").toLowerCase().includes(keyword) ||
        (student?.name ?? "").toLowerCase().includes(keyword) ||
        (student?.student_no ?? "").toLowerCase().includes(keyword);
      const issueMatched =
        filters.issue === "all"
        || (filters.issue === "failed" && processingState(row) === "failed")
        || (filters.issue === "unmatched" && !row.submission.student_id)
        || (filters.issue === "quality" && derivedIssues(row).length > 0);
      return keywordMatched && issueMatched && matchesQualityFilter(row, filters.quality);
    });
  }, [filters.issue, filters.quality, filters.search, rows, studentById]);

  const summary = useMemo(() => {
    const states = rows.map(processingState);
    return {
      total: rows.length,
      pending: states.filter((state) => state === "pending").length,
      processing: states.filter((state) => state === "processing").length,
      completed: states.filter((state) => state === "completed").length,
      failed: states.filter((state) => state === "failed").length
    };
  }, [rows]);

  const studentName = (submission: Submission) => {
    if (!submission.student_id) {
      return "未关联学生";
    }
    if (!canReadStudentNames) {
      return "无姓名权限";
    }
    return studentById.get(submission.student_id)?.name ?? "已关联（姓名未加载）";
  };

  const runAction = async (key: string, action: () => Promise<void>, successText: string, reload?: () => Promise<void>) => {
    const actionState = { context: writeContext, key };
    try {
      const result = await runCaptureCommand({
        key, gate: commandGateRef.current, command: action, reload,
        onStart: () => setAction(actionState), onSettled: () => setAction((current) => current === actionState ? null : current)
      });
      if (result === "completed" && committed.current?.write === writeContext) message.success(successText);
    } catch (currentError) {
      if (committed.current?.write === writeContext) message.error(formatError(currentError));
    }
  };

  const openPages = async (row: SubmissionView) => {
    if (pageDetailId.current === row.submission.id) return;
    pageDetailId.current = row.submission.id;
    void client.cancelQueries({ queryKey: detailKey("pages") });
    const request = pageRequestRef.current.begin();
    previewRequestRef.current.invalidate();
    setPreviewLoading(false);
    setPageDrawer(row);
    setPreview(null);
    if (row.pages.length === 0 && row.submission.actual_page_count > 0) {
      const isCurrent = () => pageRequestRef.current.isCurrent(request) && committed.current?.view === viewContext;
      try {
        const detailed = await readDetail("pages", row.submission);
        if (!isCurrent()) return;
        replaceRow(detailed);
        setPageDrawer(detailed);
      } catch (error) {
        if (isCurrent()) setPageDrawer({ ...row, detailError: formatError(error) });
      }
    }
  };

  const previewPage = async (page: SubmissionPage) => {
    const requestId = previewRequestRef.current.begin();
    setPreviewLoading(true);
    try {
      const file = await downloadFileBlob(page.file_asset_id);
      if (!previewRequestRef.current.isCurrent(requestId)) return;
      setPreview((current) => {
        if (current?.url) {
          URL.revokeObjectURL(current.url);
        }
        return { url: URL.createObjectURL(file.blob), contentType: file.contentType, filename: file.filename };
      });
    } catch (currentError) {
      if (previewRequestRef.current.isCurrent(requestId)) message.error(formatError(currentError));
    } finally {
      if (previewRequestRef.current.isCurrent(requestId)) setPreviewLoading(false);
    }
  };

  const replacePage = async (page: SubmissionPage, file: File) => {
    if (!canWrite || committed.current?.write !== writeContext || !pageDrawer || !selectedExam) {
      message.error("请先选择答题卡");
      return;
    }
    await runAction(
      `replace-${page.id}`,
      async () => {
        const upload = await uploadFile(file, {
          owner_type: "submission",
          owner_id: pageDrawer.submission.id,
          school_id: selectedExam.school_id,
          exam_id: selectedExam.id,
          submission_id: pageDrawer.submission.id
        });
        // 文件上传与关联是两个请求。切校、换考或撤销写权限后，不能继续关联旧答卷。
        if (committed.current?.write !== writeContext) throw new Error("当前考试或权限已变化，请重新打开答卷后重试。");
        await replaceSubmissionPage(pageDrawer.submission.id, page.page_no, upload.file.id);
      },
      "页面已替换，请前往批次处理重新检查图片质量",
      () => refreshSingle(pageDrawer.submission.id)
    );
  };

  const openOcrDrawer = async (row: SubmissionView) => {
    if (ocrDetailId.current === row.submission.id) return;
    ocrDetailId.current = row.submission.id;
    void client.cancelQueries({ queryKey: detailKey("ocr") });
    const request = ocrRequestRef.current.begin();
    const isCurrent = () => ocrRequestRef.current.isCurrent(request) && committed.current?.view === viewContext;
    setOcrDrawer({ row, tasks: [], loading: true });
    try {
      const detailed = row.ocrTasks.length > 0 ? row : await readDetail("ocr", row.submission);
      // 关闭、切换答卷或考试都会作废旧请求，迟到的识别记录不能重新打开抽屉。
      if (!isCurrent()) return;
      replaceRow(detailed);
      setOcrDrawer({ row: detailed, tasks: detailed.ocrTasks, loading: false });
    } catch (currentError) {
      if (!isCurrent()) return;
      setOcrDrawer({ row, tasks: [], loading: false, error: formatError(currentError) });
    }
  };

  const loadMoreOcrTasks = async () => {
    const current = ocrDrawer;
    if (!current || current.loading || current.loadingMore || !current.row.ocrHasMore || !current.row.ocrNextCursor) return;
    const request = ocrRequestRef.current.begin();
    const isCurrent = () => ocrRequestRef.current.isCurrent(request) && committed.current?.view === viewContext;
    setOcrDrawer({ ...current, loadingMore: true });
    try {
      const result = await client.fetchQuery({
        ...readOptions,
        queryKey: [...detailKey("ocr"), current.row.submission.id, current.row.ocrNextCursor],
        queryFn: ({ signal }) => listOcrTasks(current.row.submission.id, { limit: 20, cursor: current.row.ocrNextCursor }, signal),
      });
      if (!isCurrent()) return;
      const byId = new Map(current.tasks.map((task) => [task.id, task]));
      for (const task of result.tasks) byId.set(task.id, task);
      const tasks = [...byId.values()];
      const row = { ...current.row, ocrTasks: tasks, ocrNextCursor: result.next_cursor, ocrHasMore: result.has_more };
      replaceRow(row);
      setOcrDrawer((latest) => {
        if (latest?.row.submission.id !== current.row.submission.id) return latest;
        return { ...latest, row, tasks, loadingMore: false };
      });
    } catch (currentError) {
      if (!isCurrent()) return;
      message.error(formatError(currentError));
      setOcrDrawer((latest) => latest ? { ...latest, loadingMore: false } : latest);
    }
  };

  const columns = captureSubmissionColumns({ studentName, openPages, openOcrDrawer });
  const pageColumns = capturePageColumns({ previewLoading, previewPage, replacePage, canWrite, actioning });
  const ocrTaskColumns = captureOcrTaskColumns();

  return (
    <div className="page-stack">
      <PageHeader
        title="历史答卷"
        description="查看既有答卷、原始页面与识别记录。新答卷统一从批次导入，由服务端检查完整性、图像质量、身份与模板。"
        actions={<Space wrap>
          <Button icon={<RefreshCw size={16} />} onClick={() => void loadCaptureData(selectedExamId)} loading={captureLoading}>
            刷新
          </Button>
          <Button type={canManageProcessing ? "primary" : "default"} icon={<FileUp size={16} />} disabled={!onNavigate || !selectedExam}
            onClick={() => { if (selectedExam) onNavigate?.(`/exams/${encodeURIComponent(selectedExam.id)}/capture`); }}>
            {canManageProcessing ? "前往批次导入与处理" : "查看本场采集批次"}
          </Button>
        </Space>}
      />

      {!canManageProcessing ? <Alert type="info" showIcon message="当前入口用于历史材料核对" description="你可以查看已授权材料；新增导入或继续处理需要采集权限，请联系学校采集负责人。" /> : null}

      {selectedExamId && canManageProcessing ? <ProcessingOperationsPanel key={selectedExamId} examId={selectedExamId} canManage={canManageProcessing} onNavigate={onNavigate} /> : null}

      {studentLookupError ? (
        <Alert type="info" showIcon message="学生姓名未完全加载" description="部分学生姓名暂时无法加载，不影响查看已授权答卷，稍后刷新重试即可。" />
      ) : null}

      <FilterBar>
        <div className="capture-toolbar">
          <Select
            className="exam-picker"
            placeholder="选择考试"
            value={selectedExamId || undefined}
            options={exams.map((exam) => ({ label: exam.name, value: exam.id }))}
            onChange={(examId) => setSelection({ routeExamId: initialExamId, examId })}
            loading={loading}
          />
          <Input
            className="toolbar-input"
            prefix={<Search size={16} />}
            placeholder="搜索学生或准考证号"
            value={filters.search}
            onChange={(event) => setFilters((current) => ({ ...current, search: event.target.value }))}
          />
          <Select
            className="toolbar-select"
            value={filters.quality}
            options={qualityFilterOptions}
            onChange={(value) => setFilters((current) => ({ ...current, quality: value, issue: "all" }))}
          />
        </div>
      </FilterBar>

      <SubmissionCaptureSummary summary={summary} />

      <CaptureRecords
        state={{ loading, error, exam: selectedExam, captureLoading, captureError }}
        table={{ rows, filteredRows, summary, columns, hasMoreSubmissions: Boolean(capture.hasNextPage), loadingMore: capture.isFetchingNextPage, loadMore: loadMoreSubmissions }}
        reloadExams={loadExams}
        reloadCapture={loadCaptureData}
      />

      <Drawer title="答题卡页面" open={Boolean(pageDrawer)} width={860} onClose={() => {
        pageDetailId.current = null;
        pageRequestRef.current.invalidate();
        void client.cancelQueries({ queryKey: detailKey("pages") });
        previewRequestRef.current.invalidate();
        setPreviewLoading(false);
        setPageDrawer(null);
        setPreview(null);
      }}>
        {pageDrawer ? (
          <SubmissionPageDetails row={pageDrawer} preview={preview} studentName={studentName} columns={pageColumns} />
        ) : null}
      </Drawer>

      <Drawer title="文字识别详情" open={Boolean(ocrDrawer)} width={920} onClose={() => {
        ocrDetailId.current = null;
        ocrRequestRef.current.invalidate();
        void client.cancelQueries({ queryKey: detailKey("ocr") });
        setOcrDrawer(null);
      }}>
        <SubmissionOcrDetails drawer={ocrDrawer} columns={ocrTaskColumns} loadMore={loadMoreOcrTasks} />
      </Drawer>
    </div>
  );
}
