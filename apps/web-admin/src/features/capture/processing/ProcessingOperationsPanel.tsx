import { useLayoutEffect, useMemo, useRef, useState } from "react";
import { useInfiniteQuery, useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Alert, App, Button, Descriptions, Input, Modal, Select, Space, type TableColumnsType } from "antd";
import { RefreshCw } from "lucide-react";
import { ApiClientError, getUserErrorMessage } from "../../../api/client";
import {
  assignProcessingException,
  getProcessingSummary,
  listProcessingExceptions,
  resolveProcessingException,
  retryProcessingException,
  type ProcessingException,
  type ProcessingExceptionSeverity,
  type ProcessingExceptionStatus,
} from "../../../api/processing";
import { useAuth } from "../../../auth/AuthContext";
import { sessionAuthorizationKey } from "../../../auth/session";
import { EmptyState } from "../../../components/common/PageState";
import { ResponsiveTable } from "../../../components/common/ResponsiveTable";
import { StatusTag } from "../../../components/common/StatusTag";
import { hashQueryParam } from "../../../router/query";
import { listProcessingActors } from "../../../api/workflowActors";
import { ProcessingExceptionEvidence } from "./ProcessingExceptionEvidence";
import { processingExceptionContextOptions, ProcessingExceptionMismatch, processingReadOptions, processingScopeKey } from "./processingQueries";
import type { StatusTone } from "../../../types";

function formatError(error: unknown) {
  if (error instanceof ApiClientError) {
    console.warn(`API 请求失败 ${error.status} ${error.code}`, error);
  }
  return getUserErrorMessage(error, "操作失败，请稍后重试");
}
function formatTime(value?: string) {
  if (!value) return "-";
  const parsed = new Date(value);
  return Number.isNaN(parsed.getTime()) ? value : parsed.toLocaleString("zh-CN", { hour12: false });
}

const processingStageLabels: Record<string, string> = {
  RECEIVED: "已接收",
  VALIDATED: "已校验",
  QUALITY_CHECKED: "质量检查",
  REGISTERED: "版面校正",
  IDENTIFIED: "身份识别",
  PARSED: "内容识别",
  SEGMENTED: "题目切分",
  READY: "可阅卷"
};

const processingIssueLabels: Record<string, string> = {
  BLOCKED_MISSING_IDENTITY: "未识别到考生信息",
  BLOCKED_MISSING_PAGE: "答题卡页数不完整",
  BLOCKED_BAD_ALIGNMENT: "版面校正失败",
  BLOCKED_LOW_IMAGE_QUALITY: "图像质量不达标",
  OCR_LOW_CONFIDENCE: "文字识别置信度偏低",
  MATH_PARSE_FAILED: "数学内容解析失败",
  CHEMISTRY_PARSE_FAILED: "化学内容解析失败",
  TABLE_PARSE_FAILED: "表格解析失败",
  DIAGRAM_PARSE_FAILED: "图形解析失败",
  SEGMENTATION_FAILED: "题目切分失败"
};

function processingStageLabel(stage: string) {
  return processingStageLabels[stage] ?? stage;
}

function processingIssueLabel(code: string) {
  return processingIssueLabels[code] ?? code;
}

function processingExceptionTone(exception: ProcessingException): StatusTone {
  if (exception.severity === "P0" || exception.severity === "P1") return "danger";
  if (exception.severity === "P2") return "warning";
  return "neutral";
}

// 接口保留 P0–P3 用于筛选与兼容；教师按处理优先级阅读，是否阻断仍单独使用 blocking 的真实状态。
const processingPriorityLabels: Record<ProcessingExceptionSeverity, string> = { P0: "立即处理", P1: "优先处理", P2: "常规处理", P3: "稍后处理" };

function processingExceptionStatusTone(status: string): StatusTone {
  if (status === "resolved") return "success";
  if (status === "assigned") return "processing";
  return "warning";
}

function processingExceptionStatusLabel(status: string) {
  if (status === "resolved") return "已解决";
  if (status === "assigned") return "已指派";
  return "待处理";
}

function processingAssigneeLabel(exception: ProcessingException) {
  // 是否已指派取绑定 ID；展示只用业务摘要，不把缺失的人员资料替换成 UUID。
  if (!exception.assigned_to) return "未指派";
  const name = exception.assigned_to_name?.trim();
  const username = exception.assigned_to_username?.trim();
  if (!name) return username || "已指派，人员资料暂不可用";
  const usernameSuffix = username ? `（${username}）` : "";
  return `${name}${usernameSuffix}`;
}

type ProcessingOperationsProps = Readonly<{ examId: string; canManage: boolean; onNavigate?: (path: string) => void }>;

type ProcessingCommand = ({ kind: "retry" } | { kind: "assign" | "resolve"; value: string }) & { exception: ProcessingException };

export function ProcessingOperationsPanel(props: ProcessingOperationsProps) {
  const { user } = useAuth();
  const authorization = sessionAuthorizationKey(user);
  // 授权或考试变化会同时清空异常、人员选项和窗口。旧请求的回执不能作用于新实例。
  return <ProcessingOperationsWorkspace key={JSON.stringify([authorization, props.examId])} {...props} authorization={authorization} />;
}

function ProcessingOperationsWorkspace({ examId, canManage, onNavigate, authorization }: ProcessingOperationsProps & { authorization: string }) {
  const { message } = App.useApp();
  const client = useQueryClient();
  const scope = processingScopeKey(authorization, examId);
  const focusedExceptionID = hashQueryParam("exception");
  const [severity, setSeverity] = useState<ProcessingExceptionSeverity>();
  const [status, setStatus] = useState<ProcessingExceptionStatus | undefined>("open");
  const [assigning, setAssigning] = useState<ProcessingException | null>(null);
  const [assigneeID, setAssigneeID] = useState("");
  const [resolving, setResolving] = useState<ProcessingException | null>(null);
  const [resolution, setResolution] = useState("");
  const focusVisit = useMemo(() => ({ focusedExceptionID }), [focusedExceptionID]);
  const [evidenceSelection, setEvidenceSelection] = useState<{ visit: typeof focusVisit; exception: ProcessingException | null }>();
  function showEvidence(exception: ProcessingException | null) {
    setEvidenceSelection({ visit: focusVisit, exception });
  }

  const summaryQuery = useQuery({
    ...processingReadOptions, queryKey: [...scope, "summary"],
    queryFn: ({ signal }) => getProcessingSummary(examId, signal),
  });
  const listQuery = useInfiniteQuery({
    ...processingReadOptions, queryKey: [...scope, "exceptions", severity, status],
    initialPageParam: "",
    queryFn: ({ pageParam, signal }) => listProcessingExceptions({ examId, severity, status, limit: 25, ...(pageParam ? { cursor: pageParam } : {}) }, signal),
    getNextPageParam: (last, _pages, _param, used) => last.has_more && last.next_cursor && !used.includes(last.next_cursor) ? last.next_cursor : undefined,
  });
  const readDenied = [summaryQuery.error, listQuery.error].some(error => error instanceof ApiClientError && [401, 403].includes(error.status));
  const canCommand = canManage && !readDenied;
  const focus = useQuery({ ...processingExceptionContextOptions(authorization, examId, focusedExceptionID), enabled: Boolean(focusedExceptionID) && !readDenied });
  const people = useQuery({
    ...processingReadOptions, queryKey: [...scope, "actors", canCommand ? assigning?.id : undefined],
    queryFn: ({ signal }) => listProcessingActors(examId, signal),
    enabled: Boolean(assigning) && canCommand,
  });

  // 汇总与列表独立降级。分页失败保留已加载的记录；明确的授权拒绝需要同时隐藏旧读和证据。
  const summary = !readDenied && !summaryQuery.isError ? summaryQuery.data?.summary : undefined;
  const exceptions = Array.from(new Map((readDenied || (listQuery.isError && !listQuery.isFetchNextPageError) ? [] : listQuery.data?.pages ?? [])
    .flatMap(page => page.exceptions)
    .filter(item => item.exam_id === examId)
    .map(item => [item.id, item])).values());
  const loading = summaryQuery.isFetching || (listQuery.isFetching && !listQuery.isFetchingNextPage);
  const error = summaryQuery.isError && listQuery.isError ? formatError(summaryQuery.error)
    : summaryQuery.isError || listQuery.isError ? "部分处理状态暂时无法加载，可稍后刷新。" : null;
  const focusError = readDenied || focus.isError
    ? focus.error instanceof ProcessingExceptionMismatch ? "该异常不属于当前考试，请核对入口。" : "未能读取指定异常，请在列表中查找或重试。"
    : "";
  const focusedException = !focusError ? focus.data?.exception : undefined;
  const viewing = readDenied ? null : evidenceSelection?.visit === focusVisit ? evidenceSelection.exception : focusedException;
  const actors = !people.isError && canCommand ? people.data ?? [] : [];
  const actorLoading = people.isFetching;
  const actorError = people.isError ? getUserErrorMessage(people.error, "处理人员加载失败") : "";

  // 列表筛选不是写权限。一条命令在途时可切换筛选，成功后只刷新仍在展示的授权范围。
  const permission = useMemo(() => ({ canCommand }), [canCommand]);
  const activePermission = useRef<typeof permission | null>(null);
  const commandBusy = useRef(false);
  useLayoutEffect(() => {
    activePermission.current = permission;
    if (!permission.canCommand) { setAssigning(null); setResolving(null); }
    return () => { activePermission.current = null; };
  }, [permission]);
  useLayoutEffect(() => { if (readDenied) setEvidenceSelection(undefined); }, [readDenied]);

  function refresh() {
    return client.resetQueries({
      queryKey: scope,
      predicate: query => ["summary", "exceptions", "context"].includes(String(query.queryKey[scope.length])),
    });
  }
  async function loadMore() {
    if (!listQuery.hasNextPage || listQuery.isFetching || commandBusy.current) return;
    await listQuery.fetchNextPage({ cancelRefetch: false });
  }

  const command = useMutation({
    // 显式命令失败后由用户决定是否重试，断网重连不能自动续发旧窗口的操作。
    retry: false, networkMode: "always",
    mutationFn: async (input: ProcessingCommand & { permission: typeof permission }): Promise<void> => {
      if (activePermission.current !== input.permission || !input.permission.canCommand || input.exception.exam_id !== examId) {
        throw new Error("当前考试或权限已变化，请刷新后重试。");
      }
      switch (input.kind) {
        case "retry": await retryProcessingException(input.exception.id); break;
        case "assign": await assignProcessingException(input.exception.id, input.value); break;
        case "resolve": await resolveProcessingException(input.exception.id, input.value); break;
      }
    },
    onSuccess: async (_result, input) => {
      if (activePermission.current !== input.permission) return;
      if (input.kind === "assign") {
        setAssigning(current => current?.id === input.exception.id ? null : current);
      } else if (input.kind === "resolve") {
        setResolving(current => current?.id === input.exception.id ? null : current);
      }
      message.success({ retry: "已重新进入处理队列", assign: "已指派处理人", resolve: "异常已标记为解决" }[input.kind]);
      await refresh();
    },
    onError: (error, input) => {
      if (activePermission.current === input.permission) message.error(formatError(error));
    },
    onSettled: () => { commandBusy.current = false; },
  });
  const actioning = command.isPending ? `${command.variables.kind}:${command.variables.exception.id}` : null;
  function startCommand(input: ProcessingCommand) {
    if (!canCommand || activePermission.current !== permission || commandBusy.current || input.exception.exam_id !== examId || input.exception.status === "resolved") return;
    commandBusy.current = true;
    command.mutate({ ...input, permission });
  }
  function assign() {
    if (!assigning || !canCommand) return;
    const id = assigneeID.trim();
    if (actorLoading || !actors.some(actor => actor.id === id)) {
      message.warning("请选择本校有处理权限的启用人员");
      return;
    }
    startCommand({ kind: "assign", exception: assigning, value: id });
  }
  function resolve() {
    if (!resolving || !canCommand) return;
    const note = resolution.trim();
    if (!note) {
      message.warning("请填写处理说明");
      return;
    }
    startCommand({ kind: "resolve", exception: resolving, value: note });
  }

  const exceptionColumns: TableColumnsType<ProcessingException> = [
    {
      title: "问题",
      key: "issue",
      render: (_, exception) => (
        <div className="capture-identity-cell">
          <strong>{processingIssueLabel(exception.code)}</strong>
          <span className="muted-text">考号 {exception.candidate_no || "尚未匹配"} · {exception.page_no ? `第 ${exception.page_no} 页` : "页号待核对"}</span>
        </div>
      )
    },
    {
      title: "处理优先级",
      dataIndex: "severity",
      width: 96,
      render: (_value, exception) => <StatusTag tone={processingExceptionTone(exception)}>{processingPriorityLabels[exception.severity] ?? "待核对优先级"}</StatusTag>
    },
    {
      title: "状态",
      dataIndex: "status",
      width: 100,
      render: (value: string) => <StatusTag tone={processingExceptionStatusTone(value)}>{processingExceptionStatusLabel(value)}</StatusTag>
    },
    {
      title: "处理人",
      dataIndex: "assigned_to",
      width: 132,
      render: (_value: string | undefined, exception) => processingAssigneeLabel(exception)
    },
    {
      title: "更新时间",
      dataIndex: "updated_at",
      width: 168,
      render: formatTime
    },
    {
      title: "操作",
      key: "actions",
      width: 220,
      render: (_, exception) => (
        <Space className="table-actions" size={4} wrap>
          <Button size="small" onClick={() => showEvidence(exception)}>查看异常页</Button>
          {canCommand && exception.status !== "resolved" && exception.retry_source_id ? (
            <Button
              size="small"
              loading={actioning === `retry:${exception.id}`}
              onClick={() => startCommand({ kind: "retry", exception })}
            >
              重试
            </Button>
          ) : null}
          {canCommand && exception.status !== "resolved" ? (
            <Button
              size="small"
              loading={actioning === `assign:${exception.id}`}
              onClick={() => {
                setAssigneeID(exception.assigned_to ?? "");
                setAssigning(exception);
              }}
            >
              指派
            </Button>
          ) : null}
          {canCommand && exception.status !== "resolved" ? (
            <Button
              size="small"
              loading={actioning === `resolve:${exception.id}`}
              onClick={() => {
                setResolution("");
                setResolving(exception);
              }}
            >
              解决
            </Button>
          ) : null}
        </Space>
      )
    }
  ];

  const stageItems = (summary?.by_stage ?? []).filter((item) => item.count > 0);

  return (
    <section className="workspace-section">
      <div className="section-head">
        <div>
          <h2>处理状态</h2>
          <p>按页面汇总导入、质量检查、识别和切题状态。</p>
        </div>
        <Button icon={<RefreshCw size={16} />} loading={loading} onClick={() => void refresh()}>
          刷新
        </Button>
      </div>

      {error ? (
        <Alert
          type="warning"
          showIcon
          message="处理状态未完全加载"
          description={error}
          action={<Button size="small" onClick={() => void refresh()}>重试</Button>}
        />
      ) : null}

      {focusedExceptionID ? (
        <Alert
          style={{ marginTop: 16 }}
          type={focusError ? "warning" : "info"}
          showIcon
          message={focusError || (focusedException ? "已定位指定处理异常" : "正在读取指定处理异常")}
          description="指定异常单独读取，可能不符合当前列表筛选；处理完成后请刷新工作区。"
        />
      ) : null}

      {summary ? (
        <>
          <Descriptions size="small" column={{ xs: 2, sm: 4 }} style={{ marginTop: 16 }}>
            <Descriptions.Item label="总页数">{summary.total_pages}</Descriptions.Item>
            <Descriptions.Item label="可阅卷">{summary.ready_pages}</Descriptions.Item>
            <Descriptions.Item label="待处理">{summary.pending_pages}</Descriptions.Item>
            <Descriptions.Item label="需处理">{summary.blocked_pages}</Descriptions.Item>
          </Descriptions>
          {stageItems.length > 0 ? (
            <Space wrap size={[6, 6]} style={{ marginTop: 12 }}>
              {stageItems.map((item) => <StatusTag key={item.stage} tone={item.stage === "READY" ? "success" : "processing"}>{`${processingStageLabel(item.stage)} ${item.count}`}</StatusTag>)}
            </Space>
          ) : null}
          {summary.blocked_pages > 0 ? (
            <Alert
              style={{ marginTop: 16 }}
              type="warning"
              showIcon
              message={`${summary.blocked_pages} 页需要处理`}
              description="请在下方异常列表中重试、指派或确认解决。"
            />
          ) : null}
        </>
      ) : null}

      <div className="section-head" style={{ marginTop: 20 }}>
        <div>
          <h2>处理异常</h2>
          <p>仅显示当前考试的页面级异常。</p>
        </div>
        <Space wrap>
          <Select<ProcessingExceptionSeverity>
            className="toolbar-select"
            allowClear
            placeholder="全部优先级"
            value={severity}
            options={(Object.keys(processingPriorityLabels) as ProcessingExceptionSeverity[]).map((value) => ({ label: processingPriorityLabels[value], value }))}
            onChange={(value) => setSeverity(value)}
          />
          <Select<ProcessingExceptionStatus>
            className="toolbar-select"
            allowClear
            placeholder="全部状态"
            value={status}
            options={[
              { label: "待处理", value: "open" },
              { label: "已指派", value: "assigned" },
              { label: "已解决", value: "resolved" }
            ]}
            onChange={(value) => setStatus(value)}
          />
        </Space>
      </div>
      <ResponsiveTable<ProcessingException>
        className="dense-data-table"
        rowKey="id"
        columns={exceptionColumns}
        dataSource={focusedException?.exam_id === examId && !exceptions.some(item => item.id === focusedException.id) ? [focusedException, ...exceptions] : exceptions}
        loading={loading}
        pagination={false}
        size="small"
        mobilePrimaryCount={2}
        rowClassName={(exception) => exception.id === focusedExceptionID ? "capture-focused-processing-exception" : ""}
        locale={{ emptyText: <EmptyState title="暂无处理异常" description="当前筛选条件下没有需要处理的页面。" /> }}
      />
      {!readDenied && listQuery.hasNextPage ? <Button loading={listQuery.isFetchingNextPage} disabled={loading || Boolean(actioning)} onClick={() => void loadMore()}>加载更多异常</Button> : null}

      <Modal
        title="指派处理人"
        open={canCommand && Boolean(assigning)}
        okText="确认指派"
        cancelText="取消"
        confirmLoading={Boolean(assigning && actioning === `assign:${assigning.id}`)}
        onCancel={() => setAssigning(null)}
        onOk={() => void assign()}
      >
        <p className="muted-text">选择当前考试所在学校内、具有处理权限的启用人员。</p>
        {actorError ? <Alert type="error" message={actorError} action={<Button onClick={() => void people.refetch()}>重试人员列表</Button>} /> : null}
        {!actorLoading && !actorError && actors.length === 0 ? <Alert type="info" message="当前没有可分派的处理人员，请在学校人员管理中配置处理权限后重试。" /> : null}
        <Select style={{ width: "100%" }} showSearch optionFilterProp="label" loading={actorLoading} value={assigneeID || undefined} onChange={setAssigneeID} placeholder="选择处理人员" options={actors.map(actor => ({ value: actor.id, label: `${actor.display_name || actor.username}（${actor.username}）` }))} />
      </Modal>
      <Modal title="异常页面材料" open={viewing?.exam_id === examId} onCancel={() => showEvidence(null)} footer={null} width={800} destroyOnHidden>
        {viewing?.exam_id === examId ? <ProcessingExceptionEvidence key={`${examId}:${viewing.id}`} id={viewing.id} examId={examId} onNavigate={onNavigate} /> : null}
      </Modal>
      <Modal
        title="确认解决异常"
        open={canCommand && Boolean(resolving)}
        okText="确认解决"
        cancelText="取消"
        confirmLoading={Boolean(resolving && actioning === `resolve:${resolving.id}`)}
        onCancel={() => setResolving(null)}
        onOk={() => void resolve()}
      >
        <p className="muted-text">请记录已采取的处理措施，便于后续追溯。</p>
        <Input.TextArea autoFocus rows={3} value={resolution} onChange={(event) => setResolution(event.target.value)} placeholder="例如：已人工确认页面完整，允许继续处理" />
      </Modal>
    </section>
  );
}
