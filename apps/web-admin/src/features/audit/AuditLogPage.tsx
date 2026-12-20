import { Alert, App, Button, DatePicker, Input, Select, Space, Tooltip, type TableColumnsType } from "antd";
import { Download, LockKeyhole, RefreshCw, Search, ShieldCheck } from "lucide-react";
import { useCallback, useLayoutEffect, useMemo, useRef, useState } from "react";
import { useInfiniteQuery, useQuery, useQueryClient } from "@tanstack/react-query";
import { AuditLogExportTerminalError, exportAuditLogs, listAuditLogs, type AuditLog, type AuditLogExportAttempt, type AuditLogFilter } from "../../api/audit";
import { getBusinessCommandSession } from "../../api/businessCommand";
import { ApiClientError } from "../../api/client";
import { listExams } from "../../api/exams";
import { listManagedUsers } from "../../api/users";
import { useAuth } from "../../auth/AuthContext";
import { sessionAuthorizationKey } from "../../auth/session";
import { EmptyState, ErrorState, LoadingState } from "../../components/common/PageState";
import { ResponsiveTable } from "../../components/common/ResponsiveTable";
import { StatusTag } from "../../components/common/StatusTag";
import { examSubjectLabel } from "../../constants/examStatus";
import { actionLabel, actionLabels, actionTone, AuditLogDetailDrawer, auditReasonText, exportWatermarkText, formatError, formatTime, saveBlob, targetTypeLabel } from "./auditLogPresentation";

interface AuditLogPageProps {
  canRead: boolean;
  canExport: boolean;
  tenantName: string;
}

type ExportScope = {
  controller?: AbortController;
  attempt?: { filterKey: string; request: AuditLogExportAttempt };
};

const readOptions = { staleTime: 0, gcTime: 0, retry: false, refetchOnWindowFocus: false, refetchOnReconnect: false } as const;

export function AuditLogPage(props: Readonly<AuditLogPageProps>) {
  const { user } = useAuth();
  const [sessionGeneration, setSessionGeneration] = useState(0);
  useLayoutEffect(() => {
    const reset = () => setSessionGeneration(current => current + 1);
    window.addEventListener("business-command-scope-changed", reset);
    return () => window.removeEventListener("business-command-scope-changed", reset);
  }, []);
  // 同一账号重新登录或管理学校变化后，旧筛选、详情、读取和导出必须随授权一同失效。
  const authorization = JSON.stringify([sessionAuthorizationKey(user), getBusinessCommandSession().generation, sessionGeneration, props.canRead]);
  return <AuditLogWorkspace key={authorization} {...props} authorization={authorization} />;
}

function AuditLogWorkspace({ canRead, canExport, tenantName, authorization }: Readonly<AuditLogPageProps & { authorization: string }>) {
  const { message, modal } = App.useApp();
  const client = useQueryClient();
  const [selectedLog, setSelectedLog] = useState<AuditLog | null>(null);
  const [drawerOpen, setDrawerOpen] = useState(false);
  const [actionFilter, setActionFilter] = useState("");
  const [actorFilter, setActorFilter] = useState("");
  const [examFilter, setExamFilter] = useState("");
  const [createdFrom, setCreatedFrom] = useState("");
  const [createdTo, setCreatedTo] = useState("");
  const [keyword, setKeyword] = useState("");
  const [lastWatermark, setLastWatermark] = useState("");
  const detailTriggerRef = useRef<HTMLElement | null>(null);
  const exportScopeRef = useRef<ExportScope | null>(null);
  const [exporting, setExporting] = useState(false);
  const [filter, setFilter] = useState<AuditLogFilter>({});

  const filterKey = JSON.stringify(filter);
  const rootKey = ["audit-logs", authorization] as const;
  const firstKey = [...rootKey, "first", filterKey] as const;
  const first = useQuery({ ...readOptions, queryKey: firstKey, enabled: canRead,
    queryFn: ({ signal }) => listAuditLogs({ ...filter, limit: 50 }, signal) });
  const examCatalog = useQuery({ ...readOptions, queryKey: [...rootKey, "exams"], enabled: canRead,
    queryFn: ({ signal }) => listExams({}, signal) });
  const people = useQuery({ ...readOptions, queryKey: [...rootKey, "people"], enabled: canRead,
    queryFn: ({ signal }) => listManagedUsers({ limit: 200 }, signal) });
  const paginationKey = [...rootKey, "later", filterKey] as const;
  const firstCursor = first.data?.has_more ? first.data.next_cursor ?? "" : "";
  // 每次成功刷新从首屏重新出发。数据更新次数能区分同一毫秒内的两个成功响应。
  const generation = client.getQueryState(firstKey)?.dataUpdateCount ?? 0;
  const later = useInfiniteQuery({
    ...readOptions, queryKey: [...paginationKey, generation], enabled: false, initialPageParam: firstCursor,
    queryFn: ({ pageParam, signal }) => listAuditLogs({ ...filter, limit: 50, cursor: pageParam }, signal),
    getNextPageParam: (last, _pages, _param, used) => last.has_more && last.next_cursor && !used.includes(last.next_cursor) ? last.next_cursor : undefined,
  });
  const denied = [first.error, later.error].some(cause => cause instanceof ApiClientError && [401, 403].includes(cause.status));
  const mayRead = canRead && !denied;
  const logs = useMemo(() => mayRead ? Array.from(new Map([...(first.data?.audit_logs ?? []), ...(later.data?.pages.flatMap(page => page.audit_logs) ?? [])].map(item => [item.id, item])).values()) : [], [first.data, later.data, mayRead]);
  const exams = mayRead && !examCatalog.isError ? examCatalog.data?.exams ?? [] : [];
  const users = mayRead && !people.isError ? people.data?.users ?? [] : [];
  const usersFailed = mayRead && people.isError;
  const loading = mayRead && (first.isPending || first.isFetching);
  const error = first.isError ? formatError(first.error) : denied ? formatError(later.error) : null;
  const hasMore = mayRead && (later.data ? later.hasNextPage : Boolean(firstCursor));
  const loadingMore = later.isFetchingNextPage;
  const lastLoadedAt = mayRead && first.dataUpdatedAt ? new Date(first.dataUpdatedAt).toISOString() : "";

  useLayoutEffect(() => {
    // 卸载或撤权只停止本地等待，已被服务端受理的文件任务仍可按其生命周期完成。
    exportScopeRef.current = canExport && mayRead ? {} : null;
    setExporting(false);
    setLastWatermark("");
    return () => {
      exportScopeRef.current?.controller?.abort();
      exportScopeRef.current = null;
    };
  }, [canExport, mayRead]);
  useLayoutEffect(() => {
    if (!mayRead) { setSelectedLog(null); setDrawerOpen(false); detailTriggerRef.current = null; }
  }, [mayRead]);

  const pendingFilter = useMemo<AuditLogFilter>(
    () => ({
      action: actionFilter.trim() || undefined,
      q: keyword.trim() || undefined,
      actor_id: actorFilter.trim() || undefined,
      exam_id: examFilter || undefined,
      created_from: createdFrom || undefined,
      created_to: createdTo || undefined
    }),
    [actionFilter, actorFilter, createdFrom, createdTo, examFilter, keyword]
  );

  const actionOptions = useMemo(
    () => Object.entries(actionLabels).map(([value, label]) => ({ value, label: `${label} · ${value}` })),
    []
  );
  const filtersChanged = JSON.stringify(pendingFilter) !== JSON.stringify(filter);

  const userNameById = useMemo(() => new Map(users.map((item) => [item.id, item.display_name])), [users]);

  const actorName = useCallback(
    (actor?: string) => {
      if (!actor) {
        return "系统自动处理";
      }
      return userNameById.get(actor) ?? `操作人员（ID ${actor.slice(0, 8)}）`;
    },
    [userNameById]
  );

  const summary = useMemo(
    () => ({
      total: logs.length,
      actors: new Set(logs.map((item) => item.actor_id).filter(Boolean)).size,
      failures: logs.filter((item) => item.action.includes("failed") || item.action.includes("rejected")).length,
      sensitive: logs.filter((item) => item.action.includes("publish") || item.action.includes("export") || item.action.includes("adjust")).length
    }),
    [logs]
  );

  const columns = useMemo<TableColumnsType<AuditLog>>(
    () => [
      { title: "时间", dataIndex: "created_at", width: 170, render: (value: string) => formatTime(value) },
      { title: "操作人员", dataIndex: "actor_id", width: 170, render: (value?: string) => (value ? <span title={value}>{actorName(value)}</span> : actorName(value)) },
      { title: "操作内容", dataIndex: "action", width: 230, render: (value: string) => <span title={value}>{actionLabel(value)}</span> },
      { title: "业务对象", width: 170, render: (_, record) => <span title={record.target_type || undefined}>{targetTypeLabel(record.target_type)}</span> },
      { title: "说明", dataIndex: "reason", ellipsis: true, render: (value: string | undefined, record: AuditLog) => auditReasonText(record.action, value) },
      { title: "结果", dataIndex: "action", width: 90, render: (value: string) => <StatusTag tone={actionTone(value)}>{value.includes("failed") || value.includes("rejected") ? "失败" : "完成"}</StatusTag> }
    ],
    [actorName]
  );

  const filterVisit = useMemo(() => ({ filterKey }), [filterKey]);
  const currentRead = useMemo(() => ({ filterVisit, generation }), [filterVisit, generation]);
  const activeRead = useRef<typeof currentRead | null>(null);
  const revision = useRef(0);
  useLayoutEffect(() => {
    activeRead.current = currentRead;
    return () => { activeRead.current = null; };
  }, [currentRead]);

  const loadLogs = async () => {
    if (!canRead || activeRead.current !== currentRead) return;
    revision.current += 1;
    // 刷新先停止旧分页，首屏失败时仍可显示同筛选的上次成功记录。
    await client.cancelQueries({ queryKey: paginationKey });
    if (activeRead.current !== currentRead) return;
    if (denied) {
      // 已被拒绝的记录不参与后续重试的降级显示。
      await client.resetQueries({ queryKey: rootKey });
    } else {
      await Promise.all([first.refetch(), examCatalog.refetch()]);
    }
  };

  const loadMoreLogs = async () => {
    if (!hasMore || later.isFetching || loading || error) return;
    const result = await later.fetchNextPage({ cancelRefetch: false });
    if (activeRead.current === currentRead && result.isFetchNextPageError && !(result.error instanceof ApiClientError && [401, 403].includes(result.error.status))) {
      message.error(formatError(result.error));
    }
  };

  const applyFilter = () => {
    if (!filtersChanged) return;
    setSelectedLog(null);
    setDrawerOpen(false);
    detailTriggerRef.current = null;
    setFilter(pendingFilter);
  };

  const openDetail = (record: AuditLog, trigger: HTMLElement) => {
    detailTriggerRef.current = trigger;
    setSelectedLog(record);
    setDrawerOpen(true);
  };

  const closeDetail = () => {
    setDrawerOpen(false);
    requestAnimationFrame(() => detailTriggerRef.current?.focus());
  };

  const exportLogs = () => {
    const scope = exportScopeRef.current;
    if (!canExport || !mayRead || !scope || scope.controller || !logs.length || loading || error) return;
    const session = getBusinessCommandSession();
    const readRevision = revision.current;
    let confirmedController: AbortController | undefined;
    modal.confirm({
      title: "导出操作记录",
      content: "将按当前筛选条件申请 CSV 文件。导出会被记录在案，文件带有可追溯水印，请妥善保管。",
      okText: "确认导出",
      cancelText: "取消",
      onCancel: () => confirmedController?.abort(),
      onOk: async () => {
        if (scope !== exportScopeRef.current || scope.controller || session !== getBusinessCommandSession() || activeRead.current?.filterVisit !== filterVisit) return;
        const controller = new AbortController();
        scope.controller = controller;
        confirmedController = controller;
        const ownsExport = () => scope === exportScopeRef.current && session === getBusinessCommandSession();
        setExporting(true);
        try {
          // 列表、后续游标和导出使用同一份已应用的筛选。失败后重试相同筛选时继续原任务。
          if (scope.attempt?.filterKey !== filterKey) {
            scope.attempt = { filterKey, request: { idempotencyKey: crypto.randomUUID() } };
          }
          const result = await exportAuditLogs({ ...filter, limit: 200 }, scope.attempt.request, controller.signal);
          if (!ownsExport() || controller.signal.aborted) return;
          saveBlob(result.blob, result.filename ?? "audit-logs.csv");
          scope.attempt = undefined;
          setLastWatermark(result.watermark ?? "");
          message.success("操作记录已导出");
          if (activeRead.current === currentRead && readRevision === revision.current) void loadLogs();
        } catch (currentError) {
          if (!ownsExport() || controller.signal.aborted) return;
          if (currentError instanceof AuditLogExportTerminalError) scope.attempt = undefined;
          message.error(formatError(currentError));
        } finally {
          if (ownsExport()) setExporting(false);
          scope.controller = undefined;
          confirmedController = undefined;
        }
      }
    });
  };

  return (
    <div className="audit-shell">
      <section className="audit-topbar">
        <div>
          <Space align="center" wrap>
          <h1>操作记录</h1>
          </Space>
          <p>查看谁在什么时间执行了什么操作，异常时再展开技术详情。</p>
        </div>
        <Space wrap>
          <Button icon={<RefreshCw size={16} />} onClick={loadLogs} loading={loading}>
            刷新
          </Button>
          <Tooltip title={!canExport ? "需要「导出操作记录」权限" : ""}>
            <span>
            <Button type="primary" icon={<Download size={16} />} disabled={!mayRead || !canExport || logs.length === 0 || loading || Boolean(error)} loading={exporting} onClick={exportLogs}>
                导出 CSV
              </Button>
            </span>
          </Tooltip>
        </Space>
      </section>

      {!mayRead ? <Alert type="error" showIcon title="没有查看权限" description="当前账号没有「查看操作记录」的权限，请联系系统管理员开通。" /> : null}
      {error ? <ErrorState message={error} onRetry={loadLogs} /> : null}
      {error && logs.length > 0 ? <Alert type="warning" showIcon title="当前查询未成功，列表保留上次成功读取的记录；请重试后继续分页或导出。" /> : null}

      <section className="audit-scope-panel">
        <LockKeyhole size={18} />
        <span>数据范围：仅显示 {tenantName} 的操作记录；记录不可修改、不可删除。</span>
      </section>

      <section className="audit-filter-panel">
        <label className="audit-filter-field"><span>关键词</span><Input prefix={<Search size={16} />} placeholder="搜索账号、操作说明或对象编号" aria-label="搜索操作记录" maxLength={128} value={keyword} onChange={event => setKeyword(event.target.value)} onPressEnter={applyFilter} allowClear /></label>
        <label className="audit-filter-field audit-filter-dates">
          <span>时间范围</span>
          <DatePicker.RangePicker
            showTime
            onChange={(dates) => {
              setCreatedFrom(dates?.[0]?.toISOString() ?? "");
              setCreatedTo(dates?.[1]?.toISOString() ?? "");
            }}
          />
        </label>
        <label className="audit-filter-field">
          <span>操作人</span>
          <Select allowClear showSearch disabled={usersFailed} placeholder={usersFailed ? "人员列表暂不可用" : "全部人员"} optionFilterProp="label" value={actorFilter || undefined} options={users.map((item) => ({ value: item.id, label: item.display_name }))} onChange={(value) => setActorFilter(value ?? "")} />
          {usersFailed ? <Button size="small" onClick={() => void people.refetch()}>重试人员列表</Button> : null}
        </label>
        <label className="audit-filter-field">
          <span>操作类型</span>
          <Select allowClear showSearch optionFilterProp="label" placeholder="全部类型" value={actionFilter || undefined} options={actionOptions} onChange={(value) => setActionFilter(value ?? "")} />
        </label>
        <label className="audit-filter-field">
          <span>考试</span>
          <Select allowClear showSearch optionFilterProp="label" placeholder="全部考试" value={examFilter || undefined} options={exams.map((exam) => ({ value: exam.id, label: `${exam.name} · ${examSubjectLabel(exam.subject)}` }))} onChange={(value) => setExamFilter(value ?? "")} />
        </label>
        <Button className="audit-apply-filter" type="primary" icon={<Search size={16} />} onClick={applyFilter} loading={loading}>应用筛选</Button>
        {filtersChanged ? <p className="audit-filter-pending">筛选条件尚未应用，列表与导出仍按上次查询。</p> : null}
      </section>

      <section className="audit-summary-strip">
        <div>
          <span>已加载记录</span>
          <strong>{summary.total}</strong>
        </div>
        <div>
          <span>涉及人员</span>
          <strong>{summary.actors}</strong>
        </div>
        <div>
          <span>异常操作</span>
          <strong>{summary.failures}</strong>
        </div>
        <div>
          <span>敏感操作</span>
          <strong>{summary.sensitive}</strong>
        </div>
      </section>

      <section className="audit-table-panel">
        <div className="panel-head">
          <div>
            <h2>操作记录</h2>
            <p>当前已加载 {logs.length} 条{hasMore ? "，还有更多可加载" : ""}。{lastLoadedAt ? `最近成功读取：${formatTime(lastLoadedAt)}` : ""}</p>
          </div>
        </div>
        {loading ? (
          <LoadingState label="正在读取操作记录" />
        ) : (
          <>
            <ResponsiveTable
              className="dense-data-table"
              rowKey="id"
              size="small"
              columns={columns}
              dataSource={logs}
              pagination={false}
              onRow={(record) => ({
                tabIndex: 0,
                onClick: (event) => openDetail(record, event.currentTarget),
                onKeyDown: (event) => {
                  if (event.key === "Enter" || event.key === " ") {
                    event.preventDefault();
                    openDetail(record, event.currentTarget);
                  }
                }
              })}
              locale={{ emptyText: <EmptyState title="暂无操作记录" description="当前筛选条件下没有操作记录，可放宽时间范围后重试。" /> }}
            />
            {hasMore && !error ? (
              <Button block loading={loadingMore} onClick={() => void loadMoreLogs()}>
                加载更多操作记录
              </Button>
            ) : null}
          </>
        )}
      </section>

      <section className="audit-export-panel">
        <ShieldCheck size={18} />
        <span>{exportWatermarkText(lastWatermark)}</span>
      </section>

      <AuditLogDetailDrawer selectedLog={mayRead ? selectedLog : null} open={mayRead && drawerOpen} onClose={closeDetail} actorName={actorName} />
    </div>
  );
}

export { auditReasonText } from "./auditLogPresentation";
