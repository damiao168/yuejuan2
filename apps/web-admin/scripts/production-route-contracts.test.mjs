import assert from "node:assert/strict";
import { readFileSync, readdirSync } from "node:fs";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import test from "node:test";
import { appealEndpointFailures, movedProductionRouteFailures, personalGradingQueueFailures } from "./production-route-contracts.mjs";

const root = resolve(dirname(fileURLToPath(import.meta.url)), "..");
const read = (path) => readFileSync(join(root, path), "utf8");
function sourceFiles(directory) {
  return readdirSync(join(root, directory), { withFileTypes: true }).flatMap((entry) => {
    const path = join(directory, entry.name);
    return entry.isDirectory() ? sourceFiles(path) : /\.(ts|tsx)$/.test(entry.name) && !/\.(test|spec)\./.test(entry.name) ? [read(path)] : [];
  });
}
const source = {
  routes: read("src/router/routes.tsx"), appLayout: read("src/router/layout/AppLayout.tsx"),
  layoutPresentation: read("src/router/layout/appLayoutPresentation.tsx"), appShell: read("src/AppShell.tsx"),
  appRouter: read("src/router/appRouter.tsx"), dashboardRoute: read("src/router/dashboardRoute.tsx"),
  examListRoute: read("src/router/examListRoute.tsx"),
  authenticatedRouteContent: read("src/router/AuthenticatedRouteContent.tsx"),
  routeStaging: read("src/router/RouteContent.tsx"),
  pageRendering: read("src/router/pageRendering.tsx"), examManagement: read("src/features/exams/management/ExamManagementPage.tsx"),
  managementOverview: read("src/features/exams/management/ManagementExamOverviewPage.tsx"),
  gradingFeature: sourceFiles("src/features/grading/workbench").join("\n")
};

test("the split production modules retain their connected contracts", () => {
  assert.deepEqual(movedProductionRouteFailures(source), []);
});

const appealApi = read("src/api/appeals.ts");
const sdkClient = read("../../packages/sdk/src/generated/client.ts");
test("appeal assignment and teacher recommendation use the matching SDK endpoints", () => {
  assert.deepEqual(appealEndpointFailures(appealApi, sdkClient), []);
});

// 只破坏一个方法，另一条路径仍留在源码里，防止门禁退回全文件查找。
for (const [name, suffix] of [["assignAppeal", "assign"], ["submitAppealRecommendation", "recommendation"]]) {
  const path = `/api/v1/appeals/{id}/${suffix}`;
  const reject = (api, sdk) => assert.deepEqual(appealEndpointFailures(api, sdk), [`Appeal API client must connect ${name} to POST ${path}.`]);
  test(`rejects a disconnected ${name} wrapper`, () => {
    reject(appealApi.replace(`return generatedApi.${name}(`, "return generatedApi.reviewAppeal("), sdkClient);
  });
  test(`rejects missing SDK method for ${name}`, () => {
    reject(appealApi, sdkClient.replace(`${name}(args:`, "missingOperation(args:"));
  });
  test(`rejects an incorrect SDK path for ${name}`, () => {
    reject(appealApi, sdkClient.replace(path, "/api/v1/appeals/{id}/review"));
  });
  test(`rejects an incorrect SDK HTTP method for ${name}`, () => {
    const start = sdkClient.indexOf(path);
    reject(appealApi, sdkClient.slice(0, start) + sdkClient.slice(start).replace('method: "POST"', 'method: "GET"'));
  });
}

// 每次破坏一处真实接线，验证修正文件归属后门禁仍会失败，而非仅因找到组件名就放行。
const mutations = [
  ["route-only application rendering", "pageRendering", "renderAppRouteContent(params: Readonly<AppRouteParams>)", "renderAppRouteContent(params: Readonly<AppRouteParams>, user: SessionUser)", "only route parameters"],
  ["route-only workspace rendering", "pageRendering", ": Readonly<ExamWorkspaceRouteParams>): ReactNode", ": Readonly<ExamWorkspaceRouteParams>, readOnly: boolean): ReactNode", "only route parameters"],
  ["experience switching", "layoutPresentation", "onExperienceChange(value as ProductExperience)", "onNavigate('/dashboard')", "explicit mixed-role switching"],
  ["workspace deep-link permission", "pageRendering", "!hasExamWorkspaceSectionAccess(experience, examWorkspace.section)", "false", "navigation and deep links"],
  ["administrator grading branch", "pageRendering", 'if (experience === "admin") return <AdminGradingOperationsPage', 'if (false) return <AdminGradingOperationsPage', "exam-level operations"],
  ["mobile drawer trigger", "layoutPresentation", "onClick={onOpenNavigation}", "onClick={() => undefined}", "navigation drawer"],
  ["teacher original image permission", "pageRendering", "canViewOriginalImage={false}", "canViewOriginalImage={true}", "original answer-sheet image"],
  ["original image retention", "gradingFeature", /originalImageUrl:\s*(?:scope\.)?allowOriginalImage\s*\?\s*artifact\.original_image_url\s*:\s*undefined/, "originalImageUrl: artifact.original_image_url", "original answer-sheet image"],
  ["original image download permission", "gradingFeature", ': canViewOriginalImage ? context.originalImageUrl ?? "" : "";', ': context.originalImageUrl ?? "";', "original answer-sheet image"],
  ["empty preview download guard", "gradingFeature", "if (!previewTaskId || !imagePath)", "if (!previewTaskId)", "original answer-sheet image"],
  ["original image selector permission", "gradingFeature", '...(canViewOriginalImage ? [{ label: "原图", value: "original" as const }] : [])', '...([{ label: "原图", value: "original" as const }])', "original answer-sheet image"],
  ["eager page import", "pageRendering", "import { lazy, type ReactNode }", 'import { GradingWorkbenchPage as EagerPage } from "../pages/GradingWorkbenchPage";\nimport { lazy, type ReactNode }', "loaded on demand"],
  ["authenticated outlet", "appShell", "<Outlet />", "<UnconnectedRouteContent />", "loaded on demand"],
  ["dashboard leaf component", "appRouter", "component: AuthenticatedRouteMatch,", "component: UnconnectedRouteContent,", "loaded on demand"],
  ["exam list leaf renderer", "appRouter", '"/exams", context.routeSession.user, renderExamList', '"/exams", context.routeSession.user, disconnectedRenderer', "lazy canonical child route"],
  ["lazy exam list module", "examListRoute", 'import { lazy } from "react";', 'import { ExamManagementPage as EagerPage } from "../pages/ExamManagementPage";\nimport { lazy } from "react";', "lazy canonical child route"],
  ["matched page handoff", "authenticatedRouteContent", "select: match => match.context.pageRenderer", "select: () => undefined", "loaded on demand"],
  ["staged route content", "authenticatedRouteContent", /\{content\}\s*<\/RouteContent>/, "{null}</RouteContent>", "loaded on demand"],
  ["staging scope identity", "routeStaging", "<StagedRouteContent key={scopeKey}", "<StagedRouteContent key=\"global\"", "loaded on demand"],
  ["page inside suspense boundary", "routeStaging", "{slot.children}", "{null}", "loaded on demand"]
];
for (const [name, key, before, after, message] of mutations) {
  test(`rejects removal of ${name}`, () => {
    const changed = source[key].replace(before, after);
    assert.notEqual(changed, source[key], "Fixture mutation must touch the actual implementation.");
    assert.ok(movedProductionRouteFailures({ ...source, [key]: changed }).some((failure) => failure.includes(message)));
  });
}

test("rejects adding generic score publication to the management list", () => {
  assert.ok(movedProductionRouteFailures({ ...source, examManagement: `${source.examManagement}\nupdateExamStatus('exam', 'published', 1);` })
    .some((failure) => failure.includes("score-release workflows")));
});

const queueSources = {
  grading: read("src/features/grading/workbench/GradingWorkbench.tsx"),
  gradingQueue: read("src/features/grading/workbench/hooks/useGradingQueue.ts"),
  gradingQueuePages: read("src/features/grading/workbench/hooks/useGradingQueuePages.ts"),
};
test("split queue pages preserve personal scope and complete reviewer progress", () => {
  assert.deepEqual(personalGradingQueueFailures(queueSources), []);
});
for (const [name, key, before, after] of [
  ["personal assignment", "gradingQueue", "assigned_to: currentUserId", "assigned_to: undefined"],
  ["scope forwarding", "gradingQueue", /filterQuery, scopeQuery\s*\}\);/, "filterQuery\n    });"],
  ["pagination scope", "gradingQueuePages", "listReviewTasks({ ...filterQuery, limit: 50, cursor })", "listReviewTasks({ limit: 50, cursor })"],
  ["complete progress scope", "gradingQueuePages", /listReviewTasks\(\{ \.\.\.scopeQuery, limit: 1 \}\)/g, "listReviewTasks({ ...filterQuery, limit: 1 })"],
]) {
  test(`rejects removal of queue ${name}`, () => {
    const changed = queueSources[key].replace(before, after);
    assert.notEqual(changed, queueSources[key], "Fixture mutation must touch the actual implementation.");
    assert.ok(personalGradingQueueFailures({ ...queueSources, [key]: changed }).length > 0);
  });
}
