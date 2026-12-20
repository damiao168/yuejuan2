import { App, Form, type UploadProps } from "antd";
import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import { getBusinessCommandSession, isBusinessCommandSessionCurrent } from "../../api/businessCommand";
import { confirmRegistration, createCaptureBatch, findCaptureTargets, getCaptureBatchSummary, overrideCapturePageQuality, processCaptureBatch, processSubmissionPages, recoverCaptureBatchCommand, reopenCaptureBatch, retryRegistration, updateCapturePage, type CaptureBatch, type CapturePage, type CreateCaptureBatchInput } from "../../api/capture";
import { excludeCaptureFile, type CaptureCollectionIssue } from "../../api/captureCollection";
import { ApiClientError, getUserErrorMessage } from "../../api/client";
import { downloadFileBlob } from "../../api/files";
import { sessionAuthorizationKey, type SessionUser } from "../../auth/session";
import { acceptBatchCreateCommand, batchCreateCommandKey, loadBatchCreateCommand } from "./batchCreateCommand";
import { captureProgressPercent, captureSummary } from "./captureBatchSummary";
import { type CaptureCollectionTarget } from "./CaptureCollectionPanel";
import { captureFileColumns, capturePageColumns } from "./captureColumns";
import { useCaptureBatchDetail } from "./useCaptureBatchDetail";
import { useCaptureBatchList } from "./useCaptureBatchList";
import { useCaptureBatchPolling } from "./useCaptureBatchPolling";
import { useCaptureBatchTabData } from "./useCaptureBatchTabData";
import { useCaptureCollection } from "./useCaptureCollection";
import { useCaptureMatchActions } from "./useCaptureMatchActions";
import { useCaptureUpload } from "./useCaptureUpload";
import { hashQueryParam } from "../../router/query";

import { captureSelectionError } from "./CaptureFileOrderPreview";


export function formatError(error: unknown) {
  return getUserErrorMessage(error, "操作失败，请重试");
}
// 列表由查询缓存管理，定位、预览与上传仍由页面约束当前批次和操作范围。
export function useCaptureBatchPage({
  user,
  examId,
  canManage,
  examStatus = "collecting",
  onCollectionChanged,
}: Readonly<{
  user: SessionUser;
  examId: string;
  canManage: boolean;
  examStatus?: string;
  onCollectionChanged?: () => Promise<unknown>;
}>) {
  const { message } = App.useApp();
  const [form] = Form.useForm<{
    name: string;
    source_type: CaptureBatch["source_type"];
    reason?: string;
  }>();
  const [session] = useState(getBusinessCommandSession);
  const mounted = useRef(false);
  const isCurrent = () => mounted.current && isBusinessCommandSessionCurrent(session);
  const authorization = user.tenant && user.id && session.scope === `${user.tenant}:${user.id}`
    ? JSON.stringify([sessionAuthorizationKey(user), session.generation]) : "";
  const {
    batches, mergeBatches, selectedId, setSelectedId, loading, loadingMoreBatches,
    hasMoreBatches, error, readDenied, loadBatches, loadMoreBatches
  } = useCaptureBatchList(examId, authorization);
  const [modalOpen, setModalOpen] = useState(false);
  const [creating, setCreating] = useState(false);
  const newFilesInput = useRef<HTMLInputElement>(null);
  const [newFiles, setNewFiles] = useState<File[]>([]);
  const [newPdfPending, setNewPdfPending] = useState(false);
  const [appendPdfPending, setAppendPdfPending] = useState(false);
  const [newUpload, setNewUpload] = useState<{ examId: string; batchId: string; files: File[]; pages: number }>();
  const [appendPreview, setAppendPreview] = useState<{ batchId: string; examId: string; files: File[]; pages: number; original?: typeof replacement }>();
  const creationBusy = useRef(false);
  const creationCommandKey = batchCreateCommandKey(user.tenant, user.id, examId);
  const [pendingCreation, setPendingCreation] = useState(() => {
    try { return Boolean(loadBatchCreateCommand(localStorage, creationCommandKey)); } catch { return true; }
  });
  const [actioning, setActioning] = useState(false);
  const [preview, setPreview] = useState<{ url: string; page: CapturePage }>();
  const [correctionRunId, setCorrectionRunId] = useState<string>();
  const [activeTab, setActiveTab] = useState("files");
  const queryBatchId = hashQueryParam("batch");
  const querySubmissionId = hashQueryParam("submission");
  const queryStudentId = hashQueryParam("student");
  const queryPageId = hashQueryParam("page");
  const queryTab = hashQueryParam("tab") || "matching";
  const [pagesPerStudent, setPagesPerStudent] = useState<number>();
  const [located, setLocated] = useState<{ batchId: string; submissionId: string; pageId: string; tab: string }>();
  const [locationError,setLocationError]=useState("");
  const [locationAttempt,setLocationAttempt]=useState(0);
  const [locating, setLocating] = useState(() => Boolean(queryBatchId || querySubmissionId || queryStudentId));
  const [locationChoices, setLocationChoices] = useState<Array<{ batch: CaptureBatch; submissionId: string; candidateNo: string }>>([]);
  const [replacement, setReplacement] = useState<{ fileId: string; batchId: string; name: string; reason: string; code: string }>();
  const locatedSubmission = selectedId === located?.batchId ? located.submissionId : "";
  const { detail, detailError, detailLoading, matching, matchingError, applyMatchingOrganization, matchingLoading,
    matchingMoreLoading, matchingMoreError, loadMoreMatching, loadDetail: loadSummary, loadMatching, resetDetail
  } = useCaptureBatchDetail(mergeBatches, setActiveTab, selectedId, activeTab, selectedId === located?.batchId ? located.tab : undefined, locatedSubmission);
  const locationApplies = selectedId === located?.batchId && activeTab === located.tab;
  const tabTarget = { pageId: locationApplies ? located.pageId : "", submissionId: locationApplies ? located.submissionId : "" };
  const tabData = useCaptureBatchTabData(locating ? "" : detail?.batch.id ?? "", activeTab, tabTarget);
  const selectedBatch = useRef(selectedId);
  selectedBatch.current = selectedId;
  const refreshTab = tabData.refresh;
  const loadDetail = useCallback(async (batchId: string, quiet = false) => {
    // 异步命令可以晚于换批次结束，只允许发出时的批次触发当前窗口回读。
    if (!mounted.current || !batchId || batchId !== selectedBatch.current) return;
    await Promise.all([loadSummary(batchId, quiet), quiet ? refreshTab() : undefined]);
  }, [loadSummary, refreshTab]);
  const { uploading, pendingUpload, uploadSources, retryUpload, discardUpload } = useCaptureUpload(detail, examId, loadDetail, selectedId);
  const collection = useCaptureCollection(examId, `${batches.map(batch => `${batch.id}:${batch.revision}`).join(",")}:${detail?.batch.revision ?? ""}:${uploading}:${actioning}`);
  const currentExamStatus = collection.summary?.exam_status ?? examStatus;
  const supplement = ["grading", "reviewing"].includes(currentExamStatus);
  const canCreateBatch = canManage && (currentExamStatus === "collecting" || supplement);
  // 考试进入只读状态时仍保留当前标签和队列，但此前启动的恢复流程不能再发起创建。
  const createAllowed = useRef(canCreateBatch);
  createAllowed.current = canCreateBatch;
  const [reopenOpen, setReopenOpen] = useState(false);
  const [reopenReason, setReopenReason] = useState("");
  const [qualityOverridePage, setQualityOverridePage] = useState<CapturePage>();
  const overrideTarget = useRef(qualityOverridePage);
  overrideTarget.current = qualityOverridePage;
  const [overriding, setOverriding] = useState<CapturePage>();
  const overrideRequest = useRef<CapturePage | undefined>(undefined);
  const [qualityOverrideReason, setQualityOverrideReason] = useState("");
  const previewRequestRef = useRef(0);
  const locationRequest = useRef(0);
  const handledLocation = useRef("");
  const currentExam = useRef(examId);
  useLayoutEffect(() => {
    mounted.current = true;
    return () => {
      mounted.current = false;
      previewRequestRef.current += 1;
      locationRequest.current += 1;
    };
  }, []);
  if (currentExam.current !== examId) { currentExam.current = examId; locationRequest.current += 1; }
  const unfinishedBatch = !["completed", "cancelled"].includes(detail?.batch.status ?? "");
  // 进入阅卷不等于本场导入已结束；旧流程留下的未封存批次仍可处理，关闭台账后只能新建补传。
  const canEditSelectedBatch = canManage && collection.summary?.closed !== true && (currentExamStatus === "collecting" ||
    (supplement && (detail?.batch.purpose === "supplement" || (collection.summary?.closed === false && unfinishedBatch))));
  const batchCanManage = canEditSelectedBatch && !locating && !uploading && detail?.batch.id === selectedId && !detailLoading && !detailError && !["completed", "cancelled"].includes(detail?.batch.status ?? "");

  function matchingReadOnlyReason() {
    if (locating || detailLoading || detail?.batch.id !== selectedId) return "正在读取所选答卷，读取完成后才能修改学生匹配。";
    if (detailError) return "批次读取失败，暂不能修改学生匹配。请先重试读取批次。";
    if (uploading) return "正在上传答卷，请等待上传完成后再确认学生。";
    if (["finalized", "published", "archived"].includes(currentExamStatus)) return "考试已定稿、发布或归档，当前只能查看答卷，不能修改学生匹配。";
    if (!canManage) return "当前账号没有修改答卷的权限，请联系本场考试管理员处理。";
    if (detail?.batch.status === "cancelled") return "本批次已取消，当前只能查看答卷，不能修改学生匹配。";
    if (collection.summary?.closed === true) return "本场导入已结束，原批次只能查看，不能直接修改学生匹配。";
    if (detail?.batch.status === "completed") return canEditSelectedBatch
      ? "本批次已完成，学生匹配和页码修改已锁定。请先重开批次，再核对学生。"
      : "本批次已完成，当前阶段不能重开原批次，学生匹配和页码仅可查看。";
    return "当前考试阶段仅可处理允许编辑的批次，此批次的学生匹配暂不能修改。";
  }

  const defaultPages = collection.summary?.pages_per_student;
  // biome-ignore lint/correctness/useExhaustiveDependencies: 换批次使用本场模板页数重新初始化，不携带另一批次的手动设置。
  useEffect(() => { setPagesPerStudent(defaultPages && defaultPages >= 1 && defaultPages <= 20 ? defaultPages : undefined); }, [examId, selectedId]);
  useEffect(() => {
    // 模板事实可能晚于批次到达；只补尚未选择的值，后续刷新不能覆盖用户的显式修改。
    if (defaultPages && Number.isInteger(defaultPages) && defaultPages >= 1 && defaultPages <= 20) setPagesPerStudent(current => current ?? defaultPages);
  }, [defaultPages]);

  // biome-ignore lint/correctness/useExhaustiveDependencies: 换考试或授权范围时清理旧批次详情及影像请求。
  useEffect(() => {
    resetDetail();
    previewRequestRef.current += 1;
    setPreview(undefined);
    setNewFiles([]); setNewUpload(undefined); setAppendPreview(undefined); setModalOpen(false);
    setReplacement(undefined);
    setLocated(undefined);
    setLocationChoices([]);
    setLocationError("");
  }, [authorization, examId, resetDetail]);
  useEffect(() => () => { locationRequest.current += 1; }, []);
  const selectLocatedAnswer = useCallback((choice: { batch: CaptureBatch; submissionId: string }, tab: string, pageId = "") => {
    setSelectedId(choice.batch.id);
    setLocated({ batchId: choice.batch.id, submissionId: choice.submissionId, pageId, tab });
    setActiveTab(tab);
    setLocating(false);
  }, [setSelectedId]);

  useEffect(() => {
    if (readDenied) {
      // 列表已拒绝读取时，不能再通过旧深链或名册定位显示批次。
      locationRequest.current += 1;
      handledLocation.current = "";
      setLocationChoices([]); setLocated(undefined); setLocating(false);
      return;
    }
    if (loading || (!queryBatchId && !querySubmissionId && !queryStudentId)) return;
    // 深链只定位一次；批次列表刷新不能覆盖之后的手动选择，主动重试另起一次定位。
    const locationKey = JSON.stringify([authorization, examId, queryBatchId, querySubmissionId, queryStudentId, queryPageId, queryTab, locationAttempt]);
    if (handledLocation.current === locationKey) return;
    let active = true;
    setLocating(true); setLocationError(""); setLocationChoices([]);
    const locate = async () => {
      const targets = queryBatchId ? [{ batch_id: queryBatchId, submission_id: querySubmissionId, candidate_no: "" }]
        : (await findCaptureTargets(examId, querySubmissionId, queryStudentId)).targets;
      const unique = [...new Map(targets.map(target => [`${target.batch_id}:${target.submission_id}`, target])).values()];
      if (!unique.length) throw new Error("尚未找到该名册对象的采集页面，请核查漏扫或未确认学生的答卷。");
      const choices = await Promise.all(unique.map(async target => {
        const result = await getCaptureBatchSummary(target.batch_id);
        if (result.batch.exam_id !== examId) throw new Error("答卷不属于当前考试");
        return { batch: result.batch, submissionId: target.submission_id, candidateNo: target.candidate_no };
      }));
      if (!active) return;
      handledLocation.current = locationKey;
      mergeBatches(...choices.map(choice => choice.batch));
      if (choices.length > 1) {
        // 同一名册对象可能有重扫/重复答卷，不能静默把第一份当作需要处理的唯一对象。
        setLocationChoices(choices); setSelectedId(""); setLocated(undefined); return;
      }
      selectLocatedAnswer(choices[0], queryTab, queryPageId);
    };
    void locate().catch(cause => { if (active) { handledLocation.current = locationKey; setLocationError(formatError(cause)); setLocating(false); } });
    return () => { active = false; };
  }, [authorization, examId, loading, readDenied, locationAttempt, queryBatchId, querySubmissionId, queryStudentId, queryPageId, queryTab, selectLocatedAnswer, mergeBatches, setSelectedId]);
  useEffect(() => {
    previewRequestRef.current += 1;
    setPreview(undefined);
    setCorrectionRunId(undefined);
    setQualityOverridePage(undefined);
    setQualityOverrideReason("");
    setReopenOpen(false);
    void loadSummary(selectedId);
  }, [loadSummary, selectedId]);
  useEffect(() => {
    // 同一批次选择另一条深链也需要重新定位答卷。
    if (activeTab === "matching" && !locating) void loadMatching(selectedId, undefined, locatedSubmission);
  }, [activeTab, loadMatching, locating, selectedId, locatedSubmission]);
  useCaptureBatchPolling(activeTab !== "students" && detail?.batch.id === selectedId ? selectedId : undefined, detail?.batch.status, loadDetail);
  useEffect(
    () => () => {
      if (preview?.url) URL.revokeObjectURL(preview.url);
    },
    [preview],
  );
  // 本地仍有待确认命令时复用原载荷和幂等键；页面表单的新编辑不能偷偷改变已经发出的操作。
  async function submitBatch() {
    if (creationBusy.current || !canCreateBatch || !isCurrent()) return;
    creationBusy.current = true;
    let commandId: string | undefined;
    // 恢复期间另一个窗口可能已确认原命令并写入下一条，旧结果不得清理或重发新记录。
    const ownsCommand = () => isCurrent() && createAllowed.current && Boolean(commandId)
      && loadBatchCreateCommand(localStorage, creationCommandKey)?.payload.idempotency_key === commandId;
    try {
      const pending = loadBatchCreateCommand(localStorage, creationCommandKey);
      if (!pending) {
        const error = captureSelectionError(newFiles, pagesPerStudent);
        if (error || newPdfPending) throw new Error(error || "请先应用或恢复PDF页序");
      }
      const values: Omit<CreateCaptureBatchInput, "idempotency_key"> = pending?.payload ?? {
        ...await form.validateFields(), ...(supplement ? { purpose: "supplement" as const } : {}),
      };
      if (!isCurrent() || !createAllowed.current) return;
      setCreating(true);
      const command = acceptBatchCreateCommand(localStorage, creationCommandKey, values);
      commandId = command.payload.idempotency_key;
      setPendingCreation(true);
      const recovered = pending ? (await recoverCaptureBatchCommand(examId, commandId)).command : null;
      if (!ownsCommand()) return;
      if (recovered && (recovered.command_id !== commandId ||
          (recovered.status !== "not_accepted" && !(recovered.status === "succeeded" && recovered.batch)))) {
        throw new Error("创建回执与当前操作不一致，请先核对已有批次");
      }
      const result = recovered?.status === "succeeded" && recovered.batch
        ? { batch: recovered.batch } : await createCaptureBatch(examId, command.payload);
      if (!ownsCommand()) return;
      if (result.batch.exam_id !== examId || result.batch.tenant_id !== user.tenant) {
        throw new Error("创建回执与当前学校或考试不一致，请先核对已有批次");
      }
      try { localStorage.removeItem(creationCommandKey); } catch { /* 恢复仍返回同一个批次。 */ }
      // 创建回执属于原考试；切换后的页面不能接收旧文件选择或被旧结果改选批次。
      if (!isCurrent()) return;
      setPendingCreation(false);
      setModalOpen(false);
      form.resetFields();
      await loadBatches();
      if (!isCurrent()) return;
      setSelectedId(result.batch.id);
      if (newFiles.length && pagesPerStudent) {
        setNewUpload({ examId, batchId: result.batch.id, files: newFiles, pages: pagesPerStudent });
        setNewFiles([]);
      }
      await collection.load();
      if (!isCurrent()) return;
      message.success(supplement ? "补传批次已创建，当前阅卷阶段保持不变" : "采集批次已创建");
    } catch (currentError) {
      if (currentError instanceof ApiClientError && currentError.code === "capture_invalid_input") {
        try {
          if (ownsCommand()) { localStorage.removeItem(creationCommandKey); setPendingCreation(false); }
        } catch { /* 保留恢复数据。 */ }
      }
      if (isCurrent()) message.error(formatError(currentError));
    } finally {
      creationBusy.current = false;
      if (isCurrent()) setCreating(false);
    }
  }

  useEffect(() => {
    if (!newUpload || newUpload.examId !== examId || detail?.batch.id !== newUpload.batchId || selectedId !== newUpload.batchId || !batchCanManage) return;
    // 创建回执与当前批次详情都到达后才上传；先取走待办，重绘不能重复发出同次选择。
    setNewUpload(undefined);
    void uploadSources(newUpload.files, newUpload.pages);
  }, [newUpload, examId, detail?.batch.id, selectedId, batchCanManage, uploadSources]);

  const uploadProps: UploadProps = {
    multiple: true,
    showUploadList: false,
    accept: ".pdf,.png,.jpg,.jpeg,.tif,.tiff",
    disabled: !batchCanManage || !pagesPerStudent || Boolean(pendingUpload),
    beforeUpload: (file, files) => {
      // antd 为每个文件调用一次；首个回调只建立本地预检，同一次选择不能被拆成多个学生组。
      if (file === files[0] && batchCanManage && pagesPerStudent && !pendingUpload) {
        const original = replacement?.batchId === selectedId ? replacement : undefined;
        setAppendPreview({ batchId: selectedId, examId, files: [...files], pages: pagesPerStudent, original });
      }
      return false;
    },
  };

  function confirmAppendPreview() {
    const selection = appendPreview;
    if (!selection || appendPdfPending || !batchCanManage || selection.batchId !== selectedId || selection.examId !== examId || captureSelectionError(selection.files, selection.pages)) return;
    setAppendPreview(undefined);
    const original = selection.original;
    if (!original) { void uploadSources(selection.files, selection.pages); return; }
    void uploadSources(selection.files, selection.pages, async fileIds => {
          if (!fileIds[0]) throw new Error("尚未收到替代文件登记结果，请重试本次上传");
          await excludeCaptureFile(original.fileId, original.reason, fileIds[0]);
          if (isCurrent() && currentExam.current === examId) {
            setReplacement(value => value?.fileId === original.fileId ? undefined : value);
            await collection.load();
            message.success("替代答卷已登记，原选择的全部材料已退出有效输入；请等待新答卷处理完成");
          }
        });
  }

  async function startProcessing() {
    if (!detail || !batchCanManage) return;
    setActioning(true);
    try {
      await processCaptureBatch(detail.batch.id);
      await loadDetail(detail.batch.id, true);
      message.success("文件已进入页面处理队列");
    } catch (currentError) {
      message.error(formatError(currentError));
    } finally {
      setActioning(false);
    }
  }

  function reopenBatch() {
    setReopenReason("");
    setReopenOpen(true);
  }

  async function confirmReopen() {
    if (detail?.batch.id !== selectedId || !canEditSelectedBatch || !reopenReason.trim()) return;
    setActioning(true);
    try {
      await reopenCaptureBatch(detail.batch.id, reopenReason.trim());
      setReopenOpen(false);
      await Promise.all([loadBatches(), loadDetail(detail.batch.id, true)]);
      message.success("批次已重开");
    } catch (currentError) {
      message.error(formatError(currentError));
    } finally {
      setActioning(false);
    }
  }

  async function startPageProcessing(submissionId: string) {
    const submission = tabData.submissions.items.find(item => item.submission_id === submissionId);
    if (!batchCanManage || !detail || !submission) return;
    if (submission.grouping_blocked) {
      message.error("这份答卷尚未完成分组，请先核对缺页、文件失败或学生身份冲突");
      return;
    }
    setActioning(true);
    try {
      const result = await processSubmissionPages(submissionId);
      await loadDetail(detail.batch.id, true);
      message.success(result.runs.length > 0
        ? `已开始处理 ${result.runs.length} 页（版面对齐与题目切分）`
        : "已开始识别首张答卷模板");
    } catch (currentError) {
      message.error(formatError(currentError));
    } finally {
      setActioning(false);
    }
  }

  async function confirmQualityOverride() {
    if (!detail || !batchCanManage || qualityOverridePage?.capture_batch_id !== selectedId || !qualityOverridePage?.submission_page_id || !qualityOverrideReason.trim()) return;
    if (!isCurrent() || overrideRequest.current === qualityOverridePage) return;
    // 切页不取消服务端已受理的放行。原请求只能收起它自己的窗口，不能清掉下一页的理由。
    const ownsDialog = () => isCurrent() && selectedBatch.current === selectedId &&
      overrideTarget.current === qualityOverridePage && overrideRequest.current === qualityOverridePage;
    overrideRequest.current = qualityOverridePage;
    setOverriding(qualityOverridePage);
    try {
      const result = await overrideCapturePageQuality(
        qualityOverridePage.submission_page_id,
        qualityOverrideReason.trim(),
      );
      if (!ownsDialog()) return;
      await loadDetail(detail.batch.id, true);
      if (!ownsDialog()) return;
      setQualityOverridePage(undefined);
      setQualityOverrideReason("");
      message.success(`质量误判已放行，并恢复 ${result.registration_runs.length} 个版面对齐任务`);
    } catch (currentError) {
      if (ownsDialog()) message.error(formatError(currentError));
    } finally {
      if (overrideRequest.current === qualityOverridePage) {
        overrideRequest.current = undefined;
        setOverriding(undefined);
      }
    }
  }

  async function showPage(page: CapturePage) {
    if (page.capture_batch_id !== selectedId) return;
    const requestId = ++previewRequestRef.current;
    try {
      const blob = await downloadFileBlob(page.decoded_file_asset_id);
      if (requestId !== previewRequestRef.current) return;
      const url = URL.createObjectURL(blob.blob);
      setPreview((current) => {
        if (current?.url) URL.revokeObjectURL(current.url);
        return { url, page };
      });
    } catch (currentError) {
      if (requestId === previewRequestRef.current) message.error(formatError(currentError));
    }
  }

  async function rotatePage(page: CapturePage) {
    if (!batchCanManage || page.capture_batch_id !== selectedId) return;
    try {
      await updateCapturePage(page.id, {
        revision: page.revision,
        rotation_degrees: (page.rotation_degrees + 90) % 360,
      });
      await loadDetail(page.capture_batch_id, true);
      message.success("页面旋转已保存，后续处理将重新校验");
    } catch (currentError) {
      message.error(formatError(currentError));
    }
  }

  const { matchStudent, markUnknown, matchPage, changePageLifecycle, splitSubmission, mergeSubmissions } = useCaptureMatchActions({
    selectedId, loadMatching, loadDetail, applyMatchingOrganization, setActioning,
  });

  const fileColumns = captureFileColumns();
  const pageColumns = capturePageColumns({ batchCanManage, showPage, rotatePage, changePageLifecycle, setQualityOverrideReason, setQualityOverridePage });

  const progressPercent = useMemo(() => captureProgressPercent(detail?.batch), [detail?.batch]);
  const summary = useMemo(() => captureSummary(detail?.batch), [detail?.batch]);

  function clearTabTarget() {
    setLocated(current => current && { ...current, submissionId: "", pageId: "" });
  }

  async function locateCollectionTarget(target: CaptureCollectionTarget) {
    if (readDenied || uploading || locating || !target.batchId) return false;
    setLocating(true);
    setLocationError("");
    const sourceExam = examId;
    const request = ++locationRequest.current;
    try {
      const result = await getCaptureBatchSummary(target.batchId);
      if (request !== locationRequest.current || sourceExam !== currentExam.current) return false;
      if (result.batch.exam_id !== sourceExam) throw new Error("答卷不属于当前考试");
      mergeBatches(result.batch);
      setLocationChoices([]);
      selectLocatedAnswer({ batch: result.batch, submissionId: target.submissionId ?? "" }, target.tab);
      document.getElementById("capture-processing-records")?.scrollIntoView?.({ behavior: "smooth", block: "start" });
      return true;
    } catch (cause) {
      if (request === locationRequest.current && sourceExam === currentExam.current) setLocationError(formatError(cause));
      return false;
    } finally {
      if (request === locationRequest.current && sourceExam === currentExam.current) setLocating(false);
    }
  }

  async function prepareReplacement(issue: CaptureCollectionIssue, reason: string) {
    if (!issue.file_id || !await locateCollectionTarget({ batchId: issue.batch_id, tab: "files" })) throw new Error("暂时无法定位待替代材料，请刷新核对后重试");
    setPagesPerStudent(defaultPages && Number.isInteger(defaultPages) && defaultPages >= 1 && defaultPages <= 20 ? defaultPages : undefined);
    setReplacement({ fileId: issue.file_id, batchId: issue.batch_id, name: issue.name, reason, code: issue.code });
  }
  async function resolveRegistration(runId: string, action: "confirm" | "retry") {
    if (!batchCanManage || tabData.processing.error || !tabData.processing.data?.blockers.some(item => item.registration_run_id === runId && item.stage === "registration")) return;
    setActioning(true);
    try {
      if (action === "confirm") {
        await confirmRegistration(runId, "人工核对版面对齐边界与题目区域正确");
      } else {
        await retryRegistration(runId);
      }
      // 确认与重试成功后都回读当前批次；刷新和提示不属于某一个动作分支。
      await loadDetail(selectedId, true);
      message.success(action === "confirm" ? "版面对齐已确认" : "已重新排队对齐");
    } catch (currentError) {
      message.error(formatError(currentError));
    } finally {
      setActioning(false);
    }
  }
  return {
    user, examId, canManage, onCollectionChanged,
    message, form, batches, selectedId,
    setSelectedId, loading, loadingMoreBatches, hasMoreBatches,
    error, loadBatches, loadMoreBatches, modalOpen,
    setModalOpen, creating, newFilesInput, newFiles,
    setNewFiles, newPdfPending, setNewPdfPending, appendPdfPending,
    setAppendPdfPending, appendPreview, setAppendPreview, pendingCreation,
    actioning: actioning || Boolean(overriding && overriding === qualityOverridePage), preview, setPreview, correctionRunId,
    setCorrectionRunId, activeTab, setActiveTab, pagesPerStudent,
    setPagesPerStudent, locatedSubmission, selectLocatedAnswer,
    locationError, setLocationAttempt, locating,
    locationChoices, replacement, setReplacement, detail,
    detailError, detailLoading, matching, matchingError,
    matchingLoading, matchingMoreLoading, matchingMoreError, loadMoreMatching, tabData, tabTarget, clearTabTarget, loadDetail, loadMatching,
    uploading, pendingUpload, retryUpload, discardUpload,
    collection, supplement, canCreateBatch, reopenOpen,
    setReopenOpen, reopenReason, setReopenReason, qualityOverridePage,
    setQualityOverridePage, qualityOverrideReason, setQualityOverrideReason, previewRequestRef,
    canEditSelectedBatch, batchCanManage, matchingReadOnlyReason, submitBatch,
    uploadProps, confirmAppendPreview, startProcessing, reopenBatch,
    confirmReopen, startPageProcessing, confirmQualityOverride, showPage,
    matchStudent, markUnknown, matchPage, splitSubmission,
    mergeSubmissions, fileColumns, pageColumns, progressPercent,
    summary, locateCollectionTarget,
    prepareReplacement, resolveRegistration,
  };
}
