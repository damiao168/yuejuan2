import { useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { useQuery } from "@tanstack/react-query";
import { Alert, Button, Spin } from "antd";
import { getProcessingExceptionImage, type ProcessingExceptionContext } from "../../../api/processing";
import { getUserErrorMessage } from "../../../api/client";
import { useAuth } from "../../../auth/AuthContext";
import { sessionAuthorizationKey } from "../../../auth/session";
import { processingExceptionContextOptions } from "./processingQueries";

function renderExceptionMaterial(value: ProcessingExceptionContext | undefined, error: string, retry: ReactNode, examId: string, onNavigate: ((path: string) => void) | undefined) {
  if (error) {
    return <Alert type="error" showIcon message={error} action={retry} />;
  }
  if (!value) {
    return <Spin tip="正在读取异常页面" />;
  }
  return <>
    <p>考号：{value.candidate_no || "尚未匹配"} · 第 {value.page_no} 页</p>
    <details><summary>排障信息</summary><p className="muted-text">答卷：{value.submission_id} · 页面：{value.exception.page_id}</p></details>
    {value.capture_batch_id && onNavigate ? <Button onClick={() => onNavigate(`/exams/${encodeURIComponent(examId)}/capture?batch=${encodeURIComponent(value.capture_batch_id!)}&submission=${encodeURIComponent(value.submission_id)}&page=${encodeURIComponent(value.capture_page_id || "")}&tab=${value.exception.code === "BLOCKED_MISSING_IDENTITY" || value.exception.code === "BLOCKED_MISSING_PAGE" ? "matching" : "image-quality"}`)}>打开本页处理工作区</Button> : null}
  </>;
}

type EvidenceProps = Readonly<{ id: string; examId: string; onNavigate?: (path: string) => void }>;

export function ProcessingExceptionEvidence(props: EvidenceProps) {
  const { user } = useAuth();
  const authorization = sessionAuthorizationKey(user);
  return <ProcessingExceptionMaterial key={JSON.stringify([authorization, props.examId, props.id])} {...props} authorization={authorization} />;
}

function ProcessingExceptionMaterial({ id, examId, onNavigate, authorization }: EvidenceProps & { authorization: string }) {
  const context = useQuery(processingExceptionContextOptions(authorization, examId, id));
  const [attempt, setAttempt] = useState(0);
  const [retrying, setRetrying] = useState(false);
  const retryPending = useRef(false);
  const value = !retrying && !context.isFetching && !context.isError ? context.data : undefined;
  const read = useMemo(() => value ? { value, attempt } : null, [value, attempt]);
  const [image, setImage] = useState<{ read: typeof read; url?: string; error?: string; release?: () => void }>();
  const visibleImage = read && image?.read === read ? image : undefined;
  useEffect(() => {
    if (!read) return;
    const controller = new AbortController();
    let objectURL = "";
    function release() {
      if (!objectURL) return;
      URL.revokeObjectURL(objectURL);
      objectURL = "";
    }
    void getProcessingExceptionImage(id, controller.signal).then(response => {
      if (controller.signal.aborted) return;
      objectURL = URL.createObjectURL(response.blob);
      setImage({ read, url: objectURL, release });
    }).catch(cause => {
      if (!controller.signal.aborted) setImage({ read, error: getUserErrorMessage(cause, "异常页原图读取失败") });
    });
    // URL 只归当前证据窗口所有。关闭、切换或重读时中止旧原图并释放本地 URL。
    return () => { controller.abort(); release(); };
  }, [id, read]);
  const retry = <Button loading={retrying} onClick={async () => {
    // 同一事件中按钮可能尚未重绘，先占用重试，避免第二次读取取消第一次请求。
    if (retryPending.current) return;
    retryPending.current = true;
    setRetrying(true);
    try { await context.refetch(); }
    finally { retryPending.current = false; setAttempt(current => current + 1); setRetrying(false); }
  }}>重试页面材料</Button>;
  const error = context.isError && !retrying ? getUserErrorMessage(context.error, "异常页面材料读取失败") : "";
  return <section aria-label="异常页面材料">
    {renderExceptionMaterial(value, error, retry, examId, onNavigate)}
    {visibleImage?.error ? <Alert type="error" showIcon message={visibleImage.error} action={retry} /> : null}
    {visibleImage?.url ? <img src={visibleImage.url} alt={`异常页原图，第 ${value?.page_no} 页`} style={{ maxWidth: "100%", maxHeight: 540 }} onError={() => {
      visibleImage.release?.();
      setImage(current => current === visibleImage ? { read, error: "异常页原图显示失败，请重试" } : current);
    }} /> : null}
  </section>;
}
