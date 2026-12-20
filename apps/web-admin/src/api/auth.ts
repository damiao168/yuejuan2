import { EduGradeApi, type ActivationPreview as ApiActivationPreview, type AuthLoginRequest, type SecurityEvent as ApiSecurityEvent, type UpdateAccountProfileRequest } from "@edugrade/sdk";
import { apiClient, ApiClientError } from "./client";

export type {
  AccountProfile,
  AuthLoginResponse as LoginResponse,
  AuthUser,
  DeviceSession,
  WechatLoginChallenge as WechatLoginChallengeResponse,
  WechatLoginStatus as WechatLoginStatusResponse,
} from "@edugrade/sdk";

const authApi = new EduGradeApi(apiClient);

export type LoginRequest = Omit<AuthLoginRequest, "client_type"> & Required<Pick<AuthLoginRequest, "identifier">>;

// 激活页显示服务端给出的密码长度，安全记录也保留新版本增加的事件类型。
export type ActivationPreview = Omit<ApiActivationPreview, "password_min_length"> & { password_min_length?: number };
export type RecoveryPreview = Omit<ActivationPreview, "school_id">;
export type SecurityEvent = Omit<ApiSecurityEvent, "event_type"> & { event_type: string };

export async function login(input: LoginRequest) {
  return authApi.login({ body: input });
}

export function startWechatLogin(input: {
  tenant_code?: string;
  tenant_hint?: string;
  remember_device?: boolean;
  public_device?: boolean;
}) {
  return authApi.startWechatLogin({ body: input });
}

export function pollWechatLogin(input: { challenge_id: string; poll_token: string }, signal?: AbortSignal) {
  return authApi.pollWechatLogin({ body: input, signal });
}

export function verifyActivation(token: string) {
  return authApi.verifyAccountActivation({ body: { token } });
}

export function completeActivation(input: { token: string; password: string }) {
  return authApi.completeAccountActivation({ body: input });
}

export function verifyRecovery(token: string) {
  return authApi.verifyCredentialRecovery({ body: { token } });
}

export function completeRecovery(input: { token: string; password: string }) {
  return authApi.completeCredentialRecovery({ body: input });
}

export async function getCurrentUser() {
  return authApi.getCurrentUser();
}

export function getAccountProfile() {
  return authApi.getAccountProfile();
}

export function updateAccountProfile(body: UpdateAccountProfileRequest) {
  return authApi.updateAccountProfile({ body });
}

export async function logout() {
  try {
    return await authApi.logout();
  } catch (error) {
    // 过期、已撤销或缺失的会话已无法继续使用；重试退出得到401也算结束，网络失败仍须隔离。
    if (error instanceof ApiClientError && error.status === 401 && error.code === "unauthenticated") return { status: "logged_out" };
    throw error;
  }
}

export function reauthenticate(password: string) {
  return authApi.reauthenticateSession({ body: { password } });
}

// 页面退出时仍须发送锁屏请求。只在此入口补充浏览器的传输选项。
const sessionLockApi = new EduGradeApi({
  request: (path, options) => apiClient.request(path, { ...options, keepalive: true })
});

export function lockCurrentSession() {
  return sessionLockApi.lockPublicComputerSession();
}

export function listSessions() {
  return authApi.listSessions();
}

export function listSecurityEvents() {
  return authApi.listPersonalSecurityEvents();
}

export function revokeSession(id: string) {
  return authApi.revokeSession({ path: { id } });
}

export function logoutAll() {
  // 当前会话失效不能证明其他设备已退出，须将 401 也交给页面处理。
  return authApi.logoutAll();
}

export function changePassword(input: { current_password: string; new_password: string }) {
  return authApi.changePassword({ body: input });
}
