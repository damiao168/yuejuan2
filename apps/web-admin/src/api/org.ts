import {
  EduGradeApi,
  type CreateOrganizationStudentRequest,
  type CreateOrganizationTenantRequest,
  type OpenOrganizationStudentAccountRequest as StudentPasswordInput,
  type OrganizationAcademicYear as AcademicYear,
  type OrganizationClass as SchoolClass,
  type OrganizationGrade,
  type OrganizationGradeCohort as GradeCohort,
  type OrganizationSchool,
  type OrganizationStudent as Student,
  type OrganizationStudentEnrollment as StudentEnrollment,
  type OrganizationStudentImportError as StudentImportError,
  type OrganizationStudentImportResult as StudentImportResult,
  type OrganizationTenant as Tenant,
  type UpdateOrganizationGradeRequest,
  type UpdateOrganizationStudentRequest,
} from "@edugrade/sdk";
import { apiClient } from "./client";

export type {
  AcademicYear, GradeCohort, SchoolClass, Student, StudentEnrollment, StudentImportError,
  StudentImportResult, StudentPasswordInput, Tenant,
};

// 组织请求复用管理端会话，写入仍由管理端传输附加 CSRF 与幂等键。
const orgApi = new EduGradeApi(apiClient);

export type CreateTenantPayload = Omit<CreateOrganizationTenantRequest, "status">;

// 学校列表保留历史记录的 null，表示学校还未设置学段。
export type School = Pick<OrganizationSchool, "id" | "tenant_id" | "name" | "code" | "status">
  & Partial<Pick<OrganizationSchool, "education_stages" | "current_academic_year_start">>;

// 网关响应始终序列化学段、级数和学年，页面依此保留必填类型。
export type Grade = OrganizationGrade & Required<Pick<OrganizationGrade, "level_no" | "academic_year">>
  & { education_stage: "junior" | "senior" };

export async function createSchool(payload: Pick<School, "name" | "code">): Promise<{ school: School }> {
  return orgApi.createOrganizationSchool({ body: { ...payload, status: "active" } });
}

export async function listTenants(filter: { q?: string; limit?: number; cursor?: string } = {}) {
  // 旧调用用 0 表示沿用默认页大小，网关只接受省略或正整数。
  return orgApi.listOrganizationTenants({ query: { ...filter, limit: filter.limit === 0 ? undefined : filter.limit } });
}

export async function createTenant(payload: CreateTenantPayload) {
  return orgApi.createOrganizationTenant({ body: { ...payload, status: "active" } });
}

export async function updateTenantStatus(id: string, status: "active" | "disabled") {
  return orgApi.updateOrganizationTenantStatus({ path: { id }, body: { status } });
}

export async function listSchools(): Promise<{ schools: School[] }> {
  return orgApi.listOrganizationSchools();
}

export async function listAcademicYears(schoolId?: string) {
  return orgApi.listOrganizationAcademicYears({ query: { school_id: schoolId } });
}

export async function listGradeCohorts(schoolId?: string) {
  return orgApi.listOrganizationGradeCohorts({ query: { school_id: schoolId } });
}

export async function listGrades(schoolId?: string, signal?: AbortSignal): Promise<{ grades: Grade[] }> {
  return orgApi.listOrganizationGrades({ query: { school_id: schoolId }, ...(signal ? { signal } : {}) }) as Promise<{ grades: Grade[] }>;
}

export async function createGrade(payload: Pick<Grade, "school_id" | "name" | "level_no" | "education_stage"> & Partial<Pick<Grade, "academic_year" | "entry_year">>): Promise<{ grade: Grade }> {
  return orgApi.createOrganizationGrade({ body: { ...payload, status: "active" } }) as Promise<{ grade: Grade }>;
}

export function updateGrade(id: string, payload: Partial<Pick<Grade, "name" | "level_no">>): Promise<{ grade: Grade }> {
  // 级数由网关按当前学段校验。页面输入原样发送以保留服务端错误。
  return orgApi.updateOrganizationGrade({ path: { id }, body: payload as UpdateOrganizationGradeRequest }) as Promise<{ grade: Grade }>;
}

export function deleteGrade(id: string) {
  return orgApi.deleteOrganizationGrade({ path: { id } });
}

export async function listClasses(gradeId?: string, signal?: AbortSignal) {
  return orgApi.listOrganizationClasses({ query: { grade_id: gradeId }, ...(signal ? { signal } : {}) });
}

export async function createClass(payload: Pick<SchoolClass, "school_id" | "grade_id" | "name" | "code">) {
  return orgApi.createOrganizationClass({ body: { ...payload, status: "active" } });
}

export function updateClass(id: string, payload: Pick<SchoolClass, "name" | "code">) {
  return orgApi.updateOrganizationClass({ path: { id }, body: payload });
}

export function deleteClass(id: string) {
  return orgApi.deleteOrganizationClass({ path: { id } });
}

export async function listStudents(filter: { classId?: string; ids?: string[]; q?: string; limit?: number; cursor?: string } = {}, signal?: AbortSignal) {
  // 网关从一个 ids 参数读取逗号分隔的学生 ID，客户端省略 limit=0 以沿用默认页大小。
  return orgApi.listOrganizationStudents({ query: {
    class_id: filter.classId,
    ids: filter.ids?.map((id) => id.trim()).filter(Boolean).join(","),
    q: filter.q,
    limit: filter.limit === 0 ? undefined : filter.limit,
    cursor: filter.cursor,
  }, ...(signal ? { signal } : {}) });
}

export async function createStudent(payload: Pick<Student, "school_id" | "class_id" | "student_no" | "name"> & Partial<Pick<Student, "gender">> & StudentPasswordInput) {
  // 省略性别与显式提交空值都沿用表单输入，性别及初始密码由网关校验。
  return orgApi.createOrganizationStudent({ body: payload as CreateOrganizationStudentRequest });
}

export function openStudentAccount(id: string, payload: StudentPasswordInput) {
  return orgApi.openOrganizationStudentAccount({ path: { id }, body: payload });
}

export async function updateStudentStatus(id: string, status: "active" | "inactive") {
  return orgApi.updateOrganizationStudent({ path: { id }, body: { status } });
}

export function deleteStudent(id: string) {
  return orgApi.deleteOrganizationStudent({ path: { id } });
}

export function updateStudent(id: string, payload: Pick<Student, "name" | "student_no"> & { gender: string }) {
  // 空字符串明确清除性别。保留网关对其他值的校验和错误响应。
  return orgApi.updateOrganizationStudent({ path: { id }, body: payload as UpdateOrganizationStudentRequest });
}

export async function listStudentEnrollments(id: string) {
  return orgApi.listOrganizationStudentEnrollments({ path: { id } });
}

export async function transferStudent(id: string, classId: string, startDate?: string) {
  return orgApi.transferOrganizationStudent({ path: { id }, body: { class_id: classId, start_date: startDate } });
}

export async function importStudentsCSV(csv: string, commandId?: string) {
  // 网关用原始字节匹配幂等请求。重试沿用原正文和命令键，未传键时由管理端传输生成。
  return orgApi.importOrganizationStudentsCSV({
    body: csv,
    headers: commandId ? { "Idempotency-Key": commandId } : undefined,
  });
}
