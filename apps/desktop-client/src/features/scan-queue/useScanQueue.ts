import { releaseQueueFiles } from "./scanQueueResources";
import { useScanQueueRecovery } from "./useScanQueueRecovery";
import { useCallback, useEffect, useRef, useState } from "react";
import { Modal } from "antd";
import { getUserErrorMessage } from "../../api/userError";
import { archiveDurableScanQueueItems, hasDurableDesktopStore, persistDurableScanQueueItem, spoolScanAsset, removeUnstartedScanQueueItem } from "../../lib/durableStore";
import { isTauriRuntime } from "../../lib/localRuntime";
import { listOfflineDraftEnvelopes } from "../../lib/offlineStore";
import { inferContentType, inspectScanFile, persistScanQueue, previewUrlForFile, readPersistedScanQueue } from "../../lib/scanFiles";
import { inspectScannerSample, type ScannerProfile } from "../../lib/scannerProfile";
import { type CaptureBatch, type CaptureScanContext } from "../../api/exams";
import type { DesktopApiClient } from "../../api/client";
import type { CaptureUploadSource } from "../../api/captureUploads";
import type { Exam, LocalLogEntry, SyncQueueItem } from "../../types";

type LogEvent = (level: LocalLogEntry["level"], message: string, context?: string) => Promise<void>;
type FileImportResult = { filename: string; saved: boolean; detail: string };
type FileImportStep = "stop" | "continue";

export function useScanQueue({
  durableScopeKey,
  exams,
  selectedExamId,
  captureBatchId,
  scanSubmissionId,
  scanStartPage,
  captureBatches,
  scanContext,
  client,
  token,
  fileImportTemplate,
  setDiagnosticError,
  logEvent
}: {
  durableScopeKey: string;
  exams: Exam[];
  selectedExamId: string;
  captureBatchId: string;
  scanSubmissionId: string;
  scanStartPage: number;
  captureBatches: CaptureBatch[];
  scanContext: CaptureScanContext | null;
  client?: DesktopApiClient;
  token?: string | null;
  fileImportTemplate: Pick<ScannerProfile, "templatePreset" | "paperSize" | "dpi" | "duplex">;
  setDiagnosticError: (message: string | null) => void;
  logEvent: LogEvent;
}) {
  const [queue, setQueue] = useState<SyncQueueItem[]>(() => hasDurableDesktopStore() ? [] : readPersistedScanQueue());
  const [offlineDraftCount, setOfflineDraftCount] = useState(0);
  const [fileImportError, setFileImportError] = useState<string | null>(null);
  const [importResults, setImportResults] = useState<FileImportResult[]>([]);
  const restoredScopeRef = useRef("");
  const replacementId = useRef<string | null>(null);
  const fileInputRef = useRef<HTMLInputElement | null>(null);
  const fileBufferRef = useRef(new Map<string, File | CaptureUploadSource>());
  const uploadInFlightRef = useRef(new Set<string>());
  const queueRef = useRef(queue);
  const durablePersistenceRef = useRef<Promise<void>>(Promise.resolve());
  const scopeRef = useRef(durableScopeKey);
  scopeRef.current = durableScopeKey;
  const importScopeKey = JSON.stringify([durableScopeKey, selectedExamId, captureBatchId.trim()]);
  const importScopeRef = useRef({ key: importScopeKey });
  if (importScopeRef.current.key !== importScopeKey) importScopeRef.current = { key: importScopeKey };

  const updateQueue = useCallback((updater: (current: SyncQueueItem[]) => SyncQueueItem[]) => {
    const next = updater(queueRef.current);
    queueRef.current = next;
    setQueue(next);
    if (hasDurableDesktopStore()) {
      if (!scopeRef.current) return;
      const scope = scopeRef.current;
      durablePersistenceRef.current = durablePersistenceRef.current
        .catch(() => undefined)
        .then(() => scopeRef.current === scope ? Promise.all(next.filter((item) => item.kind === "scan_upload")
          .map((item) => persistDurableScanQueueItem(item, scope))) : undefined)
        .then(() => undefined)
        .catch((error) => console.warn("durable scan queue persistence failed", error));
    } else {
      persistScanQueue(next);
    }
  }, []);

  const { queueRestoreStatus, queueRestoreError, queueContextError, loadingQueueContext,
    restoreQueue, refreshQueueContext, resetRecovery, invalidateRecovery } = useScanQueueRecovery({
      client, token, scopeRef, queueRef, setQueue, updateQueue, setDiagnosticError
    });
  const queueRestoreStatusRef = useRef(queueRestoreStatus);
  queueRestoreStatusRef.current = queueRestoreStatus;

  useEffect(() => {
    setFileImportError(null);
    setImportResults([]);
    replacementId.current = null;
    restoredScopeRef.current = "";
    resetRecovery();
    const durable = hasDurableDesktopStore();
    if (durable) {
      releaseQueueFiles(queueRef.current, fileBufferRef.current);
      fileBufferRef.current.clear();
      uploadInFlightRef.current.clear();
      queueRef.current = [];
      setQueue([]);
      void restoreQueue();
    }
    setOfflineDraftCount(0);
    let active = true;
    if (!durable || durableScopeKey) {
      void listOfflineDraftEnvelopes(durableScopeKey)
        .then((drafts) => { if (active && scopeRef.current === durableScopeKey) setOfflineDraftCount(drafts.length); })
        .catch(() => undefined);
    }
    return () => { active = false; };
  }, [durableScopeKey, resetRecovery, restoreQueue]);

  useEffect(() => {
    if (queueRestoreStatus === "ready" && client && token && durableScopeKey && restoredScopeRef.current !== durableScopeKey) {
      restoredScopeRef.current = durableScopeKey;
      void refreshQueueContext();
    }
  }, [client, durableScopeKey, queueRestoreStatus, refreshQueueContext, token]);

  useEffect(() => { queueRef.current = queue; }, [queue]);
  useEffect(() => () => {
    invalidateRecovery();
    releaseQueueFiles(queueRef.current, fileBufferRef.current);
    fileBufferRef.current.clear();
    uploadInFlightRef.current.clear();
  }, [invalidateRecovery]);

  const prepareFileSelection = (files: FileList | null) => {
    if (hasDurableDesktopStore() && queueRestoreStatusRef.current !== "ready") {
      setFileImportError("本机原队列尚未核实，请先重新读取队列，再决定是否导入，避免重复选择同一批答卷。"); return;
    }
    if (hasDurableDesktopStore() && !durableScopeKey) {
      setDiagnosticError("请先登录，再保存扫描原件。");
      setFileImportError("请先在线登录或解锁本账号的有效本机授权，再保存原件。");
      return;
    }
    const selected = files ? Array.from(files) : [];
    if (!selected.length) { replacementId.current = null; return; }
    if (replacementId.current && selected.length !== 1) { setFileImportError("更换原件请只选择一个文件；原队列仍保留。"); replacementId.current = null; return; }
    const selectedExam = exams.find((exam) => exam.id === selectedExamId);
    const batch = captureBatches.find((item) => item.id === captureBatchId.trim());
    // 已扫描文件不依赖本机 WIA 设备；只使用真实考试/可用批次、模板采样参数和文件检查放行。
    if (!selectedExam || batch?.exam_id !== selectedExamId || ["completed", "cancelled"].includes(batch.status)) {
      setFileImportError("请选择已加载的真实考试和该考试可继续上传的采集批次，再导入文件。"); return;
    }
    if (scanContext?.batch.id !== batch.id || scanContext.batch.exam_id !== selectedExamId || scanContext.template_status !== "ready" || !scanContext.template?.id) {
      setFileImportError("当前批次尚无已核实的答题卡模板。请重新读取模板；未绑定时请学校管理员为本次考试绑定已锁定模板。"); return;
    }
    if (!["A3", "A4", "A5", "Letter", "Legal"].includes(fileImportTemplate.paperSize)
      || !Number.isInteger(fileImportTemplate.dpi) || fileImportTemplate.dpi < 150 || fileImportTemplate.dpi > 1200) {
      setFileImportError("请确认实际纸张和 150 到 1200 DPI 的扫描清晰度。"); return;
    }
    const sampleProfile: ScannerProfile = { ...fileImportTemplate, templatePreset: scanContext.template.id,
      id: "file-import", name: "已有文件导入", deviceFingerprint: "", colorMode: "grayscale", autoRotate: false, compression: "pdf", createdAt: "", updatedAt: "" };
    const submissionId = scanSubmissionId.trim();
    const startPage = scanStartPage || 1;
    return { selected, selectedExam, batch, template: scanContext.template, sampleProfile, submissionId, startPage,
      scope: durableScopeKey, importScope: importScopeRef.current };
  };
  type PreparedFileSelection = NonNullable<ReturnType<typeof prepareFileSelection>>;

  const spoolSelectedScanFile = async (file: File, index: number, context: PreparedFileSelection, qualityChecks: NonNullable<SyncQueueItem["qualityChecks"]>, nextItems: SyncQueueItem[], results: FileImportResult[]): Promise<FileImportStep> => {
    const { selectedExam, batch, submissionId, startPage } = context;
    const failedQuality = qualityChecks.some((check) => check.status === "failed");
    try {
      // 原件写盘成功后才保留文件句柄和队列项；写盘失败不能移出旧件。
      const durableItem = await spoolScanAsset({
        file,
        examId: selectedExam.id,
        captureBatchId: batch.id,
        examName: selectedExam.name, captureBatchName: batch.name, captureBatchCreatedAt: batch.created_at,
        submissionId: submissionId || undefined,
        pageNo: startPage + index,
        qualityChecks
      }, context.scope);
      if (importScopeRef.current !== context.importScope) return "stop";
      fileBufferRef.current.set(durableItem.id, file);
      nextItems.push({
        ...durableItem,
        examName: selectedExam.name,
        captureBatchName: batch.name, captureBatchCreatedAt: batch.created_at,
        status: failedQuality ? "failed" : durableItem.status,
        detail: failedQuality ? "本地质量检查未通过，原件已安全保留" : durableItem.detail,
        previewUrl: previewUrlForFile(file),
        qualityChecks
      });
      results.push({ filename: file.name, saved: true, detail: failedQuality ? "原件已保留，质量检查失败；请修复后更换" : "已加密保留并加入队列" });
    } catch (error) {
      if (importScopeRef.current !== context.importScope) return "stop";
      await logEvent("error", "scan asset durable spool failed", error instanceof Error ? error.message : String(error));
      setDiagnosticError(getUserErrorMessage(error, "扫描原件无法写入耐久本地存储，已停止加入上传队列"));
      setFileImportError(getUserErrorMessage(error, "部分原件无法写入本机加密存储；已入队文件保留，请检查磁盘后重选失败文件。"));
      results.push({ filename: file.name, saved: false, detail: getUserErrorMessage(error, "写入本机失败，请检查磁盘、账号授权后重选该文件") });
      setImportResults([...results]);
    }
    return "continue";
  };

  const queueBrowserScanFile = (file: File, index: number, context: PreparedFileSelection, qualityChecks: NonNullable<SyncQueueItem["qualityChecks"]>, nextItems: SyncQueueItem[], results: FileImportResult[]) => {
    const { selectedExam, batch, submissionId, startPage } = context;
    const failedQuality = qualityChecks.some((check) => check.status === "failed");
    const recovered = queueRef.current.find((item) => item.requiresReselect && item.fileName === file.name && item.fileSize === file.size && item.kind === "scan_upload");
    if (recovered) {
      if (recovered.previewUrl) URL.revokeObjectURL(recovered.previewUrl);
      fileBufferRef.current.set(recovered.id, file);
      updateQueue((current) => current.map((item) => item.id === recovered.id ? {
        ...item,
        status: failedQuality ? "failed" : "pending",
        progress: 0,
        detail: failedQuality ? "本地质量检查未通过" : "文件句柄已恢复，等待上传",
        requiresReselect: false,
        qualityChecks,
        previewUrl: previewUrlForFile(file),
        updatedAt: new Date().toISOString()
      } : item));
      return;
    }
    const id = crypto.randomUUID();
    fileBufferRef.current.set(id, file);
    nextItems.push({
      id,
      title: file.name,
      kind: "scan_upload",
      status: failedQuality ? "failed" : "pending",
      progress: 0,
      detail: failedQuality ? "本地质量检查未通过" : "已通过本地基础检查，等待上传",
      updatedAt: new Date().toISOString(),
      examId: selectedExam.id,
      captureBatchId: batch.id,
      examName: selectedExam?.name,
      captureBatchName: batch.name, captureBatchCreatedAt: batch.created_at,
      submissionId: submissionId || undefined,
      pageNo: startPage + index,
      fileName: file.name,
      fileSize: file.size,
      contentType: file.type || inferContentType(file.name),
      previewUrl: previewUrlForFile(file),
      requiresReselect: false,
      qualityChecks
    });
    results.push({ filename: file.name, saved: true, detail: "已加入开发队列；浏览器重启需重选原件" });
  };

  const processSelectedScanFile = async (file: File, index: number, context: PreparedFileSelection, nextItems: SyncQueueItem[], results: FileImportResult[]): Promise<FileImportStep> => {
    if (importScopeRef.current !== context.importScope) return "stop";
    let qualityChecks: NonNullable<SyncQueueItem["qualityChecks"]>;
    try {
      const scannerChecks = isTauriRuntime() ? await inspectScannerSample(file, context.sampleProfile) : [];
      qualityChecks = [...await inspectScanFile(file), ...scannerChecks,
        { key: "template_preset", label: "答题卡模板", status: "not_configured" as const, detail: `已选 ${context.template.name} 第 ${context.template.version_no} 版；原件是否匹配仍由服务端上传后核对。` }];
    } catch (error) {
      if (importScopeRef.current !== context.importScope) return "stop";
      results.push({ filename: file.name, saved: false, detail: getUserErrorMessage(error, "原件检查失败，请核对格式并重新选择该文件") });
      setImportResults([...results]);
      setFileImportError("部分文件检查失败；已入队文件保留，请核对失败文件后重新选择。");
      return "continue";
    }
    if (importScopeRef.current !== context.importScope) return "stop";
    if (hasDurableDesktopStore()) return spoolSelectedScanFile(file, index, context, qualityChecks, nextItems, results);
    queueBrowserScanFile(file, index, context, qualityChecks, nextItems, results);
    return "continue";
  };

  const handleFileSelection = async (files: FileList | null) => {
    setFileImportError(null);
    setImportResults([]);
    // 文件检查前捕获本次替换对象；后续选择另一旧件不能改变这次导入将移出的原件。
    const oldId = replacementId.current;
    const context = prepareFileSelection(files);
    if (replacementId.current === oldId) replacementId.current = null;
    if (!context) return;
    const nextItems: SyncQueueItem[] = [];
    const results: FileImportResult[] = [];
    for (const [index, file] of context.selected.entries()) {
      // 耐久队列模式下，账户切换终止整次导入；单个文件失败只跳过该文件。
      if (await processSelectedScanFile(file, index, context, nextItems, results) === "stop") return;
    }
    if (importScopeRef.current !== context.importScope) return;
    if (nextItems.length) updateQueue((current) => {
      const nextIDs = new Set(nextItems.map((item) => item.id));
      return [...nextItems, ...current.filter((item) => !nextIDs.has(item.id))];
    });
    if (oldId && nextItems.length) {
      // 新原件已入队后才尝试移出旧条目；移出失败时仍保留原队列记录。
      if (!nextItems.some((item) => item.id === oldId)) await removeQueueItem(oldId, true);
      else setFileImportError("所选文件与已有原件相同，原队列已保留；如需修复请更换修正后的文件。");
    }
    // 替换选择已在开始时消费；结束旧导入不能清掉后来选择的新替换对象。
    if (importScopeRef.current !== context.importScope) return;
    setImportResults(results);
    await logEvent("info", "scan files queued", `${context.selected.length} files`);
  };

  const removableItem = (id: string) => queueRef.current.find((item) => item.id === id && !item.remoteUploadId && !item.fileAssetId && item.status !== "uploading" && item.status !== "succeeded" && !uploadInFlightRef.current.has(id));
  const removeQueueItem = async (id: string, replacement = false) => {
    const scope = scopeRef.current;
    const item = removableItem(id); if (!item) { setFileImportError("已启动上传的文件不能移出或改属，请核对服务端状态。"); return; }
    const accepted = replacement || await new Promise<boolean>((resolve) => Modal.confirm({ title: `移出 ${item.fileName ?? item.title}？`, content: "该文件将停止等待上传；本机加密原件继续留存，不删除磁盘文件。更换考试或批次时请重新导入并核对归属。", okText: "确认移出队列", cancelText: "保留", onOk: () => resolve(true), onCancel: () => resolve(false) }));
    if (!accepted || scopeRef.current !== scope || !removableItem(id)) return;
    try {
      await durablePersistenceRef.current;
      if (hasDurableDesktopStore()) await removeUnstartedScanQueueItem(item.localAssetId ?? id, scope);
      if (scopeRef.current !== scope) return;
      if (item.previewUrl) URL.revokeObjectURL(item.previewUrl);
      fileBufferRef.current.delete(id); updateQueue((items) => items.filter((entry) => entry.id !== id));
    } catch (error) { setFileImportError(getUserErrorMessage(error, "移出失败，原件与队列已保留。")); }
  };
  const chooseReplacement = (id: string) => {
    const item = removableItem(id);
    if (item?.examId !== selectedExamId || item.captureBatchId !== captureBatchId.trim()) { setFileImportError("请先切换到该文件所属考试与批次，再更换原件。已启动上传的原件不能更换。"); return; }
    replacementId.current = id; fileInputRef.current?.click();
  };
  const reinspectQueueItem = async (id: string) => {
    const item = removableItem(id); const file = fileBufferRef.current.get(id);
    if (!item || !(file instanceof File)) { setFileImportError("请重新选择原件进行检查；已启动上传的文件不能改写。"); return; }
    if (item.examId !== selectedExamId || item.captureBatchId !== captureBatchId.trim() || scanContext?.batch.id !== item.captureBatchId || scanContext.template_status !== "ready" || !scanContext.template) { setFileImportError("请切换到该文件所属考试和批次，并重新读取已锁定模板后检查。"); return; }
    const scope = scopeRef.current;
    // 重新检查也保留模板采样门禁；不能只跑扩展名检查就把原来的模糊、裁边或 DPI 失败清掉。
    const profile: ScannerProfile = { ...fileImportTemplate, templatePreset: scanContext.template.id, id: "file-import", name: "已有文件导入", deviceFingerprint: "", colorMode: "grayscale", autoRotate: false, compression: "pdf", createdAt: "", updatedAt: "" };
    const checks = [...await inspectScanFile(file), ...(isTauriRuntime() ? await inspectScannerSample(file, profile) : [])];
    if (scopeRef.current !== scope || !removableItem(id)) return;
    updateQueue((items) => items.map((entry) => entry.id === id ? { ...entry, qualityChecks: checks, status: checks.some((check) => check.status === "failed") ? "failed" : "pending", detail: "已重新进行文件检查；请核对检查结果后主动上传" } : entry));
  };

  const clearSucceededQueueItems = async () => {
    const scope = scopeRef.current;
    if (hasDurableDesktopStore() && !scope) return;
    const succeededIds = queueRef.current
      .filter((item) => item.kind === "scan_upload" && item.status === "succeeded")
      .map((item) => item.localAssetId ?? item.id);
    if (hasDurableDesktopStore() && succeededIds.length) {
      try {
        await archiveDurableScanQueueItems(succeededIds, scope);
        if (scopeRef.current !== scope) return;
      } catch (error) {
        if (scopeRef.current !== scope) return;
        const message = getUserErrorMessage(error, "本地已确认扫描件无法归档");
        setDiagnosticError(message);
        await logEvent("warning", "durable scan archive failed", message);
        return;
      }
    }
    updateQueue((current) => {
      releaseQueueFiles(current.filter((item) => item.status === "succeeded"), fileBufferRef.current);
      return current.filter((item) => item.status !== "succeeded");
    });
  };

  return {
    queue, offlineDraftCount, setOfflineDraftCount, fileInputRef, fileBufferRef,
    uploadInFlightRef, queueRef, durablePersistenceRef, updateQueue,
    handleFileSelection, clearSucceededQueueItems, fileImportError, importResults, removeQueueItem, reinspectQueueItem, chooseReplacement,
    queueRestoreStatus, queueRestoreError, restoreQueue, queueContextError, loadingQueueContext, refreshQueueContext
  };
}
