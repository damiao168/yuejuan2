import { useRef, useState, type FormEvent } from "react";
import { Alert, Button, Input } from "antd";
import { updateAccountProfile, type AccountProfile } from "../../api/auth";
import { ApiClientError, getUserErrorMessage } from "../../api/client";
import { normalizeDisplayName } from "../../auth/session";
import styles from "./account-profile.module.css";

export function AccountProfileForm({ profile, school, showEmployeeNo, onCancel, onSaved }: Readonly<{
  profile: AccountProfile;
  school: string;
  showEmployeeNo: boolean;
  onCancel: () => void;
  onSaved: (profile: AccountProfile, identityChanged: boolean) => void;
}>) {
  const [name, setName] = useState(normalizeDisplayName(profile.display_name));
  const [employeeNo, setEmployeeNo] = useState(profile.employee_no);
  const [phone, setPhone] = useState("");
  const [error, setError] = useState("");
  const [saving, setSaving] = useState(false);
  const submitting = useRef(false);
  const identityEdited = employeeNo.trim() !== profile.employee_no || Boolean(phone.trim());

  async function save(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (submitting.current) return;
    const displayName = normalizeDisplayName(name);
    const newPhone = phone.trim();
    if (!displayName) return setError("请输入有效的姓名。");
    if (newPhone && !/^(?:\+?86)?1\d{10}$/.test(newPhone)) return setError("请输入有效的中国大陆手机号。");
    if (!identityEdited && displayName === profile.display_name) return setError("资料未修改。");

    // 同一轮渲染中的回车和点击也只能提交一次，避免重复变更登录凭据。
    submitting.current = true;
    setSaving(true);
    setError("");
    try {
      // 姓名可能是历史乱码，旧值必须原样交给服务端核对。掩码只能作为旧值，不能当作新号码提交。
      const result = await updateAccountProfile({
        display_name: displayName, employee_no: showEmployeeNo ? employeeNo.trim() : profile.employee_no, ...(newPhone ? { phone: newPhone } : {}),
        expected_display_name: profile.display_name, expected_employee_no: profile.employee_no,
        expected_phone_masked: profile.phone_masked,
      });
      onSaved(result.profile, result.login_identity_changed);
    } catch (reason) {
      setError(reason instanceof ApiClientError && reason.code === "managed_user_profile_conflict"
        ? "资料已被更新。请先记下本次修改，取消编辑并刷新后再核对。"
        : getUserErrorMessage(reason, "资料暂时无法保存，请稍后重试。"));
    } finally {
      submitting.current = false;
      setSaving(false);
    }
  }

  return <form className={styles.editor} aria-label="编辑基本资料" onSubmit={save}>
    <dl>
      <div><dt><label htmlFor="profile-name">姓名</label></dt><dd>
        <Input id="profile-name" value={name} maxLength={80} autoComplete="name" disabled={saving} onChange={event => setName(event.target.value)} />
      </dd></div>
      <div><dt>用户名</dt><dd>{profile.username}</dd></div>
      {showEmployeeNo ? <div><dt><label htmlFor="profile-employee">教职工号</label></dt><dd>
        <Input id="profile-employee" value={employeeNo} maxLength={64} autoComplete="off" disabled={saving} onChange={event => setEmployeeNo(event.target.value)} />
      </dd></div> : null}
      <div><dt><label htmlFor="profile-phone">手机号</label></dt><dd>
        <Input id="profile-phone" type="tel" value={phone} maxLength={14} autoComplete="off" disabled={saving}
          placeholder="填写新手机号，留空不修改" onChange={event => setPhone(event.target.value)} />
        {profile.phone_masked ? <span className={styles.currentPhone}>当前号码 {profile.phone_masked}</span> : null}
      </dd></div>
      <div><dt>所属学校</dt><dd>{school}</dd></div>
    </dl>
    {identityEdited ? <p className="muted" role="status">登录信息变更后，所有设备都需要重新登录。</p> : null}
    {error ? <Alert type="error" showIcon title={error} /> : null}
    <div className={styles.actions}>
      <Button type="primary" htmlType="submit" loading={saving}>保存资料</Button>
      <Button disabled={saving} onClick={onCancel}>取消</Button>
    </div>
  </form>;
}
