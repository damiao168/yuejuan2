import {
  EduGradeApi,
  type operations,
  type PlatformSchoolActivityResponse,
  type PlatformSchoolListResponse,
  type PlatformSchoolMembersResponse,
  type PlatformSchoolModelHealth,
  type PlatformSchoolModelHealthResponse,
  type PlatformSchoolSummary,
  type PlatformSchoolUsageBreakdown,
  type PlatformSchoolUsageResponse,
  type PlatformSchoolUsageSummary,
} from "@edugrade/sdk";
import { apiClient } from "./client";

export type { PlatformSchoolListResponse, PlatformSchoolSummary };

export type SchoolStatus = PlatformSchoolSummary["status"];
export type ModelStatus = PlatformSchoolModelHealth["status"];
export type UsageWindow = "today" | "7d" | "30d" | "90d";

export type UsageSummary = PlatformSchoolUsageSummary;
export type ModelHealth = PlatformSchoolModelHealth;

// 页面只开放常用时间窗口，保留 SDK 的其它筛选和排序约束。
export type PlatformSchoolListFilter = Omit<NonNullable<operations["listPlatformSchools"]["args"]["query"]>, "usage_window">
  & { usage_window?: UsageWindow };

export type SchoolMembersResponse = PlatformSchoolMembersResponse;

type SchoolMemberFilter = NonNullable<operations["listPlatformSchoolMembers"]["args"]["query"]>;

export type UsageBreakdown = PlatformSchoolUsageBreakdown;
export type SchoolUsageResponse = PlatformSchoolUsageResponse;
export type SchoolModelHealthResponse = PlatformSchoolModelHealthResponse;
export type SchoolActivityResponse = PlatformSchoolActivityResponse;

const api = new EduGradeApi(apiClient);

export function listPlatformSchools(filter: PlatformSchoolListFilter = {}, signal?: AbortSignal) {
  return api.listPlatformSchools({ query: { ...filter, limit: filter.limit || undefined }, signal });
}
export function getPlatformSchool(tenantId: string, signal?: AbortSignal) {
  // 平台学校详情按租户 ID 寻址，摘要中的 school_id 不能用于该路由。
  return api.getPlatformSchool({ path: { tenant_id: tenantId }, signal });
}
export function listPlatformSchoolMembers(tenantId: string, filter: SchoolMemberFilter = {}, signal?: AbortSignal) {
  return api.listPlatformSchoolMembers({ path: { tenant_id: tenantId }, query: filter, signal });
}
export function getPlatformSchoolUsage(tenantId: string, filter: { window?: UsageWindow; start_date?: string; end_date?: string } = {}, signal?: AbortSignal) {
  return api.getPlatformSchoolUsage({ path: { tenant_id: tenantId }, query: filter, signal });
}
export function getPlatformSchoolModelHealth(tenantId: string, signal?: AbortSignal) {
  return api.getPlatformSchoolModelHealth({ path: { tenant_id: tenantId }, signal });
}
export function getPlatformSchoolActivity(tenantId: string, signal?: AbortSignal) {
  return api.getPlatformSchoolActivity({ path: { tenant_id: tenantId }, signal });
}
