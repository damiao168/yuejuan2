import { vi } from "vitest";
import type { AuthUser, StudentResult } from "../api";
import { studentUser } from "./studentResultFixtures";

export { makeAppeal, makeQuestion, makeResult, studentUser } from "./studentResultFixtures";

export interface ApiCall {
  url: URL;
  init: RequestInit;
}

export type ApiHandler = (call: ApiCall) => Response | undefined | Promise<Response | undefined>;

export function jsonResponse(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { "Content-Type": "application/json" }
  });
}

export function dataResponse<T>(body: T): Response {
  // JSON.stringify 会把 NaN/Infinity 改成 null；这里直接提供解析结果以覆盖有限数判断。
  return Object.assign(new Response(), { json: async () => body });
}

function requestURL(input: RequestInfo | URL): URL {
  if (typeof input === "string") return new URL(input, "http://portal.test");
  if (input instanceof URL) return input;
  return new URL(input.url, "http://portal.test");
}

function defaultResponse(call: ApiCall, user: AuthUser): Response | undefined {
  if (call.url.pathname === "/api/v1/auth/me") return jsonResponse({ user });
  if (call.url.pathname === "/api/v1/student/exams") return jsonResponse({ exams: [] });
  if (call.url.pathname === "/api/v1/student/question-appeals") return jsonResponse({ appeals: [] });
  if (call.url.pathname.endsWith("/annotations")) return jsonResponse({ annotations: [] });
  return undefined;
}

export function installApi(handler: ApiHandler = () => undefined, user: AuthUser = studentUser): ApiCall[] {
  const calls: ApiCall[] = [];
  vi.stubGlobal("fetch", vi.fn(async (input: RequestInfo | URL, init: RequestInit = {}) => {
    const call = { url: requestURL(input), init };
    calls.push(call);
    const response = await handler(call) ?? defaultResponse(call, user);
    if (response) return response;
    throw new Error(`Unexpected API request: ${init.method ?? "GET"} ${call.url.pathname}`);
  }));
  return calls;
}

export function resultRoute(call: ApiCall, result: StudentResult): Response | undefined {
  if (call.url.pathname === "/api/v1/student/exams/exam-1/result") return dataResponse({ result });
  const question = result.questions?.find((item) => call.url.pathname === `/api/v1/student/exams/exam-1/questions/${encodeURIComponent(item.question_id)}`);
  if (question) return dataResponse({ question });
  return undefined;
}

export function deferredResponse() {
  let resolve: (response: Response) => void = () => { throw new Error("Response promise not initialized"); };
  const promise = new Promise<Response>((fulfill) => { resolve = fulfill; });
  return { promise, resolve };
}
