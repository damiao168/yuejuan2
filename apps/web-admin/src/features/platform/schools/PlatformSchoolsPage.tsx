import { useCallback, useEffect, useMemo, useState } from "react";
import { useInfiniteQuery, useQueryClient } from "@tanstack/react-query";
import { App as AntApp, Button, Modal } from "antd";
import { Building2 } from "lucide-react";
import type { PlatformSchoolSummary } from "../../../api/platformSchools";
import { updateTenantStatus } from "../../../api/org";
import { CreateSchoolForm } from "./CreateSchoolForm";
import { SchoolCreatedReceipt, type SchoolDelivery } from "./SchoolCreatedReceipt";
import { SchoolManagementToolbar } from "./SchoolManagementToolbar";
import { SchoolSummaryTable, type SchoolDetailTab, type SchoolDetailTarget } from "./SchoolSummaryTable";
import { SchoolDetailDrawer } from "./SchoolDetailDrawer";
import { useAuth } from "../../../auth/AuthContext";
import { sessionAuthorizationKey } from "../../../auth/session";
import { isStepUpCancelledError, useStepUp } from "../../../auth/stepUpContext";
import { usePageInteractive } from "../../../components/common/pageReadiness";
import { platformSchoolListOptions, refreshPlatformSchoolList, type PlatformSchoolCriteria } from "./platformSchoolsQuery";

function initialSchoolFilter(search: string): PlatformSchoolCriteria {
  const params = new URLSearchParams(search);
  const status = params.get("status");
  const modelHealth = params.get("model_health");
  // 工作台只传入明确允许的筛选值；其他地址参数不能扩大或改变列表查询范围。
  return {
    usage_window: "30d", sort: "created_at", order: "desc", limit: 50,
    ...(status === "active" || status === "disabled" ? { status } : {}),
    ...(modelHealth === "healthy" || modelHealth === "warning" || modelHealth === "unconfigured" ? { model_health: modelHealth } : {})
  };
}

export function PlatformSchoolsPage({ initialSearch }: Readonly<{ initialSearch: string }>) {
  const { message } = AntApp.useApp();
  const { user } = useAuth();
  const { runWithStepUp } = useStepUp();
  const [filter, setFilter] = useState(() => initialSchoolFilter(initialSearch));
  const queryClient = useQueryClient();
  const authorization = sessionAuthorizationKey(user);
  const listOptions = useMemo(() => platformSchoolListOptions(authorization, filter), [authorization, filter]);
  const list = useInfiniteQuery(listOptions);
  const schools = useMemo(() => list.data?.pages.flatMap(page => page.schools) ?? [], [list.data]);
  const summary = list.data?.pages[0]?.summary ?? { total: 0, active: 0, disabled: 0 };
  const loading = list.isFetching && !list.isFetchingNextPage;
  const interactive = usePageInteractive();
  const [createOpen, setCreateOpen] = useState(false);
  const [delivery, setDelivery] = useState<SchoolDelivery | null>(null);
  const [creating, setCreating] = useState(false);
  const [selectedId, setSelectedId] = useState<string | null>(null);
  const [activeTab, setActiveTab] = useState<SchoolDetailTab>("overview");
  const [overviewFocus, setOverviewFocus] = useState<"created" | "status" | null>(null);
  const [membersFocus, setMembersFocus] = useState<"administrators" | null>(null);
  const { errorUpdatedAt, fetchStatus, isError, isFetchNextPageError } = list;
  useEffect(() => {
    // 路由暂存期间旧页和候选页共享全局提示，仅在当前页面可交互时报告取数失败。
    if (interactive && isError && errorUpdatedAt && fetchStatus === "idle") {
      message.error(isFetchNextPageError ? "更多学校加载失败" : "学校列表加载失败");
    }
  }, [errorUpdatedAt, fetchStatus, interactive, isError, isFetchNextPageError, message]);
  const refresh = useCallback(() => { void refreshPlatformSchoolList(queryClient, listOptions); }, [queryClient, listOptions]);
  const loadMore = () => {
    if (list.hasNextPage && !list.isFetching) {
      void list.fetchNextPage({ cancelRefetch: false });
    }
  };

  const openSchool = useCallback((school: PlatformSchoolSummary, target: SchoolDetailTarget) => {
    setSelectedId(school.tenant_id);
    let nextTab: SchoolDetailTab;
    if (target === "created" || target === "status") nextTab = "overview";
    else if (target === "administrator") nextTab = "members";
    else nextTab = target;
    setActiveTab(nextTab);
    setOverviewFocus(target === "created" || target === "status" ? target : null);
    setMembersFocus(target === "administrator" ? "administrators" : null);
  }, []);

  const changeStatus = useCallback(async (school: PlatformSchoolSummary) => {
    const status = school.status === "active" ? "disabled" : "active";
    try {
      // 学校启停影响整个租户，实际变更必须在再次验证管理员身份后执行。
      await runWithStepUp({
        reason: `${status === "active" ? "启用" : "停用"}学校“${school.name}”`,
        description: "此操作会改变整个学校机构的可用状态，需要验证平台管理员身份。",
        action: () => updateTenantStatus(school.tenant_id, status)
      });
      message.success(status === "active" ? "学校已启用" : "学校已停用");
      refresh();
    } catch (error) { if (!isStepUpCancelledError(error)) message.error("状态更新失败"); }
  }, [message, refresh, runWithStepUp]);

  const selected = schools.find((school) => school.tenant_id === selectedId) ?? null;

  return <div className="page-stack platform-school-page">
    <section className="page-heading platform-school-page-heading"><div><h1>学校管理</h1><p>统一管理学校账号、成员规模、AI 用量和运行状态</p></div></section>
    <SchoolManagementToolbar filter={filter} onChange={setFilter} onRefresh={refresh} onCreate={() => { setDelivery(null); setCreateOpen(true); }} loading={loading} summary={summary} />
    <SchoolSummaryTable schools={schools} loading={loading} usageWindow={filter.usage_window ?? "30d"} onOpen={openSchool} onChangeStatus={(school) => void changeStatus(school)} />
    {list.hasNextPage ? <div className="load-more-row"><Button loading={list.isFetchingNextPage} disabled={loading} onClick={loadMore}>加载更多学校</Button></div> : null}
    <SchoolDetailDrawer school={selected} activeTab={activeTab} overviewFocus={overviewFocus} membersFocus={membersFocus} onTabChange={(tab) => { setActiveTab(tab); setOverviewFocus(null); setMembersFocus(null); }} onClose={() => setSelectedId(null)} />
    <Modal title={<span className="platform-school-create-title"><Building2 size={18} /> 新建学校</span>} open={createOpen} footer={null} closable={!creating} maskClosable={!creating} keyboard={!creating} onCancel={() => { if (!creating) setCreateOpen(false); }} destroyOnHidden>
      {delivery ? <SchoolCreatedReceipt delivery={delivery} onDone={() => { setCreateOpen(false); setDelivery(null); }} /> : <CreateSchoolForm onSavingChange={setCreating} onCancel={() => setCreateOpen(false)} onCreated={(_, receipt) => { setDelivery(receipt); refresh(); }} />}
    </Modal>
  </div>;
}
