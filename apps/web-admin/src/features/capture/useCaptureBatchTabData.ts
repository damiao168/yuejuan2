import { useCallback, useEffect, useRef, useState } from "react";
import {
  getProcessingSummary, listCaptureBatchFiles, listCaptureBatchPages, listCaptureBatchSubmissions, listCaptureUploadGroups, type QualityPageFilter,
} from "../../api/capture";
import { getUserErrorMessage } from "../../api/client";

interface PanelRead<T> {
  key: string;
  data?: T;
  error?: string;
  loading: boolean;
}

function usePanelRead<T>(key: string, load: (signal: AbortSignal) => Promise<T>) {
  const [state, setState] = useState<PanelRead<T>>();
  const request = useRef(0);
  const activeRequest = useRef<AbortController>(undefined);
  const scope = useRef({ key, load });
  // 批次、筛选与游标在渲染时切换。旧窗口的响应在 effect 清理前到达也不能写回。
  if (scope.current.key !== key) request.current += 1;
  scope.current = { key, load };

  const refresh = useCallback(async () => {
    const { key, load } = scope.current;
    if (!key) return;
    const generation = ++request.current;
    activeRequest.current?.abort();
    const controller = new AbortController();
    activeRequest.current = controller;
    setState(current => ({ key, data: current?.key === key ? current.data : undefined, loading: true }));
    try {
      const data = await load(controller.signal);
      if (generation === request.current) setState({ key, data, loading: false });
    } catch (cause) {
      if (generation !== request.current) return;
      setState(current => ({ key, data: current?.data, error: getUserErrorMessage(cause, "读取失败，请重试"), loading: false }));
    }
  }, []);

  useEffect(() => {
    if (!key) return;
    void refresh();
    return () => {
      request.current += 1;
      activeRequest.current?.abort();
    };
  }, [key, refresh]);

  const current = key && state?.key === key ? state : undefined;
  return { data: current?.data, error: current?.error, loading: Boolean(key) && (current?.loading ?? true), refresh };
}

export interface CaptureWindow<T> {
  items: T[];
  hasData: boolean;
  loading: boolean;
  error?: string;
  page: number;
  pageSize: number;
  hasMore: boolean;
  next: () => void;
  previous: () => void;
  refresh: () => Promise<void>;
}

const firstWindow = [""];
const windowSize = 20;

export function useCaptureWindow<T>(scope: string, load: (cursor: string, signal: AbortSignal) => Promise<{ items: T[]; next_cursor: string; has_more: boolean }>): CaptureWindow<T> {
  const [navigation, setNavigation] = useState<{ scope: string; cursors: string[] }>();
  // 只保留返回上一页所需的游标；每次只保存当前一页材料。
  const cursors = navigation?.scope === scope ? navigation.cursors : firstWindow;
  const cursor = cursors[cursors.length - 1];
  const { data, error, loading, refresh } = usePanelRead(scope ? JSON.stringify([scope, cursor]) : "", signal => load(cursor, signal));
  const nextCursor = data?.has_more && data.next_cursor !== cursor ? data.next_cursor : "";
  return {
    items: data?.items ?? [], hasData: Boolean(data), loading, error, page: cursors.length, pageSize: windowSize, hasMore: Boolean(nextCursor), refresh,
    next: () => { if (!loading && nextCursor) setNavigation({ scope, cursors: [...cursors, nextCursor] }); },
    previous: () => { if (!loading && cursors.length > 1) setNavigation({ scope, cursors: cursors.slice(0, -1) }); },
  };
}

export function useCaptureBatchTabData(batchId: string, activeTab: string, target: { pageId?: string; submissionId?: string }) {
  const issueTab = activeTab === "issues";
  const fileTab = activeTab === "files";
  const qualityTab = activeTab === "image-quality";
  const processingTab = activeTab === "processing";
  const targetScope = JSON.stringify([batchId, target.pageId, target.submissionId]);
  const [qualitySelection, setQualitySelection] = useState<{ scope: string; filter: QualityPageFilter }>();
  const qualityFilter = qualitySelection?.scope === targetScope ? qualitySelection.filter : "all";
  const setQualityFilter = (filter: QualityPageFilter) => setQualitySelection({ scope: targetScope, filter });

  const files = useCaptureWindow(batchId && (issueTab || fileTab) ? JSON.stringify([batchId, activeTab]) : "", async (cursor, signal) => {
    const response = await listCaptureBatchFiles(batchId, { limit: windowSize, cursor, scope: issueTab ? "failed" : undefined }, signal);
    return { ...response, items: response.files };
  });
  const pages = useCaptureWindow(batchId && (issueTab || fileTab || qualityTab)
    ? JSON.stringify([targetScope, activeTab, qualityTab ? qualityFilter : ""]) : "", async (cursor, signal) => {
    const response = await listCaptureBatchPages(batchId, {
      limit: windowSize, cursor, order: "sequence", scope: issueTab ? "issues" : qualityTab ? "quality" : "all",
      quality: qualityTab ? qualityFilter : undefined, page_id: target.pageId, submission_id: target.submissionId,
    }, signal);
    return { ...response, items: response.pages };
  });
  const groups = useCaptureWindow(batchId && (issueTab || fileTab) ? batchId : "", async (cursor, signal) => {
    const response = await listCaptureUploadGroups(batchId, { limit: windowSize, cursor }, signal);
    return { ...response, items: response.groups };
  });
  const submissions = useCaptureWindow(batchId && processingTab ? targetScope : "", async (cursor, signal) => {
    const response = await listCaptureBatchSubmissions(batchId, { limit: windowSize, cursor, submission_id: target.submissionId }, signal);
    return { ...response, items: response.submissions };
  });

  const [answerSelection, setAnswerSelection] = useState<{ scope: string; submissionId: string }>();
  const selectedSubmissionId = answerSelection?.scope === targetScope ? answerSelection.submissionId : target.submissionId ?? "";
  const selectSubmission = (submissionId: string) => setAnswerSelection({ scope: targetScope, submissionId });
  const currentSubmission = submissions.items.find(item => item.submission_id === selectedSubmissionId);
  const processing = usePanelRead(batchId && processingTab && currentSubmission ? JSON.stringify([batchId, selectedSubmissionId]) : "", async signal => {
    // 答卷必须先由当前批次的有界列表确认。回读只针对展开的答卷，翻页后不再读取原答卷。
    const result = await getProcessingSummary(selectedSubmissionId, signal);
    if (result.submission_id !== selectedSubmissionId) throw new Error("返回的处理信息不属于当前答卷，请重试");
    return result;
  });

  const refresh = useCallback(async () => {
    await Promise.all([files.refresh(), pages.refresh(), groups.refresh(), submissions.refresh(), processing.refresh()]);
  }, [files.refresh, pages.refresh, groups.refresh, submissions.refresh, processing.refresh]);

  return { files, pages, groups, submissions, processing, selectedSubmissionId, selectSubmission, qualityFilter, setQualityFilter, refresh };
}
