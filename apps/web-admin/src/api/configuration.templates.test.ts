import { afterEach, expect, it, vi } from "vitest";
import {
  approveOMRCalibration, cloneAnswerSheetTemplate, createAnswerSheetTemplate, discardOMRCalibration,
  labelOMRCalibrationCase, listAnswerSheetTemplates, listOMRCalibrations, revokeOMRCalibration,
  updateAnswerSheetTemplate, type TemplatePayload,
} from "./configuration";

afterEach(() => vi.unstubAllGlobals());

const layout: TemplatePayload["layout"] = {
  pages: [{ page_no: 1, width: 600, height: 800, registration_marks: [], identity_regions: [], question_regions: [] }],
  editor_state: { version: 1, source_sha256: "a".repeat(64), candidates: [] },
  omr_profile: { mode: "manual_only", version: "opencv-fill-v1" },
};
const input: TemplatePayload = { exam_paper_id: "paper-1", name: "试卷 A", page_count: 1, layout };
const template = { ...input, id: "sheet/1", revision: 3 };
const reason = "对照答题卡原图后重新核实校准记录";

it("模板读写区分创建用试卷、更新用修订号和无正文的复制命令", async () => {
  const fetch = vi.fn<typeof globalThis.fetch>()
    .mockResolvedValueOnce(Response.json({ templates: [] }))
    .mockResolvedValueOnce(Response.json({ template }, { status: 201 }))
    .mockResolvedValueOnce(Response.json({ template: { ...template, revision: 4 } }))
    .mockResolvedValueOnce(Response.json({ template: { ...template, id: "sheet/2" } }, { status: 201 }));
  vi.stubGlobal("fetch", fetch);
  await expect(listAnswerSheetTemplates("exam/1")).resolves.toEqual({ templates: [] });
  await expect(createAnswerSheetTemplate("exam/1", input)).resolves.toEqual({ template });
  await expect(updateAnswerSheetTemplate(template.id, input, 3)).resolves.toMatchObject({ template: { revision: 4 } });
  await expect(cloneAnswerSheetTemplate(template.id)).resolves.toMatchObject({ template: { id: "sheet/2" } });
  const list = "/api/v1/exams/exam%2F1/answer-sheet-templates";
  const target = "/api/v1/answer-sheet-templates/sheet%2F1";
  expect(fetch.mock.calls.map(([url, init]) => [url, init?.method, init?.body])).toEqual([
    [list, "GET", undefined],
    [list, "POST", JSON.stringify(input)],
    [target, "PATCH", JSON.stringify({ name: input.name, page_count: 1, layout, expected_revision: 3 })],
    [`${target}/clone`, "POST", undefined],
  ]);
  const keys = fetch.mock.calls.slice(1).map(([, init]) => {
    expect(init?.credentials).toBe("include");
    const headers = new Headers(init?.headers);
    expect(headers.get("X-EduGrade-CSRF")).toBe("1");
    expect(headers.get("Idempotency-Key")).toMatch(/^[a-f0-9-]{36}$/);
    return headers.get("Idempotency-Key");
  });
  expect(new Set(keys).size).toBe(3);
});

it("没有校准记录时返回空列表，不自动创建校准", async () => {
  const fetch = vi.fn<typeof globalThis.fetch>().mockResolvedValueOnce(Response.json({ calibrations: [] }));
  vi.stubGlobal("fetch", fetch);
  await expect(listOMRCalibrations(template.id)).resolves.toEqual({ calibrations: [] });
  expect(fetch).toHaveBeenCalledExactlyOnceWith(
    "/api/v1/answer-sheet-templates/sheet%2F1/omr-calibrations", expect.objectContaining({ method: "GET" }),
  );
});

it.each([
  { suffix: "cases/case%2F1/label", run: () => labelOMRCalibrationCase("cal/1", "case/1", []), body: { expected_options: [] } },
  { suffix: "cases/case%2F2/label", run: () => labelOMRCalibrationCase("cal/1", "case/2", ["A", "D"]), body: { expected_options: ["A", "D"] } },
  { suffix: "approve", run: () => approveOMRCalibration("cal/1", reason), body: { approval_note: reason } },
  { suffix: "revoke", run: () => revokeOMRCalibration("cal/1", reason), body: { reason } },
  { suffix: "discard", run: () => discardOMRCalibration("cal/1", reason), body: { reason } },
])("校准 $suffix 如实提交选项或说明，保留回执", async ({ suffix, run, body }) => {
  const receipt = { calibration: { session: { id: "cal/1" }, cases: [] } };
  const fetch = vi.fn<typeof globalThis.fetch>().mockResolvedValueOnce(Response.json(receipt));
  vi.stubGlobal("fetch", fetch);
  await expect(run()).resolves.toEqual(receipt);
  expect(fetch).toHaveBeenCalledExactlyOnceWith(`/api/v1/omr-calibrations/cal%2F1/${suffix}`, expect.objectContaining({
    method: "POST", credentials: "include", body: JSON.stringify(body),
  }));
  const headers = new Headers(fetch.mock.calls[0][1]?.headers);
  expect(headers.get("Idempotency-Key")).toBeTruthy();
  expect(headers.get("X-EduGrade-CSRF")).toBe("1");
});

it("校准状态冲突时交回原错误，不自动重放已处理的样本", async () => {
  const error = { code: "invalid_scoring_run_transition", message: "状态已改变" };
  const fetch = vi.fn<typeof globalThis.fetch>().mockResolvedValueOnce(Response.json({ error }, { status: 409 }));
  vi.stubGlobal("fetch", fetch);
  await expect(labelOMRCalibrationCase("cal", "case", ["A"])).rejects.toMatchObject({ status: 409, code: error.code });
  expect(fetch).toHaveBeenCalledTimes(1);
});
