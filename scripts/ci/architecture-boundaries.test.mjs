import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { mkdirSync, mkdtempSync, rmSync, symlinkSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { dirname, join, resolve } from "node:path";
import { test } from "node:test";

import {
  checkFrontendDebt, checkModuleBoundaries, checkRuntimeDependencyPaths, checkWebAdminImportBoundaries, countBroadAuthStoreConsumers, findLargeInterfaces,
  frontendSources, labRuntimeViolation, MAX_BROAD_AUTH_STORE_CONSUMERS,
} from "../check-architecture-boundaries.mjs";
import { checkUUIDPredicateDebt, readColumnTypes, uuidPredicateMatches } from "./uuid-predicates.mjs";

const uuidColumns = readColumnTypes([
  "CREATE TABLE exam (id UUID, status TEXT, request_id UUID); CREATE TABLE audit (id UUID, request_id TEXT);",
  "ALTER TABLE exam ADD COLUMN IF NOT EXISTS assigned_to UUID;",
]);

test("UUID predicate casts cover fragments, aliases, CAST syntax, wrapped and reversed comparisons", () => {
  for (const sql of [
    "SELECT 1 FROM exam e WHERE e.id::text=$1",
    'SELECT 1 FROM exam AS e WHERE $1 = CAST("e"."id" AS TEXT)',
    "SELECT 1 FROM exam e WHERE (e.id)::text=$1",
    "SELECT 1 FROM exam e WHERE $1 = CAST((e.id) AS TEXT)",
    "AND COALESCE(assigned_to::text, '') IN ($1, $2)",
    "e.id::text = ANY($%d::text[])",
    "AND EXISTS (SELECT 1 FROM exam WHERE request_id::text=$1)",
    "SELECT 1 FROM audit a JOIN exam e ON e.request_id::text=a.request_id",
  ]) {
    assert.equal(uuidPredicateMatches("const query = " + JSON.stringify(sql), uuidColumns).size, 1, sql);
  }
});

test("projections, ordinary text fields, parameter casts and Go or SQL comments stay out of the UUID baseline", () => {
  const source = [
    "// Query with `WHERE id::text=$1`",
    '/* unused "AND e.id::text=$3" */',
    'const query = `SELECT id::text, id::text=$2 AS matches, request_id::text FROM audit',
    " WHERE id=$1::uuid AND $2::text=request_id AND request_id::text=$2",
    " AND uuid_send(id)::text=$3",
    " AND EXISTS (SELECT id::text FROM exam WHERE status::text='WHERE id::text=$1')",
    " /* OR id::text=$1 */ -- AND id::text = $9",
    " ORDER BY id::text`",
    "const update = `UPDATE exam SET status=id::text WHERE id=$1::uuid RETURNING id::text`",
  ].join("\n");
  assert.deepEqual([...uuidPredicateMatches(source, uuidColumns)], []);
});

test("UUID allowances apply only to the original file, SQL and occurrence count and shrink after repair", () => {
  const path = "exam/store.go";
  const old = 'const query = "WHERE e.id::text=$1"';
  const matches = uuidPredicateMatches(old, uuidColumns);
  const baseline = { [path]: Object.fromEntries(matches) };
  const check = (name, source) => checkUUIDPredicateDebt(new Map([[name, uuidPredicateMatches(source, uuidColumns)]]), baseline);
  assert.deepEqual(check(path, old.replace("::text=", "::text = ")), []);
  assert.match(check(path, old + "\n" + old).join("\n"), /2, allowed 1/);
  assert.match(check(path, old.replace("$1", "$2")).join("\n"), /allowed 0/);
  assert.match(check("exam/other.go", old).join("\n"), /other.go:.*allowed 0/);
  assert.match(check(path, old.replace("e.id::text=$1", "e.id=$1::uuid")).join("\n"), /reduce obsolete/);
});

const frontendDebt = {
  source_max_lines: 700,
  css_max_lines: 700,
  use_state_max_calls: 15,
  legacy_source_max_lines: {},
  legacy_css_max_lines: {},
  legacy_use_state_max_calls: {},
};

test("runtime scripts cannot source Windows, POSIX or computed lab paths", () => {
  for (const source of [
    String.raw`$path = Join-Path $root "lab\scripts\start.ps1"`,
    '$path = Join-Path -Path $root -ChildPath lab',
    'exec ../../lab/scripts/start.sh',
    'cd ../../lab',
    'cp lab/* /opt/eval',
    '$runtime = Join-Path $root "lab"',
    'COPY lab /opt/eval',
    'COPY --chown=10001 config lab /opt/eval/',
    'ADD ["lab", "/opt/eval"]',
    'COPY --chown=10001 \\' + '\n  lab /opt/eval/',
  ]) assert.match(labRuntimeViolation("infra/start.ps1", source), /references the lab/);
  assert.match(labRuntimeViolation("scripts/evals/replay.py", 'run("lab/scripts/replay.sh")'), /references the lab/);
  const taxonomyOutput = 'writeFileSync("lab/src/schemas/gradingTaxonomy.generated.js", generated)';
  assert.equal(labRuntimeViolation("scripts/sync-grading-contracts.mjs", taxonomyOutput), null);
  assert.match(labRuntimeViolation("scripts/launch-local.ps1", taxonomyOutput), /references the lab/);
  assert.equal(labRuntimeViolation("scripts/launch-local.ps1", "Join-Path $root 'infra/docker-compose'"), null);
  assert.equal(labRuntimeViolation("services/worker/loader.py", 'source = "grading-lab/model"'), null);
});

function runtimeFixture(t) {
  const tempParent = resolve(tmpdir());
  const fixture = mkdtempSync(join(tempParent, "architecture-runtime-"));
  t.after(() => {
    assert.equal(dirname(resolve(fixture)), tempParent);
    rmSync(fixture, { recursive: true, force: true });
  });
  execFileSync("git", ["init", "--quiet"], { cwd: fixture });
  return fixture;
}

test("runtime scan checks new files and dependency manifests across all production directories", (t) => {
  const fixture = runtimeFixture(t);
  const fixtures = {
    "scripts/replay.mjs": 'readFileSync("lab/config/example.json")',
    "scripts/start-worker": '#!/bin/sh\nexec ./lab/scripts/start.sh',
    "scripts/Deploy.psm1": '$config = Join-Path $root "lab/config.json"',
    "scripts/README.md": 'Offline experiments are under lab/evals.',
    "scripts/RELEASE_NOTES": 'Offline experiments are under lab/evals.',
    "infra/job/Dockerfile.local": 'COPY ["lab", "/opt/eval"]',
    "infra/job/Makefile": 'run:\n\t./lab/scripts/start.sh',
    "infra/job/worker.service": 'ExecStart=/srv/edugrade/lab/scripts/worker',
    "services/gateway/go.mod": 'replace example.test/experiments => ../../lab',
    "services/worker/requirements-local.txt": '-e ../../lab',
    "services/worker/tests/test_fixture.py": 'Path("../../lab/fixtures")',
    "lab/scripts/eval.mjs": 'readFileSync("lab/config/example.json")',
  };
  for (const [path, source] of Object.entries(fixtures)) {
    mkdirSync(dirname(join(fixture, path)), { recursive: true });
    writeFileSync(join(fixture, path), source);
  }
  execFileSync("git", ["add", "--", "services/gateway/go.mod"], { cwd: fixture });
  assert.deepEqual(checkRuntimeDependencyPaths(fixture).map((failure) => failure.split(" references ")[0]).sort(), [
    "infra/job/Dockerfile.local",
    "infra/job/Makefile",
    "infra/job/worker.service",
    "scripts/Deploy.psm1",
    "scripts/replay.mjs",
    "scripts/start-worker",
    "services/gateway/go.mod",
    "services/worker/requirements-local.txt",
  ]);
});

test("runtime scan detects aliases into the lab even if their target is absent", { skip: process.platform === "win32" }, (t) => {
  const fixture = runtimeFixture(t);
  for (const directory of ["scripts", "lab", "lab-assets"]) mkdirSync(join(fixture, directory));
  writeFileSync(join(fixture, "lab", "settings.json"), "{}");
  writeFileSync(join(fixture, "lab", "README.md"), "Offline experiments");
  writeFileSync(join(fixture, "lab-assets", "settings.json"), "{}");
  // 中转链接位于扫描目录外，只有解析生产链接的目标才能发现这条依赖。
  symlinkSync("lab/settings.json", join(fixture, "shared-settings.json"));
  symlinkSync("../shared-settings.json", join(fixture, "scripts", "settings.json"));
  symlinkSync("../lab/offline", join(fixture, "scripts", "offline"));
  symlinkSync("../lab/README.md", join(fixture, "scripts", "offline-notes.md"));
  symlinkSync("../lab-assets/settings.json", join(fixture, "scripts", "default-settings.json"));
  execFileSync("git", ["add", "--", "scripts/settings.json"], { cwd: fixture });

  assert.deepEqual(checkRuntimeDependencyPaths(fixture).map((failure) => failure.split(" references ")[0]).sort(), [
    "scripts/offline",
    "scripts/settings.json",
  ]);
});

test("module constructors must use capabilities instead of whole modules", () => {
  const source = `type IdentityModule struct {}
func NewGradingModule(identity *IdentityModule) *GradingModule { return nil }
`;
  assert.match(checkModuleBoundaries(source).join("\n"), /accepts \*IdentityModule/);
});

test("dependency structs reject HTTP handlers but permit application ports", () => {
  const bad = `type GradingDependencies struct {
  Image http.HandlerFunc
}`;
  const good = `type GradingDependencies struct {
  Image segment.CropImageReader
}`;
  assert.match(checkModuleBoundaries(bad).join("\n"), /http\.HandlerFunc/);
  assert.deepEqual(checkModuleBoundaries(good), []);
});

test("large Go interfaces remain an advisory signal", () => {
  const methods = Array.from({ length: 21 }, (_, index) => `  Method${index}() error`).join("\n");
  assert.equal(findLargeInterfaces(`type Store interface {\n${methods}\n}`, "store.go").length, 1);
});

test("audit fields use horizontal whitespace rather than absorbing unrelated blank lines", () => {
  const source = `type Dependencies struct {${"\n".repeat(20000)}  Audit\t auth.Store\n  audit auth.Store\n}`;
  assert.equal(countBroadAuthStoreConsumers([source]), 2);
});

test("broad audit store consumers cannot grow beyond the debt budget", () => {
  const source = `type Handler struct {
  audit auth.Store
}
func NewHandler(audit auth.Store) {}
type Dependencies struct { Audit auth.Store }
`;
  assert.equal(countBroadAuthStoreConsumers([source]), 2);
  assert.ok(MAX_BROAD_AUTH_STORE_CONSUMERS < 20);
});

test("store fields are counted by type regardless of name, embedding or layout", () => {
  const source = `type Dependencies struct {
  Audits auth.Store
  renamed *auth.Store
  First, Second auth.Store
  auth.Store
  Narrow auth.AuditRepository
  // False auth.Store
  Label string \`json:"auth.Store"\`
}
type Inline struct { Other auth.Store; Narrow auth.AuditRepository }
func New(audit auth.Store) {}
/* type Ignored struct { Fake auth.Store } */`;
  assert.equal(countBroadAuthStoreConsumers([source]), 6);
});

test("frontend debt allows reductions but rejects new giants and growth", () => {
  const debt = {
    ...frontendDebt,
    legacy_source_max_lines: { "old/Page.tsx": 900 },
    legacy_css_max_lines: { "src/styles.css": 29 },
  };
  const source = (lines) => "line\n".repeat(lines);
  const current = [
    { path: "old/Page.tsx", source: source(800) },
    { path: "new/Page.tsx", source: source(700) },
    { path: "src/styles.css", source: source(28) },
  ];
  assert.deepEqual(checkFrontendDebt(current, debt), []);
  assert.deepEqual(checkFrontendDebt([
    { path: "old/Page.tsx", source: source(901) },
    { path: "new/Page.tsx", source: source(701) },
    { path: "src/styles.css", source: source(30) },
  ], debt), [
    "old/Page.tsx: grew to 901 source lines; debt budget is 900",
    "new/Page.tsx: 701 source lines; maximum is 700",
    "src/styles.css: grew to 30 stylesheet lines; debt budget is 29",
  ]);
  assert.match(checkFrontendDebt([
    { path: "old/Page.tsx", source: source(700) },
    { path: "src/styles.css", source: source(29) },
  ], debt).join("\n"), /remove its obsolete frontend debt entry/);
  assert.match(checkFrontendDebt([
    ...current,
    { path: "src/styles/features/new.css", source: source(701) },
  ], debt).join("\n"), /701 stylesheet lines; maximum is 700/);
});

test("the production scan covers every app and skips only tests and known test helpers", (t) => {
  const projectRoot = mkdtempSync(join(tmpdir(), "architecture-boundaries-"));
  t.after(() => rmSync(projectRoot, { recursive: true, force: true }));
  const productionFiles = [
    "apps/desktop-client/src/components/MockBadge.tsx",
    "apps/example/src/model.ts",
    "apps/student-portal/src/styles/deep/feature.module.css",
    "apps/web-admin/src/pages/NewPage.tsx",
  ];
  const otherFiles = [
    "apps/desktop-client/src/components/MockBadge.behavior.spec.ts",
    "apps/student-portal/src/styles/deep/feature.test.css",
    "apps/student-portal/src/test/setup.ts",
    "apps/web-admin/src/components/Related.test.tsx",
    "apps/web-admin/src/features/answer-sheet-template/testing/Fixture.ts",
    "apps/web-admin/src/test-utils/legacy.tsx",
    "apps/web-admin/other/outside.ts",
    "apps/web-admin/src/example.js",
  ];
  for (const file of [...productionFiles, ...otherFiles]) {
    const path = join(projectRoot, file);
    mkdirSync(dirname(path), { recursive: true });
    writeFileSync(path, "// filler\n".repeat(701));
  }
  mkdirSync(join(projectRoot, "apps", "shell-only"));

  const sources = frontendSources(projectRoot);
  assert.deepEqual(sources.map(({ path }) => path), productionFiles);
  assert.equal(checkFrontendDebt(sources, frontendDebt).length, productionFiles.length);
});

function webAdminBoundaryFixture(t, modules) {
  const tempParent = resolve(tmpdir());
  const projectRoot = mkdtempSync(join(tempParent, "architecture-web-cycle-"));
  t.after(() => {
    assert.equal(dirname(resolve(projectRoot)), tempParent);
    rmSync(projectRoot, { recursive: true, force: true });
  });
  const app = join(projectRoot, "apps", "web-admin");
  mkdirSync(app, { recursive: true });
  writeFileSync(join(app, "tsconfig.json"), JSON.stringify({
    compilerOptions: { module: "ESNext", moduleResolution: "Bundler", paths: { "@src/*": ["./src/*"] } },
    include: ["src"],
  }));
  for (const [name, source] of Object.entries(modules)) {
    const file = join(app, "src", name);
    mkdirSync(dirname(file), { recursive: true });
    writeFileSync(file, source);
  }
  return checkWebAdminImportBoundaries(frontendSources(projectRoot), projectRoot);
}

test("Web Admin import cycles ignore type-only declarations and deferred dynamic imports", (t) => {
  // 每条被忽略的边都有静态返回边。若误把类型或按需加载计入图，当前无环结构就会被报错。
  const failures = webAdminBoundaryFixture(t, {
    "app.tsx": `import { value } from "@src/values";
import type { Plain } from "./types";
import { type Inline } from "./types";
export type { Plain } from "./types";
export { type Inline } from "./types";
export const entry = value;
export const load = () => import("./deferred");`,
    "values/index.ts": 'export { value } from "./leaf.js";',
    "values/leaf.ts": "export const value = 1;",
    "types.ts": 'import { entry } from "./app"; export const read = () => entry; export type Plain = typeof entry; export type Inline = Plain;',
    "deferred.ts": 'export { entry } from "./app";',
  });
  assert.deepEqual(failures, []);
});

test("Web Admin import cycles report the runtime chain through a paths alias and barrel", (t) => {
  const failures = webAdminBoundaryFixture(t, {
    "app.ts": 'import { type Service, run } from "@src/services"; export const app = () => run();',
    "services/index.ts": 'export { type Service, run } from "./run.js";',
    "services/run.ts": 'export { app as run } from "../app"; export type Service = object;',
  });
  assert.deepEqual(failures, [
    "Web Admin static import cycle: apps/web-admin/src/app.ts -> apps/web-admin/src/services/index.ts -> apps/web-admin/src/services/run.ts -> apps/web-admin/src/app.ts",
  ]);
});

test("Web Admin feature pairs reject reciprocal runtime imports through distinct files", (t) => {
  const failures = webAdminBoundaryFixture(t, {
    "features/grading/entry.ts": 'export { drawer } from "../calibration/drawer";',
    "features/grading/helper.ts": "export const helper = 1;",
    "features/calibration/drawer.ts": 'import { helper } from "@src/features/grading/helper"; export const drawer = helper;',
    "features/onboarding/entry.ts": 'export { createSchool } from "../platform/form";',
    "features/onboarding/data.ts": "export type Setup = unknown;",
    "features/platform/form.ts": 'import type { Setup } from "../onboarding/data"; export const createSchool = (data: Setup) => data;',
  });
  assert.deepEqual(failures, [
    "Web Admin reciprocal feature imports: apps/web-admin/src/features/grading/entry.ts -> apps/web-admin/src/features/calibration/drawer.ts; apps/web-admin/src/features/calibration/drawer.ts -> apps/web-admin/src/features/grading/helper.ts",
  ]);
});

test("Web Admin pages keep route entries and common presentation free of feature dependencies", (t) => {
  const failures = webAdminBoundaryFixture(t, {
    "pages/ExamplePage.tsx": 'export { Example, type Value } from "../features/example/entry";',
    "pages/ModulePage.tsx": 'export const ModulePage = () => null;',
    "features/example/entry.ts": 'import { Title } from "../../components/common/Title"; export const Example = Title; export type Value = string;',
    "components/common/Title.tsx": 'export const Title = () => <h1 />;',
    "router/routes.ts": 'export const load = () => import("../pages/ExamplePage");',
  });
  assert.deepEqual(failures, []);
});

test("Web Admin ownership rejects misplaced implementation and reverse directory edges", (t) => {
  const failures = webAdminBoundaryFixture(t, {
    "components/LegacyView.tsx": "export const LegacyView = () => null;",
    "components/common/Widget.tsx": 'export const lazyFeature = () => import("@src/features/example/entry");',
    "features/example/entry.ts": 'export type View = import("@src/pages/ExamplePage").View;',
    "pages/ExamplePage.tsx": "export const Example = () => null; export type View = unknown;",
    "pages/example.css": ".demo { display: none; }",
  });
  assert.deepEqual(failures, [
    "apps/web-admin/src/components/LegacyView.tsx: Web Admin components belong in components/common or their owning feature",
    "apps/web-admin/src/pages/ExamplePage.tsx: Web Admin pages must only re-export their owning feature",
    "apps/web-admin/src/pages/example.css: Web Admin pages must only re-export their owning feature",
    "Web Admin directory import: apps/web-admin/src/components/common/Widget.tsx -> apps/web-admin/src/features/example/entry.ts",
    "Web Admin directory import: apps/web-admin/src/features/example/entry.ts -> apps/web-admin/src/pages/ExamplePage.tsx",
  ]);
});

test("state debt counts React calls across alias, JSX and multiline generic syntax", () => {
  const path = "apps/web-admin/src/components/Workspace.tsx";
  const source = `import React, { useState as state } from "react";
import * as hooks from "react";
import { useState } from "./not-react";

export function Workspace() {
  // state(0)
  const label = "React.useState(false)";
  useState(0);
  ${"state(0);\n".repeat(12)}
  state<
    Map<string, { update: () => string }>
  >();
  React.useState(label);
  hooks["useState"](0);
  return <span>state(0)</span>;
}`;
  assert.deepEqual(checkFrontendDebt([{ path, source }], frontendDebt), []);
  assert.deepEqual(checkFrontendDebt([{ path, source: `${source}\nstate(0);` }], frontendDebt), [
    `${path}: 16 useState calls; maximum is 15`,
  ]);
});

test("frozen state debt rejects growth and requires removing obsolete or missing entries", () => {
  const path = "apps/desktop-client/src/components/useWorkspace.ts";
  const debt = {
    ...frontendDebt,
    legacy_use_state_max_calls: { [path]: 18 },
  };
  const sources = (count) => [{
    path,
    source: `import { useState } from "react";\n${"useState(0);\n".repeat(count)}`,
  }];
  assert.deepEqual(checkFrontendDebt(sources(17), debt), []);
  assert.deepEqual(checkFrontendDebt(sources(18), debt), []);
  assert.deepEqual(checkFrontendDebt(sources(19), debt), [
    `${path}: grew to 19 useState calls; debt budget is 18`,
  ]);
  assert.deepEqual(checkFrontendDebt(sources(15), debt), [
    `${path}: now has 15 useState calls; remove its obsolete frontend debt entry`,
  ]);
  assert.deepEqual(checkFrontendDebt([], debt), [
    `${path}: frontend debt entry has no matching production file`,
  ]);
});

test("invalid thresholds and entries cannot disable a frontend budget", () => {
  const path = "apps/web-admin/src/pages/Example.tsx";
  assert.deepEqual(checkFrontendDebt([], {
    ...frontendDebt,
    css_max_lines: undefined,
    legacy_source_max_lines: [],
    legacy_use_state_max_calls: { [path]: "unlimited" },
  }), [
    "frontend debt: legacy_source_max_lines must map file paths to budgets",
    "frontend debt: css_max_lines must be a positive integer",
    `${path}: legacy_use_state_max_calls budget must be a positive integer`,
  ]);
});
