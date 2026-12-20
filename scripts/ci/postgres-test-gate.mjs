import fs from "node:fs";
import path from "node:path";

export const moduleName = "edugrade-enterprise/services/api-gateway";

const databaseCommandPackages = ["cmd/db-migrate", "cmd/reliability-repair"];

const serverTestPrefix = `${moduleName}/internal/server.`;
// 这是点名复测允许启用模板并行的名单。全包执行时，由各用例显式调用已迁移数据库夹具。
const frozenServerTests = new Set([
  "TestE2EPostgresQuestionBank",
  "TestE2EPostgresQuestionBankFrozenImport",
  "TestE2EPostgresQuestionBankMetadataACLSearch",
  "TestE2EPostgresQuestionBankPublication",
  "TestE2EPostgresQuestionBankSearchCursor",
  "TestCoreWorkflowE2EWithPostgresTestDatabase",
  "TestExamArchiveCommandsE2EWithPostgresTestDatabase",
  "TestPostgresEvidenceHistoryUsesFrozenGroupedMember",
  // 仅在各自随机库写入。导出使用独立存储桶，受限运行角色按用例创建和清理。
  "TestPostgresAsyncAuditExportThroughAuthenticatedRoutes",
  "TestPostgresAsyncPrintPackageFollowsLiveLedger",
  "TestScoringCommandRecoveryWithPostgresTestDatabase",
  "TestSubjectiveCommandRecoveryWithPostgresTestDatabase",
  "TestStory060RosterReconciliationAndAbsenceE2EWithPostgresTestDatabase",
  "TestExamRosterFreezeBlocksUpdateAndDirectMutationE2EWithPostgresTestDatabase",
  "TestStory060FiveHundredStudentRosterScaleE2EWithPostgresTestDatabase",
  "TestCaptureCollectionCompletionWithPostgresTestDatabase",
  "TestPostgresCapturePagesCursorKeepsVisibleRowsAndScope",
  "TestPostgresScanProgressAndBoundedBatchSubmissions",
  "TestStory060CaptureRecoveryE2EWithPostgresTestDatabase",
  "TestStory060StudentSheetIdentityE2EWithPostgresTestDatabase",
  "TestStory060MultiPageInsertionMissingPageAndPrintPackageE2EWithPostgresTestDatabase",
  "TestStory060ProvisioningWithPostgresIsScopedAndIdempotent",
  // Worker 用例只写各自的克隆库。涉及 RLS 的用例另建随机登录角色，关闭连接后清理角色。
  "TestCaptureFileWorkerCompletionReplaysOriginalLease",
  "TestImageQualityWorkerClaimsShareActivationAndLease",
  "TestImageQualityResultReceiptWithPostgres",
  "TestWorkerRuntimeReliabilityWithPostgresTestDatabase",
  "TestPostgresWorkerExhaustionRecoversBusinessSources",
]);

function usesFrozenTemplate(key) {
  if (!key.startsWith(serverTestPrefix)) return false;
  const name = key.slice(serverTestPrefix.length);
  return name.startsWith("TestStory056") || frozenServerTests.has(name);
}

// 混合复测时，未列入名单的用例不能因为同批其他测试启用了模板而改变自己的运行方式。
export function focusedTemplateTests(tests) {
  return tests.filter(name => usesFrozenTemplate(`${serverTestPrefix}${name}`));
}

export function postgresTemplatePlan({ packages, tests, expected }) {
  const freeze = [...expected].some(usesFrozenTemplate);
  // 只有显式选定的模板用例可提高到四并发。混合范围保留原 Go 并发设置及包间串行。
  const fourWorkers = freeze && packages.length === 1 && packages[0] === "./internal/server"
    && tests.length > 0 && focusedTemplateTests(tests).length === tests.length;
  return { freeze, parallelArgs: fourWorkers ? ["-parallel=4"] : [] };
}

export function normalizePostgresTestDsn(source) {
  if (!source?.trim()) throw new Error("EDUGRADE_E2E_DATABASE_URL is required; PostgreSQL tests may not be skipped");
  let url;
  try { url = new URL(source.trim()); } catch {
    // 连接字符串可能含密码；无效输入的异常不能原样打印到 CI 日志。
    throw new Error("PostgreSQL test DSN must be a postgres:// or postgresql:// URL");
  }
  if (!["postgres:", "postgresql:"].includes(url.protocol)) throw new Error("PostgreSQL test DSN must be a postgres:// or postgresql:// URL");
  // pgx 的 query 参数会覆盖 pathname，重写测试库之前必须清除全部数据库别名。
  url.searchParams.delete("database");
  url.searchParams.delete("dbname");
  return url.toString();
}

export function postgresFixtureDsn(source, database, { frozen = false } = {}) {
  const namePattern = frozen ? /^edugrade_ci_template_[a-f0-9]{32}_test$/ : /^edugrade_ci_shared_[a-f0-9]{32}_test$/;
  if (!namePattern.test(database)) throw new Error("Unexpected database name from test fixture setup");
  const url = new URL(normalizePostgresTestDsn(source));
  url.pathname = `/${database}`;
  return url.toString();
}

// 这些用例需要额外运行环境，或只由父测试启动子进程；新的数据库测试不得加到此表绕过门禁。
const optionalTests = new Set([
  `${moduleName}/internal/server.TestBusinessCommandReservationCrashHelper`,
  `${moduleName}/internal/apicontract.TestReliabilitySharedClientContract`,
  `${moduleName}/internal/subjective.TestHTTPAdapterRealLocalAgent`,
  `${moduleName}/internal/paper.TestQuestionRubricDraftUsesPythonContractWithoutImportSources`,
  `${moduleName}/internal/paper.TestQuestionRubricSegmentsReachRealPythonWithStoredContext`,
  `${moduleName}/internal/paper.TestTemplateLibraryVisualClientAgainstRunningCV`,
]);

// 同一集成作业提供 Redis。单列关键用例，避免跨网关行为测试消失时作业仍通过。
export const requiredRedisTests = Object.freeze([
  `${moduleName}/internal/modelgovernance.TestRedisManagedChatConcurrencyAcrossHandlers`,
  `${moduleName}/internal/modelquota.TestRedisModelRequestQuotaSharesRollingWindowAcrossGateways`,
  `${moduleName}/internal/platformschools.TestRedisPublicSchoolLookupFixedWindowAndSourceCapacity`,
  `${moduleName}/internal/schoolassistant.TestRedisSchoolAssistantConversationLimitAcrossHandlers`,
  `${moduleName}/internal/server.TestPublicSchoolLookupQuotaSharedByTwoRedisRouters`,
  `${moduleName}/internal/server.TestPostgresRedisSessionGrantCacheAcrossGatewayStores`,
]);

// 全树发现不能让关键事务用例随删除、改名或发现规则变化一起消失。
// 这些名称只固定最低必测范围；其他已发现的 PostgreSQL 用例仍必须运行且不能跳过。
export const requiredPostgresTests = Object.freeze([
  `${moduleName}/cmd/db-migrate.TestMigratePostgresAppliesAndRechecksEmbeddedRelease`,
  `${moduleName}/cmd/db-migrate.TestMigratePostgresRollsBackAndRetriesFailedMigration`,
  `${moduleName}/cmd/db-migrate.TestMigratePostgresSerializesConcurrentAttempts`,
  `${moduleName}/cmd/db-migrate.TestMigratePostgresRequiresAndAdoptsVerifiedBaseline`,
  `${moduleName}/cmd/db-migrate.TestMigratePostgresLegacyConfigurationTenantRLS`,
  `${moduleName}/cmd/db-migrate.TestMigratePostgresGradingEvaluationDetailsTenantRLS`,
  `${moduleName}/cmd/db-migrate.TestMigratePostgresReleaseGateTenantRLS`,
  `${moduleName}/cmd/db-migrate.TestMigratePostgresRegradeAppealTenantRLS`,
  `${moduleName}/cmd/db-migrate.TestMigratePostgresAnswerGroupTenantRLS`,
  `${moduleName}/cmd/db-migrate.TestMigratePostgresBackmarkTenantRLS`,
  `${moduleName}/cmd/db-migrate.TestMigratePostgresGraderCalibrationTenantRLS`,
  `${moduleName}/cmd/db-migrate.TestMigratePostgresReviewQualityTenantRLS`,
  `${moduleName}/cmd/db-migrate.TestMigratePostgresPrintLedgerTenantRLS`,
  `${moduleName}/cmd/db-migrate.TestMigratePostgresOMRTenantRLS`,
  `${moduleName}/cmd/db-migrate.TestMigratePostgresSeedQualityTenantRLS`,
  `${moduleName}/cmd/db-migrate.TestMigratePostgresScoreReleaseEvidenceTenantRLS`,
  `${moduleName}/cmd/db-migrate.TestMigratePostgresScoreReleaseCurrentTenantRLS`,
  `${moduleName}/cmd/db-migrate.TestMigratePostgresAIEligibilityDisagreementTenantRLS`,
  `${moduleName}/cmd/db-migrate.TestMigratePostgresPaperImportInputTenantRLS`,
  `${moduleName}/cmd/db-migrate.TestMigratePostgresPaperImportTenantRLS`,
  `${moduleName}/cmd/db-migrate.TestMigratePostgresCapturePageProcessingTenantRLS`,
  `${moduleName}/cmd/db-migrate.TestMigratePostgresCaptureMaterialTenantRLS`,
  `${moduleName}/cmd/db-migrate.TestMigratePostgresCaptureUploadTenantRLS`,
  `${moduleName}/cmd/db-migrate.TestMigratePostgresMathPilotGateTenantRLS`,
  `${moduleName}/cmd/db-migrate.TestMigratePostgresGoldPaperTenantRLS`,
  `${moduleName}/cmd/db-migrate.TestMigratePostgresModelCalibrationTenantRLS`,
  `${moduleName}/cmd/db-migrate.TestMigratePostgresStudentEnrollmentTenantRLS`,
  `${moduleName}/cmd/db-migrate.TestMigratePostgresMathUnderstandingTenantRLS`,
  `${moduleName}/cmd/db-migrate.TestMigratePostgresCaptureDecodeUploadIntent`,
  `${moduleName}/cmd/db-migrate.TestMigratePostgresRegistrationUploadIntent`,
  `${moduleName}/cmd/db-migrate.TestMigratePostgresQuestionAssessmentMaterialTenantRLS`,
  `${moduleName}/cmd/db-migrate.TestMigratePostgresExamBlueprintSectionTenantRLS`,
  `${moduleName}/cmd/db-migrate.TestMigratePostgresExamStudentAttendanceTenantRLS`,
  `${moduleName}/cmd/db-migrate.TestMigratePostgresProcessingProjectionTenantRLS`,
  `${moduleName}/cmd/db-migrate.TestMigratePostgresProcessingProjectionCursorTenantRLS`,
  `${moduleName}/cmd/db-migrate.TestMigratePostgresFileReconciliationFindingTenantRLS`,
  `${moduleName}/cmd/db-migrate.TestMigratePostgresExamTemplateTenantRLS`,
  `${moduleName}/cmd/db-migrate.TestMigratePostgresPageRegistrationCorrectionTenantRLS`,
  `${moduleName}/cmd/db-migrate.TestMigratePostgresOCRWorkerHeartbeatTenantRLS`,
  `${moduleName}/cmd/db-migrate.TestMigratePostgresActivityEventTenantRLS`,
  `${moduleName}/cmd/db-migrate.TestMigratePostgresClassBindingTenantRLS`,
  `${moduleName}/cmd/db-migrate.TestMigratePostgresGradeClassTenantRLS`,
  `${moduleName}/cmd/db-migrate.TestMigratePostgresCommandReceiptTenantRLS`,
  `${moduleName}/cmd/db-migrate.TestMigratePostgresManagedModelAPIConfigTenantRLS`,
  `${moduleName}/cmd/db-migrate.TestMigratePostgresScoringRunTenantRLS`,
  `${moduleName}/cmd/db-migrate.TestMigratePostgresScoringRunRejectsCrossTenantHistoricalTrial`,
  `${moduleName}/cmd/db-migrate.TestMigratePostgresExamQuestionTenantRLS`,
  `${moduleName}/cmd/db-migrate.TestMigratePostgresExamQuestionRejectsCrossTenantTrials`,
  `${moduleName}/cmd/db-migrate.TestMigratePostgresWechatIdentityTenantRLS`,
  `${moduleName}/cmd/db-migrate.TestMigratePostgresCredentialTenantRLS`,
  `${moduleName}/cmd/db-migrate.TestMigratePostgresWechatChallengeTenantRLS`,
  `${moduleName}/cmd/db-migrate.TestMigratePostgresWechatAuthorizationRevocation`,
  `${moduleName}/cmd/db-migrate.TestMigratePostgresAuthSessionTenantRLS`,
  `${moduleName}/cmd/db-migrate.TestMigratePostgresUserRoleTenantRLS`,
  `${moduleName}/cmd/db-migrate.TestMigratePostgresRolePermissionTenantRLS`,
  `${moduleName}/cmd/db-migrate.TestMigratePostgresAuditLogTenantRLS`,
  `${moduleName}/cmd/db-migrate.TestMigratePostgresWechatObservedDevice`,
  `${moduleName}/cmd/db-migrate.TestMigratePostgresSchoolTenantRLS`,
  `${moduleName}/cmd/db-migrate.TestMigratePostgresAccountTenantRLS`,
  `${moduleName}/cmd/db-migrate.TestMigratePostgresAuthorizationGrantJournal`,
  `${moduleName}/cmd/db-migrate.TestMigratePostgresRejectsDatabaseOwnerAsApplicationRole`,
  `${moduleName}/cmd/reliability-repair.TestPaperImportRepairTenantRLSWithPostgresTestDatabase`,
  `${moduleName}/cmd/reliability-repair.TestExamCommandRepairTenantRLSWithPostgresTestDatabase`,
  `${moduleName}/cmd/reliability-repair.TestRotateModelKeysTenantRLSWithPostgresTestDatabase`,
  `${moduleName}/internal/answergroup.TestPostgresGroupBatchPersistsMembersAndManualOutliers`,
  `${moduleName}/internal/answergroup.TestPostgresGroupBatchReadsHistoricalAndCurrentGroups`,
  `${moduleName}/internal/appeal.TestPostgresAppealUUIDFiltersKeepCurrentScopeAndStatistics`,
  `${moduleName}/internal/auth.TestPostgresManagedSessionRevokeEnforcesTargetsAndAtomicRevocation`,
  `${moduleName}/internal/auth.TestPostgresManagedUserMutationsRequireManagedSchoolForMixedRoleActor`,
  `${moduleName}/internal/capture.TestPostgresCaptureDecodeCompletionRollsBackBeforeReceipt`,
  `${moduleName}/internal/capture.TestPostgresCaptureDecodeUploadIntentsCommitWithResult`,
  `${moduleName}/internal/capture.TestCapturePostgresTemplateMatchReplaysOriginalEvidenceAndProjection`,
  `${moduleName}/internal/capture.TestPostgresStudentIdentityPreventsCrossRosterAndConcurrentDoubleBinding`,
  `${moduleName}/internal/capture.TestPostgresCollectionMissingPagesAndLateReceiptFailureRecoverAtomically`,
  `${moduleName}/internal/capture.TestPostgresRegistrationCorrectionAuditFailureRollsBackApplyAndUndo`,
  `${moduleName}/internal/capture.TestPostgresRegistrationUploadIntentsCommitWithResult`,
  `${moduleName}/internal/db.TestTenantBusinessPoolRejectsMaintenanceScopePostgres`,
  `${moduleName}/internal/db.TestTenantTableRLSDoesNotRegress`,
  `${moduleName}/internal/db.TestAllTenantTablesHaveRLS`,
  `${moduleName}/internal/auth.TestPostgresWechatIdentityTenantRLS`,
  `${moduleName}/internal/auth.TestPostgresCredentialCompletionTenantRLS`,
  `${moduleName}/internal/auth.TestPostgresWechatChallengeTenantRLS`,
  `${moduleName}/internal/auth.TestPostgresWechatRevocationBeforeSession`,
  `${moduleName}/internal/auth.TestPostgresSessionTenantRLS`,
  `${moduleName}/internal/auth.TestLoginAuditTenantRLSPostgres`,
  `${moduleName}/internal/auth.TestPostgresWechatChallengeCleanupKeepsRecentRowsAndSkipsLockedRows`,
  `${moduleName}/internal/paper.TestPaperRegistrationUUIDPredicatesPostgres`,
  `${moduleName}/internal/paper.TestReferenceSnapshotUUIDPredicatesPostgres`,
  `${moduleName}/internal/paper.TestReferenceSourcesAndCropUUIDPredicatesPostgres`,
  `${moduleName}/internal/paper.TestReferenceReadinessUUIDLocksPostgres`,
  `${moduleName}/internal/review.TestPostgresReviewStatisticsKeepsUUIDMatchingAndScope`,
  `${moduleName}/internal/review.TestPostgresDoubleMarkPolicyUUIDFiltersAndWriteFallback`,
  `${moduleName}/internal/review.TestPostgresDoubleMarkUUIDSubmissionAndTaskLabels`,
  `${moduleName}/internal/exam.TestPostgresExamUUIDScopeAndFilters`,
  `${moduleName}/internal/files.TestPostgresCaptureDecodeUploadCleanup`,
  `${moduleName}/internal/files.TestPostgresRegistrationUploadCleanup`,
  `${moduleName}/internal/server.TestAnswerGroupTenantRLSWithPostgresTestDatabase`,
  `${moduleName}/internal/server.TestArbitrationTaskListUsesCurrentScopeInPostgres`,
  `${moduleName}/internal/server.TestReviewTaskListUsesCurrentScopeInPostgres`,
  `${moduleName}/internal/server.TestBackmarkTenantRLSWithPostgresTestDatabase`,
  `${moduleName}/internal/server.TestCaptureDecodeDirectUploadWithPostgresAndMinIO`,
  `${moduleName}/internal/server.TestGraderCalibrationTenantRLSWithPostgresTestDatabase`,
  `${moduleName}/internal/server.TestScoreReleaseCurrentTenantRLSWithPostgresTestDatabase`,
  `${moduleName}/internal/server.TestAIEligibilityDisagreementTenantRLSWithPostgresTestDatabase`,
  `${moduleName}/internal/server.TestPaperImportInputTenantRLSWithPostgresTestDatabase`,
  `${moduleName}/internal/server.TestPaperImportTenantRLSWithPostgresTestDatabase`,
  `${moduleName}/internal/server.TestMathPilotGateTenantRLSWithPostgresTestDatabase`,
  `${moduleName}/internal/server.TestMathUnderstandingTenantRLSWithPostgresTestDatabase`,
  `${moduleName}/internal/server.TestQuestionAssessmentMaterialTenantRLSWithPostgresTestDatabase`,
  `${moduleName}/internal/server.TestExamBlueprintSectionTenantRLSWithPostgresTestDatabase`,
  `${moduleName}/internal/server.TestExamStudentAttendanceTenantRLSWithPostgresTestDatabase`,
  `${moduleName}/internal/server.TestFileReconciliationTenantRLSWithPostgresTestDatabase`,
  `${moduleName}/internal/server.TestExamTemplateTenantRLSWithPostgresTestDatabase`,
  `${moduleName}/internal/server.TestPageRegistrationCorrectionTenantRLSWithPostgresTestDatabase`,
  `${moduleName}/internal/server.TestOCRWorkerHeartbeatTenantRLSWithPostgresTestDatabase`,
  `${moduleName}/internal/server.TestActivityEventTenantRLSWithPostgresTestDatabase`,
  `${moduleName}/internal/server.TestClassBindingTenantRLSWithPostgresTestDatabase`,
  `${moduleName}/internal/server.TestGradeClassTenantRLSWithPostgresTestDatabase`,
  `${moduleName}/internal/server.TestCommandReceiptTenantRLSWithPostgresTestDatabase`,
  `${moduleName}/internal/server.TestManagedModelAPIConfigTenantRLSWithPostgresTestDatabase`,
  `${moduleName}/internal/server.TestScoringRunTenantRLSWithPostgresTestDatabase`,
  `${moduleName}/internal/server.TestExamQuestionTenantRLSWithPostgresTestDatabase`,
  `${moduleName}/internal/server.TestPlatformMemberActivationTenantRLSWithPostgresTestDatabase`,
  `${moduleName}/internal/server.TestTenantGrantTemplateIsolationWithPostgresTestDatabase`,
  `${moduleName}/internal/server.TestAuditIntegrityTenantRLSWithPostgresTestDatabase`,
  `${moduleName}/internal/server.TestPublicSchoolBoundariesWithPostgresTestDatabase`,
  `${moduleName}/internal/server.TestSubjectiveGradeClassTenantRLSWithPostgresTestDatabase`,
  `${moduleName}/internal/server.TestTemplateMatchTenantRLSWithPostgresTestDatabase`,
  `${moduleName}/internal/server.TestPostgresCaptureBatchCancellationRetiresOnlyItsOwnMaterials`,
  `${moduleName}/internal/server.TestPostgresCaptureUploadNativeMigrationRetainsLegacyChunks`,
  `${moduleName}/internal/server.TestPostgresCaptureNativeCleanupPreservesSessionFacts`,
  `${moduleName}/internal/server.TestPostgresCaptureLegacyUploadDrainChecksEveryRemainingDependency`,
  `${moduleName}/internal/server.TestPostgresWorkerExhaustionRecoversBusinessSources`,
  `${moduleName}/internal/server.TestProcessingProjectionTenantRLSWithPostgresTestDatabase`,
  `${moduleName}/internal/server.TestGoldPaperTenantRLSWithPostgresTestDatabase`,
  `${moduleName}/internal/server.TestModelCalibrationTenantRLSWithPostgresTestDatabase`,
  `${moduleName}/internal/server.TestStudentEnrollmentTenantRLSWithPostgresTestDatabase`,
  `${moduleName}/internal/db.TestTenantTransactionScopePostgres`,
  `${moduleName}/internal/grading.TestPostgresScoringRecoveryCoordinatorTakeover`,
  `${moduleName}/internal/mathunderstanding.TestPostgresRecognitionCompletionRollsBackArtifactsAndTriggeredTasks`,
  `${moduleName}/internal/modelgovernance.TestPostgresInvalidationRevokesDependentApprovalsAtomically`,
  `${moduleName}/internal/ocr.TestPostgresCompletionReplaysOriginalPrecisionAndOrder`,
  `${moduleName}/internal/org.TestSchoolCalendarPostgresUsesTenantDateAndLegacyOverride`,
  `${moduleName}/internal/releasegate.TestPostgresPublicationCommitsEvidenceAndStatusTogether`,
  `${moduleName}/internal/score.TestPostgresHistoricalPublicationRemainsReadableUntilFormalVersion`,
  `${moduleName}/internal/score.TestPostgresLegacyPublicationSharesSnapshotAndSurvivesNewerRelease`,
  `${moduleName}/internal/scorerelease.TestPostgresAnonymousRegistryRollbackAndCommitFailure`,
  `${moduleName}/internal/scorerelease.TestPostgresConcurrentRegradePublicationPreservesBothCorrections`,
  `${moduleName}/internal/scorerelease.TestPostgresPublicationReceiptRollsBackLateFailureAndNeverRewindsCurrent`,
  `${moduleName}/internal/scorerelease.TestPostgresRegradeRecoversFractionalHistoricalDraft`,
  `${moduleName}/internal/scorerelease.TestPostgresReleaseGateUsesStoredHundredths`,
  `${moduleName}/internal/server.TestImageQualityResultReceiptWithPostgres`,
  `${moduleName}/internal/server.TestImageQualityWorkerClaimsShareActivationAndLease`,
  `${moduleName}/internal/server.TestInfrastructureMaintenancePoolsPostgres`,
  `${moduleName}/internal/server.TestLegacyScorePublicationUsesCurrentSnapshotWithPostgresTestDatabase`,
  `${moduleName}/internal/server.TestOMRCompletionReceiptWithPostgresTestDatabase`,
  `${moduleName}/internal/server.TestPaperImportSourceChangesSerializeReviewWithPostgresTestDatabase`,
  `${moduleName}/internal/server.TestPostgresE2EMigrationRollsBackFailedFileAndLedger`,
  `${moduleName}/internal/server.TestPostgresMathVerificationRuntimeAtomicActivation`,
  `${moduleName}/internal/server.TestPostgresModelCredentialKeyRingRotation`,
  `${moduleName}/internal/server.TestPostgresPlatformPanelRoleBindingUsesAuthorizedSchoolScope`,
  `${moduleName}/internal/server.TestRegistrationDirectUploadWithPostgresAndMinIO`,
  `${moduleName}/internal/server.TestRequestIdempotencyWithPostgresTestDatabase`,
  `${moduleName}/internal/server.TestReviewAnnotationTenantRLSWithPostgresTestDatabase`,
  `${moduleName}/internal/server.TestReviewDraftTenantRLSWithPostgresTestDatabase`,
  `${moduleName}/internal/server.TestWorkerDirectUploadIntentAndCommitWithPostgresAndMinIO`,
  `${moduleName}/internal/subjective.TestPostgresSubjectiveRunIdentityAndBatchConstraints`,
  `${moduleName}/internal/subjective.TestPostgresGlobalGradingAPIFactAndReplay`,
  `${moduleName}/internal/subjective.TestPostgresImageSettlementManagedIdentityRollbackAndReplay`,
  `${moduleName}/internal/subjective.TestRemediationPostgresWorkerCompletionAtomicRollbackAndReplay`,
  `${moduleName}/internal/subjective.TestRemediationPostgresLeaseRotationDoesNotAcceptLateCallbacks`,
  `${moduleName}/internal/workerruntime.TestOperationalWorkerMetricsUsesReadyTasksAndActiveTenants`,
  `${moduleName}/tools/online-fk-indexes.TestPostgresOnlineForeignKeyIndexes`,
  `${moduleName}/tools/online-fk-indexes.TestPostgresOnlineSearchIndexes`,
  `${moduleName}/tools/online-fk-indexes.TestPostgresForeignKeyIndexCoveragePlan`,
]);

export function assertRequiredPostgresTests(expected) {
  const missing = [...requiredPostgresTests, ...requiredRedisTests].filter(key => !expected.has(key));
  if (missing.length) throw new Error(`Required PostgreSQL and Redis integration tests are not discovered: ${JSON.stringify(missing)}`);
}

export function discoverPostgresTests(cwd) {
  function walk(dir) {
    return fs.readdirSync(dir, { withFileTypes: true }).flatMap(entry => entry.isDirectory() ? walk(path.join(dir, entry.name)) : [path.join(dir, entry.name)]);
  }
  const aliases = new Set();
  const expected = new Set();
  const declared = new Set();
  const testFiles = [...databaseCommandPackages, "internal", "tools"].flatMap(name => {
    const directory = path.join(cwd, name);
    return fs.existsSync(directory) ? walk(directory) : [];
  }).filter(file => file.endsWith("_test.go"));
  for (const file of testFiles) {
    const source = fs.readFileSync(file, "utf8");
    const matches = [...source.matchAll(/(?:Getenv|LookupEnv)\(\s*"((?:EDUGRADE|YUEJUAN)_[A-Z0-9_]*(?:DATABASE_URL|PG_DSN))"\s*\)/g)];
    for (const match of matches) aliases.add(match[1]);
    const databaseFixture = matches.length || (/(?:postgres|integration)_test\.go$/.test(file) && /pgx|postgres/i.test(source));
    const packageName = `${moduleName}/${path.relative(cwd, path.dirname(file)).split(path.sep).join("/")}`;
    for (const match of source.matchAll(/^func (Test\w+)\(t \*testing\.T\)/gm)) {
      const key = `${packageName}.${match[1]}`;
      declared.add(key);
      if ((databaseFixture || requiredRedisTests.includes(key)) && !optionalTests.has(key)) expected.add(key);
    }
  }
  return { aliases, expected, declared };
}

export function createPostgresTestGate(expected) {
  const observed = new Set();
  const skipped = new Set();
  return {
    observe(event) {
      if (!event.Test) return;
      const key = `${event.Package}.${event.Test}`;
      if (expected.has(key) && (event.Action === "pass" || event.Action === "fail")) observed.add(key);
      // 子测试和经共享夹具访问数据库的测试也不能跳过，不能只依赖文件名枚举。
      if (event.Action === "skip" && !optionalTests.has(key)) skipped.add(key);
    },
    finish(status) {
      const missing = [...expected].filter(key => !observed.has(key));
      if (status !== 0 || skipped.size || missing.length) throw new Error(`PostgreSQL gate failed: exit=${status}, skipped=${JSON.stringify([...skipped])}, missing=${JSON.stringify(missing)}`);
      return observed.size;
    },
  };
}

// CI 不传参数，始终运行全树；本地修正失败后可显式复验具体包，输出必须标明局部范围。
export function postgresTestScope(requested, expected, declared = expected) {
  if (!requested.length) return { packages: ["./..."], tests: [], filterArgs: [], expected, label: "full Go tree" };
  const filters = requested.filter(name => name.startsWith("--tests="));
  const packageNames = requested.filter(name => !name.startsWith("--tests="));
  const validPackage = name => databaseCommandPackages.some(command => name === `./${command}`) || /^\.\/internal\/[a-z0-9_]+$/.test(name)
    || /^\.\/tools\/[a-z0-9][a-z0-9_-]*(?:\/[a-z0-9][a-z0-9_-]*)*$/.test(name);
  if (filters.length > 1 || !packageNames.length || packageNames.some(name => !validPackage(name))) throw new Error("Local PostgreSQL rerun accepts explicit ./internal/<package> or ./tools/<path> names only, plus ./cmd/db-migrate and ./cmd/reliability-repair");
  const tests = filters.length ? [...new Set(filters[0].slice("--tests=".length).split(","))] : [];
  if (tests.some(name => !/^Test[A-Za-z0-9_]+$/.test(name))) throw new Error("Local rerun test names must be literal top-level Go Test names");
  const packages = [...new Set(packageNames)];
  const prefixes = packages.map(name => `${moduleName}/${name.slice(2)}.`);
  // Go 的 -run 会静默忽略拼错的名字；逐个核对声明，避免部分匹配被误当成全部复验。
  const unknown = tests.filter(name => !prefixes.some(prefix => declared.has(`${prefix}${name}`)));
  if (unknown.length) throw new Error(`Unknown top-level tests in selected packages: ${unknown.join(", ")}`);
  const selected = new Set([...expected].filter(key => prefixes.some(prefix => key.startsWith(prefix)) && (!tests.length || tests.includes(key.slice(key.lastIndexOf(".") + 1)))));
  // 纯工具包可能只测解析或回放；仍由真实 Go 退出码和零跳过约束，不能借工具包放空 internal 的数据库范围。
  if (!selected.size && !packages.every(name => name.startsWith("./tools/"))) throw new Error("No required PostgreSQL tests in selected packages");
  return { packages, tests, filterArgs: tests.length ? ["-run", `^(${tests.join("|")})$`] : [], expected: selected, label: `selected packages: ${packages.join(", ")}${tests.length ? `; selected tests: ${tests.join(", ")}` : ""}` };
}
