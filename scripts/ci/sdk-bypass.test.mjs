import assert from "node:assert/strict";
import { test } from "node:test";
import { checkClientPaths, checkSdkBypasses, countSdkBypasses, findSdkBypasses, sdkRoutes } from "../check-sdk-bypass.mjs";

const file = "apps/web-admin/src/api/exams.ts";
const json = { "200": { content: { "application/json": {} } } };
const operation = (operationId, responses = json, requestType) => ({
  operationId,
  responses,
  requestBody: requestType ? { content: { [requestType]: {} } } : undefined,
});
const spec = { paths: {
  "/health": { get: operation("getGatewayHealth") },
  "/api/v1/students/import-csv": { post: operation("importRoster", json, "text/csv") },
  "/api/v1/exams": { get: operation("listExams"), post: operation("createExam") },
  "/api/v1/exams/{id}": { get: operation("getExam"), delete: operation("deleteExam", { "204": {} }) },
  "/api/v1/exams/stream": { get: operation("watchExams", { "200": { content: { "text/event-stream": {} } } }) },
  "/api/v1/upload": { post: operation("upload", json, "multipart/form-data") },
  "/api/v1/chunks": { put: operation("uploadChunk", json, "application/octet-stream") },
  "/api/v1/download": { get: operation("download", { "200": { content: { "application/pdf": {} } } }) },
  "/api/v1/contract-only": { get: operation("contractOnly") },
  "/api/v1/exams/{id}/scores": { get: operation("listScores") },
} };
const generated = `class EduGradeApi {
  getGatewayHealth() {}
  importRoster() {}
  listExams() {}
  createExam() {}
  getExam() {}
  deleteExam() {}
  watchExams() {}
  upload() {}
  uploadChunk() {}
  download() {}
  listScores() {}
}`;
const routes = sdkRoutes(spec, generated);
const scan = (source) => findSdkBypasses([{ path: file, source }], routes);

test("client literals are gated even before a route has an SDK method", () => {
  const errors = checkClientPaths([{ path: file, source: [
    'const path = "/api/v1/future";',
    'otherTransport.send(`/api/v1/${domain}-commands/${id}`);',
    'fetch(`${baseUrl}/api/v1/future-list`, { method: dynamic });',
    'apiClient.request("/api/v1/contract-only");',
    'const split = "/api" + "/v1/undocumented";',
    'fetch("https://external.example/api/v1/exams");',
    '// fetch("/api/v1/future");',
  ].join("\n") }], {});
  assert.deepEqual(errors.map(error => error.split(":")[1]), ["1", "2", "3", "4", "5"]);
});

test("a binary exception belongs to one path, transport and file, and expires when removed", () => {
  const allowed = { [file]: { "apiClient.requestBlob": ["/api/v1/exams/{}/image"] } };
  const source = 'apiClient.requestBlob(`/api/v1/exams/${encodeURIComponent(id)}/image`);';
  assert.deepEqual(checkClientPaths([{ path: file, source }], allowed), []);
  assert.equal(checkClientPaths([{ path: file, source: source + source }], allowed).length, 1);
  for (const changed of [
    { path: file, source: source.replace("image", "metadata") },
    { path: file, source: source.replace("requestBlob", "request") },
    { path: "apps/web-admin/src/api/another.ts", source },
  ]) {
    const failures = checkClientPaths([changed], allowed);
    assert.match(failures[0], /unapproved hand-written API path/);
    assert.match(failures[1], /remove stale stream path/);
  }
});

test("file uploads do not exempt JSON requests to the same path", () => {
  const allowed = { [file]: { "apiClient.request:fileForm": ["/api/v1/files"] } };
  const source = 'apiClient.request("/api/v1/files", { method: "POST", body: fileForm(file, metadata) });';
  assert.deepEqual(checkClientPaths([{ path: file, source }], allowed), []);
  const body = source.replace("fileForm(file, metadata)", "JSON.stringify(metadata)");
  assert.match(checkClientPaths([{ path: file, source: body }], allowed)[0], /unapproved/);
  for (const changed of [source.replace("POST", "PATCH"), source.replace("metadata)", "metadata), ...options")]) {
    assert.match(checkClientPaths([{ path: file, source: changed }], allowed)[0], /unapproved/);
  }
});

test("desktop health and CSV imports cannot silently bypass their generated methods", () => {
  const hits = scan([
    'this.request("/health");',
    'fetch(`${baseUrl}/health?check=1`);',
    'apiClient.request("/api/v1/students/import-csv", { method: "POST", body: csv });',
    'fetch("/health/live");',
    'fetch("https://external.example/health");',
    'fetch("/health", { method: "POST" });',
  ].join("\n"));
  assert.deepEqual(hits.map(({ line, operationId }) => [line, operationId]), [
    [1, "getGatewayHealth"], [2, "getGatewayHealth"], [3, "importRoster"],
  ]);
});

test("checked syntax covers request and fetch, exact methods and local constants", () => {
  const calls = scan([
    'request("/api/v1/exams?sort=name");',
    'const route = "/api" + "/v1/exams";',
    'const method = "POST";',
    'apiClient.request(route, { "method": method });',
    'fetch(client.url("/api/v1/exams/a"), { method: "DELETE" });',
    'fetch(`${baseUrl}/api/v1/exams/a`);',
    'client.request(`/api/v1/exams/${encodeURIComponent(id)}/scores${buildQueryString(filter)}`);',
    'const query = term ? `?q=${term}` : "";',
    'request(`/api/v1/exams${query}`);',
  ].join("\n"));
  assert.deepEqual(calls.map(({ line, operationId }) => [line, operationId]), [
    [1, "listExams"], [4, "createExam"], [5, "deleteExam"],
    [6, "getExam"], [7, "listScores"], [9, "listExams"],
  ]);
});

test("opaque payloads, unresolved routes and upload, download and SSE operations are skipped", () => {
  const calls = scan([
    '// request("/api/v1/exams");',
    'analytics.log("/api/v1/exams");',
    'sdk.createExam({ body: { url: "/api/v1/exams" } });',
    'const path = "/api/v1/exams";',
    'function send(path: string) { request(path); }',
    'request(opaque, { body: "/api/v1/exams" });',
    'fetch("https://external.example/api/v1/exams");',
    'request(path, { method: "POST", ...dynamic });',
    'request("/api/v1/contract-only");',
    'request("/api/v1/upload", { method: "POST" });',
    'fetch("/api/v1/chunks", { method: "PUT" });',
    'fetch("/api/v1/download");',
    'fetch("/api/v1/exams/stream");',
    'fetch("/api/v1/exams/");',
    'fetch(`/api/v1/exams/${encodeURIComponent(id)}`);',
  ].join("\n"));
  assert.deepEqual(calls, []);
});

test("the baseline ignores line changes and expires removed counts", () => {
  const oneCall = scan('request("/api/v1/exams");');
  const baseline = countSdkBypasses(oneCall);
  assert.deepEqual(checkSdkBypasses(scan('\nrequest("/api/v1/exams");'), baseline), []);
  assert.deepEqual(checkSdkBypasses(scan('request("/api/v1/exams");\nrequest("/api/v1/exams");'), baseline), [
    `${file}:2: use @edugrade/sdk EduGradeApi.listExams`,
  ]);
  assert.match(checkSdkBypasses([], baseline).join("\n"), /reduce the existing SDK bypass count/u);
});
