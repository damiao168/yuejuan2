import type { ExamPaperQuestionListResponse } from "@edugrade/sdk";
import { afterEach, describe, expect, it, vi } from "vitest";
import {
  addPaperImportSources,
  cancelPaperImport,
  createPaperImport,
  createQuestion,
  createRubric,
  deleteQuestion,
  getPaperImport,
  listPapers,
  listQuestions,
  listScoringRules,
  registerPaperFromFile,
  replacePaperImportSources,
  retryPaperImportParse,
  savePaperImportReview,
  updateQuestion,
  type PaperImportDraftQuestion,
  type PaperImportIssue,
  type QuestionPayload,
  type RubricPayload,
  validatePaperConfig
} from "./papers";

const importId = "import/识别";
it("切题时可中止旧题评分规则请求，题号中的斜杠按路径参数编码", async () => {
  const controller = new AbortController();
  const request = vi.fn<typeof fetch>().mockImplementationOnce(async (_url, { signal } = {}) => {
    if (signal !== controller.signal) throw new Error("缺少评分规则取消信号");
    return new Promise<Response>((_resolve, reject) => {
      signal.addEventListener("abort", () => reject(signal.reason), { once: true });
    });
  });
  vi.stubGlobal("fetch", request);
  const result = expect(listScoringRules("question/1", controller.signal)).rejects.toMatchObject({ name: "AbortError" });
  controller.abort();
  await result;
  expect(request).toHaveBeenCalledExactlyOnceWith("/api/v1/questions/question%2F1/scoring-rules",
    expect.objectContaining({ method: "GET", signal: controller.signal }));
});

const importPath = "/api/v1/paper-imports/import%2F%E8%AF%86%E5%88%AB";
const commandId = "paper-import-command";
const sources = [
  { file_asset_id: "asset-1", document_index: 0, role_hint: "question" as const },
  { file_asset_id: "asset-2", document_index: 1 }
];
const createPayload = {
  exam_paper_id: "paper-1", subject: "math", sources,
  paper_file_asset_id: "legacy-paper", answer_file_asset_id: "legacy-answer"
};

afterEach(() => {
  vi.unstubAllGlobals();
});

describe("试卷准备 API", () => {
  const examId = "exam/甲";
  const examPath = "/api/v1/exams/exam%2F%E7%94%B2";
  const paper = {
    id: "paper", exam_id: examId, tenant_id: "tenant", file_asset_id: "asset", version_no: 1,
    status: "uploaded", purpose: "", file: {
      original_name: "试卷.pdf", content_type: "application/pdf", size_bytes: 123,
      hash_sha256: "hash", storage_bucket: "bucket", storage_key: "key"
    }
  } as const;

  it("默认试卷用途不加查询参数，答题卡单独读取", async () => {
    const older = { papers: [paper] } satisfies Awaited<ReturnType<typeof listPapers>>;
    const empty = { papers: [] } satisfies Awaited<ReturnType<typeof listPapers>>;
    const fetchMock = vi.fn<typeof fetch>().mockResolvedValueOnce(Response.json(older)).mockResolvedValueOnce(Response.json(empty));
    vi.stubGlobal("fetch", fetchMock);

    await expect(listPapers(examId)).resolves.toEqual(older);
    await expect(listPapers(examId, "answer_sheet")).resolves.toEqual(empty);
    expect(fetchMock.mock.calls.map(([path]) => path)).toEqual([`${examPath}/papers`, `${examPath}/papers?purpose=answer_sheet`]);
    for (const [, init] of fetchMock.mock.calls) {
      expect(init).toMatchObject({ method: "GET", credentials: "include" });
      expect(new Headers(init?.headers).has("Idempotency-Key")).toBe(false);
    }
  });

  it.each([
    { purpose: "question_paper", body: '{"file_asset_id":"asset"}' },
    { purpose: "answer_sheet", body: '{"file_asset_id":"asset","purpose":"answer_sheet"}' }
  ] as const)("登记 $purpose 保留原正文和重复登记回执", async ({ purpose, body }) => {
    const response = { paper: { ...paper, purpose }, duplicate: true, note: "uploaded file asset linked to exam paper" };
    const fetchMock = vi.fn<typeof fetch>().mockResolvedValueOnce(Response.json(response, { status: 201 }));
    vi.stubGlobal("fetch", fetchMock);

    await expect(registerPaperFromFile(examId, "asset", purpose)).resolves.toEqual(response);
    expect(fetchMock).toHaveBeenCalledExactlyOnceWith(`${examPath}/papers`, expect.objectContaining({ method: "POST", credentials: "include", body }));
    const headers = new Headers(fetchMock.mock.calls[0]?.[1]?.headers);
    expect(headers.get("X-EduGrade-CSRF")).toBe("1");
    expect(headers.get("Idempotency-Key")).toMatch(/^[0-9a-f-]{36}$/);
  });

  it("校验配置发送无正文 POST，将业务问题保留在成功回包", async () => {
    const response = { result: { valid: false, issues: [{ code: "no_questions", message: "试卷尚未配置题目" }] } };
    const fetchMock = vi.fn<typeof fetch>().mockResolvedValueOnce(Response.json(response));
    vi.stubGlobal("fetch", fetchMock);

    await expect(validatePaperConfig(examId)).resolves.toEqual(response);
    expect(fetchMock).toHaveBeenCalledExactlyOnceWith(`${examPath}/validate-paper-config`, expect.objectContaining({ method: "POST", credentials: "include" }));
    const init = fetchMock.mock.calls[0]?.[1];
    expect(init?.body).toBeUndefined();
    expect(new Headers(init?.headers).has("Content-Type")).toBe(false);
  });
});

describe("试卷题目 API", () => {
  const examId = "exam/甲";
  const questionId = "question/甲";
  const examPath = "/api/v1/exams/exam%2F%E7%94%B2/questions";
  const questionPath = "/api/v1/questions/question%2F%E7%94%B2";
  const question = {
    id: questionId, tenant_id: "tenant", exam_id: examId, question_no: "1", question_type: "calculation",
    score: 6, options: [], knowledge_points: [], sort_order: 0, status: "active",
  };

  it("原样返回缺分题及历史字段，空题目列表保持空数组", async () => {
    const response = { questions: [{
      ...question, score: 0, score_source: "missing", options: null, knowledge_points: null,
      source_type: "question_bank", bank_content: { stem: "bank source" },
      answer_key: { id: "answer", question_id: questionId, answer_version: "v1", standard_answer: null, equivalent_answers: null, tolerance: null },
    }] } satisfies ExamPaperQuestionListResponse;
    const empty = { questions: [] };
    const fetchMock = vi.fn<typeof fetch>().mockResolvedValueOnce(Response.json(response)).mockResolvedValueOnce(Response.json(empty));
    vi.stubGlobal("fetch", fetchMock);

    await expect(listQuestions(examId)).resolves.toEqual(response);
    await expect(listQuestions(examId)).resolves.toEqual(empty);
    for (const [path, init] of fetchMock.mock.calls) {
      expect(path).toBe(examPath);
      expect(init).toMatchObject({ method: "GET", credentials: "include" });
      const headers = new Headers(init?.headers);
      expect(headers.has("Idempotency-Key")).toBe(false);
      expect(headers.has("X-EduGrade-CSRF")).toBe(false);
    }
  });

  it("创建保留试卷 ID，编辑从共用表单选取 Go PATCH 字段并发送零值和清空操作", async () => {
    const editorPayload: QuestionPayload = {
      exam_paper_id: "paper-1", question_no: "1", question_type: "calculation", score: 6,
      stem: "", options: [], parent_question_no: "", subquestion_no: "", knowledge_points: [],
      answer_area: { page: 1, x: 0 }, sort_order: 0,
      answer_key: { standard_answer: 0, equivalent_answers: [], tolerance: null },
    };
    const { exam_paper_id, ...patch } = editorPayload;
    const fetchMock = vi.fn<typeof fetch>()
      .mockResolvedValueOnce(Response.json({ question: { ...question, exam_paper_id } }, { status: 201 }))
      .mockResolvedValueOnce(Response.json({ question }))
      .mockResolvedValueOnce(Response.json({ error: { code: "invalid_score" }, request_id: "zero-score" }, { status: 400 }))
      .mockResolvedValueOnce(Response.json({ status: "deleted" }));
    vi.stubGlobal("fetch", fetchMock);

    await expect(createQuestion(examId, editorPayload)).resolves.toEqual({ question: { ...question, exam_paper_id } });
    await expect(updateQuestion(questionId, editorPayload)).resolves.toEqual({ question });
    await expect(updateQuestion(questionId, { score: 0 })).rejects.toMatchObject({ status: 400, code: "invalid_score", requestId: "zero-score" });
    await expect(deleteQuestion(questionId)).resolves.toEqual({ status: "deleted" });

    expect(fetchMock.mock.calls.map(([path, init]) => [path, init?.method])).toEqual([
      [examPath, "POST"], [questionPath, "PATCH"], [questionPath, "PATCH"], [questionPath, "DELETE"],
    ]);
    expect(fetchMock.mock.calls.slice(0, 3).map(([, init]) => JSON.parse(String(init?.body)))).toEqual([
      editorPayload, patch, { score: 0 },
    ]);
    expect(fetchMock.mock.calls[3][1]?.body).toBeUndefined();
    for (const [, init] of fetchMock.mock.calls) {
      const headers = new Headers(init?.headers);
      expect(init?.credentials).toBe("include");
      expect(headers.get("Content-Type")).toBe(init?.body ? "application/json" : null);
      expect(headers.get("X-EduGrade-CSRF")).toBe("1");
      expect(headers.get("Idempotency-Key")).toMatch(/^[0-9a-f-]{36}$/);
    }
  });

  it("新建量规保留递归证据条件和空数组，并传回锁定冲突", async () => {
    const body: RubricPayload = {
      status: "draft", max_score: 6, deductions: [], examples: [],
      points: [{ id: "synthetic-point", description: "合成评分点", score: 6, required: false, evidence_requirements: [{ type: "all_of", children: [{ type: "final_result" }, { type: "unit", target: "cm" }] }] }],
    };
    const response = { rubric: { ...body, id: "rubric-1", question_id: questionId, version: "v1" } };
    const fetchMock = vi.fn<typeof fetch>()
      .mockResolvedValueOnce(Response.json(response, { status: 201 }))
      .mockResolvedValueOnce(Response.json({ error: { code: "rubric_locked" }, request_id: "locked-rubric" }, { status: 409 }));
    vi.stubGlobal("fetch", fetchMock);

    await expect(createRubric(questionId, body)).resolves.toEqual(response);
    await expect(createRubric(questionId, body)).rejects.toMatchObject({ status: 409, code: "rubric_locked", requestId: "locked-rubric" });
    for (const [path, init] of fetchMock.mock.calls) {
      expect(path).toBe(`${questionPath}/rubric`);
      expect(init).toMatchObject({ method: "POST", credentials: "include", body: JSON.stringify(body) });
      const headers = new Headers(init?.headers);
      expect(headers.get("Content-Type")).toBe("application/json");
      expect(headers.get("X-EduGrade-CSRF")).toBe("1");
      expect(headers.get("Idempotency-Key")).toMatch(/^[0-9a-f-]{36}$/);
    }
  });
});

describe("paper import API", () => {
  it("保存复核时保留识别来源的零偏移和解答步骤，回包带回结构化问题", async () => {
    const source = { source_id: "source-1", file_asset_id: "asset-1", document_index: 0, text_start: 0, text_end: 4 };
    const question: PaperImportDraftQuestion = {
      question_no: "1", question_type: "calculation", score: 5, stem: "计算结果",
      knowledge_points: [], confidence: 0.9, issues: [], source_refs: [source],
      solution: { raw_text: "2+2=4", steps: [{ step_no: 1, content: "2+2=4" }], source_refs: [source] },
    };
    const issue: PaperImportIssue = {
      code: "needs_review", severity: "warning", certainty: "suspected",
      question_no: "1", message: "请核对识别内容", source_refs: [source],
    };
    const updatedAt = "2026-12-06T08:00:00Z";
    const response = { import: { id: importId, questions: [question], structured_issues: [issue] } };
    const fetchMock = vi.fn<typeof fetch>().mockResolvedValueOnce(Response.json(response));
    vi.stubGlobal("fetch", fetchMock);

    await expect(savePaperImportReview(importId, 7, [question], updatedAt)).resolves.toEqual(response);
    expect(fetchMock).toHaveBeenCalledExactlyOnceWith(`${importPath}/review`, expect.objectContaining({
      method: "PUT",
      body: JSON.stringify({ expected_generation: 7, expected_updated_at: updatedAt, questions: [question] }),
    }));
  });

  it.each([
    {
      operation: "create", method: "POST", status: 201,
      path: "/api/v1/exams/exam%2Fone/paper-imports", body: createPayload, key: commandId,
      send: () => createPaperImport("exam/one", createPayload, commandId)
    },
    {
      operation: "detail", method: "GET", status: 200, path: importPath,
      send: () => getPaperImport(importId)
    },
    {
      operation: "append sources", method: "POST", status: 202, path: `${importPath}/sources`,
      body: { sources, expected_generation: 7 }, key: commandId,
      send: () => addPaperImportSources(importId, 7, sources, commandId)
    },
    {
      operation: "remove all sources", method: "PUT", status: 202, path: `${importPath}/sources`,
      body: { sources: [], expected_generation: 7 }, key: commandId,
      send: () => replacePaperImportSources(importId, 7, [], commandId)
    },
    {
      operation: "cancel", method: "POST", status: 200, path: `${importPath}/cancel?expected_generation=7`,
      key: commandId, send: () => cancelPaperImport(importId, 7, commandId)
    },
    {
      operation: "retry parse", method: "POST", status: 202, path: `${importPath}/retry-parse?expected_generation=7`,
      key: expect.stringMatching(/^[0-9a-f]{8}-/), send: () => retryPaperImportParse(importId, 7)
    }
  ])("preserves the $operation request and JSON response", async ({ method, status, path, body, key, send }) => {
    const response = { import: { id: importId, generation: 7, status: "processing" } };
    const fetchMock = vi.fn<typeof fetch>().mockResolvedValue(Response.json(response, { status }));
    vi.stubGlobal("fetch", fetchMock);

    await expect(send()).resolves.toEqual(response);

    expect(fetchMock).toHaveBeenCalledExactlyOnceWith(path, expect.objectContaining({
      method, credentials: "include"
    }));
    const init = fetchMock.mock.calls[0]?.[1];
    const headers = new Headers(init?.headers);
    expect(headers.get("Accept")).toBe("application/json");
    expect(headers.get("Content-Type")).toBe(body ? "application/json" : null);
    expect(headers.get("Idempotency-Key")).toEqual(key ?? null);
    expect(headers.get("X-EduGrade-CSRF")).toBe(method === "GET" ? null : "1");
    expect(init?.body).toBe(JSON.stringify(body));
  });

  it.each([
    { action: "cancel", send: () => cancelPaperImport(importId, 0, commandId) },
    { action: "retry-parse", send: () => retryPaperImportParse(importId, 0) }
  ])("sends a zero generation to $action and propagates the gateway error", async ({ action, send }) => {
    const response = { error: { code: "invalid_configuration" } };
    const fetchMock = vi.fn<typeof fetch>().mockResolvedValue(Response.json(response, { status: 400 }));
    vi.stubGlobal("fetch", fetchMock);

    await expect(send()).rejects.toMatchObject({ name: "ApiClientError", status: 400, code: "invalid_configuration" });
    expect(fetchMock).toHaveBeenCalledExactlyOnceWith(
      `${importPath}/${action}?expected_generation=0`, expect.objectContaining({ method: "POST" })
    );
  });
});
