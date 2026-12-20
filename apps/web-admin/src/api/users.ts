import {
  EduGradeApi,
  type CreateManagedOrganizationUserRequest,
  type CreatedManagedUserActivation as ManagedUserActivation,
  type ManagedOrganizationUser,
  type ManagedOrganizationUserPage,
  type ManagedUserRecovery,
  type operations,
  type SubjectCode,
  type UpdateManagedUserAccessRequest as UpdateManagedUserAccessPayload,
  type UpdateManagedUserProfileRequest,
} from "@edugrade/sdk";
import { isTeachingSubjectCode, normalizeTeachingSubject } from "../constants/teachingSubjects";
import { ApiClientError, apiClient } from "./client";

export type { AssignableRole } from "@edugrade/sdk";
export type { ManagedUserActivation, ManagedUserRecovery, UpdateManagedUserAccessPayload };

// 职责变更和凭据恢复沿用管理端传输，最近认证由网关要求，ApiClient 负责通知界面。
const managedUserApi = new EduGradeApi(apiClient);

export type ManagedUser = Omit<ManagedOrganizationUser, "teaching_subjects"> & {
  // 历史学科名称留在列表，展示、资格判断和提交旧值时均能识别别名。
  teaching_subjects?: string[];
  activation_expires_at?: string;
};

type ManagedUserFilter = NonNullable<operations["listManagedOrganizationUsers"]["args"]["query"]>;
type ManagedUserPage = Omit<ManagedOrganizationUserPage, "users"> & { users: ManagedUser[] };

export type CreateManagedUserPayload = Omit<CreateManagedOrganizationUserRequest, "teaching_subjects"> & {
  teaching_subjects?: string[];
};

export type UpdateManagedUserProfilePayload = Omit<UpdateManagedUserProfileRequest, "teaching_subjects" | "expected_teaching_subjects"> & {
  teaching_subjects?: string[];
  expected_teaching_subjects?: string[];
};

function teachingSubjectCodes(subjects: string[] | undefined): SubjectCode[] | undefined {
  if (subjects === undefined) return undefined;
  const codes = subjects.map(normalizeTeachingSubject);
  // 网关会归一后比较学科快照。禁止丢弃未知值，否则请求可能覆盖调用方没认出的旧配置。
  if (codes.length > 9 || !codes.every(isTeachingSubjectCode)) {
    throw new ApiClientError(400, "invalid_teaching_subjects", "请选择有效的任教学科");
  }
  return [...new Set(codes)];
}

export async function listManagedUsers(filter: ManagedUserFilter = {}, signal?: AbortSignal): Promise<ManagedUserPage> {
  // 省略旧调用中的 limit=0，兼容依赖网关默认页大小的筛选。
  return managedUserApi.listManagedOrganizationUsers({ query: {
    ...filter, limit: filter.limit === 0 ? undefined : filter.limit,
  }, ...(signal ? { signal } : {}) });
}

export async function listAllManagedUsers(filter: { q?: string; role?: string } = {}): Promise<ManagedUser[]> {
  const users = new Map<string, ManagedUser>();
  const seenCursors = new Set<string>();
  let cursor: string | undefined;
  do {
    const page = await listManagedUsers({ ...filter, limit: 200, cursor });
    for (const user of page.users) users.set(user.id, user);
    if (!page.has_more) break;
    // 搜索和职责管理需要完整授权名单；游标异常必须报错，不能将部分名单标成全部人员。
    if (!page.next_cursor || seenCursors.has(page.next_cursor)) throw new Error("人员分页异常，请刷新后重试");
    seenCursors.add(page.next_cursor);
    cursor = page.next_cursor;
  } while (cursor);
  return [...users.values()];
}

export async function updateManagedUserAccess(id: string, payload: UpdateManagedUserAccessPayload): Promise<{ user: ManagedUser }> {
  // 携带调用方看到的旧职责，网关据此拒绝覆盖并发修改。
  return managedUserApi.updateManagedUserAccess({ path: { id }, body: payload });
}

export async function updateManagedUserProfile(id: string, payload: UpdateManagedUserProfilePayload): Promise<{ user: ManagedUser; login_identity_changed: boolean }> {
  // 手机号只在主动更换时提交。原学科快照随请求交给网关检查并发修改。
  return managedUserApi.updateManagedUserProfile({ path: { id }, body: {
    ...payload,
    teaching_subjects: teachingSubjectCodes(payload.teaching_subjects),
    expected_teaching_subjects: teachingSubjectCodes(payload.expected_teaching_subjects),
  } });
}

export async function listAllActiveGraders(): Promise<ManagedUser[]> {
  const users = new Map<string, ManagedUser>();
  const seenCursors = new Set<string>();
  let cursor: string | undefined;
  do {
    const page = await listManagedUsers({ role: "grader", limit: 200, cursor });
    for (const user of page.users) {
      if (user.status === "active" && user.roles.includes("grader")) users.set(user.id, user);
    }
    if (!page.has_more) break;
    // 游标停滞时直接失败，不能把已读的部分人员误当作完整可分配名单。
    if (!page.next_cursor || seenCursors.has(page.next_cursor)) throw new Error("阅卷员分页异常，请刷新后重试");
    seenCursors.add(page.next_cursor);
    cursor = page.next_cursor;
  } while (cursor);
  return [...users.values()];
}

export async function listAssignableRoles() {
  return managedUserApi.listAssignableRoles();
}

export async function createManagedUser(payload: CreateManagedUserPayload): Promise<{ user: ManagedUser; activation?: ManagedUserActivation }> {
  return managedUserApi.createManagedOrganizationUser({ body: {
    ...payload,
    teaching_subjects: teachingSubjectCodes(payload.teaching_subjects),
  } });
}

export async function updateManagedUserStatus(id: string, status: "active" | "disabled"): Promise<{ user: ManagedUser }> {
  return managedUserApi.updateManagedUserStatus({ path: { id }, body: { status } });
}

export async function createCredentialRecovery(id: string) {
  return managedUserApi.createManagedUserCredentialRecovery({ path: { id } });
}

export async function reissueManagedUserActivation(id: string) {
  return managedUserApi.reissueManagedUserActivation({ path: { id } });
}
