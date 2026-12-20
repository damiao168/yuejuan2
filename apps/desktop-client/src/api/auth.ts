import { EduGradeApi, type AuthLoginRequest } from "@edugrade/sdk";
import type { LoginResult } from "../types";
import type { DesktopApiClient } from "./client";

// 桌面登录表单只提供学校代码和用户名，不能依赖浏览器的身份提示字段。
export type LoginPayload = Required<Pick<AuthLoginRequest, "tenant_code" | "username" | "password">>;

export async function login(client: DesktopApiClient, payload: LoginPayload): Promise<LoginResult> {
  return new EduGradeApi(client).createAccessToken({
    body: { ...payload, client_type: "desktop", device_name: "EduGrade Desktop" },
  });
}

export async function getCurrentUser(client: DesktopApiClient) {
  return new EduGradeApi(client).getCurrentUser();
}

export async function logout(client: DesktopApiClient, signal?: AbortSignal) {
  return new EduGradeApi(client).logout({ signal });
}
