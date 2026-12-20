import ts from "typescript";

function functionDeclaration(source, name) {
  const file = ts.createSourceFile("contract.tsx", source, ts.ScriptTarget.Latest, true, ts.ScriptKind.TSX);
  return file.statements.find((node) => ts.isFunctionDeclaration(node) && node.name?.text === name);
}

function functionSource(source, name) {
  return functionDeclaration(source, name)?.getText() ?? "";
}

// 路由工厂从各自的上下文取得会话和工作台状态。检查它实际返回的函数，防止重新透传非路由参数。
function routeRenderer(source, hookName, name, paramsType) {
  const hook = functionDeclaration(source, hookName);
  const renderer = hook?.body?.statements.find(ts.isReturnStatement)?.expression;
  if (!renderer || !ts.isFunctionExpression(renderer) || renderer.name?.text !== name
    || renderer.parameters.length !== 1 || renderer.parameters[0].type?.getText() !== `Readonly<${paramsType}>`) return "";
  return renderer.getText();
}

function returnedCall(declaration, target) {
  const call = declaration?.body?.statements.find(ts.isReturnStatement)?.expression;
  return call && ts.isCallExpression(call) && call.expression.getText() === target ? call : undefined;
}

function objectField(object, name) {
  if (!object || !ts.isObjectLiteralExpression(object)) return undefined;
  return object.properties.find((property) => ts.isPropertyAssignment(property) && property.name.getText() === name)?.initializer;
}

// 申诉包装函数已使用 SDK。按同名方法核对实际返回的请求，避免其他接口的路径或 POST 字样误通过。
export function appealEndpointFailures(appealApi, sdkClient) {
  const api = ts.createSourceFile("appeals.ts", appealApi, ts.ScriptTarget.Latest, true);
  const sdk = ts.createSourceFile("client.ts", sdkClient, ts.ScriptTarget.Latest, true);
  const exported = (node) => node.modifiers?.some((modifier) => modifier.kind === ts.SyntaxKind.ExportKeyword);
  const client = sdk.statements.find((node) => ts.isClassDeclaration(node) && node.name?.text === "EduGradeApi" && exported(node));
  const importsClient = api.statements.filter(ts.isImportDeclaration).some((node) => {
    const bindings = node.importClause?.namedBindings;
    return node.moduleSpecifier.text === "@edugrade/sdk" && !node.importClause?.isTypeOnly
      && bindings && ts.isNamedImports(bindings) && bindings.elements.some((element) => !element.isTypeOnly && element.getText() === "EduGradeApi");
  });
  const usesClient = api.statements.filter(ts.isVariableStatement).some((node) =>
    node.declarationList.declarations.some((declaration) => declaration.name.getText() === "generatedApi"
      && declaration.initializer?.getText() === "new EduGradeApi(apiClient)"));
  const failures = [];
  for (const [name, suffix] of [["assignAppeal", "assign"], ["submitAppealRecommendation", "recommendation"]]) {
    const wrapper = api.statements.find((node) => ts.isFunctionDeclaration(node) && node.name?.text === name && exported(node));
    const forward = returnedCall(wrapper, `generatedApi.${name}`);
    const method = client?.members.find((member) => ts.isMethodDeclaration(member) && member.name.getText() === name);
    const path = method?.body?.statements.filter(ts.isVariableStatement).flatMap((statement) => [...statement.declarationList.declarations])
      .find((declaration) => declaration.name.getText() === "requestPath")?.initializer;
    const request = returnedCall(method, "this.transport.request");
    const verb = objectField(request?.arguments[1], "method");
    const endpoint = `/api/v1/appeals/{id}/${suffix}`;
    if (!(importsClient && usesClient && objectField(forward?.arguments[0], "path")?.getText().replace(/\s/g, "") === "{id}"
      && path && ts.isCallExpression(path) && path.expression.getText() === "fillPath"
      && path.arguments.length === 2 && ts.isStringLiteral(path.arguments[0]) && path.arguments[0].text === endpoint && path.arguments[1].getText() === "args.path"
      && request?.arguments[0]?.getText() === "requestPath" && verb && ts.isStringLiteral(verb) && verb.text === "POST")) {
      failures.push(`Appeal API client must connect ${name} to POST ${endpoint}.`);
    }
  }
  return failures;
}

function hasStagedSuspense(source) {
  const routeStage = functionDeclaration(source, "RouteStage");
  function containsPage(child) {
    if (ts.isJsxExpression(child)) return child.expression?.getText() === "slot.children";
    return (ts.isJsxElement(child) || ts.isJsxFragment(child)) && child.children.some(containsPage);
  }
  function visit(node) {
    // 页面必须处于 Suspense 的子树中；fallback 的 JSX 只负责等待状态。
    if (ts.isJsxElement(node) && node.openingElement.tagName.getText() === "Suspense" && node.children.some(containsPage)) return true;
    return ts.forEachChild(node, visit);
  }
  return Boolean(routeStage && visit(routeStage));
}

function deferredPages(source) {
  const file = ts.createSourceFile("pages.tsx", source, ts.ScriptTarget.Latest, true, ts.ScriptKind.TSX);
  const pages = file.statements.filter(ts.isVariableStatement).flatMap((node) => [...node.declarationList.declarations])
    .filter((node) => ts.isIdentifier(node.name) && node.name.text.endsWith("Page"));
  const eagerPageImport = file.statements.filter(ts.isImportDeclaration).some((node) =>
    node.importClause?.phaseModifier !== ts.SyntaxKind.TypeKeyword && ts.isStringLiteral(node.moduleSpecifier) && /\/pages\/.*Page$/.test(node.moduleSpecifier.text));
  return !eagerPageImport && pages.length > 0 && pages.every((node) => node.initializer
    && ts.isCallExpression(node.initializer) && node.initializer.expression.getText(file) === "lazy"
    && /import\(/.test(node.initializer.getText(file)));
}

// 拆分后的约束检查执行规则所在模块以及调用接线，不能只在旧父组件中搜索同名文字。
// 这些静态门禁补充行为测试，不能替代服务端鉴权或证明任意写法都安全。
export function movedProductionRouteFailures({ routes, appLayout, layoutPresentation, appShell, appRouter, authenticatedRouteContent, routeStaging, pageRendering, dashboardRoute, examListRoute, examManagement, managementOverview, gradingFeature }) {
  const failures = [];
  const check = (condition, message) => { if (!condition) failures.push(message); };
  const routeContent = routeRenderer(pageRendering, "useAppRouteRenderer", "renderAppRouteContent", "AppRouteParams");
  const grading = functionSource(pageRendering, "renderGrading");
  const workspaceModule = routeRenderer(pageRendering, "useExamWorkspaceRenderer", "renderExamWorkspaceModule", "ExamWorkspaceRouteParams");
  check(routeContent && workspaceModule, "Route renderers must accept only route parameters.");
  const answerViewer = functionSource(gradingFeature, "useAnswerViewer");
  check(/experienceLabel\(experience\)/.test(layoutPresentation)
    && /onExperienceChange\(value as ProductExperience\)/.test(layoutPresentation)
    && /<ShellNavigation[\s\S]*?onExperienceChange=\{onExperienceChange\}/.test(appLayout)
    && /<ShellTopbar[\s\S]*?experience=\{experience\}/.test(appLayout),
  "AppLayout must identify the current product end and support explicit mixed-role switching.");
  check(/teacher:\s*\[\]/.test(routes)
    && /if \(examWorkspace && !hasExamWorkspaceSectionAccess\(experience, examWorkspace.section\)\)\s*\{\s*return <ForbiddenState/.test(routeContent),
  "Teacher identities must remain outside administrator exam workspaces for navigation and deep links.");
  check(/if \(experience === "admin"\) return <AdminGradingOperationsPage/.test(grading)
    && /return <GradingWorkbenchPage[\s\S]*?canManageTasks=\{false\}/.test(grading),
  "Administrator grading navigation must open exam-level operations instead of the personal workbench.");
  check(/<Drawer[\s\S]*?open=\{navigationOpen\}/.test(appLayout)
    && /<ShellTopbar[\s\S]*?onOpenNavigation=\{\(\) => setNavigationOpen\(true\)\}/.test(appLayout)
    && /mobile-nav-button[\s\S]*?onClick=\{onOpenNavigation\}/.test(layoutPresentation),
  "Compact viewports must use a navigation drawer.");
  check(/function loadTaskContext\(/.test(gradingFeature)
    && /originalImageUrl:\s*(?:scope\.)?allowOriginalImage\s*\?\s*artifact\.original_image_url\s*:\s*undefined/.test(gradingFeature)
    && /canViewOriginalImage=\{false\}/.test(grading)
    && /canViewOriginalImage=\{experience === "admin"\}/.test(workspaceModule)
    // 预览先按权限生成路径，再拒绝空路径；门禁同时核对两步，不能只依赖原图选择器隐藏。
    && /const imagePath =[\s\S]*?: canViewOriginalImage \? context\.originalImageUrl \?\? "" : ""/.test(answerViewer)
    && /if \(!previewTaskId \|\| !imagePath\) \{[\s\S]*?return;/.test(answerViewer)
    && /downloadReviewWorkspaceImage\(imagePath\)/.test(answerViewer)
    && /\.\.\.\(canViewOriginalImage\s*\?\s*\[\{[^}]*value:\s*"original"[^}]*\}\]\s*:\s*\[\]\)/.test(gradingFeature),
  "Teacher grading must neither retain nor request the original answer-sheet image.");
  // 当前列表不提供通用阶段变更，已发布是筛选值；不能为满足旧 nextStatus 规则重新添写入口。
  check(!/\bupdateExamStatus\s*\(|\bpublishScores?\s*\(|status:\s*["']published["']/.test(`${examManagement}\n${managementOverview}`),
  "Management exam lists must not bypass score-release workflows through generic status actions.");
  check(deferredPages(pageRendering)
    && deferredPages(dashboardRoute)
    && /<AuthProvider\b[^>]*>[\s\S]*?<AppRouteParamsContext\.Provider\b[^>]*>\s*<Outlet\s*\/>\s*<\/AppRouteParamsContext\.Provider>[\s\S]*?<\/AuthProvider>/.test(appShell)
    && /const dashboardRoute = createRoute\(\{[\s\S]*?component: AuthenticatedRouteMatch,[\s\S]*?beforeLoad: [\s\S]*?pageRenderer: prepareCanonicalPageRenderer\([^\n]*"\/dashboard"[^\n]*renderDashboard\)/.test(appRouter)
    && /useMatch\([\s\S]*?match\.context\.pageRenderer/.test(authenticatedRouteContent)
    && /<AuthenticatedRouteContent\s+\{\.\.\.params\}\s+renderPage=\{renderPage\}/.test(authenticatedRouteContent)
    && /const renderAppRouteContent = useAppRouteRenderer\(renderPage\)/.test(authenticatedRouteContent)
    && /const content = renderAppRouteContent\(params\)/.test(authenticatedRouteContent)
    && /if \(matchedPage\) return matchedPage\(params, user\)/.test(routeContent)
    && /<RouteContent\b[\s\S]*?>\s*\{content\}\s*<\/RouteContent>/.test(authenticatedRouteContent)
    && /<StagedRouteContent key=\{scopeKey\} \{\.\.\.props\}/.test(routeStaging)
    && /<RouteStage[\s\S]*?slot=\{slot\}/.test(routeStaging)
    && hasStagedSuspense(routeStaging),
  "Production pages must be loaded on demand.");
  check(deferredPages(examListRoute)
    && /const examListRoute = createRoute\(\{[\s\S]*?path: "\/\$experience\/exams",[\s\S]*?component: AuthenticatedRouteMatch,[\s\S]*?beforeLoad: [\s\S]*?pageRenderer: prepareCanonicalPageRenderer\([^\n]*"\/exams"[^\n]*renderExamList\)/.test(appRouter),
  "The exam list must use a lazy canonical child route.");
  return failures;
}

// 筛选作用域仍在父 hook 构造；分页和汇总迁移到子 hook 后，两端接线都必须检查。
export function personalGradingQueueFailures({ grading, gradingQueue, gradingQueuePages }) {
  const failures = [];
  const scopeQuery = /const scopeQuery[\s\S]*?\n {2}\}\), \[[^\n]+\]\);/.exec(gradingQueue)?.[0] ?? "";
  const initial = gradingQueuePages.split("const loadTasks = useCallback")[1]?.split("const loadMoreTasks = useCallback")[0] ?? "";
  const pagination = gradingQueuePages.split("const loadMoreTasks = useCallback")[1]?.split("const refreshTaskAggregate = useCallback")[0] ?? "";
  const aggregate = gradingQueuePages.split("const refreshTaskAggregate = useCallback")[1] ?? "";
  const filteredRequest = /listReviewTasks\(\{\s*\.\.\.filterQuery,/;
  const scopedRequest = /listReviewTasks\(\{\s*\.\.\.scopeQuery,\s*limit:\s*1\s*\}\)/;
  if (!(/useGradingQueue/.test(grading)
    && /personalScope\s*\|\|\s*\(canManageTasks\s*&&\s*canWork\s*&&\s*queueScope\s*===\s*"mine"\)/.test(scopeQuery)
    && /assigned_to:\s*currentUserId/.test(scopeQuery)
    && /const filterQuery[\s\S]*?\.\.\.scopeQuery/.test(gradingQueue)
    && /useGradingQueuePages\(\{[\s\S]*?filterQuery, scopeQuery\s*\}\)/.test(gradingQueue)
    && [initial, pagination, aggregate].every((source) => filteredRequest.test(source))
    && [initial, aggregate].every((source) => scopedRequest.test(source)))) {
    failures.push("Teacher grading must enforce personal task scope in initial load, pagination, and aggregate refresh.");
  }
  const reviewerProgress = /const reviewerProgress[\s\S]*?\n {2}\}, \[[^\n]+\]\);/.exec(gradingQueue)?.[0] ?? "";
  if (!(/taskAggregate\?\.reviewers/.test(reviewerProgress)
    && /setTaskAggregate\(progress\.aggregate \?\? null\)/.test(initial)
    && scopedRequest.test(initial) && scopedRequest.test(aggregate)
    && !/filteredTasks/.test(reviewerProgress))) {
    failures.push("Reviewer progress must use the complete server-side task aggregate, independent of the current queue filter.");
  }
  return failures;
}
