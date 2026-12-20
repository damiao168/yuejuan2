import { useCallback, useEffect, useRef, useState, type RefObject } from "react";
import type { DesktopApiClient } from "../../api/client";
import { getCaptureBatchProgress, listCaptureBatchFiles, listCaptureBatchSubmissions, type CaptureBatch, type CaptureBatchProgress, type CaptureProgressFile, type LinkedCaptureSubmission } from "../../api/exams";
import { getUserErrorMessage } from "../../api/userError";
import type { WorkspaceKey } from "../../types";

type CaptureProgressSelection = {
  scope: string;
  token: string | null;
  examId: string;
  batchId: string;
  client: DesktopApiClient;
};

const submissionUUID = /^[0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12}$/i;

// 快照归当前考试、批次和会话所有。选择改变后，旧进度、翻页和手填答卷核对随即失效。
export function useCaptureBatchProgress({
  selection, selectionRef, workspace, handleProcessedBatch, handleRefreshScanContext,
}: {
  selection: CaptureProgressSelection;
  selectionRef: RefObject<CaptureProgressSelection>;
  workspace: WorkspaceKey;
  handleProcessedBatch: (batch: CaptureBatch) => void;
  handleRefreshScanContext: () => Promise<void>;
}) {
  const [scanSubmissionId, updateScanSubmissionId] = useState("");
  const scanSubmissionRef = useRef("");
  const [verifiedSubmission, setVerifiedSubmission] = useState<LinkedCaptureSubmission>();
  const [submissionLookupError, setSubmissionLookupError] = useState<string | null>(null);
  const [loadingSubmissionLookup, setLoadingSubmissionLookup] = useState(false);
  const [processingError, setProcessingError] = useState<string | null>(null);
  const [loadingProcessing, setLoadingProcessing] = useState(false);
  const processingRequest = useRef(0);
  const submissionLookupRequest = useRef(0);
  const fileRequest = useRef(0);
  const loadingMoreSubmissionsRef = useRef(false);
  const loadingFilesRef = useRef(false);
  const [uploadWatch, setUploadWatch] = useState<{ owner: typeof selection; attempt: number } | null>(null);
  const [processingSnapshot, setProcessingSnapshot] = useState<{ owner: typeof selection; detail: CaptureBatchProgress; submissions: LinkedCaptureSubmission[]; cursor: string } | null>(null);
  const [loadingMoreSubmissions, setLoadingMoreSubmissions] = useState(false);
  const [fileSnapshot, setFileSnapshot] = useState<{ owner: typeof selection; files: CaptureProgressFile[]; cursor: string } | null>(null);
  const [processingFileError, setProcessingFileError] = useState<string | null>(null);
  const [loadingProcessingFiles, setLoadingProcessingFiles] = useState(false);
  // 同一账号也可能切换考试或批次；渲染直接核对归属，不等待 effect 才隐藏旧答卷。
  const scopedProcessing = processingSnapshot?.owner === selection ? processingSnapshot : null;
  const scopedFiles = fileSnapshot?.owner === selection ? fileSnapshot : null;
  const processingDetail = scopedProcessing?.detail ?? null;
  const scopedSubmissions = scopedProcessing?.submissions ?? [];
  const linkedSubmissions = scopedProcessing && verifiedSubmission && !scopedSubmissions.some(item => item.submission_id === verifiedSubmission.submission_id)
    ? [...scopedSubmissions, verifiedSubmission] : scopedSubmissions;
  const linkedSubmissionIds = linkedSubmissions.map(item => item.submission_id);

  const setScanSubmissionId = useCallback((id: string) => {
    submissionLookupRequest.current += 1;
    scanSubmissionRef.current = id;
    updateScanSubmissionId(id);
    // 精确核实的答卷可能不在已加载的分页中；再次选择同一答卷时仍保留它的批次关联。
    setVerifiedSubmission(current => current?.submission_id === id ? current : undefined);
    setSubmissionLookupError(null);
    setLoadingSubmissionLookup(false);
  }, []);

  const clearProcessing = useCallback(() => {
    processingRequest.current += 1;
    fileRequest.current += 1;
    loadingMoreSubmissionsRef.current = false;
    loadingFilesRef.current = false;
    setProcessingSnapshot(null); setProcessingError(null); setLoadingProcessing(false); setScanSubmissionId("");
    setLoadingMoreSubmissions(false); setFileSnapshot(null); setProcessingFileError(null); setLoadingProcessingFiles(false);
  }, [setScanSubmissionId]);
  // biome-ignore lint/correctness/useExhaustiveDependencies: selection 变化用于撤下上一考试或批次的结果，不能删除该依赖。
  useEffect(() => {
    clearProcessing();
    return () => { processingRequest.current += 1; };
  }, [selection, clearProcessing]);
  const handleRefreshProcessing = async () => {
    const owner = selectionRef.current;
    if (!owner.token || !owner.scope || !owner.batchId || !owner.examId) return;
    const previousSubmission = scanSubmissionRef.current.trim();
    // 重新读取时撤下旧关联。上一页选过的答卷可能已移出批次，须用精确查询重新核对。
    setScanSubmissionId("");
    setProcessingSnapshot(null); setProcessingError(null);
    loadingMoreSubmissionsRef.current = false;
    setLoadingMoreSubmissions(false);
    const request = ++processingRequest.current;
    setLoadingProcessing(true);
    const isCurrent = () => selectionRef.current === owner && request === processingRequest.current;
    try {
      const result = await getCaptureBatchProgress(owner.client, owner.batchId);
      if (!isCurrent()) return;
      if (result.batch.id !== owner.batchId || result.batch.exam_id !== owner.examId) throw new Error("处理结果与当前考试或批次不一致，请重新选择批次。");
      const links = result.batch.submission_count > 0
        ? await listCaptureBatchSubmissions(owner.client, owner.batchId)
        : { submissions: [], next_cursor: "", has_more: false };
      let selected = links.submissions.find(item => item.submission_id === previousSubmission);
      if (isCurrent() && !selected && submissionUUID.test(previousSubmission) && links.has_more) {
        const id = previousSubmission.toLowerCase();
        const exact = await listCaptureBatchSubmissions(owner.client, owner.batchId, { submissionId: id });
        selected = exact.submissions.find(item => item.submission_id === id);
      }
      if (!isCurrent()) return;
      setProcessingSnapshot({ owner, detail: result, submissions: links.submissions, cursor: links.has_more ? links.next_cursor : "" });
      handleProcessedBatch(result.batch);
      setScanSubmissionId(selected?.submission_id ?? links.submissions[0]?.submission_id ?? "");
      setVerifiedSubmission(selected);
    } catch (error) { if (isCurrent()) setProcessingError(getUserErrorMessage(error, "服务端批次处理状态读取失败，请重试。")); }
    finally { if (isCurrent()) setLoadingProcessing(false); }
  };
  const handleLoadMoreSubmissions = async () => {
    if (!scopedProcessing?.cursor || loadingMoreSubmissionsRef.current) return;
    const { owner, cursor } = scopedProcessing;
    const request = processingRequest.current;
    const isCurrent = () => selectionRef.current === owner && request === processingRequest.current;
    loadingMoreSubmissionsRef.current = true;
    setLoadingMoreSubmissions(true);
    setProcessingError(null);
    try {
      const result = await listCaptureBatchSubmissions(owner.client, owner.batchId, { cursor });
      if (!isCurrent()) return;
      setProcessingSnapshot(current => current?.owner === owner && current.cursor === cursor
        ? { ...current, submissions: [...current.submissions, ...result.submissions], cursor: result.has_more ? result.next_cursor : "" } : current);
    } catch (error) {
      if (isCurrent()) setProcessingError(getUserErrorMessage(error, "后续答卷读取失败，请重试。"));
    } finally {
      if (isCurrent()) { loadingMoreSubmissionsRef.current = false; setLoadingMoreSubmissions(false); }
    }
  };
  const handleCheckTypedSubmission = async () => {
    const owner = selectionRef.current;
    const id = scanSubmissionRef.current.trim().toLowerCase();
    if (!scopedProcessing || owner !== scopedProcessing.owner || !id) return;
    if (!submissionUUID.test(id)) { setSubmissionLookupError("请输入完整的服务端答卷标识。"); return; }
    if (linkedSubmissionIds.includes(id)) { setScanSubmissionId(id); return; }
    const request = ++submissionLookupRequest.current;
    const isCurrent = () => selectionRef.current === owner && request === submissionLookupRequest.current;
    setLoadingSubmissionLookup(true); setSubmissionLookupError(null);
    try {
      const result = await listCaptureBatchSubmissions(owner.client, owner.batchId, { submissionId: id });
      if (!isCurrent()) return;
      const verified = result.submissions.find(item => item.submission_id === id);
      if (verified) { scanSubmissionRef.current = id; updateScanSubmissionId(id); }
      setVerifiedSubmission(verified);
      if (!verified) setSubmissionLookupError("该答卷尚未关联到当前批次。");
    } catch (error) {
      if (isCurrent()) setSubmissionLookupError(getUserErrorMessage(error, "答卷关联核对失败，请重试。"));
    } finally {
      if (isCurrent()) setLoadingSubmissionLookup(false);
    }
  };
  const handleLoadProcessingFiles = async (more = false) => {
    const owner = selectionRef.current;
    const cursor = more ? scopedFiles?.cursor : "";
    if (!scopedProcessing || scopedProcessing.owner !== owner || loadingFilesRef.current || (more && !cursor)) return;
    const request = ++fileRequest.current;
    const isCurrent = () => selectionRef.current === owner && fileRequest.current === request;
    loadingFilesRef.current = true; setLoadingProcessingFiles(true); setProcessingFileError(null);
    try {
      const result = await listCaptureBatchFiles(owner.client, owner.batchId, cursor);
      if (!isCurrent()) return;
      setFileSnapshot(current => ({
        owner, files: more && current?.owner === owner ? [...current.files, ...result.files] : result.files,
        cursor: result.has_more ? result.next_cursor : "",
      }));
    } catch (error) {
      if (isCurrent()) setProcessingFileError(getUserErrorMessage(error, "原件处理状态读取失败，请重试。"));
    } finally {
      if (isCurrent()) { loadingFilesRef.current = false; setLoadingProcessingFiles(false); }
    }
  };
  const handleUploadCompleted = async ({ examId, captureBatchId: batchId }: { examId: string; captureBatchId: string }) => {
    const owner = selectionRef.current;
    // 历史队列可上传到原批次，但只能刷新当前正在查看的批次；不能借完成回调切换教师的检查目标。
    if (owner.examId !== examId || owner.batchId !== batchId) return;
    setUploadWatch({ owner, attempt: 0 });
    await Promise.all([handleRefreshProcessing(), handleRefreshScanContext()]);
  };
  const processingPending = Boolean(processingDetail && (["matching", "processing"].includes(processingDetail.batch.status) || processingDetail.has_pending_files));
  // 上传确认与后台拆页可能先后完成；有限轮询等待真实关联，不把上传成功直接视为页数或图像通过。
  // biome-ignore lint/correctness/useExhaustiveDependencies: 定时回调读取当前 selection ref；刷新函数变化不能不断重设等待时间。
  useEffect(() => {
    if (!uploadWatch || uploadWatch.owner !== selection || !processingPending || loadingProcessing) return;
    if (uploadWatch.attempt >= 30) { setUploadWatch(null); setProcessingError("文件仍在后台处理，请稍后刷新当前批次继续检查。"); return; }
    const timer = window.setTimeout(() => {
      if (selectionRef.current !== uploadWatch.owner) return;
      setUploadWatch({ owner: uploadWatch.owner, attempt: uploadWatch.attempt + 1 });
      void handleRefreshProcessing();
    }, 2000);
    return () => window.clearTimeout(timer);
  }, [selection, uploadWatch, processingPending, loadingProcessing]);
  // 进入扫描或选择批次后读取当前进度；响应回填不改变 selection，避免循环查询。
  // biome-ignore lint/correctness/useExhaustiveDependencies: 请求使用本次 selection 快照，非稳定刷新函数不能作为自动读取触发器。
  useEffect(() => {
    if (workspace === "scan" && selection.examId && selection.batchId && selection.token) {
      void handleRefreshProcessing();
    }
  }, [workspace, selection]);

  return {
    scanSubmissionId, setScanSubmissionId, clearProcessing, processingDetail, linkedSubmissionIds, linkedSubmissions, processingError, loadingProcessing, processingPending, handleRefreshProcessing, handleUploadCompleted,
    hasMoreSubmissions: Boolean(scopedProcessing?.cursor), loadingMoreSubmissions, handleLoadMoreSubmissions,
    submissionLookupError, loadingSubmissionLookup, handleCheckTypedSubmission,
    processingFiles: scopedFiles?.files ?? null, hasMoreProcessingFiles: Boolean(scopedFiles?.cursor),
    processingFileError, loadingProcessingFiles, handleLoadProcessingFiles,
  };
}
