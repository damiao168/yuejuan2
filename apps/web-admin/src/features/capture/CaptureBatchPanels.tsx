// 批次详情只负责展示；异步命令和当前批次校验仍由页面统一持有，避免面板切换改变操作范围。
import { Alert, Button, Empty, Progress, Select, Space, Tabs, Upload, type TableColumnsType, type UploadProps } from "antd";
import type { ReactNode } from "react";
import { FileUp, RefreshCw, ScanLine, SlidersHorizontal, Undo2, Workflow } from "lucide-react";
import type { CaptureBatchWorkbench, CaptureFile, CapturePage, CaptureUploadGroupStatus, ProcessingSummary } from "../../api/capture";
import { ErrorState, LoadingState } from "../../components/common/PageState";
import { ResponsiveTable } from "../../components/common/ResponsiveTable";
import { StatusTag } from "../../components/common/StatusTag";
import { ImageQualityWorkspace } from "./ImageQualityWorkspace";
import { MatchingWorkspace } from "./MatchingWorkspace";
import type { useCaptureBatchList } from "./useCaptureBatchList";
import type { useCaptureBatchDetail } from "./useCaptureBatchDetail";
import type { CaptureWindow, useCaptureBatchTabData } from "./useCaptureBatchTabData";
import type { captureSummary } from "./captureBatchSummary";
import { statusLabels, statusTone } from "./capturePresentation";
import { captureFileColumns, capturePageColumns, captureFileErrorLabel } from "./captureColumns";
import type { PendingCaptureUpload } from "./useCaptureUpload";

export function CaptureBatchListPanel({ batches, selectedId, setSelectedId, hasMoreBatches, loadingMoreBatches, loadMoreBatches, disabled }: Readonly<Pick<ReturnType<typeof useCaptureBatchList>, "batches" | "selectedId" | "setSelectedId" | "hasMoreBatches" | "loadingMoreBatches" | "loadMoreBatches"> & { disabled?: boolean }>) {
  return (
    <aside className="capture-batch-list">
      <div className="capture-pane-title">
        <strong>批次</strong>
        <span>{batches.length}</span>
      </div>
      {batches.map((batch) => (
        <button
          type="button"
          key={batch.id}
          disabled={disabled}
          className={batch.id === selectedId ? "capture-batch-row active" : "capture-batch-row"}
          onClick={() => setSelectedId(batch.id)}
        >
          <span>
            <strong>{batch.name}</strong>
            <small>{new Date(batch.created_at).toLocaleString("zh-CN", { hour12: false })}</small>
          </span>
          <StatusTag tone={statusTone(batch.status)}>{batch.status === "ready" ? "本批处理完成" : statusLabels[batch.status]}</StatusTag>
        </button>
      ))}
      {hasMoreBatches ? <Button block loading={loadingMoreBatches} onClick={() => void loadMoreBatches()}>加载更多批次</Button> : null}
    </aside>
  );
}

function CaptureProgress({ percent }: Readonly<{ percent: number | null }>) {
  if (percent === null) return null;
  return <div aria-label="页面处理完成进度"><small>页面处理完成进度</small><Progress percent={percent} size="small" /></div>;
}

function CaptureWindowNavigation({ label, window }: Readonly<{ label: string; window: CaptureWindow<unknown> }>) {
  return window.page > 1 || window.hasMore ? <Space aria-label={`${label}分页`} wrap>
    <Button size="small" onClick={window.previous} disabled={window.loading || window.page === 1} aria-label={`${label}上一页`}>上一页</Button>
    <span>第 {window.page} 页</span>
    <Button size="small" onClick={window.next} disabled={window.loading || !window.hasMore} aria-label={`${label}下一页`}>下一页</Button>
  </Space> : null;
}

function captureWindowState(window: CaptureWindow<unknown>, label: string) {
  if (window.error) return <ErrorState message={`${label}读取失败：${window.error}`} onRetry={() => void window.refresh()} />;
  if (!window.hasData) return <LoadingState label={`正在读取${label}`} />;
  return null;
}

function CaptureWindowContent({ label, window, children }: Readonly<{ label: string; window: CaptureWindow<unknown>; children: ReactNode }>) {
  return <section aria-label={label}>
    {captureWindowState(window, label) ?? children}
    <CaptureWindowNavigation label={label} window={window} />
  </section>;
}

function CaptureIssueQueue({ files, pages, pageColumns, actioning, batchCanManage, startProcessing, uploadRepair }: Readonly<{
  files: CaptureWindow<CaptureFile>;
  pages: CaptureWindow<CapturePage>;
  pageColumns: TableColumnsType<CapturePage>;
  actioning: boolean;
  batchCanManage: boolean;
  startProcessing: () => Promise<void>;
  uploadRepair: () => void;
}>) {
  if (files.hasData && pages.hasData && !files.error && !pages.error && !files.items.length && !pages.items.length && files.page === 1 && pages.page === 1) {
    return <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description="当前没有需要人工处理的页面" />;
  }
  return (
    <div className="capture-issue-queue">
      <CaptureWindowContent label="失败文件" window={files}>
        {files.items.map(file => <div className="capture-file-issue" key={file.id}>
          <div><strong>{file.original_name}</strong><span title={file.error_code || undefined}>文件处理失败：{captureFileErrorLabel(file.error_code)}</span></div>
          <Space><Button icon={<RefreshCw size={15} />} loading={actioning} disabled={!batchCanManage} onClick={() => void startProcessing()}>重试原文件</Button><Button icon={<FileUp size={15} />} disabled={!batchCanManage} onClick={uploadRepair}>上传修复文件</Button></Space>
        </div>)}
      </CaptureWindowContent>
      <CaptureWindowContent label="异常页面" window={pages}>
        {pages.items.length ? <ResponsiveTable className="dense-data-table" rowKey="id" columns={pageColumns} mobilePrimaryCount={pageColumns.length} dataSource={pages.items} pagination={false} size="small" /> : null}
      </CaptureWindowContent>
    </div>
  );
}

function pageProcessingLabel(complete: boolean, summary?: ProcessingSummary) {
  if (complete) return "已完成版面对齐与题目切分";
  if (summary) return `已完成 ${summary.ready_pages} 页 · 需人工处理 ${summary.blocked_pages} 页 · 处理中 ${summary.pending_pages} 页`;
  return "等待版面对齐或人工确认";
}

type CaptureTabData = ReturnType<typeof useCaptureBatchTabData>;

function CaptureProcessingList({ tabData, actioning, batchCanManage, resolveRegistration, setCorrectionRunId, startPageProcessing }: Readonly<{
  tabData: CaptureTabData;
  actioning: boolean;
  batchCanManage: boolean;
  resolveRegistration: (runId: string, action: "confirm" | "retry") => Promise<void>;
  setCorrectionRunId: (runId: string | undefined) => void;
  startPageProcessing: (submissionId: string) => Promise<void>;
}>) {
  const { submissions, selectedSubmissionId, selectSubmission, processing } = tabData;
  return (
    <CaptureWindowContent label="答卷处理列表" window={submissions}>
    {submissions.items.length === 0 ? <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description="当前没有答卷可处理" /> : null}
    <div className="capture-processing-list">
      {submissions.items.map(({ submission_id: submissionId, page_count: pages, ready_page_count: readyPages, grouping_blocked: groupingBlocked }, index) => {
        const complete = pages > 0 && readyPages === pages;
        const expanded = selectedSubmissionId === submissionId;
        const summary = expanded && !processing.error ? processing.data : undefined;
        return (
          <div key={submissionId} className="capture-processing-row">
            <div>
              <strong>答卷 {(submissions.page - 1) * submissions.pageSize + index + 1}</strong>
              <span>{pages} 页 · {pageProcessingLabel(complete, summary)}</span>
              {expanded && processing.error ? <ErrorState message={processing.error} onRetry={() => void processing.refresh()} /> : null}
              {expanded && processing.loading && !summary ? <LoadingState label="正在读取答卷处理详情" /> : null}
            </div>
            <Space wrap>
              <Button size="small" aria-expanded={expanded} onClick={() => selectSubmission(expanded ? "" : submissionId)}>{expanded ? "收起处理详情" : "查看处理详情"}</Button>
              {summary?.blockers
                .filter((item) => item.registration_run_id && item.stage === "registration")
                .map((item) => (
                  <Space key={item.page_id} wrap>
                    {["confirm_registration", "retry_registration"].includes(item.action) && (
                      <Button
                        type={item.action === "confirm_registration" ? "primary" : "default"}
                        loading={actioning}
                        disabled={!batchCanManage || groupingBlocked}
                        onClick={() => void resolveRegistration(item.registration_run_id!, item.action === "confirm_registration" ? "confirm" : "retry")}
                      >
                        {item.action === "confirm_registration" ? `确认第 ${item.page_no} 页对齐` : `重试第 ${item.page_no} 页对齐`}
                      </Button>
                    )}
                    <Button icon={<SlidersHorizontal size={15} />} disabled={!batchCanManage || groupingBlocked} onClick={() => setCorrectionRunId(item.registration_run_id)}>校正第 {item.page_no} 页边界</Button>
                  </Space>
                ))}
              <Button icon={<Workflow size={16} />} loading={actioning} disabled={!batchCanManage || complete || groupingBlocked} onClick={() => void startPageProcessing(submissionId)}>{complete ? "处理完成" : groupingBlocked ? "等待答卷完整分组" : "对齐版面并切题"}</Button>
            </Space>
          </div>
        );
      })}
    </div>
    </CaptureWindowContent>
  );
}

function CaptureGroupingStatus({ groups }: Readonly<{ groups: CaptureWindow<CaptureUploadGroupStatus> }>) {
  return <CaptureWindowContent label="上传组诊断" window={groups}>{groups.items.map(group => {
    const { upload_group_id: id, expected_file_count: expectedFiles, registered_file_count: registeredFiles, pages_per_student: pagesPerStudent,
      decoded_page_count: totalPages, failed_file_count: failed, duplicate_file_count: duplicate } = group;
    const problems: string[] = [];
    if (registeredFiles < expectedFiles) problems.push(`应有 ${expectedFiles} 个文件，已登记 ${registeredFiles} 个，文件尚未上传齐全。请重试本次上传`);
    if (failed) problems.push(`${failed} 个文件解码失败，请重试原文件`);
    if (duplicate) problems.push(`${duplicate} 个重复文件未计入完整答卷，请核对后一次重新选择完整答卷`);
    if (group.incomplete_pages) {
      const missing = (pagesPerStudent - totalPages % pagesPerStudent) % pagesPerStudent;
      problems.push(`已解码 ${totalPages} 页，每名学生 ${pagesPerStudent} 页${missing ? `，缺少 ${missing} 页` : "，页面不完整"}，请一次重新选择完整答卷`);
    }
    if (group.identity_conflict) problems.push("同一份答卷的学生身份冲突，请核对学生信息与页面顺序");
    if (problems.length) return <Alert key={id} type="warning" showIcon message="上传组尚未完整分组，不进入后续页面处理" description={`${problems.join("；")}。每次文件选择独立分组，不会与其他选择凑页。`} />;
    if (group.waiting_files) return <Alert key={id} type="info" showIcon message="上传组等待文件拆页与分组校验" description={`每名学生 ${pagesPerStudent} 页；PDF/TIFF 按解码后的实际页数计算，完整分组后才进入后续处理。`} />;
    return null;
  })}</CaptureWindowContent>;
}

function CaptureMatchingContent({ loading, error, onRetry, queue, workspaceProps }: Readonly<{
  loading: boolean;
  error?: string;
  onRetry: () => void;
  queue?: Parameters<typeof MatchingWorkspace>[0]["queue"];
  workspaceProps: Omit<Parameters<typeof MatchingWorkspace>[0], "queue">;
}>) {
  // 匹配读取尚未完成时优先显示加载状态，旧队列不能冒充本次读取结果。
  if (loading) return <LoadingState label="正在加载匹配答卷" />;
  if (error) return <ErrorState message={error} onRetry={onRetry} />;
  if (!queue) return <Empty description="暂无匹配数据" />;
  return <MatchingWorkspace queue={queue} {...workspaceProps} />;
}

export function CaptureBatchWorkspace({
  detail, detailError, detailLoading, selectedId, loadDetail, canManage, batchCanManage,
  progressPercent, summary, uploadProps, uploading, actioning, startProcessing,
  reopenBatch, activeTab, setActiveTab, tabData, target, clearTarget, pageColumns, fileColumns, uploadRepair,
  onOverride, processingProps, matchingProps,
  pagesPerStudent, setPagesPerStudent, pendingUpload, retryUpload, discardUpload,
  uploadLabel = "导入文件",
  collectionPanel, batchListPanel, batchListState,
}: Readonly<{
  detail?: CaptureBatchWorkbench;
  detailError?: string;
  detailLoading: boolean;
  selectedId: string;
  loadDetail: ReturnType<typeof useCaptureBatchDetail>["loadDetail"];
  canManage: boolean;
  batchCanManage: boolean;
  progressPercent: number | null;
  summary: ReturnType<typeof captureSummary>;
  uploadProps: UploadProps;
  uploading: boolean;
  uploadLabel?: string;
  pagesPerStudent?: number;
  setPagesPerStudent: (pages: number) => void;
  pendingUpload?: PendingCaptureUpload;
  retryUpload: () => Promise<void>;
  discardUpload: () => void;
  actioning: boolean;
  startProcessing: () => Promise<void>;
  reopenBatch: () => void;
  activeTab: string;
  setActiveTab: (key: string) => void;
  tabData: CaptureTabData;
  target: { pageId?: string; submissionId?: string };
  clearTarget: () => void;
  pageColumns: ReturnType<typeof capturePageColumns>;
  fileColumns: ReturnType<typeof captureFileColumns>;
  uploadRepair: () => void;
  onOverride: (page: CapturePage) => void;
  processingProps: Omit<Parameters<typeof CaptureProcessingList>[0], "tabData" | "actioning" | "batchCanManage">;
  matchingProps: Parameters<typeof CaptureMatchingContent>[0];
  collectionPanel: ReactNode;
  batchListPanel: ReactNode;
  batchListState?: ReactNode;
}>) {
  // 全场核对不依赖某个批次详情；批次读取失败时仍保留该标签，不能把全场结束操作绑到单批次数据。
  const batchState = batchListState ?? (detailError && !detail
    ? <ErrorState message={detailError} onRetry={() => void loadDetail(selectedId)} />
    : detailLoading || !detail ? <LoadingState label="正在读取批次" /> : null);
  const batchHeader = (tabKey: string) => detail && !batchState ? <>
    {detailError ? <Alert type="warning" showIcon message={detailError} action={<Button onClick={() => void loadDetail(selectedId, true)}>重试读取批次</Button>} /> : null}
    <header className="capture-batch-header">
      <div>
        <Space>
          <ScanLine size={20} />
          <h2>{detail.batch.name}</h2>
          <StatusTag tone={statusTone(detail.batch.status)}>{detail.batch.status === "ready" ? "本批处理完成" : statusLabels[detail.batch.status]}</StatusTag>
        </Space>
        <CaptureProgress percent={progressPercent} />
      </div>
      <Space wrap>
        <label htmlFor={`capture-pages-per-student-${tabKey}`}>每名学生答题卡页数</label>
        <Select id={`capture-pages-per-student-${tabKey}`} aria-label="每名学生答题卡页数" placeholder="请先选择页数" value={pagesPerStudent}
          style={{ width: 200 }} disabled={!batchCanManage || Boolean(pendingUpload)} onChange={setPagesPerStudent}
          options={Array.from({ length: 20 }, (_, index) => ({ value: index + 1, label: index === 0 ? "1 页（单面）" : index === 1 ? "2 页（正反面）" : `${index + 1} 页` }))} />
        <Upload {...uploadProps}>
          <Button icon={<FileUp size={16} />} loading={uploading} disabled={!batchCanManage || !pagesPerStudent || Boolean(pendingUpload)}>{uploadLabel}</Button>
        </Upload>
        <Button type="primary" icon={<Workflow size={16} />} onClick={() => void startProcessing()} loading={actioning}
          disabled={!batchCanManage || !detail.has_processable_files}>
          {detail.batch.failed_count > 0 ? "处理待办文件" : "开始处理"}
        </Button>
        {detail.batch.status === "completed" && canManage && (
          <Button icon={<Undo2 size={16} />} onClick={reopenBatch} loading={actioning}>重开批次</Button>
        )}
      </Space>
    </header>
    <p>每人{pagesPerStudent ?? "待选择"}页，按学生连续排列；每次须选择完整答卷。</p>
    <section aria-label="页序与分组规则"><h3>页序与分组规则</h3><p>按文件选择顺序及文件内页序，每N页组成一份答卷。支持每人1–20页；PDF/TIFF按解码页数计算。每次选择独立分组，不能跨两次选择补页；缺页须处理后才能继续。</p></section>
    {pendingUpload ? <Alert type={pendingUpload.error ? "warning" : "info"} showIcon message={`${uploading ? "正在上传" : "本次上传未完成"}：已登记 ${pendingUpload.completedFiles}/${pendingUpload.totalFiles} 个文件，每名学生 ${pendingUpload.pagesPerStudent} 页`}
      description={pendingUpload.error || "请等待本次选择的文件按顺序上传和登记。"}
      action={!uploading ? <Space><Button onClick={() => void retryUpload()} disabled={!batchCanManage}>重试本次上传</Button><Button onClick={discardUpload}>结束本次上传</Button></Space> : undefined} /> : null}
    <div className="capture-summary-strip">
      {summary.map((item) => <div key={item.label}><span>{item.label}</span><strong>{item.value}</strong></div>)}
    </div>
  </> : null;
  const targetNotice = target.pageId || target.submissionId
    ? <Alert type="info" showIcon message={target.pageId ? "已定位到指定页面" : "已定位到指定答卷"}
        action={<Button size="small" onClick={clearTarget}>查看整批</Button>} />
    : null;
  const batchItems = [
      {
        key: "issues",
        label: `需要处理 (${(detail?.batch.review_count ?? 0) + (detail?.batch.failed_count ?? 0)})`,
        children: detail ? <div className="capture-detail-stack">
          <CaptureGroupingStatus groups={tabData.groups} />
          {targetNotice}
          <CaptureIssueQueue files={tabData.files} pages={tabData.pages} pageColumns={pageColumns} actioning={actioning} batchCanManage={batchCanManage} startProcessing={startProcessing} uploadRepair={uploadRepair} />
        </div> : null,
      },
      {
        key: "files",
        label: "全部文件与页面",
        children: detail ? <div className="capture-detail-stack">
          <CaptureGroupingStatus groups={tabData.groups} />
          <CaptureWindowContent label="文件" window={tabData.files}>
            <ResponsiveTable className="dense-data-table" rowKey="id" columns={fileColumns} mobilePrimaryCount={fileColumns.length} dataSource={tabData.files.items} pagination={false} size="small" />
          </CaptureWindowContent>
          {targetNotice}
          <CaptureWindowContent label="页面" window={tabData.pages}>
            <ResponsiveTable className="dense-data-table" rowKey="id" columns={pageColumns} mobilePrimaryCount={pageColumns.length} dataSource={tabData.pages.items} pagination={false} size="small" />
          </CaptureWindowContent>
        </div> : null,
      },
      {
        key: "image-quality",
        label: `图像质检 (${detail?.quality_counts.all ?? 0})`,
        children: detail ? <>
          {targetNotice}
          <ImageQualityWorkspace key={selectedId} pages={tabData.pages.items} counts={detail.quality_counts}
            filter={tabData.qualityFilter} onFilterChange={tabData.setQualityFilter}
            listState={captureWindowState(tabData.pages, "质检页面")} pagination={<CaptureWindowNavigation label="质检页面" window={tabData.pages} />}
            canManage={batchCanManage} onRefresh={() => loadDetail(detail.batch.id, true)} onOverride={onOverride} />
        </> : null,
      },
      {
        key: "processing",
        label: `页面处理 (${detail?.batch.submission_count ?? 0})`,
        children: detail ? <>{targetNotice}<CaptureProcessingList tabData={tabData} actioning={actioning} batchCanManage={batchCanManage} {...processingProps} /></> : null,
      },
      {
        key: "matching",
        label: matchingProps.queue && !matchingProps.queue.pagination ? `学生匹配（待确认 ${matchingProps.queue.submissions.filter(item => item.identity_status !== "matched").length}）` : "学生匹配",
        children: <CaptureMatchingContent {...matchingProps} />,
      },
  ];
  return <Tabs className="capture-workspace-tabs" activeKey={activeTab} onChange={setActiveTab}
      items={[
        ...batchItems.map(item => ({ ...item, children: item.key === activeTab ? <div className="capture-batch-layout" aria-label="批次与材料详情">
          {batchListPanel}
          <main className="capture-batch-workspace">{batchHeader(item.key)}<div className="capture-tab-content">{batchState ?? item.children}</div></main>
        </div> : null })),
        // 全场核对持续挂载；切回批次时不丢失筛选、未完成命令或确认框的生命周期。
        { key: "students", label: "全场学生核对", forceRender: true, children: <div className="capture-collection-tab">{collectionPanel}</div> },
      ]} />
}
