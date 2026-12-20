import { afterEach, describe, expect, it, vi } from "vitest";
import { analyzeAnswerSheetObjectiveGrid } from "./answerSheetObjectiveGrid";
import { orderAnswerSheetPages } from "./answerSheetPageOrder";
import { deleteAnswerSheetSource } from "./answerSheetSources";
import { analyzeAnswerSheetTemplatePage } from "./answerSheetTemplateAnalysis";
import {
  instantiateAnswerSheetTemplate, listAnswerSheetTemplateLibrary, publishAnswerSheetTemplate, resolveAnswerSheetTemplate
} from "./answerSheetTemplateLibrary";

const image = { width: 100, height: 200, media_type: "image/jpeg" as const, data_base64: "aW1hZ2U=", sha256: "image-digest" };
const bbox = { x: 0.2, y: 0.3, width: 0.4, height: 0.1 };
const fetchJson = (response: unknown) => {
  const fetchMock = vi.fn<typeof fetch>().mockImplementation(async () => Response.json(response));
  vi.stubGlobal("fetch", fetchMock);
  return fetchMock;
};

afterEach(() => vi.unstubAllGlobals());

describe("答题卡 SDK 请求", () => {
  it("重试收录时保留调用方的幂等键和模板快照", async () => {
    const response = { library: { id: "library-1" } };
    const fetchMock = fetchJson(response);
    const payload = {
      name: "数学答题卡", expected_revision: 3,
      confirmed_blank_reference: true, confirmed_reusable_layout: true
    } as const;

    await expect(publishAnswerSheetTemplate("template/a", payload, "same-publication")).resolves.toEqual(response);
    await expect(publishAnswerSheetTemplate("template/a", payload, "same-publication")).resolves.toEqual(response);

    expect(fetchMock).toHaveBeenCalledTimes(2);
    for (const [path, request] of fetchMock.mock.calls) {
      expect(path).toBe("/api/v1/answer-sheet-templates/template%2Fa/library");
      expect(request).toMatchObject({ method: "POST", body: JSON.stringify(payload), credentials: "include" });
      const headers = new Headers(request?.headers);
      expect(headers.get("Idempotency-Key")).toBe("same-publication");
      expect(headers.get("X-EduGrade-CSRF")).toBe("1");
    }
  });

  it("保留选用模板的空 JSON 请求体和解析时的试卷 ID", async () => {
    const response = { status: "matched", candidates: [], instance: { template: { id: "draft-1" }, paper: { id: "paper-1" }, reused: true } };
    const fetchMock = fetchJson(response.instance);
    const root = "/api/v1/exams/exam%2Fa/answer-sheet-template-library";
    const signal = new AbortController().signal;
    fetchMock.mockResolvedValueOnce(Response.json({ libraries: [] }));

    await expect(listAnswerSheetTemplateLibrary("exam/a", signal)).resolves.toEqual({ libraries: [] });
    await expect(instantiateAnswerSheetTemplate("exam/a", "library/a")).resolves.toEqual(response.instance);
    fetchMock.mockResolvedValueOnce(Response.json(response));
    await expect(resolveAnswerSheetTemplate("exam/a", "paper/a")).resolves.toEqual(response);

    expect(fetchMock).toHaveBeenNthCalledWith(1, root, expect.objectContaining({ method: "GET", signal }));
    expect(fetchMock).toHaveBeenNthCalledWith(2, `${root}/library%2Fa/instantiate`, expect.objectContaining({
      method: "POST", body: "{}", headers: expect.any(Headers)
    }));
    expect(new Headers(fetchMock.mock.calls[1][1]?.headers).get("Content-Type")).toBe("application/json");
    expect(fetchMock).toHaveBeenNthCalledWith(3, `${root}/resolve`, expect.objectContaining({
      method: "POST", body: JSON.stringify({ exam_paper_id: "paper/a" })
    }));
  });

  it("传递分析的取消信号和原始坐标，并保留响应中的定位信息", async () => {
    const response = { analysis: { registration: { status: "not_found" }, fill_grading_groups: [{ group_id: "fill" }] } };
    const fetchMock = fetchJson(response);
    const signal = new AbortController().signal;
    const source = { ...image, expected_revision: 3, expected_source_sha256: "source-digest", page_no: 1 };
    const page = { ...source, candidates: [{ candidate_id: "region-1", bbox, evidence_refs: [] }], writing_state: "unknown" as const };
    const grid = { ...source, block_bbox: bbox, option_count: 4, option_orientation: "horizontal" as const };

    await expect(analyzeAnswerSheetTemplatePage("template/a", page, signal)).resolves.toEqual(response);
    await analyzeAnswerSheetObjectiveGrid("template/a", grid, signal);

    expect(fetchMock).toHaveBeenNthCalledWith(1, "/api/v1/answer-sheet-templates/template%2Fa/analyze-page",
      expect.objectContaining({ method: "POST", body: JSON.stringify(page), signal }));
    expect(fetchMock).toHaveBeenNthCalledWith(2, "/api/v1/answer-sheet-templates/template%2Fa/analyze-objective-grid",
      expect.objectContaining({ method: "POST", body: JSON.stringify(grid), signal }));
  });

  it("对页序和删除来源请求中的考试及来源 ID 做路径编码", async () => {
    const pages = [{ ...image, page_id: "page-1" }];
    const signal = new AbortController().signal;
    const fetchMock = fetchJson({ status: "ordered", page_order: ["page-1"], reason_codes: [] });
    await orderAnswerSheetPages("exam/a", pages, signal);
    const deleted = { deleted: true, paper_id: "paper/a", deleted_template_ids: ["template-1"] };
    fetchMock.mockResolvedValueOnce(Response.json(deleted));
    await expect(deleteAnswerSheetSource("exam/a", "paper/a")).resolves.toEqual(deleted);

    expect(fetchMock).toHaveBeenNthCalledWith(1, "/api/v1/exams/exam%2Fa/answer-sheet-page-order",
      expect.objectContaining({ method: "POST", body: JSON.stringify({ pages }), signal }));
    expect(fetchMock).toHaveBeenNthCalledWith(2, "/api/v1/exams/exam%2Fa/papers/paper%2Fa", expect.objectContaining({ method: "DELETE" }));
    expect(fetchMock.mock.calls[1][1]?.body).toBeUndefined();
  });
});
