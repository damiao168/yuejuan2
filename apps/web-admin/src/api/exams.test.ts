import type { ExamPage } from "@edugrade/sdk";
import { afterEach, describe, expect, it, vi } from "vitest";
import { beginExamCreateCommand, commandAfterFailure, loadExamCreateCommand } from "../features/exams/create/examCreateCommand";
import { archiveExam, archiveManagementExam, checkManagementExamArchive, createExam, createExamSession, getExam, getManagementExam, listAllExams, listAllManagementExams, listExams, listManagementExams, recoverExamSessionCommand, recoverManagementExamCommand, refreshExamCandidates, restoreManagementExam, updateExam, updateExamStatus, updateManagementExam, type Exam, type ExamSessionPayload } from "./exams";
import { listExamTemplates } from "./examTemplates";

afterEach(() => {
  vi.unstubAllGlobals();
});

const payload: ExamSessionPayload = {
  school_id: "school-1", grade_id: "grade-1", name: "期中", exam_type: "midterm",
  grading_mode: "ai_assisted", appeal_enabled: true, publish_policy: "after_admin_approval",
  class_ids: ["class-1"], subjects: [{
    subject: "math", total_score: 100, duration_minutes: 90,
    candidate_rule: "all_selected_classes", class_ids: [],
    sections: [{ title: "全卷", question_type: "short_answer", question_count: 10, score_per_question: 10 }]
  }]
};

const exam = (id: string, revision = 1): Exam => ({
  id, tenant_id: "tenant-1", school_id: "school-1", name: id, subject: "math", exam_type: "midterm",
  total_score: 100, status: "ready", grading_mode: "ai_assisted", appeal_enabled: true,
  publish_policy: "after_admin_approval", created_by: "admin-1", class_ids: ["class-1"], revision
});

const examPage = (exams: Exam[], has_more: boolean, next_cursor: string) => new Response(JSON.stringify({ exams, has_more, next_cursor }), {
  headers: { "Content-Type": "application/json" }
});

describe("单科考试和考试方案 SDK", () => {
  const record = { ...exam("exam/甲", 2), exam_session_id: "session", exam_session_name: "期中",
    created_at: "2026-12-05T08:00:00Z", updated_at: "2026-12-06T08:00:00Z" };

  it("详情保留整场归属、空班级列表和当前修订", async () => {
    const response = { exam: { ...record, class_ids: [] } } satisfies Awaited<ReturnType<typeof getExam>>;
    const fetchMock = vi.fn<typeof fetch>().mockResolvedValueOnce(Response.json(response));
    vi.stubGlobal("fetch", fetchMock);

    await expect(getExam(record.id)).resolves.toEqual(response);
    expect(fetchMock).toHaveBeenCalledExactlyOnceWith("/api/v1/exams/exam%2F%E7%94%B2", expect.objectContaining({ method: "GET", credentials: "include" }));
  });

  it("旧向导创建单科考试保留未发送的类型和显式关闭申诉", async () => {
    const input = { school_id: "school-1", name: "测试考试", subject: "math", total_score: 100, grading_mode: "ai_assisted",
      publish_policy: "manual", appeal_enabled: false, class_ids: [] } as const;
    const body = { ...input, class_ids: [...input.class_ids] };
    const response = { exam: { ...record, status: "draft", appeal_enabled: false, class_ids: [] } };
    const fetchMock = vi.fn<typeof fetch>().mockResolvedValueOnce(Response.json(response, { status: 201 }));
    vi.stubGlobal("fetch", fetchMock);

    await expect(createExam(body)).resolves.toEqual(response);
    expect(fetchMock).toHaveBeenCalledExactlyOnceWith("/api/v1/exams", expect.objectContaining({ method: "POST", credentials: "include", body: JSON.stringify(body) }));
    const headers = new Headers(fetchMock.mock.calls[0]?.[1]?.headers);
    expect(headers.get("Idempotency-Key")).toMatch(/^[0-9a-f-]{36}$/);
    expect(headers.get("X-EduGrade-CSRF")).toBe("1");
  });

  it("更新保留当前修订、空班级列表和冻结名单错误", async () => {
    const input = { class_ids: [], expected_revision: 2 };
    const response = { exam: { ...record, class_ids: [], revision: 3 } };
    const failure = { request_id: "exam-request", error: { code: "exam_candidates_frozen", message: "candidate roster is frozen" } };
    const fetchMock = vi.fn<typeof fetch>().mockResolvedValueOnce(Response.json(response)).mockResolvedValueOnce(Response.json(failure, { status: 409 }));
    vi.stubGlobal("fetch", fetchMock);

    await expect(updateExam(record.id, input)).resolves.toEqual(response);
    await expect(updateExam(record.id, input)).rejects.toMatchObject({ status: 409, code: failure.error.code, requestId: failure.request_id, payload: failure });
    expect(fetchMock.mock.calls).toHaveLength(2);
    for (const [path, init] of fetchMock.mock.calls) {
      expect(path).toBe("/api/v1/exams/exam%2F%E7%94%B2");
      expect(init).toMatchObject({ method: "PATCH", credentials: "include", body: '{"class_ids":[],"expected_revision":2}' });
    }
  });

  it("状态更新保留原修订和响应的新修订，重复提交时透传版本冲突", async () => {
    const response = { exam: { ...record, status: "configured", revision: 3 } } satisfies Awaited<ReturnType<typeof updateExamStatus>>;
    const failure = { request_id: "exam-status", error: { code: "resource_version_conflict", message: "refresh and retry" } };
    const fetchMock = vi.fn<typeof fetch>().mockResolvedValueOnce(Response.json(response))
      .mockResolvedValueOnce(Response.json(failure, { status: 409 }));
    vi.stubGlobal("fetch", fetchMock);

    await expect(updateExamStatus(record.id, "configured", record.revision)).resolves.toEqual(response);
    await expect(updateExamStatus(record.id, "configured", record.revision)).rejects.toMatchObject({
      status: 409, code: failure.error.code, requestId: failure.request_id, payload: failure
    });
    expect(fetchMock).toHaveBeenCalledTimes(2);
    const keys = fetchMock.mock.calls.map(([path, init]) => {
      expect(path).toBe("/api/v1/exams/exam%2F%E7%94%B2/status");
      expect(init).toMatchObject({ method: "POST", credentials: "include", body: '{"status":"configured","expected_revision":2}' });
      const headers = new Headers(init?.headers);
      expect(headers.get("X-EduGrade-CSRF")).toBe("1");
      expect(headers.get("Content-Type")).toBe("application/json");
      expect(headers.get("Idempotency-Key")).toMatch(/^[0-9a-f-]{36}$/);
      return headers.get("Idempotency-Key");
    });
    expect(keys[0]).not.toBe(keys[1]);
  });

  it("旧单科归档保留修订号，收到整场归档提示后不自动改发管理命令", async () => {
    const failure = { request_id: "legacy-archive", error: { code: "exam_management_archive_required", message: "请先检查整场考试" } };
    const fetchMock = vi.fn<typeof fetch>().mockResolvedValueOnce(Response.json(failure, { status: 409 }));
    vi.stubGlobal("fetch", fetchMock);

    await expect(archiveExam(record.id, record.revision)).rejects.toMatchObject({
      status: 409, code: failure.error.code, requestId: failure.request_id, payload: failure
    });
    expect(fetchMock).toHaveBeenCalledExactlyOnceWith("/api/v1/exams/exam%2F%E7%94%B2/archive", expect.objectContaining({
      method: "POST", credentials: "include", body: '{"expected_revision":2}'
    }));
    const headers = new Headers(fetchMock.mock.calls[0][1]?.headers);
    expect(headers.get("X-EduGrade-CSRF")).toBe("1");
    expect(headers.get("Idempotency-Key")).toMatch(/^[0-9a-f-]{36}$/);
  });

  it("方案列表保留可空历史科目和分段、学段筛选与额外元数据", async () => {
    const base = { id: "template", tenant_id: "school", code: "school.math", name: "考试方案", description: "",
      exam_type: "", education_stage: "senior" as const, source: "school" as const, recommended: false, version: 1 };
    const response = { exam_templates: [
      { ...base, school_id: "private-school", subjects: null },
      { ...base, id: "other", subjects: [{ id: "subject", subject: "math", total_score: 100, duration_minutes: 90,
        candidate_rule: "all_selected_classes", sort_order: 1, sections: null }] },
    ] } satisfies Awaited<ReturnType<typeof listExamTemplates>>;
    const fetchMock = vi.fn<typeof fetch>().mockImplementation(async () => Response.json(response));
    vi.stubGlobal("fetch", fetchMock);

    await expect(listExamTemplates()).resolves.toEqual(response);
    await expect(listExamTemplates({ educationStage: "senior" })).resolves.toEqual(response);
    expect(fetchMock.mock.calls.map(([path]) => path)).toEqual(["/api/v1/exam-templates", "/api/v1/exam-templates?education_stage=senior"]);
  });
});

it("保留考试列表的默认分页、查询编码和完整考试字段", async () => {
  const resolved: ExamPage["exams"][number] = {
    ...exam("exam-1"),
    exam_session_id: "session-1",
    exam_session_name: "期中考试",
    exam_session_grade_id: "grade-1",
    created_at: "2026-12-05T00:00:00Z",
    updated_at: "2026-12-05T00:00:00Z",
  };
  const earlierPage = { exams: [resolved] };
  const fetchMock = vi.fn<typeof fetch>().mockResolvedValue(Response.json(earlierPage));
  vi.stubGlobal("fetch", fetchMock);

  await expect(listExams({ status: "", limit: 0, cursor: "", school_id: "school /1" })).resolves.toEqual(earlierPage);
  expect(fetchMock).toHaveBeenCalledExactlyOnceWith("/api/v1/exams?school_id=school+%2F1", expect.objectContaining({
    method: "GET", credentials: "include",
  }));
});

describe("listAllExams", () => {
  it("reads later pages with the same filters and removes duplicate exam rows", async () => {
    const fetchMock = vi.fn<typeof fetch>()
      .mockResolvedValueOnce(examPage(Array.from({ length: 100 }, (_, index) => exam(`exam-${index}`)), true, "page-2"))
      .mockResolvedValueOnce(examPage([exam("exam-99", 2), exam("exam-100")], false, ""));
    vi.stubGlobal("fetch", fetchMock);

    const result = await listAllExams({ school_id: "school-1", status: "ready" });

    expect(result.exams).toHaveLength(101);
    expect(result.exams[99]).toMatchObject({ id: "exam-99", revision: 2 });
    expect(result.exams[100]?.id).toBe("exam-100");
    expect(fetchMock).toHaveBeenCalledTimes(2);
    const queries = fetchMock.mock.calls.map(([url]) => Object.fromEntries(new URL(String(url), "http://local").searchParams));
    expect(queries).toEqual([
      { school_id: "school-1", status: "ready", limit: "100" },
      { school_id: "school-1", status: "ready", limit: "100", cursor: "page-2" }
    ]);
  });

  it("stops when has_more is false even if a next cursor remains", async () => {
    const fetchMock = vi.fn<typeof fetch>().mockResolvedValueOnce(examPage([exam("exam-1")], false, "unused-cursor"));
    vi.stubGlobal("fetch", fetchMock);

    await expect(listAllExams()).resolves.toEqual({ exams: [exam("exam-1")] });
    expect(fetchMock).toHaveBeenCalledTimes(1);
  });

  it("rejects a missing next cursor instead of returning an incomplete exam list", async () => {
    const fetchMock = vi.fn<typeof fetch>().mockResolvedValueOnce(examPage([exam("exam-1")], true, ""));
    vi.stubGlobal("fetch", fetchMock);

    await expect(listAllExams()).rejects.toThrow("考试分页异常");
    expect(fetchMock).toHaveBeenCalledTimes(1);
  });

  it("rejects a repeated cursor even when it cycles back through another page", async () => {
    const fetchMock = vi.fn<typeof fetch>()
      .mockResolvedValueOnce(examPage([exam("exam-1")], true, "page-2"))
      .mockResolvedValueOnce(examPage([exam("exam-2")], true, "page-3"))
      .mockResolvedValueOnce(examPage([exam("exam-3")], true, "page-2"));
    vi.stubGlobal("fetch", fetchMock);

    await expect(listAllExams()).rejects.toThrow("考试分页异常");
    expect(fetchMock).toHaveBeenCalledTimes(3);
  });

  it("propagates a later page request error instead of returning the first page", async () => {
    const fetchMock = vi.fn<typeof fetch>()
      .mockResolvedValueOnce(examPage([exam("exam-1")], true, "page-2"))
      .mockResolvedValueOnce(new Response(JSON.stringify({ error: { code: "service_unavailable" } }), {
        status: 503, headers: { "Content-Type": "application/json" }
      }));
    vi.stubGlobal("fetch", fetchMock);

    await expect(listAllExams()).rejects.toMatchObject({ name: "ApiClientError", status: 503, code: "service_unavailable" });
    expect(fetchMock).toHaveBeenCalledTimes(2);
  });

  it("cancellation after a page response stops pagination before requesting the next page", async () => {
    const controller = new AbortController();
    const fetchMock = vi.fn<typeof fetch>().mockImplementationOnce(async () => {
      controller.abort();
      return examPage([exam("exam-1")], true, "page-2");
    });
    vi.stubGlobal("fetch", fetchMock);

    await expect(listAllExams({}, controller.signal)).rejects.toMatchObject({ name: "AbortError" });
    expect(fetchMock).toHaveBeenCalledExactlyOnceWith(expect.any(String), expect.objectContaining({ signal: controller.signal }));
  });
});

describe("createExamSession", () => {
  it("uses the same stable command ID in the header and business payload", async () => {
    const commandId = "exam-session-command-123";
    const fetchMock = vi.fn(async (_url: string | URL | Request, init?: RequestInit) => {
      void init;
      return new Response(JSON.stringify({
        exam_session: { id: "session-1", school_id: "school-1", grade_id: "grade-1", name: "期中", exam_type: "midterm", status: "draft", exams: [] }
      }), { status: 201, headers: { "Content-Type": "application/json" } });
    });
    vi.stubGlobal("fetch", fetchMock);
    await createExamSession(payload, commandId);

    const init = fetchMock.mock.calls[0]?.[1];
    const headers = new Headers(init?.headers);
    expect(headers.get("Idempotency-Key")).toBe(commandId);
    expect(JSON.parse(String(init?.body))).toMatchObject({ command_id: commandId, name: "期中" });
  });

  it("retries a lost post-commit response through the real client with the same id and body", async () => {
    const command = beginExamCreateCommand(payload, "stable-command-after-503");
    const fetchMock = vi.fn<typeof fetch>()
      .mockResolvedValueOnce(new Response(JSON.stringify({ error: { code: "idempotency_persist_failed" } }), { status: 503, headers: { "Content-Type": "application/json", "Retry-After": "2" } }))
      .mockResolvedValueOnce(new Response(JSON.stringify({ exam_session: { id: "session-1", school_id: "school-1", grade_id: "grade-1", name: "期中", exam_type: "midterm", status: "draft", exams: [] } }), { status: 201, headers: { "Content-Type": "application/json" } }));
    vi.stubGlobal("fetch", fetchMock);

    let retained = command;
    try {
      await createExamSession(command.payload, command.commandId);
    } catch (error) {
      retained = commandAfterFailure(command, error)!;
    }
    await createExamSession(retained.payload, retained.commandId);

    expect(fetchMock).toHaveBeenCalledTimes(2);
    const requests = fetchMock.mock.calls.map(([, init]) => ({
      key: new Headers(init?.headers).get("Idempotency-Key"),
      body: String(init?.body)
    }));
    expect(requests[0]).toEqual(requests[1]);
    expect(requests[0]?.key).toBe("stable-command-after-503");
  });

  it.each(["quick", undefined] as const)("恢复创建方式 %s 的旧命令时保留省略分区的请求正文", async (creation_mode) => {
    const original = {
      ...payload, creation_mode,
      subjects: [{ subject: "math", total_score: 100, duration_minutes: 90, candidate_rule: "all_selected_classes", class_ids: [] }],
    };
    const command = { ...beginExamCreateCommand(original, "saved-command"), state: "unknown" };
    const retained = loadExamCreateCommand({ getItem: () => JSON.stringify(command) }, "saved-key");
    if (!retained) throw new Error("missing persisted command");
    const exam_session = { id: "session-1", school_id: "school-1", grade_id: "grade-1", name: "期中", exam_type: "midterm", status: "draft", exams: [exam("exam-1")] };
    const fetchMock = vi.fn<typeof fetch>().mockResolvedValue(Response.json({ exam_session }, { status: 201 }));
    vi.stubGlobal("fetch", fetchMock);

    await expect(createExamSession(retained.payload, retained.commandId)).resolves.toEqual({ exam_session });
    expect(fetchMock).toHaveBeenCalledExactlyOnceWith("/api/v1/exam-sessions", expect.objectContaining({
      method: "POST", credentials: "include", body: JSON.stringify({ ...original, command_id: command.commandId }),
    }));
    const headers = new Headers(fetchMock.mock.calls[0]?.[1]?.headers);
    expect(headers.get("Idempotency-Key")).toBe(command.commandId);
    expect(headers.get("X-EduGrade-CSRF")).toBe("1");
    expect(headers.get("Content-Type")).toBe("application/json");
  });
});

it("按原命令 ID 查询考试创建回执，保留未决状态和已创建考试", async () => {
  const processing = { command_id: "command/23", status: "processing" };
  const succeeded = {
    command_id: processing.command_id, status: "succeeded",
    exam_session: { id: "session-1", school_id: "school-1", grade_id: "grade-1", name: "期中", exam_type: "midterm", status: "draft", exams: [exam("exam-1")] },
  };
  const fetchMock = vi.fn<typeof fetch>()
    .mockResolvedValueOnce(Response.json({ command: processing }))
    .mockResolvedValueOnce(Response.json({ command: succeeded }));
  vi.stubGlobal("fetch", fetchMock);

  await expect(recoverExamSessionCommand(processing.command_id)).resolves.toEqual({ command: processing });
  await expect(recoverExamSessionCommand(processing.command_id)).resolves.toEqual({ command: succeeded });
  expect(fetchMock.mock.calls.map(([path, init]) => [path, init?.method, init?.credentials])).toEqual([
    ["/api/v1/exam-sessions/commands/command%2F23", "GET", "include"],
    ["/api/v1/exam-sessions/commands/command%2F23", "GET", "include"],
  ]);
});

it("使用无正文的写请求刷新本场考生快照，原样返回人数变化", async () => {
  const candidate_refresh = { before_count: 16, after_count: 17, added_count: 2, removed_count: 1 };
  const fetchMock = vi.fn<typeof fetch>().mockResolvedValue(Response.json({ candidate_refresh }));
  vi.stubGlobal("fetch", fetchMock);

  await expect(refreshExamCandidates("exam /1")).resolves.toEqual({ candidate_refresh });
  expect(fetchMock).toHaveBeenCalledExactlyOnceWith("/api/v1/exams/exam%20%2F1/candidates/refresh", expect.objectContaining({
    method: "POST", credentials: "include",
  }));
  const init = fetchMock.mock.calls[0][1];
  const headers = new Headers(init?.headers);
  expect(init?.body).toBeUndefined();
  expect(headers.get("X-EduGrade-CSRF")).toBe("1");
  expect(headers.get("Idempotency-Key")).toMatch(/^[0-9a-f-]{36}$/);
});

describe("整场考试 API", () => {
  it("保留旧分页协议，省略零条数和空游标并接受无分页标志的返回", async () => {
    const fetchMock = vi.fn<typeof fetch>().mockResolvedValue(Response.json({ exams: [] }));
    vi.stubGlobal("fetch", fetchMock);

    await expect(listManagementExams({ limit: 0, cursor: "", search: "期中 / A", archive: "all" })).resolves.toEqual({ exams: [] });

    const [url, init] = fetchMock.mock.calls[0];
    expect(String(url)).toBe("/api/v1/exam-management?search=%E6%9C%9F%E4%B8%AD+%2F+A&archive=all");
    expect(init).toMatchObject({ method: "GET", credentials: "include" });
    expect(init?.cache).toBeUndefined();
  });

  it("整场分页异常拒绝返回部分范围", async () => {
    const fetchMock = vi.fn<typeof fetch>().mockResolvedValue(new Response(JSON.stringify({ exams: [], has_more: true }), { headers: { "Content-Type": "application/json" } }));
    vi.stubGlobal("fetch", fetchMock);
    await expect(listAllManagementExams({ archive: "all" })).rejects.toThrow("考试分页异常");
    expect(String(fetchMock.mock.calls[0][0])).toContain("/api/v1/exam-management?archive=all");
  });

  it("详情与公共编辑以整场 kind/id 定位，名称修改不夹带学科设置", async () => {
    const fetchMock = vi.fn<typeof fetch>().mockImplementation(async () => new Response(JSON.stringify({ exam: {} }), { headers: { "Content-Type": "application/json" } }));
    vi.stubGlobal("fetch", fetchMock);
    await getManagementExam("session", "session/1");
    await updateManagementExam({ kind: "session", id: "session/1" }, { name: "期末", expected_revision: 4, expected_subject_revisions: { math: 2, physics: 3 } }, "stable-edit-command");
    expect(String(fetchMock.mock.calls[0][0])).toBe("/api/v1/exam-management/session/session%2F1");
    expect(fetchMock.mock.calls[1][1]).toMatchObject({ method: "PATCH", credentials: "include" });
    expect(JSON.parse(String(fetchMock.mock.calls[1][1]?.body))).toEqual({ name: "期末", expected_revision: 4, expected_subject_revisions: { math: 2, physics: 3 } });
    const headers = new Headers(fetchMock.mock.calls[1][1]?.headers);
    expect(headers.get("Idempotency-Key")).toBe("stable-edit-command");
    expect(headers.get("X-EduGrade-CSRF")).toBe("1");
  });

  it("归档与恢复在请求体和幂等头使用相同命令 ID，传入全部学科版本", async () => {
    const fetchMock = vi.fn<typeof fetch>().mockImplementation(async () => new Response(JSON.stringify({ exam: {} }), { headers: { "Content-Type": "application/json" } }));
    vi.stubGlobal("fetch", fetchMock);
    const version = { expected_revision: 4, expected_subject_revisions: { math: 2, physics: 3 } };
    await archiveManagementExam({ kind: "session", id: "session" }, version, "archive-command");
    await restoreManagementExam({ kind: "session", id: "session" }, version, "restore-command");
    for (const [index, action] of ["archive", "restore"].entries()) {
      expect(String(fetchMock.mock.calls[index][0])).toBe(`/api/v1/exam-management/session/session/${action}`);
      expect(fetchMock.mock.calls[index][1]?.method).toBe("POST");
      expect(JSON.parse(String(fetchMock.mock.calls[index][1]?.body))).toEqual({ ...version, command_id: `${action}-command` });
      expect(new Headers(fetchMock.mock.calls[index][1]?.headers).get("Idempotency-Key")).toBe(`${action}-command`);
    }
  });

  it("归档核验和命令回执使用各自 GET 路径，未决回执直接交给调用方处理", async () => {
    const check = { allowed: false, blockers: [{ code: "grading", message: "阅卷中" }] };
    const command = { command_id: "command/23", status: "processing" };
    const fetchMock = vi.fn<typeof fetch>()
      .mockResolvedValueOnce(Response.json({ check }))
      .mockResolvedValueOnce(Response.json({ command }));
    vi.stubGlobal("fetch", fetchMock);

    await expect(checkManagementExamArchive({ kind: "standalone", id: "exam/4" })).resolves.toEqual({ check });
    await expect(recoverManagementExamCommand(command.command_id)).resolves.toEqual({ command });

    expect(fetchMock.mock.calls.map(([url, init]) => [String(url), init?.method])).toEqual([
      ["/api/v1/exam-management/standalone/exam%2F4/archive-check", "GET"],
      ["/api/v1/exam-management/commands/command%2F23", "GET"]
    ]);
  });
});
