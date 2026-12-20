import { afterEach, describe, expect, it, vi } from "vitest";
import {
  completeCaptureCollection,
  excludeCaptureFile,
  getCaptureCollectionSummary,
  type CaptureCollectionSummary
} from "./captureCollection";

const examId = "exam/甲";
const examPath = "/api/v1/exams/exam%2F%E7%94%B2";
const summary = {
  exam_id: examId, exam_status: "collecting", revision: 8, closed: false,
  pages_per_student: 2, roster_count: 2, required_count: 1, ready_count: 1, absent_count: 1,
  pending_count: 0, can_complete: true, blockers: [], entries: [], issues: []
} satisfies CaptureCollectionSummary;

afterEach(() => vi.unstubAllGlobals());

describe("capture collection API", () => {
  it("reads the summary using the encoded exam path", async () => {
    const fetchMock = vi.fn<typeof fetch>().mockResolvedValue(Response.json({ summary }));
    vi.stubGlobal("fetch", fetchMock);

    await expect(getCaptureCollectionSummary(examId)).resolves.toEqual({ summary });

    expect(fetchMock).toHaveBeenCalledExactlyOnceWith(
      `${examPath}/capture-summary`, expect.objectContaining({ method: "GET", credentials: "include" })
    );
  });

  it("resends the original completion revision and business key after a lost response", async () => {
    const completion = { revision: summary.revision, idempotency_key: "finish-collection", reason: "名册已核对" };
    const receipt = { summary: { ...summary, closed: true, revision: 9, exam_status: "grading" } };
    const fetchMock = vi.fn<typeof fetch>()
      .mockRejectedValueOnce(new TypeError("connection reset"))
      .mockResolvedValueOnce(Response.json(receipt));
    vi.stubGlobal("fetch", fetchMock);

    await expect(completeCaptureCollection(examId, completion)).rejects.toThrow("connection reset");
    await expect(completeCaptureCollection(examId, completion)).resolves.toEqual(receipt);

    expect(fetchMock).toHaveBeenCalledTimes(2);
    const transportKeys = fetchMock.mock.calls.map(([path, init]) => {
      expect(path).toBe(`${examPath}/complete-collection`);
      expect(init).toMatchObject({ method: "POST", credentials: "include", body: JSON.stringify(completion) });
      const headers = new Headers(init?.headers);
      expect(headers.get("X-EduGrade-CSRF")).toBe("1");
      const transportKey = headers.get("Idempotency-Key");
      expect(transportKey).toMatch(/^[0-9a-f-]{36}$/);
      return transportKey;
    });
    expect(new Set(transportKeys).size).toBe(2);
  });

  it.each([undefined, "e86dfd37-faef-416b-a986-83c9b5cef4b6"])("preserves the optional replacement file (%s)", async replacementFileId => {
    const fileId = "file/source";
    const reason = "扫描不清晰";
    const response = { batch: {
      id: "batch-1", tenant_id: "tenant", exam_id: examId, name: "第一批", operator_id: "operator",
      source_type: "web_upload", purpose: "initial", status: "processing", revision: 9,
      file_count: 1, page_count: 2, submission_count: 1, normal_count: 1, review_count: 0, failed_count: 0,
      created_at: "2026-12-05T08:00:00Z"
    } };
    const fetchMock = vi.fn<typeof fetch>().mockResolvedValue(Response.json(response));
    vi.stubGlobal("fetch", fetchMock);

    await expect(excludeCaptureFile(fileId, reason, replacementFileId)).resolves.toEqual(response);

    expect(fetchMock).toHaveBeenCalledExactlyOnceWith("/api/v1/capture-files/file%2Fsource/exclude", expect.objectContaining({
      method: "POST", credentials: "include", body: JSON.stringify({ reason, replacement_file_id: replacementFileId })
    }));
  });

  it("omits the absent completion reason and keeps the revision conflict", async () => {
    const completion = { revision: 0, idempotency_key: "finish-collection" };
    const fetchMock = vi.fn<typeof fetch>().mockResolvedValue(Response.json({
      error: { code: "capture_revision_conflict" }
    }, { status: 409 }));
    vi.stubGlobal("fetch", fetchMock);

    await expect(completeCaptureCollection(examId, completion)).rejects.toMatchObject({
      name: "ApiClientError", status: 409, code: "capture_revision_conflict"
    });
    expect(fetchMock.mock.calls[0]?.[1]?.body).toBe(JSON.stringify(completion));
  });
});
