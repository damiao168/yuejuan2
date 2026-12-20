import { useCallback, useEffect, useRef, useState, type Dispatch, type SetStateAction } from "react";
import { getCaptureBatchWorkbench, getMatchingQueue, type CaptureBatch, type CaptureBatchWorkbench, type MatchingOrganizationResult, type MatchingQueue } from "../../api/capture";
import { getUserErrorMessage } from "../../api/client";

function updateMatchingRows(queue: MatchingQueue, rows: MatchingQueue["submissions"], removedId?: string) {
  const items = new Map(queue.submissions.map(item => [item.id, item]));
  if (removedId) items.delete(removedId);
  for (const item of rows) {
    items.set(item.id, queue.pagination ? { ...item, page_count: item.page_count ?? item.pages.length, pages: [] } : item);
  }
  return { ...queue, submissions: Array.from(items.values()).sort((a, b) => a.id.localeCompare(b.id)) };
}

export function useCaptureBatchDetail(
  mergeBatches: (batch: CaptureBatch) => void,
  setActiveTab: Dispatch<SetStateAction<string>>,
  selectedId: string,
  activeTab: string,
  preferredTab?: string,
  linkedSubmissionId?: string,
) {
  const [detail, setDetail] = useState<CaptureBatchWorkbench>();
  const [detailLoading, setDetailLoading] = useState(false);
  const [matching, setMatching] = useState<MatchingQueue>();
  const [matchingLoading, setMatchingLoading] = useState(false);
  const [detailError, setDetailError] = useState<string>();
  const [matchingError, setMatchingError] = useState<string>();
  const [matchingMoreLoading, setMatchingMoreLoading] = useState(false);
  const [matchingMoreError, setMatchingMoreError] = useState<string>();
  // 详情与匹配分别计代次；切批次或重置后，两类旧请求都不能回填当前面板。
  const detailRequestRef = useRef(0);
  const matchingRequestRef = useRef(0);
  const matchingAbort = useRef<AbortController>(undefined);
  const matchingMoreRequest = useRef<AbortController>(undefined);
  const matchingState = useRef({ queue: matching, linkedSubmissionId });
  matchingState.current = { queue: matching, linkedSubmissionId };
  const scope = useRef(selectedId);
  const locationTab = useRef(preferredTab);
  locationTab.current = preferredTab;
  const matchingScope = useRef(activeTab === "matching" ? selectedId : "");
  // 渲染时就切断旧对象的请求；不能等 effect 才让旧页和新批次按钮失效。
  if (scope.current !== selectedId) {
    scope.current = selectedId;
    detailRequestRef.current += 1;
  }
  const matchingBatchId = activeTab === "matching" ? selectedId : "";
  if (matchingScope.current !== matchingBatchId) {
    matchingScope.current = matchingBatchId;
    matchingRequestRef.current += 1;
  }
  useEffect(() => () => {
    detailRequestRef.current += 1;
    matchingRequestRef.current += 1;
  }, []);
  useEffect(() => {
    if (!matchingBatchId) return;
    return () => {
      matchingAbort.current?.abort();
      matchingMoreRequest.current?.abort();
      matchingMoreRequest.current = undefined;
    };
  }, [matchingBatchId]);

  const loadDetail = useCallback(
    async (batchId: string, quiet = false) => {
      if (!batchId || batchId !== scope.current) return;
      const requestId = ++detailRequestRef.current;
      setDetailError(undefined);
      if (!quiet) { setDetail(undefined); setDetailLoading(true); }
      try {
        const result = await getCaptureBatchWorkbench(batchId);
        if (requestId !== detailRequestRef.current) return;
        if (result.batch.id !== batchId) throw new Error("返回的批次不匹配，请重试");
        setDetail(result);
        const preferred = locationTab.current;
        if (!quiet && preferred && ["issues", "files", "image-quality", "processing", "matching"].includes(preferred)) setActiveTab(preferred);
        else if (!quiet && (result.batch.failed_count > 0 || result.batch.review_count > 0)) {
          setActiveTab(current => current === "files" ? "issues" : current);
        }
        mergeBatches(result.batch);
      } catch (currentError) {
        if (requestId !== detailRequestRef.current) return;
        setDetailError(getUserErrorMessage(currentError, "批次加载失败，请重试"));
      } finally {
        if (requestId === detailRequestRef.current) setDetailLoading(false);
      }
    },
    [setActiveTab, mergeBatches],
  );

  const loadMatching = useCallback(
    async (batchId: string, affectedSubmissionId?: string, linkTo?: string) => {
      if (!batchId || batchId !== matchingScope.current) return;
      const requestId = ++matchingRequestRef.current;
      matchingAbort.current?.abort();
      matchingMoreRequest.current?.abort();
      matchingMoreRequest.current = undefined;
      setMatchingMoreLoading(false);
      setMatchingMoreError(undefined);
      const controller = new AbortController();
      matchingAbort.current = controller;
      setMatchingError(undefined);
      const { queue: previous } = matchingState.current;
      const linkedSubmissionId = linkTo ?? matchingState.current.linkedSubmissionId;
      const targeted = previous?.batch_id === batchId && previous.pagination ? affectedSubmissionId : undefined;
      if (!targeted) {
        setMatching(undefined);
        setMatchingLoading(true);
      }
      try {
        let result = await getMatchingQueue(batchId, controller.signal, targeted ? { submission_id: targeted } : undefined);
        if (result.batch_id !== batchId) throw new Error("返回的匹配队列不属于当前批次，请重试");
        if (targeted && previous?.pagination) {
          if (result.exam_id !== previous.exam_id) throw new Error("返回的答卷不属于当前考试，请重试");
          // 变动可能发生在后续页。定向更新保留已有答卷和继续加载位置。
          result = {
            ...updateMatchingRows(previous, result.submissions, targeted),
            pagination: { ...previous.pagination, revision: previous.pagination.revision + 1 },
          };
        } else if (result.pagination && linkedSubmissionId && !result.submissions.some(item => item.id === linkedSubmissionId)) {
          if (requestId !== matchingRequestRef.current) return;
          const linked = await getMatchingQueue(batchId, controller.signal, { submission_id: linkedSubmissionId });
          if (linked.batch_id !== batchId || linked.exam_id !== result.exam_id) throw new Error("定位结果不属于当前批次，请重试");
          if (requestId !== matchingRequestRef.current) return;
          const selected = linked.submissions.find(item => item.id === linkedSubmissionId);
          if (selected) result = updateMatchingRows(result, [selected]);
          else setMatchingMoreError("未在当前批次找到定位的答卷，请重新核对");
        }
        if (requestId === matchingRequestRef.current) setMatching(result);
      } catch (currentError) {
        if (requestId !== matchingRequestRef.current) return;
        setMatchingError(getUserErrorMessage(currentError, "匹配队列加载失败，请重试"));
      } finally {
        if (matchingAbort.current === controller) matchingAbort.current = undefined;
        if (requestId === matchingRequestRef.current) setMatchingLoading(false);
      }
    },
    [],
  );

  async function loadMoreMatching() {
    const next = matching?.pagination?.nextCursor;
    if (!matching || matching.batch_id !== matchingScope.current || !next || matchingAbort.current || matchingMoreRequest.current) return;
    const generation = matchingRequestRef.current;
    const controller = new AbortController();
    matchingMoreRequest.current = controller;
    setMatchingMoreLoading(true);
    setMatchingMoreError(undefined);
    try {
      const result = await getMatchingQueue(matching.batch_id, controller.signal, { cursor: next });
      const pagination = result.pagination;
      if (!pagination || result.batch_id !== matching.batch_id || result.exam_id !== matching.exam_id) throw new Error("续页不属于当前批次，请重试");
      if (generation !== matchingRequestRef.current) return;
      setMatching(current => current && {
        ...updateMatchingRows(current, result.submissions),
        pagination: { ...pagination, revision: current.pagination?.revision ?? 0 },
      });
    } catch (error) {
      if (generation === matchingRequestRef.current) setMatchingMoreError(getUserErrorMessage(error, "更多答卷读取失败，请重试"));
    } finally {
      if (matchingMoreRequest.current === controller) {
        matchingMoreRequest.current = undefined;
        setMatchingMoreLoading(false);
      }
    }
  }

  const matchingBaseRequest = matchingRequestRef.current;
  async function applyMatchingOrganization(batchId: string, result: MatchingOrganizationResult) {
    if (batchId !== matchingScope.current) return;
    if (result.batch_id !== batchId) {
      await loadMatching(batchId);
      return;
    }
    if (result.view === "changes") {
      // 若队列已重新读取，重新核对当前批次，避免把旧批次的变动写到新队列。
      if (matchingBaseRequest !== matchingRequestRef.current || matching?.batch_id !== batchId || matching.exam_id !== result.exam_id) {
        await loadMatching(batchId);
        return;
      }
      setMatching(current => {
        if (!current || current.batch_id !== batchId || current.exam_id !== result.exam_id) return current;
        const updated = updateMatchingRows(current, result.submissions, result.removed_submission_id);
        if (updated.pagination) updated.pagination = { ...updated.pagination, revision: updated.pagination.revision + 1 };
        return updated;
      });
    } else {
      // 旧网关返回完整队列，直接替换，免去额外一次读取。
      setMatching(result);
    }
    matchingRequestRef.current += 1;
    matchingAbort.current?.abort();
    matchingAbort.current = undefined;
    matchingMoreRequest.current?.abort();
    matchingMoreRequest.current = undefined;
    setMatchingMoreLoading(false);
    setMatchingMoreError(undefined);
    setMatchingError(undefined);
    setMatchingLoading(false);
  }

  const resetDetail = useCallback(() => {
    detailRequestRef.current += 1;
    matchingRequestRef.current += 1;
    matchingAbort.current?.abort();
    matchingAbort.current = undefined;
    matchingMoreRequest.current?.abort();
    matchingMoreRequest.current = undefined;
    setDetail(undefined);
    setMatching(undefined);
    setDetailError(undefined);
    setMatchingError(undefined);
    setDetailLoading(false);
    setMatchingLoading(false);
    setMatchingMoreLoading(false);
    setMatchingMoreError(undefined);
  }, []);

  return { detail: detail?.batch.id === selectedId ? detail : undefined, detailError, detailLoading,
    matching: matching?.batch_id === matchingBatchId ? matching : undefined, matchingError, applyMatchingOrganization, matchingLoading,
    loadDetail, loadMatching, loadMoreMatching, matchingMoreLoading, matchingMoreError, resetDetail };
}
