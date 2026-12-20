import type { ScoringTrialResult } from "@edugrade/sdk";
import { afterEach, describe, expect, it, vi } from "vitest";
import { createScoringAITrial, decideScoringAITrial, enqueueScoringAITrial, getScoringRunAITrials, type CreateScoringAITrialInput } from "./scoringTrials";

afterEach(() => { vi.unstubAllGlobals(); });

function jsonResponse(value: unknown, status = 200) {
  return new Response(JSON.stringify(value), { status, headers: { "Content-Type": "application/json" } });
}

const input: CreateScoringAITrialInput = {
  command_id: "stable-trial-command",
  question_id: "question-1",
  samples: [{ segment_id: "segment-1", human_score: 0, roles: ["representative", "boundary", "incomplete_evidence"] }]
};

describe("AI 试改服务端资源 API", () => {
  it("scopes recovery to the encoded scoring run and forwards request cancellation", async () => {
    // 未派发与派发前失败是两种状态，不能用默认回执补齐缺失值。
    const pending = { status: "pending", evidence: [], risk_flags: [] } satisfies ScoringTrialResult;
    const failed = {
      ...pending, status: "failed", material_receipt: {
        stage: "failed_before_send", image_count: 0, permit_consumed: false,
        manifest_hash: "a".repeat(64), recorded_at: "2026-12-06T09:02:00Z"
      }
    } satisfies ScoringTrialResult;
    const trials = [{
      id: "trial-1",
      sample_batch_id: "batch-1",
      samples: [{ result: pending }, { result: failed }, { result: { material_receipt: { stage: "provider_request_attempted", image_count: 1 } } }]
    }];
    const fetchMock = vi.fn<typeof fetch>().mockResolvedValue(jsonResponse({ trials }));
    vi.stubGlobal("fetch", fetchMock);
    const controller = new AbortController();
    await expect(getScoringRunAITrials("run/1", controller.signal)).resolves.toEqual({ trials });
    expect(fetchMock.mock.calls[0][0]).toBe("/api/v1/scoring-runs/run%2F1/ai-trials");
    expect(fetchMock.mock.calls[0][1]?.signal).toBe(controller.signal);
  });

  it("keeps the shared API error and sends the request once", async () => {
    const response = jsonResponse({ error: { code: "forbidden" } }, 403);
    const fetchMock = vi.fn<typeof fetch>().mockResolvedValue(response);
    vi.stubGlobal("fetch", fetchMock);
    await expect(getScoringRunAITrials("run/1")).rejects.toMatchObject({ name: "ApiClientError", status: 403, code: "forbidden" });
    expect(fetchMock).toHaveBeenCalledTimes(1);
  });

  it("reuses the same business command and independent human scores after a lost create response", async () => {
    const trial = {
      id: "trial-1", sample_batch_id: "sample-batch",
      samples: [{ result: { material_receipt: { stage: "provider_request_attempted", image_count: 1 } } }]
    };
    const fetchMock = vi.fn<typeof fetch>()
      .mockRejectedValueOnce(new TypeError("response lost"))
      .mockResolvedValueOnce(jsonResponse({ trial }, 201));
    vi.stubGlobal("fetch", fetchMock);
    await expect(createScoringAITrial("run/1", input)).rejects.toThrow("response lost");
    await expect(createScoringAITrial("run/1", input)).resolves.toEqual({ trial });
    expect(fetchMock).toHaveBeenCalledTimes(2);
    const requests = fetchMock.mock.calls.map(([url, init]) => ({
      url,
      method: init?.method,
      credentials: init?.credentials,
      csrf: new Headers(init?.headers).get("X-EduGrade-CSRF"),
      key: new Headers(init?.headers).get("Idempotency-Key"),
      body: init?.body
    }));
    expect(requests[0]).toEqual(requests[1]);
    expect(requests[0]).toEqual({
      url: "/api/v1/scoring-runs/run%2F1/ai-trials", method: "POST", credentials: "include", csrf: "1",
      key: input.command_id, body: JSON.stringify(input)
    });
  });

  it("recovers only the server-linked trial batch without sending a client-chosen batch or segment list", async () => {
    const result = { batch: { id: "server-trial-batch" }, tasks: [{ id: "task-1", status: "queued" }], enqueue_result: { accepted_count: 5 } };
    const fetchMock = vi.fn<typeof fetch>().mockResolvedValue(jsonResponse(result));
    vi.stubGlobal("fetch", fetchMock);
    await expect(enqueueScoringAITrial("run/1", "trial/1")).resolves.toEqual(result);
    expect(fetchMock.mock.calls[0][0]).toBe("/api/v1/scoring-runs/run%2F1/ai-trials/trial%2F1/enqueue");
    expect(fetchMock.mock.calls[0][1]?.method).toBe("POST");
    expect(fetchMock.mock.calls[0][1]?.body).toBeUndefined();
    const headers = new Headers(fetchMock.mock.calls[0][1]?.headers);
    expect(headers.get("X-EduGrade-CSRF")).toBe("1");
    expect(headers.get("Idempotency-Key")).toBeTruthy();
  });

  it("passes the reviewed revision and reason to expansion and surfaces a stale decision without retrying", async () => {
    const fetchMock = vi.fn<typeof fetch>().mockResolvedValue(jsonResponse({ error: { code: "trial_revision_conflict" }, conflict_revision: 8 }, 409));
    vi.stubGlobal("fetch", fetchMock);
    const decision = { decision: "expand", reason: "已逐份核对人工基准与证据", expected_revision: 7 } as const;
    await expect(decideScoringAITrial("run-1", "trial-1", decision)).rejects.toMatchObject({ status: 409, code: "trial_revision_conflict", conflictRevision: 8 });
    expect(fetchMock).toHaveBeenCalledTimes(1);
    expect(fetchMock.mock.calls[0][0]).toBe("/api/v1/scoring-runs/run-1/ai-trials/trial-1/decision");
    expect(fetchMock.mock.calls[0][1]?.body).toBe(JSON.stringify(decision));
  });

  it("returns the decided trial and its material receipt to the workbench", async () => {
    const trial = { id: "trial-1", samples: [{ result: { material_receipt: { stage: "provider_response_received", image_count: 2 } } }] };
    const fetchMock = vi.fn<typeof fetch>().mockResolvedValue(jsonResponse({ trial }));
    vi.stubGlobal("fetch", fetchMock);
    await expect(decideScoringAITrial("run-1", "trial-1", { decision: "stop", reason: "本次停止", expected_revision: 7 })).resolves.toEqual({ trial });
  });
});
