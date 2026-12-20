import type { PlatformSchoolMember } from "@edugrade/sdk";
import { useEffect, useMemo, useState } from "react";
import { Alert, Button, Input, Select, Spin, Tooltip, type TableColumnsType } from "antd";
import { Search } from "lucide-react";
import { listPlatformSchoolMembers, type SchoolMembersResponse } from "../../../api/platformSchools";
import { ResponsiveTable } from "../../../components/common/ResponsiveTable";
import { fullDate, numberText, roleLabel, shortDate } from "./schoolPresentation";
import { memberStatusLabel } from "../../members/teachers/TeacherManagementViews";

function invitationExpiryText(expiresAt?: string) {
  // 缺少日期不推断邀请有效期；到期时刻本身按过期处理。
  if (!expiresAt) return "有效期尚未核实";
  const label = new Date(expiresAt).getTime() <= Date.now() ? "已过期" : "有效至";
  return `${label} ${fullDate(expiresAt)}`;
}

export function SchoolMembersTab({ tenantId, studentCount, focus }: Readonly<{ tenantId: string; studentCount: number; focus: "administrators" | null }>) {
  const [data, setData] = useState<SchoolMembersResponse | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState(false);
  const [retry, setRetry] = useState(0);
  const [query, setQuery] = useState("");
  const [role, setRole] = useState(focus ?? "");
  const [status, setStatus] = useState("");

  // biome-ignore lint/correctness/useExhaustiveDependencies: 重试按钮更新计数，让同一学校重新发起请求。
  useEffect(() => {
    // 切换学校后丢弃旧请求的结果，避免覆盖新学校的成员列表。
    let active = true;
    setLoading(true); setError(false);
    void listPlatformSchoolMembers(tenantId).then((result) => { if (active) setData(result); }).catch(() => { if (active) setError(true); }).finally(() => { if (active) setLoading(false); });
    return () => { active = false; };
  }, [tenantId, retry]);

  useEffect(() => { setRole(focus ?? ""); }, [focus]);

  const visible = useMemo(() => (data?.members ?? []).filter((item) => {
    const matchesQuery = !query || `${item.display_name} ${item.username} ${item.employee_no ?? ""}`.toLowerCase().includes(query.toLowerCase());
    const matchesRole = !role || (role === "administrators" ? item.roles.some((value) => value.endsWith("_admin")) : item.roles.includes(role));
    return matchesQuery && matchesRole && (!status || (status === "unknown" ? !["active", "invited", "disabled"].includes(item.status) : item.status === status));
  }), [data, query, role, status]);

  const columns: TableColumnsType<PlatformSchoolMember> = [
    { title: "姓名", dataIndex: "display_name", width: 120 },
    { title: "账号", dataIndex: "username", width: 145, render: (value: string) => <span className="mono">{value}</span> },
    { title: "角色", dataIndex: "roles", width: 145, render: (roles: string[]) => roles.map((item) => roleLabel[item] ?? item).join("、") || "—" },
    { title: "状态", dataIndex: "status", width: 100, render: memberStatusLabel },
    { title: "邀请", key: "invitation", width: 180, render: (_, item) => item.status === "invited" ? <span>创建于 {fullDate(item.created_at)}<br />{invitationExpiryText(item.activation_expires_at)}</span> : "—" },
    { title: "创建日期", dataIndex: "created_at", width: 105, render: (value?: string) => <Tooltip title={fullDate(value)}>{shortDate(value)}</Tooltip> },
    { title: "最后登录", dataIndex: "last_login_at", width: 125, render: (value?: string) => <Tooltip title={fullDate(value)}>{value ? shortDate(value) : "从未登录"}</Tooltip> },
    { title: "账号信息", key: "info", width: 150, render: (_, item) => <Tooltip title={`激活：${fullDate(item.activated_at)}`}><span>{item.phone_masked || item.employee_no || "—"}</span></Tooltip> }
  ];

  if (loading) return <div className="platform-school-panel-loading"><Spin /></div>;
  if (error) return <Alert type="error" message="账号信息加载失败" showIcon action={<Button onClick={() => setRetry(value => value + 1)}>重试当前内容</Button>} />;
  return <div className="platform-school-tab-stack">
    <div className="platform-school-inline-summary">共 {data?.summary.total ?? 0} 个账号 · {numberText(studentCount)} 名学生 · {data?.summary.active ?? 0} 正常 · {data?.summary.invited ?? data?.members.filter((item) => item.status === "invited").length ?? 0} 待激活 · {data?.summary.disabled ?? 0} 已停用 · {data?.summary.admins ?? 0} 管理员</div>
    <div className="platform-school-member-filters">
      <Input prefix={<Search size={15} />} placeholder="搜索姓名或账号" allowClear value={query} onChange={(event) => setQuery(event.target.value)} />
      <Select aria-label="账号角色" value={role || "all"} onChange={(value) => setRole(value === "all" ? "" : value)} options={[{label:"全部角色",value:"all"},{label:"全部管理员",value:"administrators"},{label:"学校管理员",value:"school_admin"},{label:"教师",value:"teacher"},{label:"阅卷员",value:"grader"},{label:"仲裁员",value:"arbitrator"}]} />
      <Select aria-label="账号状态" value={status || "all"} onChange={(value) => setStatus(value === "all" ? "" : value)} options={[{label:"全部状态",value:"all"},{label:"正常",value:"active"},{label:"待激活",value:"invited"},{label:"已停用",value:"disabled"},{label:"未知状态",value:"unknown"}]} />
    </div>
    <ResponsiveTable<PlatformSchoolMember> className="dense-data-table" rowKey="id" columns={columns} dataSource={visible} pagination={{ pageSize: 15, showSizeChanger: false }} scroll={{ x: 860 }} locale={{ emptyText: "没有符合条件的账号" }} />
    <p className="platform-school-readonly-note">平台视图仅供排查。待激活或邀请已过期时，请学校管理员在人员与权限中重新生成邀请。账号启停、角色调整和凭据恢复仍由学校内的受控流程处理。</p>
  </div>;
}
