import { afterEach, describe, expect, it, vi } from "vitest";
import { RECENT_AUTH_REQUIRED_EVENT } from "./client";
import {
  type AssignableRole, createCredentialRecovery, createManagedUser, listAllActiveGraders, listAllManagedUsers, listAssignableRoles, listManagedUsers,
  reissueManagedUserActivation, type ManagedUser, updateManagedUserAccess, updateManagedUserProfile, updateManagedUserStatus,
} from "./users";

afterEach(() => vi.unstubAllGlobals());
const grader = (id: string, status = "active"): ManagedUser => ({ id, username: id, display_name: id, status, roles: ["grader"] });
const response = (users: ManagedUser[], has_more: boolean, next_cursor: string) => new Response(JSON.stringify({ users, has_more, next_cursor }));

describe("quality reviewer pagination", () => {
  it("教师账号的初始密码和确认原样传递，不把确认或首改标记混入返回凭据", async () => {
    const fetch = vi.fn().mockResolvedValue(new Response(JSON.stringify({ user: { ...grader("new"), must_change_password: true } })));
    vi.stubGlobal("fetch", fetch);
    const password = " 保留空格的初始密码123 ";
    await createManagedUser({ username: "new", display_name: "教师", school_id: "school", teaching_subjects: ["math", "数学"], role_codes: ["teacher", "grader", "arbitrator"], password, password_confirm: password });
    expect(fetch.mock.calls[0][0]).toBe("/api/v1/users");
    expect(fetch.mock.calls[0][1].method).toBe("POST");
    expect(JSON.parse(fetch.mock.calls[0][1].body)).toMatchObject({ password, password_confirm: password, teaching_subjects: ["mathematics"] });
  });
  it("完整人员列表读取超过 200 人，保留服务器搜索条件并去重", async () => {
    const fetch = vi.fn()
      .mockResolvedValueOnce(response(Array.from({ length: 200 }, (_, i) => grader(`g-${i}`)), true, "page-2"))
      .mockResolvedValueOnce(response([grader("g-199"), grader("g-200")], false, ""));
    vi.stubGlobal("fetch", fetch);
    const users = await listAllManagedUsers({ q: "教师" });
    expect(users).toHaveLength(201);
    expect(new URL(fetch.mock.calls[1][0], "http://local").searchParams.get("cursor")).toBe("page-2");
    expect(fetch.mock.calls.map(([url]) => new URL(url, "http://local").searchParams.get("q"))).toEqual(["教师", "教师"]);
  });

  it("完整人员列表拒绝重复游标，不能悄悄用部分名单确认管理员人数", async () => {
    vi.stubGlobal("fetch", vi.fn().mockImplementation(async () => response([grader("g-1")], true, "same")));
    await expect(listAllManagedUsers()).rejects.toThrow("分页异常");
  });
  it("loads beyond 200 graders with the server role filter and removes inactive/duplicate users", async () => {
    const fetch = vi.fn()
      .mockResolvedValueOnce(response(Array.from({ length: 200 }, (_, i) => grader(`g-${i}`)), true, "page-2"))
      .mockResolvedValueOnce(response([grader("g-199"), grader("g-200"), grader("disabled", "disabled"), { ...grader("admin"), roles: ["school_admin"] }], false, ""));
    vi.stubGlobal("fetch", fetch);
    const users = await listAllActiveGraders();
    expect(users).toHaveLength(201);
    expect(users[users.length - 1]?.id).toBe("g-200");
    expect(fetch.mock.calls.map(([url]) => new URL(url, "http://local").searchParams.get("role"))).toEqual(["grader", "grader"]);
    expect(new URL(fetch.mock.calls[1][0], "http://local").searchParams.get("cursor")).toBe("page-2");
  });

  it("reports a broken cursor instead of silently returning an incomplete reviewer list", async () => {
    vi.stubGlobal("fetch", vi.fn().mockResolvedValue(response([grader("g-1")], true, "")));
    await expect(listAllActiveGraders()).rejects.toThrow("分页异常");
  });
});

describe("managed user SDK transport", () => {
  it("uses the server's assignable roles and propagates permission denials", async () => {
    const roles: AssignableRole[] = [
      { code: "teacher", name: "教师", scope_type: "exam_task" },
      { code: "grader", name: "阅卷员", scope_type: "exam_task", description: "负责阅卷" },
    ];
    const fetchMock = vi.fn<typeof fetch>()
      .mockResolvedValueOnce(Response.json({ roles }))
      .mockResolvedValueOnce(Response.json({ error: { code: "forbidden" } }, { status: 403 }));
    vi.stubGlobal("fetch", fetchMock);

    await expect(listAssignableRoles()).resolves.toEqual({ roles });
    await expect(listAssignableRoles()).rejects.toMatchObject({ status: 403, code: "forbidden" });
    expect(fetchMock).toHaveBeenCalledTimes(2);
    for (const [url, init] of fetchMock.mock.calls) {
      expect(url).toBe("/api/v1/roles");
      expect(init).toMatchObject({ method: "GET", credentials: "include" });
      expect(init?.body).toBeUndefined();
      const headers = new Headers(init?.headers);
      expect(headers.has("X-EduGrade-CSRF")).toBe(false);
      expect(headers.has("Idempotency-Key")).toBe(false);
    }
  });

  it("forwards the old subject snapshot and preserves profile conflicts", async () => {
    const id = "teacher/1";
    const payload = {
      display_name: "教师", employee_no: "", expected_display_name: "原姓名", expected_employee_no: "T01",
      expected_phone_masked: "138****0000", teaching_subjects: ["physics"], expected_teaching_subjects: ["数学"],
    };
    const fetchMock = vi.fn<typeof fetch>().mockResolvedValue(Response.json({
      error: { code: "managed_user_profile_conflict" }, request_id: "profile-conflict",
    }, { status: 409 }));
    vi.stubGlobal("fetch", fetchMock);

    await expect(updateManagedUserProfile(id, payload)).rejects.toMatchObject({
      status: 409, code: "managed_user_profile_conflict", requestId: "profile-conflict",
    });
    const [url, init] = fetchMock.mock.calls[0];
    expect([url, init?.method, JSON.parse(String(init?.body))]).toEqual([
      "/api/v1/users/teacher%2F1/profile", "PATCH", { ...payload, expected_teaching_subjects: ["mathematics"] },
    ]);
    expect(new Headers(init?.headers).get("X-EduGrade-CSRF")).toBe("1");
  });

  it("rejects an unknown old subject without sending an incomplete snapshot", async () => {
    const fetchMock = vi.fn<typeof fetch>();
    vi.stubGlobal("fetch", fetchMock);

    await expect(updateManagedUserProfile("teacher", {
      display_name: "教师", employee_no: "", expected_display_name: "教师", expected_employee_no: "",
      expected_phone_masked: "", teaching_subjects: ["physics"], expected_teaching_subjects: ["unknown"],
    })).rejects.toMatchObject({ status: 400, code: "invalid_teaching_subjects" });
    expect(fetchMock).not.toHaveBeenCalled();
  });

  it("preserves the default limit and leaves historical teaching subjects unchanged", async () => {
    const historical = { ...grader("teacher"), teaching_subjects: ["数学"] };
    const fetchMock = vi.fn<typeof fetch>().mockResolvedValue(response([historical], false, ""));
    vi.stubGlobal("fetch", fetchMock);

    await expect(listManagedUsers({ limit: 0, cursor: "", q: "", role: "" })).resolves.toEqual({
      users: [historical], has_more: false, next_cursor: "",
    });
    expect(fetchMock.mock.calls[0]?.[0]).toBe("/api/v1/users");
  });

  it("sends expected roles for access changes and keeps status changes separate", async () => {
    const id = "user/1";
    const payload = { role_codes: ["teacher"], expected_roles: ["grader"], reason: "调整工作职责" };
    const fetchMock = vi.fn<typeof fetch>()
      .mockResolvedValueOnce(Response.json({
        error: { code: "managed_user_access_conflict" }, request_id: "access-conflict",
      }, { status: 409 }))
      .mockResolvedValueOnce(Response.json({ user: grader(id, "disabled") }));
    vi.stubGlobal("fetch", fetchMock);

    await expect(updateManagedUserAccess(id, payload)).rejects.toMatchObject({
      status: 409, code: "managed_user_access_conflict", requestId: "access-conflict",
    });
    await expect(updateManagedUserStatus(id, "disabled")).resolves.toEqual({ user: grader(id, "disabled") });

    const [access, status] = fetchMock.mock.calls;
    expect(access[0]).toBe("/api/v1/users/user%2F1/access");
    expect(access[1]?.method).toBe("PATCH");
    expect(JSON.parse(String(access[1]?.body))).toEqual(payload);
    expect(status[0]).toBe("/api/v1/users/user%2F1/status");
    expect(status[1]?.method).toBe("PATCH");
    expect(JSON.parse(String(status[1]?.body))).toEqual({ status: "disabled" });
    for (const [, init] of fetchMock.mock.calls) {
      expect(init?.credentials).toBe("include");
      expect(new Headers(init?.headers).get("X-EduGrade-CSRF")).toBe("1");
      expect(new Headers(init?.headers).get("Idempotency-Key")).toEqual(expect.any(String));
    }
  });

  it("preserves recent-auth handling and bodyless one-time link requests", async () => {
    const browser = new EventTarget();
    const recentAuth = vi.fn();
    browser.addEventListener(RECENT_AUTH_REQUIRED_EVENT, recentAuth);
    vi.stubGlobal("window", browser);
    const preview = { display_name: "权限测试", expires_at: "2026-12-04T12:00:00Z" };
    const recovery = { ...preview, token: "synthetic-recovery", path: "/recover?token=synthetic-recovery" };
    const activation = { ...preview, token: "synthetic-activation", path: "/activate?token=synthetic-activation" };
    const fetchMock = vi.fn<typeof fetch>()
      .mockResolvedValueOnce(Response.json({ error: { code: "recent_auth_required" } }, { status: 428 }))
      .mockResolvedValueOnce(Response.json({ recovery }, { status: 201 }))
      .mockResolvedValueOnce(Response.json({ activation }, { status: 201 }));
    vi.stubGlobal("fetch", fetchMock);

    await expect(createCredentialRecovery("user/1")).rejects.toMatchObject({ status: 428, code: "recent_auth_required" });
    expect(recentAuth).toHaveBeenCalledTimes(1);
    expect(fetchMock).toHaveBeenCalledTimes(1);
    await expect(createCredentialRecovery("user/1")).resolves.toEqual({ recovery });
    await expect(reissueManagedUserActivation("user/1")).resolves.toEqual({ activation });
    expect(fetchMock.mock.calls.map(([url, init]) => [url, init?.method, init?.body])).toEqual([
      ["/api/v1/users/user%2F1/credential-reset", "POST", undefined],
      ["/api/v1/users/user%2F1/credential-reset", "POST", undefined],
      ["/api/v1/users/user%2F1/activation", "POST", undefined],
    ]);
  });
});
