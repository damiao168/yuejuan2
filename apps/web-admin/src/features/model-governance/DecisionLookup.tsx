import { useEffect, useState } from "react";
import { skipToken, useInfiniteQuery, useQuery, useQueryClient } from "@tanstack/react-query";
import { Alert, Button, Descriptions, Divider, Drawer, Empty, Input, Space, Tag } from "antd";
import { getAIEligibilityDecision, listAIEligibilityDecisions, type AIEligibilityDecisionSummary } from "../../api/scoringAssurance";
import { getSafeUserText, getUserErrorMessage } from "../../api/client";
import { useAuth } from "../../auth/AuthContext";
import { sessionAuthorizationKey } from "../../auth/session";
import { useBusinessCommandSession } from "../../query/useBusinessCommandSession";
import { scoringModeOptions } from "./assuranceOptions";
import { assuranceKey, assuranceReads, readAssurance, type AssuranceScope } from "./assuranceQuery";
import { eligibilityArchetypes, eligibilityRisks, eligibilityStages, eligibilitySubjects } from "./eligibilityScope";

function decisionLabel(item: AIEligibilityDecisionSummary) {
  const time = new Date(item.created_at).toLocaleString("zh-CN");
  const mode = scoringModeOptions.find(option => option.value === item.decision)?.label ?? "未知方式";
  const subject = eligibilitySubjects.find(option => option.value === item.subject_code)?.label ?? "未标学科";
  const stage = eligibilityStages.find(option => option.value === item.education_stage)?.label ?? "未标学段";
  const archetype = eligibilityArchetypes.find(option => option.value === item.archetype_code)?.label ?? "未标题型";
  const risk = eligibilityRisks.find(option => option.value === item.risk_tier)?.label ?? "未标风险";
  return `${subject} · ${stage} · ${archetype} · ${risk} · ${time} · ${mode}`;
}

export function DecisionLookup({ canRead, tenantID }: Readonly<{ canRead: boolean; tenantID: string }>) {
  const { user } = useAuth();
  const session = useBusinessCommandSession();
  if (!canRead || !tenantID.trim() || session.scope !== `${user.tenant}:${user.id}`) return null;
  const scope = { authorization: sessionAuthorizationKey(user), session, tenantID };
  return <DecisionLookupContent key={JSON.stringify(assuranceKey(scope, "lookup"))} scope={scope} />;
}

function DecisionLookupContent({ scope }: Readonly<{ scope: AssuranceScope }>) {
  const client = useQueryClient();
  const { tenantID } = scope;
  const [query, setQuery] = useState("");
  // 空字符串表示查全部，undefined 表示已关闭目录。翻页只沿用上一次确认的搜索条件。
  const [appliedQuery, setAppliedQuery] = useState<string>();
  const [runItemID, setRunItemID] = useState("");
  const [requestedRun, setRequestedRun] = useState<string>();
  const directoryKey = assuranceKey(scope, "decisions", appliedQuery);
  const directory = useInfiniteQuery({
    ...assuranceReads,
    queryKey: directoryKey,
    initialPageParam: "",
    queryFn: appliedQuery === undefined ? skipToken : ({ pageParam, signal }) => readAssurance(scope, signal, async () => {
      const page = await listAIEligibilityDecisions(tenantID, { q: appliedQuery, cursor: pageParam || undefined }, signal);
      if (page.decisions.some(item => item.tenant_id !== tenantID)) throw new Error("返回记录与当前学校不一致，请重新选择学校");
      return page;
    }),
    getNextPageParam: (page, _pages, _param, cursors) =>
      page.has_more && page.next_cursor?.trim() && !cursors.includes(page.next_cursor) ? page.next_cursor : undefined,
  });
  const detail = useQuery({
    ...assuranceReads,
    queryKey: assuranceKey(scope, "decision", requestedRun),
    queryFn: requestedRun ? ({ signal }) => readAssurance(scope, signal, async () => {
      const { decision } = await getAIEligibilityDecision(requestedRun, tenantID, signal);
      if (decision.tenant_id !== tenantID || decision.run_item_id !== requestedRun) throw new Error("返回决策与当前学校或运行不一致，请重新选择");
      return decision;
    }) : skipToken,
  });

  const decision = detail.isSuccess && !detail.isFetching ? detail.data : undefined;
  useEffect(() => {
    if (decision) {
      setRunItemID(decision.run_item_id);
      setAppliedQuery(undefined);
    }
  }, [decision]);

  function search() {
    setRequestedRun(undefined);
    const next = query.trim();
    if (appliedQuery === next) {
      // 同条件重查也从第一页开始，不能复用上一次分页的游标。
      void client.resetQueries({ queryKey: directoryKey, exact: true });
    } else setAppliedQuery(next);
  }

  function readDecision(id: string) {
    const next = id.trim();
    if (!next) return;
    if (next === requestedRun) void detail.refetch();
    else setRequestedRun(next);
  }

  const items = new Map<string, AIEligibilityDecisionSummary>();
  // 续页被拒绝也要撤下旧页，不能继续通过旧选项查询已失去权限的学校。
  if (directory.isSuccess && (!directory.isFetching || directory.isFetchingNextPage)) {
    for (const page of directory.data.pages) {
      for (const item of page.decisions) if (!items.has(item.id)) items.set(item.id, item);
    }
  }
  const pages = directory.data?.pages;
  const stalled = pages?.[pages.length - 1]?.has_more && !directory.hasNextPage;
  const directoryError = directory.isError ? getUserErrorMessage(directory.error, "读取运行目录失败")
    : stalled ? "运行目录分页未能继续，请重新搜索。" : undefined;
  const error = detail.isError ? getUserErrorMessage(detail.error, "读取准入决策失败") : directoryError;
  const loading = directory.isFetching;
  const reading = detail.isFetching;

  return <section className="model-assurance-decision">
    <Divider titlePlacement="left">运行准入审计</Divider>
    <Button onClick={search}>选择评分运行</Button>
    <details><summary>按运行编号查找</summary><Space.Compact style={{ maxWidth: 560, width: "100%" }}>
      <Input value={runItemID} onChange={event => { setRunItemID(event.target.value); setRequestedRun(undefined); }} placeholder="输入 AI 评分运行项编号" />
      <Button loading={reading} onClick={() => readDecision(runItemID)} disabled={!runItemID.trim()}>查看决策</Button>
    </Space.Compact></details>
    {error && appliedQuery === undefined ? <Alert type="error" showIcon message={error} /> : null}
    {decision ? <Descriptions size="small" column={2} style={{ marginTop: 12 }} items={[{ key: "decision", label: "评分方式", children: scoringModeOptions.find(option => option.value === decision.decision)?.label ?? "未知方式" }, { key: "external", label: "外部调用", children: decision.external_ai_allowed ? <Tag color="success">允许</Tag> : <Tag color="warning">禁止</Tag> }, { key: "reason", label: "原因", span: 2, children: decision.reasons.map(item => getSafeUserText(item.message, "运行条件未满足")).join("；") || "无额外阻断原因" }]} /> : null}
    <Drawer title="选择评分运行" open={appliedQuery !== undefined} width={700} onClose={() => { setAppliedQuery(undefined); setRequestedRun(undefined); }}>
      <Space.Compact block>
        <Input value={query} maxLength={128} aria-label="搜索评分运行" placeholder="搜索学科、题型或运行编号" onChange={event => setQuery(event.target.value)} onPressEnter={search} />
        <Button loading={loading} onClick={search}>搜索</Button>
      </Space.Compact>
      {error ? <Alert type="error" showIcon message={error} /> : null}
      <Space direction="vertical" style={{ width: "100%", marginTop: 16 }}>
        {[...items.values()].map(item => <Button key={item.id} loading={reading} onClick={() => readDecision(item.run_item_id)} style={{ whiteSpace: "normal", height: "auto", textAlign: "left" }}>{decisionLabel(item)}</Button>)}
        {!loading && !error && !items.size ? <Empty description="当前学校没有匹配的运行决策" /> : null}
        {directory.isSuccess && directory.hasNextPage ? <Button loading={loading} onClick={() => void directory.fetchNextPage({ cancelRefetch: false })}>加载更多运行</Button> : null}
      </Space>
    </Drawer>
  </section>;
}
