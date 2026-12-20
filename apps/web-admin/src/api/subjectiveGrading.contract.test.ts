import { afterEach, expect, it, vi } from "vitest";
import type { SessionUser } from "../auth/session";
import { createRouteRegistry, hasRouteAccess, routeFromPath } from "../router/routes";
import {
  createSubjectiveGradingBatch, enqueueSubjectiveGradingBatch, getFailedSubjectiveBatchSegments, getScoringRunAIBatches,
  getSubjectiveGradingBatch, recoverSubjectiveBatchCommand, recoverSubjectiveEnqueueCommand,
} from "./subjectiveGrading";

afterEach(() => vi.unstubAllGlobals());

it("uses one replay key to create a batch and reads the enqueued batch with a cancellable request", async () => {
  const key = "fixture-command";
  const batchID = "school/batch";
  const created = { batch: { id: batchID, status: "planned" } };
  const queued = { batch: { id: batchID, status: "processing" } };
  const enqueued = { ...queued, tasks: [{ id: "task", status: "queued" }], enqueue_result: {
    requested_count: 1, accepted_count: 1, task_count: 1, failed_count: 0, partial_success: false, failures: [],
  } };
  const fetchMock = vi.fn<(url: string, init: RequestInit) => Promise<Response>>()
    .mockResolvedValueOnce(Response.json(created, { status: 201 }))
    .mockResolvedValueOnce(Response.json(enqueued))
    .mockResolvedValueOnce(Response.json(queued));
  vi.stubGlobal("fetch", fetchMock);

  const controller = new AbortController();
  await expect(createSubjectiveGradingBatch(key, ["segment-a"], "scoring-run")).resolves.toEqual(created);
  await expect(enqueueSubjectiveGradingBatch(batchID)).resolves.toEqual(enqueued);
  await expect(getSubjectiveGradingBatch(batchID, controller.signal)).resolves.toEqual(queued);

  expect(fetchMock.mock.calls.map(([url, request]) => ({
    path: new URL(url, "https://web.example.test").pathname,
    method: request.method ?? "GET",
  }))).toEqual([
    { path: "/api/v1/subjective-grading-batches", method: "POST" },
    { path: "/api/v1/subjective-grading-batches/school%2Fbatch/enqueue", method: "POST" },
    { path: "/api/v1/subjective-grading-batches/school%2Fbatch", method: "GET" },
  ]);
  const [, createRequest] = fetchMock.mock.calls[0];
  expect(new Headers(createRequest.headers).get("Idempotency-Key")).toBe(key);
  expect(JSON.parse(String(createRequest.body))).toEqual({
    idempotency_key: key, segment_ids: ["segment-a"], scoring_run_id: "scoring-run",
  });
  const [, enqueueRequest] = fetchMock.mock.calls[1];
  expect(enqueueRequest.body).toBeUndefined();
  const [, readRequest] = fetchMock.mock.calls[2];
  expect(readRequest.signal?.aborted).toBe(false);
  controller.abort();
  expect(readRequest.signal?.aborted).toBe(true);
});

it("uses distinct read routes to recover commands and find retryable segments", async () => {
  const batchId = "school/batch";
  const commandId = "school/create";
  const batchRecovery = { command_id: commandId, status: "succeeded", batch: { id: batchId } };
  const enqueueRecovery = { command_id: "enqueue", batch_id: batchId, status: "processing", run_request_ids: ["request"] };
  const failed = { segment_ids: ["segment-b"] };
  const batches = { batches: [{ id: batchId }] };
  const fetchMock = vi.fn<(url: string, init: RequestInit) => Promise<Response>>()
    .mockResolvedValueOnce(Response.json(batchRecovery))
    .mockResolvedValueOnce(Response.json(enqueueRecovery))
    .mockResolvedValueOnce(Response.json(failed))
    .mockResolvedValueOnce(Response.json(batches));
  vi.stubGlobal("fetch", fetchMock);

  await expect(recoverSubjectiveBatchCommand(commandId)).resolves.toEqual(batchRecovery);
  await expect(recoverSubjectiveEnqueueCommand(batchId)).resolves.toEqual(enqueueRecovery);
  await expect(getFailedSubjectiveBatchSegments(batchId)).resolves.toEqual(failed);
  await expect(getScoringRunAIBatches("school/run")).resolves.toEqual(batches);

  expect(fetchMock.mock.calls.map(([url]) => new URL(url, "https://web.example.test").pathname)).toEqual([
    "/api/v1/subjective-grading-batch-commands/school%2Fcreate",
    "/api/v1/subjective-grading-batches/school%2Fbatch/enqueue-command",
    "/api/v1/subjective-grading-batches/school%2Fbatch/failed-segments",
    "/api/v1/scoring-runs/school%2Frun/ai-batches",
  ]);
  for (const [, request] of fetchMock.mock.calls) {
    expect(request.method ?? "GET").toBe("GET");
    expect(request.body).toBeUndefined();
  }
});

it("requires school grading permission to open the production batch route", () => {
  const route = routeFromPath("/grading/subjective-batches", createRouteRegistry(false));
  expect(route.key).toBe("subjectiveGradingBatches");
  const schoolAdmin = {
    id: "admin", username: "admin", displayName: "管理员", name: "管理员", role: "school_admin",
    roles: ["school_admin"], tenant: "school", school: "学校", currentExam: "", publicComputer: false,
    permissions: ["grading:manage"],
    organizationScope: { resolved: true, tenantWide: false, schoolIds: ["school"], gradeIds: [], classIds: [] },
  } satisfies SessionUser;
  expect(hasRouteAccess(schoolAdmin, route, "admin")).toBe(true);
  expect(hasRouteAccess({ ...schoolAdmin, permissions: ["exam:read"] }, route, "admin")).toBe(false);
  expect(hasRouteAccess({ ...schoolAdmin, roles: ["platform_admin"], role: "platform_admin" }, route, "admin")).toBe(false);
  expect(hasRouteAccess(null, route, "admin")).toBe(false);
});
