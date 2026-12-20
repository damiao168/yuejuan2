import { afterEach, describe, expect, it, vi } from "vitest";
import {
  createClass, createGrade, createSchool, createStudent, createTenant, deleteClass, deleteGrade,
  deleteStudent, importStudentsCSV, listAcademicYears, listClasses, listGradeCohorts, listGrades,
  listSchools, listStudentEnrollments, listStudents, listTenants, openStudentAccount, transferStudent,
  updateClass, updateGrade, updateStudent, updateStudentStatus, updateTenantStatus,
} from "./org";

afterEach(() => vi.unstubAllGlobals());

describe("organization SDK transport", () => {
  it("keeps tenant search and cursors opaque and uses the default when limit is zero", async () => {
    const tenant = { id: "tenant-1", name: "学校", code: "local", status: "active" };
    const filter = { q: "学校 + 名称", cursor: "current+page/=", limit: 200 };
    const page = { tenants: [tenant], next_cursor: "next+page/=", has_more: true };
    const finalPage = { tenants: [], next_cursor: "", has_more: false };
    const fetchMock = vi.fn<typeof fetch>()
      .mockResolvedValueOnce(Response.json(page))
      .mockResolvedValueOnce(Response.json(finalPage))
      .mockResolvedValueOnce(Response.json(finalPage))
      .mockResolvedValueOnce(Response.json({ error: { code: "invalid_pagination" }, request_id: "tenant-page-limit" }, { status: 400 }));
    vi.stubGlobal("fetch", fetchMock);

    await expect(listTenants(filter)).resolves.toEqual(page);
    await expect(listTenants()).resolves.toEqual(finalPage);
    await expect(listTenants({ q: "", cursor: "", limit: 0 })).resolves.toEqual(finalPage);
    await expect(listTenants({ limit: -1 })).rejects.toMatchObject({ status: 400, code: "invalid_pagination", requestId: "tenant-page-limit" });

    const search = new URL(String(fetchMock.mock.calls[0][0]), "http://local");
    expect(search.pathname).toBe("/api/v1/tenants");
    expect(Object.fromEntries(search.searchParams)).toEqual({ ...filter, limit: "200" });
    expect(fetchMock.mock.calls.slice(1).map(([url]) => url)).toEqual([
      "/api/v1/tenants", "/api/v1/tenants", "/api/v1/tenants?limit=-1",
    ]);
  });

  it("preserves the school's effective calendar and nullable stages and omits empty school filters", async () => {
    const scope = { tenant_id: "tenant-1", school_id: "school/1", status: "active" };
    const school = { id: scope.school_id, tenant_id: scope.tenant_id, status: scope.status, name: "学校", code: "A", education_stages: null, current_academic_year_start: 2026 };
    const academicYear = { ...scope, id: "year-1", name: "2026-2027", start_year: 2026, end_year: 2027, starts_at: "2026-09-01", ends_at: "2027-08-31", is_current: true };
    const cohort = { ...scope, id: "cohort-1", name: "2026级", education_stage: "junior", entry_year: 2026, expected_graduation_year: 2029 };
    const fetchMock = vi.fn<typeof fetch>()
      .mockResolvedValueOnce(Response.json({ schools: [school] }))
      .mockResolvedValueOnce(Response.json({ academic_years: [academicYear] }))
      .mockResolvedValueOnce(Response.json({ academic_years: [] }))
      .mockResolvedValueOnce(Response.json({ grade_cohorts: [cohort] }))
      .mockResolvedValueOnce(Response.json({ grade_cohorts: [] }));
    vi.stubGlobal("fetch", fetchMock);

    await expect(listSchools()).resolves.toEqual({ schools: [school] });
    await expect(listAcademicYears(school.id)).resolves.toEqual({ academic_years: [academicYear] });
    await expect(listAcademicYears()).resolves.toEqual({ academic_years: [] });
    await expect(listGradeCohorts(school.id)).resolves.toEqual({ grade_cohorts: [cohort] });
    await expect(listGradeCohorts("")).resolves.toEqual({ grade_cohorts: [] });

    expect(fetchMock.mock.calls.map(([url, init]) => [url, init?.method])).toEqual([
      ["/api/v1/schools", "GET"],
      ["/api/v1/academic-years?school_id=school%2F1", "GET"],
      ["/api/v1/academic-years", "GET"],
      ["/api/v1/grade-cohorts?school_id=school%2F1", "GET"],
      ["/api/v1/grade-cohorts", "GET"],
    ]);
  });

  it("encodes student enrollment IDs and preserves enrollment history and lookup errors", async () => {
    const current = {
      id: "enrollment-2", student_id: "student/1", school_id: "school-1", class_id: "class-2", class_name: "二班",
      academic_year_id: "year-1", academic_year_name: "2026-2027", grade_cohort_id: "cohort-1", grade_cohort_name: "2026级",
      status: "enrolled", start_date: "2026-12-01",
    };
    const previous = { ...current, id: "enrollment-1", class_id: "class-1", class_name: "一班", status: "transferred", start_date: "2026-09-01", end_date: "2026-12-01" };
    const history = { enrollments: [current, previous] };
    const fetchMock = vi.fn<typeof fetch>()
      .mockResolvedValueOnce(Response.json(history))
      .mockResolvedValueOnce(Response.json({ error: { code: "resource_not_found" }, request_id: "missing-student" }, { status: 404 }));
    vi.stubGlobal("fetch", fetchMock);

    await expect(listStudentEnrollments(current.student_id)).resolves.toEqual(history);
    await expect(listStudentEnrollments("missing")).rejects.toMatchObject({ status: 404, code: "resource_not_found", requestId: "missing-student" });

    expect(fetchMock.mock.calls.map(([url]) => url)).toEqual([
      "/api/v1/students/student%2F1/enrollments", "/api/v1/students/missing/enrollments",
    ]);
    for (const [, init] of fetchMock.mock.calls) {
      expect(init?.method).toBe("GET");
      expect(init?.credentials).toBe("include");
      expect(new Headers(init?.headers).has("Idempotency-Key")).toBe(false);
    }
  });

  it("keeps tenant and school writes on the authenticated JSON transport and preserves step-up errors", async () => {
    const tenant = { id: "tenant/1", name: "合成机构", code: "tenant", status: "active" };
    const input = {
      name: tenant.name, code: tenant.code, admin_username: "synthetic-admin", admin_display_name: "合成管理员",
      admin_password: "  synthetic password  ",
    };
    const schoolInput = { name: "合成学校", code: "school" };
    const school = { ...schoolInput, id: "school-1", tenant_id: tenant.id, status: "active", education_stages: [], current_academic_year_start: 2026 };
    const disabled = { ...tenant, status: "disabled" };
    const fetchMock = vi.fn<typeof fetch>()
      .mockResolvedValueOnce(Response.json({ tenant }, { status: 201 }))
      .mockResolvedValueOnce(Response.json({ error: { code: "recent_auth_required" }, request_id: "tenant-step-up" }, { status: 428 }))
      .mockResolvedValueOnce(Response.json({ tenant: disabled }))
      .mockResolvedValueOnce(Response.json({ school }, { status: 201 }));
    vi.stubGlobal("fetch", fetchMock);

    await expect(createTenant(input)).resolves.toEqual({ tenant });
    await expect(updateTenantStatus(tenant.id, "disabled")).rejects.toMatchObject({
      status: 428, code: "recent_auth_required", requestId: "tenant-step-up",
    });
    await expect(updateTenantStatus(tenant.id, "disabled")).resolves.toEqual({ tenant: disabled });
    await expect(createSchool(schoolInput)).resolves.toEqual({ school });

    expect(fetchMock.mock.calls.map(([url, init]) => [url, init?.method, init?.body])).toEqual([
      ["/api/v1/tenants", "POST", JSON.stringify({ ...input, status: "active" })],
      ["/api/v1/tenants/tenant%2F1", "PATCH", JSON.stringify({ status: "disabled" })],
      ["/api/v1/tenants/tenant%2F1", "PATCH", JSON.stringify({ status: "disabled" })],
      ["/api/v1/schools", "POST", JSON.stringify({ ...schoolInput, status: "active" })],
    ]);
    for (const [, init] of fetchMock.mock.calls) {
      const headers = new Headers(init?.headers);
      expect(init?.credentials).toBe("include");
      expect(headers.get("Content-Type")).toBe("application/json");
      expect(headers.get("X-EduGrade-CSRF")).toBe("1");
      expect(headers.get("Idempotency-Key")).toEqual(expect.any(String));
    }
  });

  it("sends original CSV bytes with the existing retry key or the transport's generated key", async () => {
    const csv = '\uFEFFstudent_no,name,school_id,class_id\r\n0001,"合成, 学生 ""甲""",school-1,class-1\r\n';
    const commandId = "student-import:retry-1";
    const rejected = { result: { created: 0, skipped: 0, committed: false, errors: [{ row: 2, message: "所选班级不属于该学校" }] } };
    const accepted = { result: { created: 0, skipped: 1, committed: true, errors: [] } };
    const fetchMock = vi.fn<typeof fetch>()
      .mockResolvedValueOnce(Response.json(rejected))
      .mockResolvedValueOnce(Response.json(rejected))
      .mockResolvedValueOnce(Response.json(accepted))
      .mockResolvedValueOnce(Response.json({ error: { code: "student_import_too_many_rows" }, request_id: "student-import-limit" }, { status: 413 }));
    vi.stubGlobal("fetch", fetchMock);

    await expect(importStudentsCSV(csv, commandId)).resolves.toEqual(rejected);
    await expect(importStudentsCSV(csv, commandId)).resolves.toEqual(rejected);
    await expect(importStudentsCSV(csv, "")).resolves.toEqual(accepted);
    await expect(importStudentsCSV(csv)).rejects.toMatchObject({ status: 413, code: "student_import_too_many_rows", requestId: "student-import-limit" });

    const keys = fetchMock.mock.calls.map(([url, init]) => {
      expect(url).toBe("/api/v1/students/import-csv");
      expect(init?.method).toBe("POST");
      expect(init?.body).toBe(csv);
      expect(init?.credentials).toBe("include");
      const headers = new Headers(init?.headers);
      expect(headers.get("Content-Type")).toBe("text/csv; charset=utf-8");
      expect(headers.get("X-EduGrade-CSRF")).toBe("1");
      return headers.get("Idempotency-Key");
    });
    expect(keys.slice(0, 2)).toEqual([commandId, commandId]);
    expect(keys.slice(2)).toEqual([expect.any(String), expect.any(String)]);
    expect(new Set(keys).size).toBe(3);
  });

  it("keeps grade filters, response fields, active creation and bodyless removal", async () => {
    const input = { school_id: "school/1", name: "初一", level_no: 7, education_stage: "junior" as const, entry_year: 2026, academic_year: undefined };
    const grade = { ...input, id: "grade/1", tenant_id: "tenant-1", academic_year: "2026-2027", academic_year_id: "year-1", grade_cohort_id: "cohort-1", status: "active" };
    const fetchMock = vi.fn<typeof fetch>()
      .mockResolvedValueOnce(Response.json({ grades: [grade] }))
      .mockResolvedValueOnce(Response.json({ grades: [] }))
      .mockResolvedValueOnce(Response.json({ grades: [] }))
      .mockResolvedValueOnce(Response.json({ grade }, { status: 201 }))
      .mockResolvedValueOnce(Response.json({ grade: { ...grade, level_no: 8 } }))
      .mockResolvedValueOnce(new Response(null, { status: 204 }));
    vi.stubGlobal("fetch", fetchMock);

    await expect(listGrades(input.school_id)).resolves.toEqual({ grades: [grade] });
    await listGrades();
    await listGrades("");
    await expect(createGrade(input)).resolves.toEqual({ grade });
    const patch = { level_no: 8, name: undefined };
    await expect(updateGrade(grade.id, patch)).resolves.toEqual({ grade: { ...grade, level_no: 8 } });
    await expect(deleteGrade(grade.id)).resolves.toBeUndefined();

    expect(fetchMock.mock.calls.map(([url, init]) => [url, init?.method])).toEqual([
      ["/api/v1/grades?school_id=school%2F1", "GET"],
      ["/api/v1/grades", "GET"],
      ["/api/v1/grades", "GET"],
      ["/api/v1/grades", "POST"],
      ["/api/v1/grades/grade%2F1", "PATCH"],
      ["/api/v1/grades/grade%2F1", "DELETE"],
    ]);
    expect(fetchMock.mock.calls[3][1]?.body).toBe(JSON.stringify({ ...input, status: "active" }));
    expect(fetchMock.mock.calls[4][1]?.body).toBe(JSON.stringify(patch));
    expect(fetchMock.mock.calls[5][1]?.body).toBeUndefined();
    for (const [, init] of fetchMock.mock.calls.slice(3)) {
      const headers = new Headers(init?.headers);
      expect(init?.credentials).toBe("include");
      expect(headers.get("X-EduGrade-CSRF")).toBe("1");
      expect(headers.get("Idempotency-Key")).toEqual(expect.any(String));
    }
  });

  it("omits unspecified student gender and sends explicit clearing with the normal write headers", async () => {
    const student = { id: "student/1", account_status: "active", must_change_password: true };
    const input = {
      school_id: "school-1", class_id: "class-1", student_no: "001", name: "学生",
      gender: undefined, password: "  synthetic password  ", password_confirm: "  synthetic password  ",
    };
    const fetchMock = vi.fn<typeof fetch>()
      .mockResolvedValueOnce(Response.json({ student }, { status: 201 }))
      .mockResolvedValueOnce(Response.json({ student }, { status: 201 }))
      .mockResolvedValueOnce(Response.json({ student }));
    vi.stubGlobal("fetch", fetchMock);

    await expect(createStudent(input)).resolves.toEqual({ student });
    const explicitGender = { ...input, gender: "" };
    await expect(createStudent(explicitGender)).resolves.toEqual({ student });
    const update = { name: "学生二", student_no: "002", gender: "" };
    await expect(updateStudent(student.id, update)).resolves.toEqual({ student });

    expect(fetchMock.mock.calls.map(([url, init]) => [url, init?.method, init?.body])).toEqual([
      ["/api/v1/students", "POST", JSON.stringify(input)],
      ["/api/v1/students", "POST", JSON.stringify(explicitGender)],
      ["/api/v1/students/student%2F1", "PATCH", JSON.stringify(update)],
    ]);
    for (const [, init] of fetchMock.mock.calls) {
      const headers = new Headers(init?.headers);
      expect(init?.credentials).toBe("include");
      expect(headers.get("Content-Type")).toBe("application/json");
      expect(headers.get("X-EduGrade-CSRF")).toBe("1");
      expect(headers.get("Idempotency-Key")).toEqual(expect.any(String));
    }
  });

  it("returns the gateway errors for grade and gender values outside the generated enums", async () => {
    const input = { name: "学生", student_no: "001", gender: "invalid" };
    const fetchMock = vi.fn<typeof fetch>()
      .mockResolvedValueOnce(Response.json({ error: { code: "grade_level_invalid" }, request_id: "grade-error" }, { status: 400 }))
      .mockResolvedValueOnce(Response.json({ error: { code: "invalid_gender" }, request_id: "gender-error" }, { status: 400 }));
    vi.stubGlobal("fetch", fetchMock);

    await expect(updateGrade("grade-1", { level_no: 42 })).rejects.toMatchObject({
      status: 400, code: "grade_level_invalid", requestId: "grade-error",
    });
    await expect(updateStudent("student-1", input)).rejects.toMatchObject({
      status: 400, code: "invalid_gender", requestId: "gender-error",
    });
    expect(fetchMock.mock.calls.map(([, init]) => init?.body)).toEqual([JSON.stringify({ level_no: 42 }), JSON.stringify(input)]);
  });

  it("sends student IDs in one query parameter and preserves cursor metadata", async () => {
    const page = { students: [], has_more: true, next_cursor: "next+page/=" };
    const fetchMock = vi.fn<typeof fetch>()
      .mockResolvedValueOnce(Response.json(page))
      .mockResolvedValueOnce(Response.json({ students: [], has_more: false, next_cursor: "" }));
    vi.stubGlobal("fetch", fetchMock);

    await expect(listStudents({
      classId: "class/1", ids: [" student-1 ", "", "student-2"], q: "学生 + 姓名", limit: 200, cursor: "current+page/=",
    })).resolves.toEqual(page);
    await listStudents({ ids: [" "], q: "", cursor: "", limit: 0 });

    const first = new URL(String(fetchMock.mock.calls[0][0]), "http://local");
    expect(first.pathname).toBe("/api/v1/students");
    expect(first.searchParams.getAll("ids")).toEqual(["student-1,student-2"]);
    expect(Object.fromEntries(first.searchParams)).toMatchObject({
      class_id: "class/1", q: "学生 + 姓名", limit: "200", cursor: "current+page/=",
    });
    expect(fetchMock.mock.calls[1][0]).toBe("/api/v1/students");
  });

  it("keeps exact passwords and sends separate account and status writes through the browser transport", async () => {
    const student = { id: "student/1", account_status: "active" };
    const fetchMock = vi.fn<typeof fetch>().mockImplementation(async () => Response.json({ student }));
    vi.stubGlobal("fetch", fetchMock);
    const passwords = { password: "  synthetic password  ", password_confirm: "  synthetic password  " };

    await expect(openStudentAccount(student.id, passwords)).resolves.toEqual({ student });
    await updateStudentStatus(student.id, "inactive");

    const [account, status] = fetchMock.mock.calls;
    expect(account[0]).toBe("/api/v1/students/student%2F1/account");
    expect(account[1]?.method).toBe("POST");
    expect(JSON.parse(String(account[1]?.body))).toEqual(passwords);
    expect(status[0]).toBe("/api/v1/students/student%2F1");
    expect(status[1]?.method).toBe("PATCH");
    expect(JSON.parse(String(status[1]?.body))).toEqual({ status: "inactive" });
    for (const [, init] of fetchMock.mock.calls) {
      const headers = new Headers(init?.headers);
      expect(init?.credentials).toBe("include");
      expect(headers.get("X-EduGrade-CSRF")).toBe("1");
      expect(headers.get("Idempotency-Key")).toEqual(expect.any(String));
    }
  });

  it("leaves transfer dates optional and exposes the gateway permission error", async () => {
    const enrollment = { student_id: "student/1", class_id: "class-2", start_date: "2026-12-04" };
    const fetchMock = vi.fn<typeof fetch>()
      .mockResolvedValueOnce(Response.json({ enrollment }))
      .mockResolvedValueOnce(Response.json({ error: { code: "organization_scope_forbidden" }, request_id: "transfer-denied" }, { status: 403 }))
      .mockResolvedValueOnce(Response.json({ student_id: "student/1", deleted: true }));
    vi.stubGlobal("fetch", fetchMock);

    await expect(transferStudent("student/1", "class-2")).resolves.toEqual({ enrollment });
    await expect(transferStudent("student/1", "class-3", "2026-12-04")).rejects.toMatchObject({
      status: 403, code: "organization_scope_forbidden", requestId: "transfer-denied",
    });
    await expect(deleteStudent("student/1")).resolves.toEqual({ student_id: "student/1", deleted: true });

    const [first, second, deletion] = fetchMock.mock.calls;
    expect(first[0]).toBe("/api/v1/students/student%2F1/enrollment");
    expect(first[1]?.method).toBe("PUT");
    expect(JSON.parse(String(first[1]?.body))).toEqual({ class_id: "class-2" });
    expect(JSON.parse(String(second[1]?.body))).toEqual({ class_id: "class-3", start_date: "2026-12-04" });
    expect(deletion[0]).toBe("/api/v1/students/student%2F1");
    expect(deletion[1]?.method).toBe("DELETE");
  });

  it("keeps class filters, the active creation default and the empty delete response", async () => {
    const payload = { school_id: "school-1", grade_id: "grade/1", name: "一班", code: "01" };
    const classRow = { ...payload, id: "class/1", status: "active" };
    const fetchMock = vi.fn<typeof fetch>()
      .mockResolvedValueOnce(Response.json({ classes: [classRow] }))
      .mockResolvedValueOnce(Response.json({ class: classRow }, { status: 201 }))
      .mockResolvedValueOnce(Response.json({ class: { ...classRow, name: "二班" } }))
      .mockResolvedValueOnce(new Response(null, { status: 204 }));
    vi.stubGlobal("fetch", fetchMock);

    await expect(listClasses(payload.grade_id)).resolves.toEqual({ classes: [classRow] });
    await createClass(payload);
    await updateClass(classRow.id, { name: "二班", code: "01" });
    await expect(deleteClass(classRow.id)).resolves.toBeUndefined();

    expect(fetchMock.mock.calls.map(([url, init]) => [url, init?.method])).toEqual([
      ["/api/v1/classes?grade_id=grade%2F1", "GET"],
      ["/api/v1/classes", "POST"],
      ["/api/v1/classes/class%2F1", "PATCH"],
      ["/api/v1/classes/class%2F1", "DELETE"],
    ]);
    expect(JSON.parse(String(fetchMock.mock.calls[1][1]?.body))).toEqual({ ...payload, status: "active" });
    expect(JSON.parse(String(fetchMock.mock.calls[2][1]?.body))).toEqual({ name: "二班", code: "01" });
  });
});
