import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { Alert, App, Button, Form, Input, Modal, Select, Space, Tabs } from "antd";
import type { TableColumnsType } from "antd";
import { getUserErrorMessage } from "../../../api/client";
import { listSchools, type School } from "../../../api/org";
import {
  createManagedUser,
  createCredentialRecovery,
  listAssignableRoles,
  listAllManagedUsers,
  reissueManagedUserActivation,
  updateManagedUserStatus,
  type AssignableRole,
  type ManagedUser
} from "../../../api/users";
import { normalizeDisplayName, type SessionUser } from "../../../auth/session";
import { ErrorState, LoadingState } from "../../../components/common/PageState";
import { ResponsiveTable } from "../../../components/common/ResponsiveTable";
import { isStepUpCancelledError, useStepUp } from "../../../auth/stepUpContext";
import { AdministratorConfigurationNotice, MemberCreationFields, MemberManagementHeading, MemberStatus, recentUsage, teacherRoles, taskStaffRoleCodes, type CreateMode } from "./TeacherManagementViews";
import { MemberProfileDialog } from "./MemberProfileDialog";
import { isSubjectManagedTeacher, normalizeTeachingSubjects, teachingSubjectOptions, teachingSubjectsLabel } from "../../../constants/teachingSubjects";

type MemberView = "teachers" | "administrators";

// 操作直接展开并允许换行，其余列共享剩余宽度，避免窄屏被动作按钮撑出横向滚动。
const memberColumnWidths = {
  username: "22%",
  phone: "13%",
  recent: "14%",
  status: 80,
  actions: "24%"
};

function memberDialogPresentation(createMode: CreateMode) {
  if (createMode === "administrator") return { title: "新增学校管理员", submitLabel: "创建管理员邀请" };
  return { title: "新增教师", submitLabel: "创建教师账号" };
}

export function TeacherManagementPage({ currentUser }: Readonly<{ currentUser: SessionUser }>) {
  const { message, modal } = App.useApp();
  const { runWithStepUp } = useStepUp();
  const [users, setUsers] = useState<ManagedUser[]>([]);
  const [roles, setRoles] = useState<AssignableRole[]>([]);
  const [schools, setSchools] = useState<School[]>([]);
  const [view, setView] = useState<MemberView>("teachers");
  const [query, setQuery] = useState("");
  const [subjectFilter, setSubjectFilter] = useState("");
  const [createMode, setCreateMode] = useState<CreateMode>("teacher");
  const [open, setOpen] = useState(false);
  const [profileUser, setProfileUser] = useState<ManagedUser | null>(null);
  const [loading, setLoading] = useState(true);
  const [saving, setSaving] = useState(false);
  const [updatingUserID, setUpdatingUserID] = useState("");
  const [error, setError] = useState("");
  const [form] = Form.useForm();
  const loadVersion = useRef(0);

  const load = useCallback(async () => {
    const version = ++loadVersion.current;
    setLoading(true);
    setError("");
    try {
      const [userResult, roleResult, schoolResult] = await Promise.all([
        listAllManagedUsers(),
        listAssignableRoles(),
        listSchools()
      ]);
      if (version !== loadVersion.current) return;
      setUsers(userResult.filter((user) => user.roles.some((role) => teacherRoles.has(role) || role === "school_admin")));
      setRoles(roleResult.roles);
      setSchools(schoolResult.schools);
    } catch (loadError) {
      if (version === loadVersion.current) setError(getUserErrorMessage(loadError, "人员名单加载失败"));
    } finally {
      if (version === loadVersion.current) setLoading(false);
    }
  }, []);
  useEffect(() => { void load(); return () => { loadVersion.current++; }; }, [load]);

  const teacherUsers = useMemo(() => users.filter((user) => !user.roles.includes("school_admin") && user.roles.some((role) => teacherRoles.has(role))), [users]);
  const administratorUsers = useMemo(() => users.filter((user) => user.roles.includes("school_admin")), [users]);
  const activeUsers = view === "teachers" ? teacherUsers : administratorUsers;
  const visible = useMemo(() => activeUsers.filter((user) => {
    const subjects = normalizeTeachingSubjects(user.teaching_subjects);
    const matchesSubject = view !== "teachers" || !subjectFilter || (subjectFilter === "unset" ? !subjects.length : subjects.includes(subjectFilter));
    return matchesSubject && `${user.display_name} ${user.phone_masked ?? ""} ${user.employee_no ?? ""} ${user.username}`.toLowerCase().includes(query.trim().toLowerCase());
  }), [activeUsers, query, subjectFilter, view]);
  const assignableRoleCodes = useMemo(() => new Set(roles.map((role) => role.code)), [roles]);
  const canCreateAdministrator = assignableRoleCodes.has("school_admin");
  const schoolNames = useMemo(() => new Map(schools.map((school) => [school.id, school.name])), [schools]);
  const schoolsNeedingBackup = useMemo(() => schools.map((school) => ({
    name: school.name,
    count: administratorUsers.filter((user) => user.school_id === school.id && user.status === "active").length
  })).filter((item) => item.count < 2), [administratorUsers, schools]);

  // 多角色账号必须所有角色都在可分配范围内，不能只因匹配其中一个低权限角色就允许管理。
  function canManageUser(user: ManagedUser) {
    return user.id !== currentUser.id && user.roles.length > 0 && user.roles.every((role) => assignableRoleCodes.has(role));
  }

  const renderActions = (user: ManagedUser) => {
    if (!canManageUser(user)) return "-";
    const busy = loading || Boolean(error) || saving || Boolean(updatingUserID);
    return <Space className="member-account-actions" size={2} wrap>
      <Button type="link" disabled={busy} onClick={() => { if (canManageUser(user)) setProfileUser(user); }}>编辑资料</Button>
      {user.status === "invited" ? <Button type="link" disabled={busy} loading={updatingUserID === user.id} onClick={() => void reissueActivation(user)}>重新生成邀请</Button> : <>
        {user.status === "active" ? <Button type="link" disabled={busy} loading={updatingUserID === user.id} onClick={() => void createRecovery(user)}>协助恢复</Button> : null}
        <Button type="link" danger={user.status === "active"} disabled={busy} onClick={() => confirmStatusChange(user)}>{user.status === "active" ? "停用" : "恢复"}</Button>
      </>}
    </Space>;
  };

  const identityColumns: TableColumnsType<ManagedUser> = [
    {
      title: "用户名", dataIndex: "username", width: memberColumnWidths.username,
      render: (username: string, user) => <span className="member-username">
        <span className="member-identity-value" title={username}>{username}</span>
        {user.id === currentUser.id ? <small>当前登录</small> : null}
      </span>
    },
    {
      title: "姓名", dataIndex: "display_name",
      render: (displayName: string) => {
        // 历史乱码与缺失姓名都显示为未填写，便于管理员识别需要补充的资料。
        const name = normalizeDisplayName(displayName);
        return <span className="member-identity-value" title={name || undefined}>{name || "未填写"}</span>;
      }
    },
    { title: "手机号", dataIndex: "phone_masked", width: memberColumnWidths.phone, render: (value?: string) => value || "未填写" }
  ];
  const teacherColumns: TableColumnsType<ManagedUser> = [
    ...identityColumns,
    { title: "任教学科", dataIndex: "teaching_subjects", render: (subjects: string[] | undefined, user) => isSubjectManagedTeacher(user.roles) ? teachingSubjectsLabel(subjects) : "—" },
    { title: "状态", dataIndex: "status", width: memberColumnWidths.status, render: (status: string, user) => <MemberStatus status={status} mustChangePassword={user.must_change_password} /> },
    { title: "最近使用", key: "last_login_at", width: memberColumnWidths.recent, render: (_, user) => recentUsage(user) },
    { title: "操作", key: "actions", width: memberColumnWidths.actions, render: (_, item) => renderActions(item) }
  ];
  const administratorColumns: TableColumnsType<ManagedUser> = [
    ...identityColumns,
    { title: "所属学校", dataIndex: "school_id", render: (schoolID?: string) => schoolID ? schoolNames.get(schoolID) ?? "学校信息已变更" : "未标明学校" },
    { title: "状态", dataIndex: "status", width: memberColumnWidths.status, render: (status: string) => <MemberStatus status={status} /> },
    { title: "最近使用", key: "last_login_at", width: memberColumnWidths.recent, render: (_, user) => recentUsage(user) },
    { title: "操作", key: "actions", width: memberColumnWidths.actions, render: (_, item) => renderActions(item) }
  ];

  async function reissueActivation(user: ManagedUser) {
    setUpdatingUserID(user.id);
    try {
      const result = await reissueManagedUserActivation(user.id);
      const activationURL = `${window.location.origin}${result.activation.path}`;
      modal.success({
        title: `已为${user.display_name}重新生成邀请`,
        width: 560,
        content: <div><p>此前的邀请链接已失效。请通过可信渠道发给本人，新链接将在 {new Date(result.activation.expires_at).toLocaleString("zh-CN")} 失效。</p><Space.Compact block><Input readOnly value={activationURL} /><Button type="link" onClick={() => void navigator.clipboard.writeText(activationURL).then(() => message.success("激活链接已复制"))}>复制</Button></Space.Compact></div>
      });
    } catch (reason) {
      message.error(getUserErrorMessage(reason, "暂时无法重新生成邀请"));
    } finally {
      setUpdatingUserID("");
    }
  }

  async function createRecovery(user: ManagedUser) {
    setUpdatingUserID(user.id);
    try {
      const result = await runWithStepUp({
        reason: `为“${user.display_name}”生成账号恢复链接`,
        description: "此操作可能改变该账号的登录凭据，因此需要验证当前管理员身份。验证后将自动继续。",
        action: () => createCredentialRecovery(user.id)
      });
      const recoveryURL = `${window.location.origin}${result.recovery.path}`;
      modal.success({
        title: `已为${user.display_name}生成恢复链接`,
        width: 560,
        content: <div><p>旧恢复链接已失效。请核对本人身份后通过可信渠道发送，新链接将在 {new Date(result.recovery.expires_at).toLocaleString("zh-CN")} 失效。</p><Space.Compact block><Input readOnly value={recoveryURL} /><Button type="link" onClick={() => void navigator.clipboard.writeText(recoveryURL).then(() => message.success("恢复链接已复制"))}>复制</Button></Space.Compact></div>
      });
    } catch (reason) {
      if (!isStepUpCancelledError(reason)) message.error(getUserErrorMessage(reason, "暂时无法生成恢复链接"));
    } finally {
      setUpdatingUserID("");
    }
  }

  function openCreate(nextMode: CreateMode) {
    setCreateMode(nextMode);
    form.resetFields();
    if (schools.length === 1) form.setFieldValue("school_id", schools[0].id);
    setOpen(true);
  }

  async function submit(values: { username: string; phone?: string; employee_no?: string; display_name: string; school_id: string; teaching_subjects?: string[]; password?: string; password_confirm?: string }) {
    setSaving(true);
    try {
      // 教师只取得分配任务的阅卷、复核资格；学校管理权限仍通过独立管理员入口创建。
      const roleCodes = createMode === "administrator" ? ["school_admin"] : taskStaffRoleCodes;
      const result = await createManagedUser({
        username: values.username.trim(),
        phone: values.phone?.trim() || undefined,
        employee_no: values.employee_no?.trim() || undefined,
        display_name: values.display_name.trim(),
        role_codes: roleCodes,
        school_id: values.school_id,
        // 初始密码原样提交；管理员邀请不携带隐藏的教师字段，不能沿用上次表单的密码。
        ...(createMode === "teacher" ? { teaching_subjects: normalizeTeachingSubjects(values.teaching_subjects), password: values.password, password_confirm: values.password_confirm } : {})
      });
      setUsers(current => [...current.filter(user => user.id !== result.user.id), result.user]);
      message.success(createMode === "administrator" ? "管理员邀请已创建" : "教师账号已创建，首次登录须修改初始密码");
      form.resetFields();
      setOpen(false);
      if (result.activation) {
        const activationURL = `${window.location.origin}${result.activation.path}`;
        modal.success({
          title: "激活邀请已生成",
          width: 560,
          content: <div><p>请通过可信渠道发给本人。链接将在 {new Date(result.activation.expires_at).toLocaleString("zh-CN")} 失效，且只能使用一次。</p><Space.Compact block><Input readOnly value={activationURL} /><Button type="link" onClick={() => void navigator.clipboard.writeText(activationURL).then(() => message.success("激活链接已复制"))}>复制</Button></Space.Compact></div>
        });
      } else if (createMode === "teacher") {
        const school = schools.find(item => item.id === values.school_id);
        modal.success({
          title: "教师账号已创建",
          content: <div><p>登录账号：{result.user.username}</p><p>学校：{school?.name ?? "所属学校"} · 学校代码：{school?.code || "请核对学校登录入口"}</p><p>任教学科：{teachingSubjectsLabel(result.user.teaching_subjects ?? values.teaching_subjects)}</p><p>请通过可信渠道将初始密码交给本人；首次登录必须修改密码。</p></div>
        });
      }
      await load();
    } catch (saveError) {
      message.error(getUserErrorMessage(saveError, createMode === "administrator" ? "添加学校管理员失败" : "创建教师账号失败"));
    } finally {
      setSaving(false);
    }
  }

  function confirmStatusChange(user: ManagedUser) {
    const disabling = user.status === "active";
    modal.confirm({
      title: disabling ? `停用${user.display_name || user.username}？` : `恢复${user.display_name || user.username}？`,
      content: disabling ? "停用后，该账号会立即退出全部设备；以后恢复也不能复用旧会话。" : "恢复后，该账号需要重新登录。",
      okText: disabling ? "确认停用" : "确认恢复",
      okButtonProps: { danger: disabling },
      cancelText: "取消",
      onOk: async () => {
        setUpdatingUserID(user.id);
        try {
          const result = await updateManagedUserStatus(user.id, disabling ? "disabled" : "active");
          setUsers((current) => current.map((item) => item.id === result.user.id ? result.user : item));
          message.success(disabling ? "账号已停用" : "账号已恢复");
        } catch (updateError) {
          message.error(getUserErrorMessage(updateError, disabling ? "账号暂时无法停用" : "账号暂时无法恢复"));
          throw updateError;
        } finally {
          setUpdatingUserID("");
        }
      }
    });
  }

  if (loading && !users.length) return <LoadingState label="正在加载人员名单" />;
  if (error && !users.length) return <ErrorState message={error} onRetry={() => void load()} />;
  const isTeacherView = view === "teachers";
  const dialog = memberDialogPresentation(createMode);
  return <div className="member-management-page">
    <MemberManagementHeading isTeacherView={isTeacherView} canCreateAdministrator={canCreateAdministrator} loading={loading} onRefresh={() => void load()} onCreate={openCreate} />
    {error ? <Alert type="warning" showIcon message="名单刷新失败，当前显示此前读取的名单" description={error} /> : null}
    <section className="member-table-section">
      <Tabs activeKey={view} onChange={(key) => { setView(key as MemberView); setQuery(""); setSubjectFilter(""); }} items={[
        { key: "teachers", label: `教学与阅卷人员（${teacherUsers.length}）` },
        { key: "administrators", label: `学校管理员（${administratorUsers.length}）` }
      ]} />
      {!isTeacherView ? <AdministratorConfigurationNotice schoolsNeedingBackup={schoolsNeedingBackup} canCreateAdministrator={canCreateAdministrator} /> : null}
      <div className="member-management-filters"><Input.Search allowClear value={query} placeholder="搜索姓名、用户名、手机号或工号" onChange={(event) => setQuery(event.target.value)} />{isTeacherView ? <Select aria-label="按任教学科筛选" allowClear value={subjectFilter || undefined} placeholder="全部学科" options={[{ value: "unset", label: "未设置学科" }, ...teachingSubjectOptions]} onChange={(value) => setSubjectFilter(value || "")} /> : null}<span>共 {visible.length} 人</span></div>
      <ResponsiveTable className="dense-data-table member-management-table" rowKey="id" size="small" columns={isTeacherView ? teacherColumns : administratorColumns} dataSource={visible} mobilePrimaryCount={4} pagination={{ pageSize: 20 }} />
    </section>
    {profileUser ? <MemberProfileDialog key={profileUser.id} user={profileUser} onCancel={() => setProfileUser(null)} onSaved={(user) => {
      setUsers((current) => current.map((item) => item.id === user.id ? user : item));
      setProfileUser(null);
    }} /> : null}
    <Modal title={dialog.title} open={open} footer={null} destroyOnHidden maskClosable={!saving} closable={!saving} onCancel={() => { if (!saving) { form.resetFields(); setOpen(false); } }}>
      <Form form={form} layout="vertical" disabled={saving} onFinish={(values) => void submit(values)}>
        <MemberCreationFields schools={schools} mode={createMode} />
        <Button type="primary" htmlType="submit" loading={saving}>{dialog.submitLabel}</Button>
      </Form>
    </Modal>
  </div>;
}
