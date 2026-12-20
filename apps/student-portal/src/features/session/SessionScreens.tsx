import { useEffect, useRef, useState, type SubmitEvent } from "react";
import { login, type AuthUser } from "../../api";
import { friendlyError } from "../../errors";
import { leaveForUnifiedLogin, unifiedLoginURL } from "../../loginEntry";

export function LoginRedirect({ notice, sessionExpired }: Readonly<{ notice?: string; sessionExpired?: boolean }>) {
  const target = unifiedLoginURL(sessionExpired);
  const redirectedTo = useRef("");
  useEffect(() => {
    // 登录只由统一入口处理；门户先结束旧请求和回执保护，再卸载到登录页，草稿继续留在同标签会话。
    // StrictMode 会重放 effect，同一地址只需要跳转一次。
    if (redirectedTo.current === target) return;
    redirectedTo.current = target;
    leaveForUnifiedLogin(target);
  }, [target]);
  return (
    <main className="portal-loading">
      {notice ? <p><output aria-live="polite">{notice}</output></p> : null}
      <p><output aria-live="polite">正在前往登录…</output></p>
    </main>
  );
}

export function StudentSignIn({ notice, onSignIn }: Readonly<{ notice?: string; onSignIn: (user: AuthUser) => void }>) {
  const [school, setSchool] = useState(() => {
    const search = new URLSearchParams(window.location.search);
    return (search.get("school") || search.get("tenant") || "").trim();
  });
  const [username, setUsername] = useState("");
  const [password, setPassword] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const pending = useRef(false);

  async function submit(event: SubmitEvent<HTMLFormElement>) {
    event.preventDefault();
    if (pending.current) return;
    const tenantCode = school.trim();
    const userName = username.trim();
    if (!tenantCode || !userName || !password) {
      setError("请填写学校代码、账号和密码。");
      return;
    }
    pending.current = true;
    setBusy(true);
    setError("");
    try {
      // 学生域只把学校代码作为登录输入。公共设备会话不会留下可信设备凭据。
      const { user } = await login({ tenant_code: tenantCode, username: userName, password, public_device: true });
      onSignIn(user);
    } catch (cause) {
      setError(friendlyError(cause, "login"));
    } finally {
      pending.current = false;
      setBusy(false);
      setPassword("");
    }
  }

  return <main className="login-screen"><section className="login-panel" aria-labelledby="student-sign-in-title">
    <h1 id="student-sign-in-title">学生登录</h1>
    {notice ? <p><output aria-live="polite">{notice}</output></p> : null}
    <form onSubmit={(event) => void submit(event)}>
      <label>学校代码<input required value={school} disabled={busy} onChange={(event) => setSchool(event.target.value)} /></label>
      <label>账号<input required autoComplete="username" value={username} disabled={busy} onChange={(event) => setUsername(event.target.value)} /></label>
      <label>密码<input required type="password" autoComplete="current-password" value={password} disabled={busy} onChange={(event) => setPassword(event.target.value)} /></label>
      {error ? <p className="form-error" role="alert">{error}</p> : null}
      <button className="primary-button" type="submit" disabled={busy}>{busy ? "正在登录…" : "登录"}</button>
    </form>
  </section></main>;
}

export function AccessDenied({ user, onLogout }: Readonly<{ user: AuthUser; onLogout: () => void }>) {
  const isStudent = user.roles.includes("student");
  return (
    <main className="portal-loading access-denied">
      <h1>{isStudent ? "学生账号尚未开通查分权限" : "此账号不是学生账号"}</h1>
      <p>{isStudent ? "请联系学校管理员核对本账号的成绩读取权限。权限开通后可重新登录查分。" : "学生端只显示本人已发布的成绩。请使用学校发放的学生账号登录。"}</p>
      <p className="muted">当前账号：{user.display_name || user.username}（{user.username}）</p>
      <button className="primary-button" type="button" onClick={onLogout}>切换账号</button>
    </main>
  );
}
