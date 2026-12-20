import assert from "node:assert/strict";
import { test } from "node:test";
import { sunsetViolations } from "./check-sunset-headers.mjs";

const endpoint = "/api/v1/submissions/{id}/segment-answers";
const source = "internal/segment/handler.go";
const previous = "Thu, 01 Oct 2026 00:00:00 GMT";
const until = "Thu, 10 Dec 2026 00:00:00 GMT";
const renewal = { route: "POST " + endpoint, source, previous, until, reason: "Move the remaining importer." };
const direct = date => [source, 'w.Header().Set("Sunset", "' + date + '")'];
const evaluate = (overrides = {}) => sunsetViolations({
  spec: { paths: {} },
  routes: [{ method: "POST", path: endpoint }],
  renewals: [renewal],
  sources: [direct(until)],
  now: Date.parse("2026-11-26T12:00:00Z"),
  ...overrides,
});

test("an exact documented renewal stays valid only before its UTC deadline", () => {
  assert.deepEqual(evaluate(), []);
  const errors = evaluate({ now: Date.parse(until) });
  assert.deepEqual(errors, [renewal.route + " passed Sunset at " + until]);
});

test("route removal, original header and missing or duplicate metadata cannot silently renew", () => {
  assert.match(evaluate({ routes: [] })[0], /Invalid Sunset renewal/);
  assert.match(evaluate({ sources: [direct(previous)] })[0], /passed Sunset/);
  assert.match(evaluate({ sources: [] })[0], /does not match renewal/);
  assert.match(evaluate({ renewals: [renewal, renewal] })[0], /Invalid Sunset renewal/);
  assert.match(evaluate({ renewals: [{ ...renewal, reason: "" }] })[0], /Invalid Sunset renewal/);
});

test("an expired OpenAPI header requires a deprecated operation with 410 and no 2xx response", () => {
  const specFor = responses => ({
    paths: { [endpoint]: { post: { deprecated: true, "x-sunset": previous, responses } } },
  });
  const legacy = specFor({ 200: { headers: { sunset: { example: previous } } }, 410: {} });
  assert.match(evaluate({ spec: legacy })[0], /410-only success contract/);
  const retired = specFor({ 410: { headers: { Sunset: { schema: { const: until } } } }, 404: {} });
  assert.match(evaluate({ spec: retired, now: Date.parse(until) })[0], /passed Sunset/);
  assert.deepEqual(evaluate({ spec: retired, now: Date.parse(until), sources: [], renewals: [] }), []);
});

test("a Go header with an invalid or dynamic date is rejected", () => {
  assert.match(evaluate({ sources: [[source, 'w.Header().Set("Sunset", date)']] })[0], /static HTTP date/);
  assert.match(evaluate({ sources: [direct("not-a-date")] })[0], /static HTTP date/);
});
