// Generated from services/api-gateway/openapi/edugrade-api.openapi.json. DO NOT EDIT.

import type { ApiBlobResponse, ApiTransport } from "../runtime";
import { appendQuery, fillPath } from "../runtime";
import type {
  UpdateTenantModelPolicyInput,
  TenantModelPolicyResponse,
  RuntimePromptResponse,
  CreateModelEvaluationRunInput,
  AddModelEvaluationCandidateInput,
  ModelEvaluationTransitionInput,
  ModelEvaluationRunPage,
  ModelEvaluationRunResponse,
  ModelEvaluationCandidateResponse,
  CreateModelApprovalInput,
  RevokeModelApprovalInput,
  ModelApprovalList,
  ModelApprovalResponse,
  ReviewWorkspaceResponse,
  ReviewDraftResponse,
  SaveReviewDraftRequest,
  SaveReviewDraftResponse,
  ArbitrationTaskPage,
  EvidenceJobResponse,
  ExamAutomationResults,
  ReprocessSegmentScoreRequest,
  EditableAnswerSheetTemplateList,
  EditableAnswerSheetTemplateResponse,
  CreateAnswerSheetTemplateRequest,
  UpdateAnswerSheetTemplateRequest,
  OMRCalibrationListResponse,
  LabelOMRCalibrationCaseRequest,
  ApproveOMRCalibrationRequest,
  EndOMRCalibrationRequest,
  ManagedAPIProbeMode,
  ResolveManagedModelAPIProviderInput,
  AutoManagedModelAPIConfigInput,
  ManagedModelAPIConfigList,
  ManagedModelAPICreated,
  ResolvedManagedModelAPIProvider,
  ManagedModelAPIValidation,
  ManagedModelDiscoveryResult,
  ManagedModelAPIProbeResponse,
  CreateExamQuestionRequest,
  UpdateExamQuestionRequest,
  ExamPaperQuestionListResponse,
  ExamPaperQuestionResponse,
  DeleteExamQuestionResponse,
  CreateExamQuestionRubricRequest,
  ExamPaperRubricResponse,
  CreateSubmissionRequest,
  AddSubmissionPageRequest,
  UpdateSubmissionStatusRequest,
  CreateSubmissionOcrTaskRequest,
  SubmissionOcrTaskResponse,
  CaptureMatchingQueue,
  CaptureMatchingQueueResponse,
  CaptureStudentMatchRequest,
  CaptureStudentUnknownRequest,
  CaptureStudentMatchResponse,
  CaptureSubmissionSplitRequest,
  CaptureSubmissionsMergeRequest,
  CaptureSubmissionSplitChanges,
  CaptureSubmissionsMergeChanges,
  LegacyAppealCloseRequest,
  ScoreFinalizeResult,
  ScoreGradePage,
  ScoreGradeQualityCheckResult,
  CreateOrganizationTenantRequest,
  OrganizationTenantResponse,
  UpdateOrganizationTenantStatusRequest,
  CreateOrganizationSchoolRequest,
  OrganizationSchoolResponse,
  OrganizationStudentImportResponse,
  DeviceSessionListResponse,
  RevokeSessionResponse,
  LogoutAllResponse,
  AssignableRoleListResponse,
  OrganizationTenantPage,
  OrganizationSchoolListResponse,
  OrganizationAcademicYearListResponse,
  OrganizationGradeCohortListResponse,
  OrganizationStudentEnrollmentListResponse,
  OcrAvailability,
  AIGradingStatusResponse,
  SingleExamStatusRequest,
  CreateManagedModelAPIInput,
  AutoManagedModelAPIInput,
  ReportOverviewResponse,
  ReportClassListResponse,
  ReportQuestionListResponse,
  ReportGradingQualityResponse,
  ScoreRosterResponse,
  DashboardSummary,
  GradingAIPlanInput,
  GradingAIPlanDetail,
  ProbeGradingAIModelRequest,
  GradingVisionProbe,
  QuestionMathRubricDraftRequest,
  RegradeReviewContextResponse,
  AnswerGroupMemberContextResponse,
  WorkflowActorsResponse,
  ProcessingExceptionContextResponse,
  CaptureObjectTargetsResponse,
  SchoolAssistantQueryRequest,
  SchoolAssistantCapabilities,
  SchoolConversationRequest,
  PaperStructurePreview,
  AdoptPaperStructureRequest,
  FillPaperImportContentRequest,
  PaperImportContentResult,
  RecordSegmentAnswerInput,
  SegmentAnswer,
  ObjectiveGrade,
  ScoringRule,
  PlatformSchoolListResponse,
  PlatformSchoolResponse,
  PlatformSchoolMembersResponse,
  PlatformSchoolUsageResponse,
  PlatformSchoolModelHealthResponse,
  PlatformSchoolActivityResponse,
  DocumentModelSelection,
  DocumentModelSelectionInput,
  ModelApplications,
  PanelModelRoleBindingInput,
  PanelModelRoleBindingList,
  PanelModelRoleBindingResponse,
  ManagedChatRequest,
  ManagedChatModelResponse,
  ManagedChatCompletionResponse,
  OnboardingReadiness,
  AuthUser,
  AuthLoginRequest,
  AuthLoginResponse,
  WechatLoginStartRequest,
  WechatLoginChallenge,
  WechatLoginPollRequest,
  WechatLoginStatus,
  AuthTokenResponse,
  ReauthenticateRequest,
  SessionLockResponse,
  ReauthenticateResponse,
  OneTimeTokenRequest,
  CompleteOneTimePasswordRequest,
  ActivationPreviewResponse,
  RecoveryPreviewResponse,
  ActivationCompleteResponse,
  RecoveryCompleteResponse,
  ManagedUserRecoveryResponse,
  ManagedUserActivationDeliveryResponse,
  SecurityEventListResponse,
  CaptureUploadRecoveryResponse,
  CaptureBatchCommandResponse,
  CaptureBatchListResponse,
  CaptureBatchResponse,
  CaptureBatchCreateRequest,
  MathRubricScoreResponse,
  WorkerTaskFailureRequest,
  CaptureDecodeUploadRequest,
  CaptureDecodeUploadCommitRequest,
  CaptureDecodeUploadVerified,
  CaptureDecodeUploadPrepared,
  CaptureFileDecodeResultRequest,
  RegistrationUploadRequest,
  CaptureRegistrationResultRequest,
  CaptureRegistrationCompletionResponse,
  WorkerSourceFailureRequest,
  WorkerTaskFailureResponse,
  CaptureFileFailureResponse,
  PageRegistrationFailureResponse,
  PageTemplateMatchFailureResponse,
  OcrTaskFailureRequest,
  OcrTaskFailureResponse,
  FailMathVerificationRuntimeRequest,
  MathVerificationFailureResponse,
  MathVerificationRuntimeInputResponse,
  CompleteMathVerificationRuntimeRequest,
  MathVerificationRuntimeResponse,
  MathUnderstandingRuntimeInputResponse,
  CompleteMathUnderstandingRuntimeRequest,
  MathUnderstandingRuntimeResponse,
  CreateMathCorrectionRequest,
  MathUnderstandingResponse,
  MathCorrectionListResponse,
  MathCorrectionResponse,
  MathTrainingExportResponse,
  EvaluateMathPilotGateRequest,
  MathPilotGateResponse,
  MathPilotGateListResponse,
  ExamWorkspaceResponse,
  CandidateRefreshResponse,
  ExamPage,
  SubmissionDetailResponse,
  SubmissionPagesResponse,
  ReplaceSubmissionPageRequest,
  ReplaceSubmissionPageResponse,
  SubmissionOcrTaskListResponse,
  SubmissionAnswerSegmentListResponse,
  SubmissionQualityCheckResponse,
  SubmissionPage,
  ReviewQueueAssignRequest,
  ReviewQueueBatchAssignRequest,
  ReviewQueueBatchAssignResponse,
  ReviewQueueClaimRequest,
  ReviewQueueRenewResponse,
  ReviewQueueReturnRequest,
  ReviewTaskDetailResponse,
  GatewayHealthResponse,
  SystemStatusResponse,
  ReviewTaskPage,
  ReviewTaskContextResponse,
  StudentQuestionReviewAnnotationListResponse,
  CreateReviewAnnotationRequest,
  UpdateReviewAnnotationRequest,
  DeleteRevisionRequest,
  ReviewAnnotationResponse,
  ReviewAnnotationListResponse,
  LegacyAppealResponse,
  LegacyAppealAssignRequest,
  LegacyAppealRecommendationRequest,
  LegacyAppealReviewRequest,
  LegacyAppealReviewResponse,
  LegacyAppealStatisticsResponse,
  AppealPage,
  BatchEnqueueResponse,
  EducationStage,
  SubjectCode,
  SubjectProfileListResponse,
  QuestionArchetypeListResponse,
  PutQuestionAssessmentProfileRequest,
  QuestionAssessmentProfileResponse,
  ExamQuestionAssessmentSnapshotResponse,
  GoldPaperStatus,
  GoldPaperResponse,
  GoldPaperListResponse,
  CreateGoldPaperVersionRequest,
  NominateGoldPaperRequest,
  RetireGoldPaperRequest,
  GoldCoverageResponse,
  PutCalibrationPolicyRequest,
  CalibrationPolicyResponse,
  CreateCalibrationSessionRequest,
  CalibrationSessionResponse,
  SubmitCalibrationAttemptRequest,
  GraderQualificationResponse,
  SubmitCalibrationAttemptResponse,
  BuildAnswerGroupsRequest,
  ReviewAnswerGroupSampleRequest,
  PutAnswerGroupDecisionRequest,
  ConfirmAnswerGroupRequest,
  RollbackAnswerGroupRequest,
  BuildAnswerGroupsResponse,
  AnswerGroupSummaryListResponse,
  AnswerGroupListResponse,
  AnswerGroupResponse,
  AnswerGroupMutationResponse,
  AnswerGroupMetricsResponse,
  ConfirmAnswerGroupResponse,
  RollbackAnswerGroupResponse,
  QualityDashboardResponse,
  PutAIEligibilityPolicyRequest,
  AIEligibilityPolicyResponse,
  AIEligibilityDecisionResponse,
  CreateGradingEvaluationRequest,
  AddGradingEvaluationObservationRequest,
  GradingEvaluationRunResponse,
  GradingEvaluationRunListResponse,
  GradingEvaluationObservationResponse,
  GradingEvaluationSliceMetricsResponse,
  GradingEvaluationResponseDifficultyResponse,
  GradingEvaluationQualitySummaryResponse,
  InvalidationReasonRequest,
  CreateModelCalibrationRequest,
  AddModelCalibrationEvidenceRequest,
  RecordModelScoreCandidateRequest,
  ModelCalibrationResponse,
  ModelCalibrationListResponse,
  ModelCalibrationEvidenceResponse,
  ModelCalibrationEvidenceListResponse,
  ModelScoreCandidateResponse,
  AIHumanDisagreementSeverity,
  AIHumanDisagreementStatus,
  ClassifyAIHumanDisagreementRequest,
  RouteAIHumanDisagreementRequest,
  AIHumanDisagreementResponse,
  AIHumanDisagreementListResponse,
  AIHumanDisagreementDatasetResponse,
  ConfirmScorePublicationRequest,
  ScoreReleaseDetail,
  CreateScoreReleaseRequest,
  CreateScoreReleaseRollbackRequest,
  ScoreReleaseResponse,
  ScoreReleaseListResponse,
  ScoreReleaseGateResponse,
  ScoreReleaseDiffResponse,
  StudentPublishedResultResponse,
  StudentPublishedQuestionResponse,
  RegradeGraderContextResponse,
  CreateRegradePreviewRequest,
  CreateRegradeJobRequest,
  RecordRegradeCandidateRequest,
  ReviewRegradeItemRequest,
  CreateRegradeScoreReleaseRequest,
  RegradePreviewResponse,
  RegradeSummaryResponse,
  RegradeJobResponse,
  RegradeJobListResponse,
  RegradeItemResponse,
  RegradeWorkItemResponse,
  RegradeWorkItemListResponse,
  CreateReleaseGatePolicyRequest,
  PreviewReleaseGateRequest,
  RequestReleaseGateWaiverRequest,
  DecideReleaseGateWaiverRequest,
  ReleaseGatePolicyResponse,
  ReleaseGateEvidenceResponse,
  ReleaseGateWaiverResponse,
  StudentPublishedExamListResponse,
  CreatePublishedQuestionAppealRequest,
  StartQuestionAppealReviewRequest,
  DecideQuestionAppealRequest,
  ResolveQuestionAppealRequest,
  PublishedQuestionAppealResponse,
  StudentPublishedQuestionAppealResponse,
  PublishedQuestionAppealListResponse,
  StudentPublishedQuestionAppealListResponse,
  PublishedQuestionAppealEventsResponse,
  PublishedQuestionAppealContextResponse,
  CaptureUploadInitRequest,
  CaptureUploadCompleteRequest,
  CaptureUploadSession,
  CaptureUploadInitResponse,
  CaptureUploadChunkResponse,
  GraderQualityWindowListResponse,
  RecomputeGraderDriftRequest,
  RecomputeGraderDriftResponse,
  GradingQualityIncidentListResponse,
  GradingQualityIncidentResponse,
  BackmarkPreviewRequest,
  CreateBackmarkBatchRequest,
  BackmarkPreviewResponse,
  BackmarkSummaryResponse,
  BackmarkRegradeInput,
  BackmarkBatchListResponse,
  BackmarkGraderItemResponse,
  BackmarkGraderItemListResponse,
  BackmarkGraderContextResponse,
  SubmitBackmarkItemRequest,
  SubmitBackmarkItemResponse,
  ProcessingStage,
  ProcessingExceptionSeverity,
  ProcessingExceptionStatus,
  ProcessingSummaryResponse,
  ProcessingExceptionListResponse,
  AssignProcessingExceptionRequest,
  ResolveProcessingExceptionRequest,
  ProcessingExceptionResponse,
  CreateExamSessionRequest,
  ExamDetailResponse,
  SingleExamCreateRequest,
  SingleExamUpdateRequest,
  ExamTemplateListResponse,
  ExamSessionResponse,
  ExamSessionCommandResponse,
  CreatePaperImportRequest,
  AddPaperImportSourcesRequest,
  ReplacePaperImportSourcesRequest,
  MathRubricDraftRequest,
  MathRubricDraftResponse,
  ReviewPaperImportRequest,
  PaperImportResponse,
  PaperImportListResponse,
  ProcessingRetryResponse,
  ScoringSummaryResponse,
  ScoringReadinessResponse,
  StartScoringRunRequest,
  ScoringRunResponse,
  CreateOMRCalibrationRequest,
  OMRCalibrationResponse,
  ScoringRunDetailResponse,
  ScoringRunRetryResponse,
  ScoringCommandRecovery,
  SubjectiveAIGradeRequest,
  CreateScoringTrialRequest,
  DecideScoringTrialRequest,
  ScoringTrialResponse,
  ScoringTrialListResponse,
  SubjectiveAIGradeResponse,
  SubjectiveGradingBatch,
  SubjectiveBatchResponse,
  SubjectiveBatchCreateRequest,
  SubjectiveBatchCommandRecovery,
  SubjectiveEnqueueCommandRecovery,
  ReviewCommandSubmitResult,
  ReviewCommandSubmitGradeInput,
  ReviewCommandArbitrationSubmitResult,
  ReviewCommandCreateArbitrationTaskInput,
  ReviewCommandAssignArbitrationInput,
  ArbitrationTaskResponse,
  ReviewCommandSubmitArbitrationInput,
  ScoreCommandSubmissionGrade,
  ScoreCommandConfirmInput,
  ScoreCommandPublishResult,
  ScoreCommandPublishInput,
  BusinessCommandReceipt,
  CreateQuestionBankRequest,
  UpdateQuestionBankRequest,
  CreateQuestionBankItemRequest,
  CreateQuestionBankVersionRequest,
  UpdateQuestionBankVersionRequest,
  QuestionBankResponse,
  QuestionBankItemResponse,
  QuestionBankItemCreateResponse,
  QuestionBankVersionResponse,
  QuestionBankPage,
  QuestionBankItemPage,
  QuestionBankVersionPage,
  QuestionBankReviewRequest,
  UpdateQuestionBankScoringRequest,
  QuestionBankReviewerBindingRequest,
  QuestionBankReviewsResponse,
  MaterializeQuestionBankRequest,
  MaterializeQuestionBankResponse,
  CreateQuestionBankRubricTemplateRequest,
  QuestionBankMetadataSchemaResponse,
  UpdateQuestionBankMetadataSchemaRequest,
  ValidateQuestionBankMetadataRequest,
  QuestionBankMetadataValidationResult,
  QuestionBankMembersResponse,
  QuestionBankACLResponse,
  UpdateQuestionBankACLRequest,
  RetireQuestionBankItemRequest,
  QuestionBankSearchPage,
  QuestionBankImportPreviewRequest,
  QuestionBankImportPreviewBatch,
  QuestionBankImportRequest,
  QuestionBankImportResult,
  QuestionBankBatchImportRequest,
  QuestionBankBatchImportResult,
  ManagementExamResponse,
  ManagementExamPage,
  ManagementUpdateRequest,
  ManagementArchiveRequest,
  ManagementArchiveCheckResponse,
  ManagementArchiveCommandResponse,
  ManagedOrganizationUserResponse,
  ManagedOrganizationUserPage,
  CreateManagedOrganizationUserRequest,
  CreateManagedOrganizationUserResponse,
  UpdateManagedUserAccessRequest,
  StudentScorePreviewResponse,
  ExamPaperListResponse,
  RegisterExamPaperRequest,
  RegisterExamPaperResponse,
  ExamPaperValidationResponse,
  ExamConfigurationReadinessReadResponse,
  StartExamCollectionResponse,
  ConfirmExamReadinessRequest,
  ExamReadinessConfirmationResponse,
  QuestionAppealReviewOpinionRequest,
  CaptureScanContextResponse,
  ExamTemplateBindingState,
  ExamTemplateBindingMutationResponse,
  BindExamTemplateRequest,
  UnbindExamTemplateRequest,
  CreateQuestionRubricDraftJobRequest,
  QuestionRubricDraftJobResponse,
  QuestionRubricDraftJobListResponse,
  AnswerSheetTemplateResponse,
  LockAnswerSheetTemplateRequest,
  PublishAnswerSheetTemplateRequest,
  AnswerSheetTemplateLibraryResponse,
  AnswerSheetTemplateLibraryListResponse,
  AnswerSheetTemplateLibraryInstance,
  ResolveAnswerSheetTemplateRequest,
  AnswerSheetTemplateLibraryResolution,
  AnalyzeAnswerSheetPageRequest,
  AnalyzeAnswerSheetPageResponse,
  AnswerSheetModelSelection,
  AnswerSheetModelSelectionInput,
  AnalyzeAnswerSheetObjectiveGridRequest,
  AnalyzeAnswerSheetObjectiveGridResponse,
  AnalyzeAnswerSheetPageOrderRequest,
  AnalyzeAnswerSheetPageOrderResponse,
  DeleteAnswerSheetSourceResponse,
  ChatModelAccess,
  ChatModelAccessInput,
  UpdateOrganizationGradeRequest,
  UpdateOrganizationClassRequest,
  UpdateOrganizationStudentRequest,
  OrganizationGradeResponse,
  OrganizationClassResponse,
  OrganizationStudentResponse,
  UpdateManagedUserProfileRequest,
  ManagedUserProfileResponse,
  DeleteOrganizationStudentResponse,
  PersonalReviewBookmarkStateResponse,
  PersonalReviewBookmarkPut,
  PersonalReviewBookmarkDelete,
  PersonalReviewBookmarkAcknowledgement,
  PersonalReviewBookmarkCleanupResponse,
  PersonalReviewBookmarkListResponse,
  PersonalReviewBookmarkContext,
  ReferenceMaterialCropRequest,
  SaveReferenceMaterialsRequest,
  WithdrawReferenceMaterialsRequest,
  ReferenceMaterialsResponse,
  ReferenceMaterialSourcesResponse,
  ReferenceMaterialCropResponse,
  ReferenceMaterialCommandResponse,
  MaterialPermitRecordRequest,
  MaterialPermitRecordResponse,
  CaptureFileRegisterRequest,
  CaptureFileResponse,
  CaptureCollectionResponse,
  CompleteCaptureCollectionRequest,
  ExcludeCaptureFileRequest,
  ManagedModelAPIConfigUpdateInput,
  ManagedModelAPIConfigResponse,
  QuestionBankHandoffRequest,
  QuestionBankClaimRequest,
  QuestionBankHandoffEventsResponse,
  AIEligibilityDecisionPage,
  PrintPackageRequestReceipt,
  PrintPackageJobReceipt,
  AuditExportReceipt,
  AuditLogPage,
  PublicSchoolNameResponse,
  SubjectiveGradingSourcePage,
  PrivateOpinionDraftResponse,
  PutPrivateOpinionDraftRequest,
  DeletePrivateOpinionDraftRequest,
  CalibrationSchoolTemplateDirectory,
  ApproveCalibrationSchoolTemplateRequest,
  WithdrawCalibrationSchoolTemplateRequest,
  CalibrationSchoolTemplateResponse,
  CreateOrganizationGradeRequest,
  OrganizationGradeListResponse,
  CreateOrganizationClassRequest,
  OrganizationClassListResponse,
  TransferOrganizationStudentRequest,
  TransferOrganizationStudentResponse,
  SeedObservationListResponse,
  CaptureBatchActionRequest,
  CaptureImageQualityRunsResponse,
  CaptureQualityOverrideRequest,
  CaptureQualityOverrideResponse,
  CaptureRegistrationQueueResponse,
  CaptureRegistrationConfirmRequest,
  CaptureRegistrationRunResponse,
  CaptureRegistrationCorrectionCreateRequest,
  CaptureRegistrationCorrectionPreviewRequest,
  CaptureRegistrationCorrectionDecisionRequest,
  CaptureRegistrationCorrectionContextResponse,
  CaptureRegistrationCorrectionResponse,
  CaptureBatchActionResponse,
  CapturePageUpdateRequest,
  CapturePageMatchRequest,
  CapturePageLifecycleRequest,
  CapturePageActionResponse,
  CaptureBatchDetailResponse,
  CaptureRegistrationRunListResponse,
  CaptureBatchFileListResponse,
  CaptureBatchSubmissionListResponse,
  CaptureSubmissionProcessingSummary,
  CaptureBatchUploadGroupListResponse,
  CaptureBatchPageListResponse,
  SeedSamplingPolicyResponse,
  PutSeedSamplingPolicyRequest,
  AccountProfileResponse,
  UpdateAccountProfileRequest,
  UpdateAccountProfileResponse,
  RestartQuestionAppealReviewRequest,
  CreateOrganizationStudentRequest,
  OpenOrganizationStudentAccountRequest,
  OrganizationStudentPage,
  CaptureStudentPrintLayout,
  CaptureIssuedStudentBarcodes,
  CaptureStudentSheet,
  CaptureStudentPrintContext
} from "./types";

export interface operations {
  "getModelPolicy": { args: { query?: { "tenant_id"?: string; }; signal?: AbortSignal; }; response: TenantModelPolicyResponse; };
  "updateModelPolicy": { args: { query?: { "tenant_id"?: string; }; headers?: { "X-EduGrade-CSRF"?: "1"; "Idempotency-Key"?: string; }; body: UpdateTenantModelPolicyInput; signal?: AbortSignal; }; response: TenantModelPolicyResponse; };
  "getCurrentRuntimePrompt": { args: { signal?: AbortSignal; }; response: RuntimePromptResponse; };
  "listModelEvaluationRuns": { args: { query?: { "tenant_id"?: string; "limit"?: number; "cursor"?: string; }; signal?: AbortSignal; }; response: ModelEvaluationRunPage; };
  "createModelEvaluationRun": { args: { headers?: { "X-EduGrade-CSRF"?: "1"; "Idempotency-Key"?: string; }; body: CreateModelEvaluationRunInput; signal?: AbortSignal; }; response: ModelEvaluationRunResponse; };
  "addModelEvaluationCandidate": { args: { path: { "id": string; }; query?: { "tenant_id"?: string; }; headers?: { "X-EduGrade-CSRF"?: "1"; "Idempotency-Key"?: string; }; body: AddModelEvaluationCandidateInput; signal?: AbortSignal; }; response: ModelEvaluationCandidateResponse; };
  "completeModelEvaluationRun": { args: { path: { "id": string; }; query?: { "tenant_id"?: string; }; headers?: { "X-EduGrade-CSRF"?: "1"; "Idempotency-Key"?: string; }; body: ModelEvaluationTransitionInput; signal?: AbortSignal; }; response: ModelEvaluationRunResponse; };
  "invalidateModelEvaluationRun": { args: { path: { "id": string; }; query?: { "tenant_id"?: string; }; headers?: { "X-EduGrade-CSRF"?: "1"; "Idempotency-Key"?: string; }; body: ModelEvaluationTransitionInput; signal?: AbortSignal; }; response: ModelEvaluationRunResponse; };
  "listModelApprovals": { args: { query?: { "tenant_id"?: string; }; signal?: AbortSignal; }; response: ModelApprovalList; };
  "createModelApproval": { args: { headers?: { "X-EduGrade-CSRF"?: "1"; "Idempotency-Key"?: string; }; body: CreateModelApprovalInput; signal?: AbortSignal; }; response: ModelApprovalResponse; };
  "revokeModelApproval": { args: { path: { "id": string; }; query?: { "tenant_id"?: string; }; headers?: { "X-EduGrade-CSRF"?: "1"; "Idempotency-Key"?: string; }; body: RevokeModelApprovalInput; signal?: AbortSignal; }; response: ModelApprovalResponse; };
  "getReviewWorkspace": { args: { path: { "id": string; }; signal?: AbortSignal; }; response: ReviewWorkspaceResponse; };
  "getReviewDraft": { args: { path: { "id": string; }; signal?: AbortSignal; }; response: ReviewDraftResponse; };
  "saveReviewDraft": { args: { path: { "id": string; }; headers?: { "Idempotency-Key"?: string; }; body: SaveReviewDraftRequest; signal?: AbortSignal; }; response: SaveReviewDraftResponse; };
  "reprocessSegmentScore": { args: { path: { "id": string; }; headers?: { "Idempotency-Key"?: string; }; body: ReprocessSegmentScoreRequest; signal?: AbortSignal; }; response: ScoringRunResponse; };
  "verifyEvidence": { args: { path: { "id": string; }; headers?: { "Idempotency-Key"?: string; }; body?: Record<string, never>; signal?: AbortSignal; }; response: EvidenceJobResponse; };
  "getExamAutomationResults": { args: { path: { "examId": string; }; signal?: AbortSignal; }; response: ExamAutomationResults; };
  "listAnswerSheetTemplates": { args: { path: { "examId": string; }; signal?: AbortSignal; }; response: EditableAnswerSheetTemplateList; };
  "createAnswerSheetTemplate": { args: { path: { "examId": string; }; headers?: { "Idempotency-Key"?: string; }; body: CreateAnswerSheetTemplateRequest; signal?: AbortSignal; }; response: EditableAnswerSheetTemplateResponse; };
  "updateAnswerSheetTemplate": { args: { path: { "id": string; }; headers?: { "Idempotency-Key"?: string; }; body: UpdateAnswerSheetTemplateRequest; signal?: AbortSignal; }; response: EditableAnswerSheetTemplateResponse; };
  "cloneAnswerSheetTemplate": { args: { path: { "id": string; }; headers?: { "Idempotency-Key"?: string; }; signal?: AbortSignal; }; response: EditableAnswerSheetTemplateResponse; };
  "labelOMRCalibrationCase": { args: { path: { "id": string; "caseId": string; }; headers?: { "Idempotency-Key"?: string; }; body: LabelOMRCalibrationCaseRequest; signal?: AbortSignal; }; response: OMRCalibrationResponse; };
  "approveOMRCalibration": { args: { path: { "id": string; }; headers?: { "Idempotency-Key"?: string; }; body: ApproveOMRCalibrationRequest; signal?: AbortSignal; }; response: OMRCalibrationResponse; };
  "revokeOMRCalibration": { args: { path: { "id": string; }; headers?: { "Idempotency-Key"?: string; }; body: EndOMRCalibrationRequest; signal?: AbortSignal; }; response: OMRCalibrationResponse; };
  "discardOMRCalibration": { args: { path: { "id": string; }; headers?: { "Idempotency-Key"?: string; }; body: EndOMRCalibrationRequest; signal?: AbortSignal; }; response: OMRCalibrationResponse; };
  "listManagedModelAPIConfigs": { args: { query: { "tenant_id": string; }; signal?: AbortSignal; }; response: ManagedModelAPIConfigList; };
  "createManagedModelAPIConfig": { args: { headers?: { "X-EduGrade-CSRF"?: "1"; "Idempotency-Key"?: string; }; body: CreateManagedModelAPIInput; signal?: AbortSignal; }; response: ManagedModelAPICreated; };
  "resolveManagedModelAPIProvider": { args: { headers?: { "X-EduGrade-CSRF"?: "1"; "Idempotency-Key"?: string; }; body: ResolveManagedModelAPIProviderInput; signal?: AbortSignal; }; response: ResolvedManagedModelAPIProvider; };
  "validateManagedModelAPIConfig": { args: { headers?: { "X-EduGrade-CSRF"?: "1"; "Idempotency-Key"?: string; }; body: AutoManagedModelAPIConfigInput; signal?: AbortSignal; }; response: ManagedModelAPIValidation; };
  "listAvailableManagedModels": { args: { headers?: { "X-EduGrade-CSRF"?: "1"; "Idempotency-Key"?: string; }; body: AutoManagedModelAPIInput; signal?: AbortSignal; }; response: ManagedModelDiscoveryResult; };
  "autoCreateManagedModelAPIConfig": { args: { headers?: { "X-EduGrade-CSRF"?: "1"; "Idempotency-Key"?: string; }; body: AutoManagedModelAPIConfigInput; signal?: AbortSignal; }; response: ManagedModelAPICreated; };
  "probeManagedModelAPIConfig": { args: { path: { "id": string; }; query: { "tenant_id": string; "mode"?: ManagedAPIProbeMode; "force"?: boolean; }; headers?: { "X-EduGrade-CSRF"?: "1"; "Idempotency-Key"?: string; }; signal?: AbortSignal; }; response: ManagedModelAPIProbeResponse; };
  "listExamQuestions": { args: { path: { "examId": string; }; signal?: AbortSignal; }; response: ExamPaperQuestionListResponse; };
  "createExamQuestion": { args: { path: { "examId": string; }; headers?: { "X-EduGrade-CSRF"?: "1"; "Idempotency-Key"?: string; }; body: CreateExamQuestionRequest; signal?: AbortSignal; }; response: ExamPaperQuestionResponse; };
  "updateExamQuestion": { args: { path: { "id": string; }; headers?: { "X-EduGrade-CSRF"?: "1"; "Idempotency-Key"?: string; }; body: UpdateExamQuestionRequest; signal?: AbortSignal; }; response: ExamPaperQuestionResponse; };
  "deleteExamQuestion": { args: { path: { "id": string; }; headers?: { "X-EduGrade-CSRF"?: "1"; "Idempotency-Key"?: string; }; signal?: AbortSignal; }; response: DeleteExamQuestionResponse; };
  "createExamQuestionRubric": { args: { path: { "id": string; }; headers?: { "X-EduGrade-CSRF"?: "1"; "Idempotency-Key"?: string; }; body: CreateExamQuestionRubricRequest; signal?: AbortSignal; }; response: ExamPaperRubricResponse; };
  "updateSubmissionStatus": { args: { path: { "id": string; }; headers?: { "Idempotency-Key"?: string; }; body: UpdateSubmissionStatusRequest; signal?: AbortSignal; }; response: SubmissionDetailResponse; };
  "getSubmissionOcrTask": { args: { path: { "id": string; }; signal?: AbortSignal; }; response: SubmissionOcrTaskResponse; };
  "getMatchingQueue": { args: { path: { "id": string; }; query?: { "view"?: "submissions" | "candidates"; "limit"?: number; "cursor"?: string; "submission_id"?: string; "search"?: string; }; signal?: AbortSignal; }; response: CaptureMatchingQueueResponse; };
  "confirmStudentMatch": { args: { path: { "id": string; }; headers?: { "Idempotency-Key"?: string; }; body: CaptureStudentMatchRequest; signal?: AbortSignal; }; response: CaptureStudentMatchResponse; };
  "markStudentUnknown": { args: { path: { "id": string; }; headers?: { "Idempotency-Key"?: string; }; body: CaptureStudentUnknownRequest; signal?: AbortSignal; }; response: CaptureStudentMatchResponse; };
  "splitCaptureSubmission": { args: { path: { "id": string; }; query?: { "view"?: "changes"; }; headers?: { "Idempotency-Key"?: string; }; body: CaptureSubmissionSplitRequest; signal?: AbortSignal; }; response: CaptureSubmissionSplitChanges | CaptureMatchingQueue; };
  "mergeCaptureSubmissions": { args: { path: { "id": string; }; query?: { "view"?: "changes"; }; headers?: { "Idempotency-Key"?: string; }; body: CaptureSubmissionsMergeRequest; signal?: AbortSignal; }; response: CaptureSubmissionsMergeChanges | CaptureMatchingQueue; };
  "closeAppeal": { args: { path: { "id": string; }; body: LegacyAppealCloseRequest; signal?: AbortSignal; }; response: LegacyAppealResponse; };
  "finalizeExamGrades": { args: { path: { "examId": string; }; headers?: { "X-EduGrade-CSRF"?: "1"; "Idempotency-Key"?: string; }; signal?: AbortSignal; }; response: ScoreFinalizeResult; };
  "listExamGrades": { args: { path: { "examId": string; }; query?: { "status"?: string; "q"?: string; "limit"?: number; "cursor"?: string; }; signal?: AbortSignal; }; response: ScoreGradePage; };
  "checkExamGradeQuality": { args: { path: { "examId": string; }; query?: { "stage"?: "confirmation" | "publish"; "require_publish"?: boolean; }; signal?: AbortSignal; }; response: ScoreGradeQualityCheckResult; };
  "updateOrganizationTenantStatus": { args: { path: { "id": string; }; headers?: { "X-EduGrade-CSRF"?: "1"; "Idempotency-Key"?: string; }; body: UpdateOrganizationTenantStatusRequest; signal?: AbortSignal; }; response: OrganizationTenantResponse; };
  "importOrganizationStudentsCSV": { args: { headers?: { "X-EduGrade-CSRF"?: "1"; "Idempotency-Key"?: string; }; body: string; signal?: AbortSignal; }; response: OrganizationStudentImportResponse; };
  "listSessions": { args: { signal?: AbortSignal; }; response: DeviceSessionListResponse; };
  "revokeSession": { args: { path: { "id": string; }; headers?: { "X-EduGrade-CSRF"?: "1"; "Idempotency-Key"?: string; }; signal?: AbortSignal; }; response: RevokeSessionResponse; };
  "logoutAll": { args: { headers?: { "X-EduGrade-CSRF"?: "1"; "Idempotency-Key"?: string; }; signal?: AbortSignal; }; response: LogoutAllResponse; };
  "listAssignableRoles": { args: { signal?: AbortSignal; }; response: AssignableRoleListResponse; };
  "listOrganizationTenants": { args: { query?: { "q"?: string; "limit"?: number; "cursor"?: string; }; signal?: AbortSignal; }; response: OrganizationTenantPage; };
  "createOrganizationTenant": { args: { headers?: { "X-EduGrade-CSRF"?: "1"; "Idempotency-Key"?: string; }; body: CreateOrganizationTenantRequest; signal?: AbortSignal; }; response: OrganizationTenantResponse; };
  "listOrganizationSchools": { args: { signal?: AbortSignal; }; response: OrganizationSchoolListResponse; };
  "createOrganizationSchool": { args: { headers?: { "X-EduGrade-CSRF"?: "1"; "Idempotency-Key"?: string; }; body: CreateOrganizationSchoolRequest; signal?: AbortSignal; }; response: OrganizationSchoolResponse; };
  "listOrganizationAcademicYears": { args: { query?: { "school_id"?: string; }; signal?: AbortSignal; }; response: OrganizationAcademicYearListResponse; };
  "listOrganizationGradeCohorts": { args: { query?: { "school_id"?: string; }; signal?: AbortSignal; }; response: OrganizationGradeCohortListResponse; };
  "listOrganizationStudentEnrollments": { args: { path: { "id": string; }; signal?: AbortSignal; }; response: OrganizationStudentEnrollmentListResponse; };
  "getOcrAvailability": { args: { signal?: AbortSignal; }; response: OcrAvailability; };
  "getAIGradingStatus": { args: { signal?: AbortSignal; }; response: AIGradingStatusResponse; };
  "updateExamStatus": { args: { path: { "id": string; }; headers?: { "Idempotency-Key"?: string; }; body: SingleExamStatusRequest; signal?: AbortSignal; }; response: ExamDetailResponse; };
  "archiveExam": { args: { path: { "id": string; }; headers?: { "Idempotency-Key"?: string; }; body?: { "expected_revision"?: number; }; signal?: AbortSignal; }; response: unknown; };
  "getExamRosterReport": { args: { path: { "examId": string; }; signal?: AbortSignal; }; response: ScoreRosterResponse; };
  "getDashboardSummary": { args: { signal?: AbortSignal; }; response: DashboardSummary; };
  "getExamGradingAIPlan": { args: { path: { "examId": string; }; signal?: AbortSignal; }; response: GradingAIPlanDetail; };
  "saveExamGradingAIPlan": { args: { path: { "examId": string; }; body: GradingAIPlanInput; signal?: AbortSignal; }; response: GradingAIPlanDetail; };
  "probeExamGradingAIModel": { args: { path: { "examId": string; }; body: ProbeGradingAIModelRequest; signal?: AbortSignal; }; response: GradingVisionProbe; };
  "suggestQuestionMathRubricDraft": { args: { path: { "examId": string; "questionId": string; }; body: QuestionMathRubricDraftRequest; signal?: AbortSignal; }; response: MathRubricDraftResponse; };
  "getPlatformModelApplications": { args: { query: { "tenant_id": string; }; signal?: AbortSignal; }; response: ModelApplications; };
  "savePlatformDocumentModelSelection": { args: { body: DocumentModelSelectionInput; signal?: AbortSignal; }; response: { "selection": DocumentModelSelection; }; };
  "getRegradeItemReviewContext": { args: { path: { "itemId": string; }; signal?: AbortSignal; }; response: RegradeReviewContextResponse; };
  "downloadRegradeItemReviewImage": { args: { path: { "itemId": string; }; signal?: AbortSignal; }; response: ApiBlobResponse; };
  "getAnswerGroupMemberContext": { args: { path: { "groupId": string; "segmentId": string; }; signal?: AbortSignal; }; response: AnswerGroupMemberContextResponse; };
  "downloadAnswerGroupMemberImage": { args: { path: { "groupId": string; "segmentId": string; }; signal?: AbortSignal; }; response: ApiBlobResponse; };
  "listExamReviewActors": { args: { path: { "examId": string; }; signal?: AbortSignal; }; response: WorkflowActorsResponse; };
  "listExamProcessingActors": { args: { path: { "examId": string; }; signal?: AbortSignal; }; response: WorkflowActorsResponse; };
  "getProcessingExceptionContext": { args: { path: { "id": string; }; signal?: AbortSignal; }; response: ProcessingExceptionContextResponse; };
  "downloadProcessingExceptionPageImage": { args: { path: { "id": string; }; signal?: AbortSignal; }; response: ApiBlobResponse; };
  "findExamCaptureTargets": { args: { path: { "examId": string; }; query?: { "submission_id"?: string; "student_id"?: string; }; signal?: AbortSignal; }; response: CaptureObjectTargetsResponse; };
  "streamSchoolConversation": { args: { body: SchoolConversationRequest; signal?: AbortSignal; }; response: unknown; };
  "getSchoolAssistantCapabilities": { args: { signal?: AbortSignal; }; response: SchoolAssistantCapabilities; };
  "streamSchoolAssistantQuery": { args: { body: SchoolAssistantQueryRequest; signal?: AbortSignal; }; response: unknown; };
  "previewPaperStructure": { args: { path: { "id": string; }; signal?: AbortSignal; }; response: PaperStructurePreview; };
  "adoptPaperStructure": { args: { path: { "id": string; }; body: AdoptPaperStructureRequest; signal?: AbortSignal; }; response: PaperStructurePreview; };
  "fillPaperImportContent": { args: { path: { "id": string; }; body: FillPaperImportContentRequest; signal?: AbortSignal; }; response: PaperImportContentResult; };
  "getExamScoringReadiness": { args: { path: { "examId": string; }; signal?: AbortSignal; }; response: ScoringReadinessResponse; };
  "getExamScoringSummary": { args: { path: { "examId": string; }; signal?: AbortSignal; }; response: ScoringSummaryResponse; };
  "recordSegmentAnswer": { args: { path: { "id": string; }; body: RecordSegmentAnswerInput; signal?: AbortSignal; }; response: { "answer": SegmentAnswer; }; };
  "createRuleGrade": { args: { path: { "id": string; }; signal?: AbortSignal; }; response: { "grade": ObjectiveGrade; }; };
  "listSegmentAIGrades": { args: { path: { "id": string; }; query?: { "limit"?: number; "cursor"?: string; "scoring_run_item_id"?: string; }; signal?: AbortSignal; }; response: { "grades": Array<ObjectiveGrade>; "has_more"?: boolean; "next_cursor"?: string; "scoring_run_item_id"?: string; }; };
  "listScoringRules": { args: { path: { "id": string; }; signal?: AbortSignal; }; response: { "scoring_rules": Array<ScoringRule>; }; };
  "createScoringRule": { args: { path: { "id": string; }; body: { "rule_type": string; "config": Record<string, unknown>; }; signal?: AbortSignal; }; response: { "scoring_rule": ScoringRule; }; };
  "updateScoringRule": { args: { path: { "id": string; }; body: { "config": Record<string, unknown>; "expected_revision": number; }; signal?: AbortSignal; }; response: { "scoring_rule": ScoringRule; }; };
  "publishScoringRule": { args: { path: { "id": string; }; signal?: AbortSignal; }; response: { "scoring_rule": ScoringRule; }; };
  "getScoringRun": { args: { path: { "runId": string; }; signal?: AbortSignal; }; response: ScoringRunDetailResponse; };
  "listScoringRunAITrials": { args: { path: { "runId": string; }; signal?: AbortSignal; }; response: ScoringTrialListResponse; };
  "createScoringRunAITrial": { args: { path: { "runId": string; }; body: CreateScoringTrialRequest; signal?: AbortSignal; }; response: ScoringTrialResponse; };
  "enqueueScoringRunAITrial": { args: { path: { "runId": string; "trialId": string; }; signal?: AbortSignal; }; response: BatchEnqueueResponse; };
  "decideScoringRunAITrial": { args: { path: { "runId": string; "trialId": string; }; body: DecideScoringTrialRequest; signal?: AbortSignal; }; response: ScoringTrialResponse; };
  "listScoringRunAIBatches": { args: { path: { "runId": string; }; signal?: AbortSignal; }; response: { "batches": Array<SubjectiveGradingBatch>; }; };
  "getFailedSubjectiveBatchSegments": { args: { path: { "batchId": string; }; signal?: AbortSignal; }; response: { "segment_ids": Array<string>; }; };
  "cancelScoringRun": { args: { path: { "runId": string; }; signal?: AbortSignal; }; response: ScoringRunResponse; };
  "retryFailedScoringRun": { args: { path: { "runId": string; }; signal?: AbortSignal; }; response: ScoringRunRetryResponse; };
  "getOMRCalibration": { args: { path: { "id": string; }; signal?: AbortSignal; }; response: OMRCalibrationResponse; };
  "listOMRCalibrations": { args: { path: { "id": string; }; signal?: AbortSignal; }; response: OMRCalibrationListResponse; };
  "createOMRCalibration": { args: { path: { "id": string; }; body: CreateOMRCalibrationRequest; signal?: AbortSignal; }; response: OMRCalibrationResponse; };
  "listPlatformSchools": { args: { query?: { "q"?: string; "status"?: "active" | "disabled"; "activity"?: "today" | "7d" | "30d" | "inactive_30d" | "never"; "model_health"?: "healthy" | "warning" | "unconfigured"; "usage_window"?: "today" | "1d" | "7d" | "30d" | "90d"; "sort"?: "created_at" | "last_activity" | "token_usage" | "student_count"; "order"?: "asc" | "desc"; "limit"?: number; "cursor"?: string; }; signal?: AbortSignal; }; response: PlatformSchoolListResponse; };
  "getPlatformSchool": { args: { path: { "tenant_id": string; }; signal?: AbortSignal; }; response: PlatformSchoolResponse; };
  "listPlatformSchoolMembers": { args: { path: { "tenant_id": string; }; query?: { "q"?: string; "role"?: "school_admin" | "tenant_admin" | "teacher" | "grader" | "arbitrator" | "auditor"; "status"?: "active" | "invited" | "disabled"; }; signal?: AbortSignal; }; response: PlatformSchoolMembersResponse; };
  "getPlatformSchoolUsage": { args: { path: { "tenant_id": string; }; query?: { "window"?: "today" | "1d" | "7d" | "30d" | "90d"; "start_date"?: string; "end_date"?: string; }; signal?: AbortSignal; }; response: PlatformSchoolUsageResponse; };
  "getPlatformSchoolModelHealth": { args: { path: { "tenant_id": string; }; signal?: AbortSignal; }; response: PlatformSchoolModelHealthResponse; };
  "getPlatformSchoolActivity": { args: { path: { "tenant_id": string; }; query?: { "limit"?: number; }; signal?: AbortSignal; }; response: PlatformSchoolActivityResponse; };
  "listPlatformPanelModelBindings": { args: { query: { "tenant_id": string; "education_stage": "junior" | "senior"; "subject_code": string; "archetype_code": string; }; signal?: AbortSignal; }; response: PanelModelRoleBindingList; };
  "savePlatformPanelModelBinding": { args: { body: PanelModelRoleBindingInput; signal?: AbortSignal; }; response: PanelModelRoleBindingResponse; };
  "getManagedChatModel": { args: { signal?: AbortSignal; }; response: ManagedChatModelResponse; };
  "createManagedChatCompletion": { args: { body: ManagedChatRequest; signal?: AbortSignal; }; response: ManagedChatCompletionResponse; };
  "streamManagedChatCompletion": { args: { body: ManagedChatRequest; signal?: AbortSignal; }; response: unknown; };
  "createSubjectiveAIGrade": { args: { path: { "id": string; }; body: SubjectiveAIGradeRequest; signal?: AbortSignal; }; response: SubjectiveAIGradeResponse; };
  "getMathRubricScore": { args: { path: { "segmentId": string; }; signal?: AbortSignal; }; response: MathRubricScoreResponse; };
  "getMathUnderstandingRuntimeInput": { args: { path: { "taskId": string; }; signal?: AbortSignal; }; response: MathUnderstandingRuntimeInputResponse; };
  "completeMathUnderstandingRuntimeTask": { args: { path: { "taskId": string; }; body: CompleteMathUnderstandingRuntimeRequest; signal?: AbortSignal; }; response: MathUnderstandingRuntimeResponse; };
  "getMathVerificationRuntimeInput": { args: { path: { "taskId": string; }; signal?: AbortSignal; }; response: MathVerificationRuntimeInputResponse; };
  "completeMathVerificationRuntimeTask": { args: { path: { "taskId": string; }; body: CompleteMathVerificationRuntimeRequest; signal?: AbortSignal; }; response: MathVerificationRuntimeResponse; };
  "failMathVerificationRuntimeTask": { args: { path: { "taskId": string; }; body: FailMathVerificationRuntimeRequest; signal?: AbortSignal; }; response: MathVerificationFailureResponse; };
  "prepareWorkerNormalizedUpload": { args: { headers: { "X-EduGrade-Worker-Task-ID": string; "X-EduGrade-Worker-Lease-Token": string; "X-EduGrade-Worker-Service": string; "X-EduGrade-Worker-Instance-ID": string; }; body: { "lease_token": string; "content_type": "image/png"; "byte_size": number; "sha256": string; "pixel_width": number; "pixel_height": number; }; signal?: AbortSignal; }; response: { "file_id": string; "upload_url": string; "upload_method": "PUT"; "upload_headers": { "Content-Type": string; "Content-Length": string; "If-None-Match": string; "X-Amz-Checksum-Sha256": string; }; "expires_at": string; "expected_sha256": string; } | { "existing_file": { "id": string; "hash_sha256": string; }; }; };
  "commitWorkerNormalizedUpload": { args: { path: { "fileId": string; }; headers: { "X-EduGrade-Worker-Task-ID": string; "X-EduGrade-Worker-Lease-Token": string; "X-EduGrade-Worker-Service": string; "X-EduGrade-Worker-Instance-ID": string; }; body: { "lease_token": string; }; signal?: AbortSignal; }; response: { "file": { "id": string; "hash_sha256": string; }; }; };
  "reportWorkerTaskFailure": { args: { path: { "taskId": string; }; headers: { "X-EduGrade-Worker-Task-ID": string; "X-EduGrade-Worker-Lease-Token": string; "X-EduGrade-Worker-Service": string; "X-EduGrade-Worker-Instance-ID": string; "Idempotency-Key": string; }; body: WorkerTaskFailureRequest; signal?: AbortSignal; }; response: WorkerTaskFailureResponse; };
  "reportWorkerTaskFailureLegacy": { args: { path: { "taskId": string; }; headers: { "X-EduGrade-Worker-Task-ID": string; "X-EduGrade-Worker-Lease-Token": string; "X-EduGrade-Worker-Service": string; "X-EduGrade-Worker-Instance-ID": string; "Idempotency-Key": string; }; body: WorkerTaskFailureRequest; signal?: AbortSignal; }; response: WorkerTaskFailureResponse; };
  "prepareCaptureDecodeUpload": { args: { path: { "fileId": string; }; headers: { "X-EduGrade-Worker-Task-ID": string; "X-EduGrade-Worker-Lease-Token": string; "X-EduGrade-Worker-Service": string; "X-EduGrade-Worker-Instance-ID": string; }; body: CaptureDecodeUploadRequest; signal?: AbortSignal; }; response: CaptureDecodeUploadPrepared; };
  "commitCaptureDecodeUpload": { args: { path: { "fileId": string; "intentId": string; }; headers: { "X-EduGrade-Worker-Task-ID": string; "X-EduGrade-Worker-Lease-Token": string; "X-EduGrade-Worker-Service": string; "X-EduGrade-Worker-Instance-ID": string; }; body: CaptureDecodeUploadCommitRequest; signal?: AbortSignal; }; response: CaptureDecodeUploadVerified; };
  "completeCaptureFileDecode": { args: { path: { "fileId": string; }; headers: { "X-EduGrade-Worker-Task-ID": string; "X-EduGrade-Worker-Lease-Token": string; "X-EduGrade-Worker-Service": string; "X-EduGrade-Worker-Instance-ID": string; }; body: CaptureFileDecodeResultRequest; signal?: AbortSignal; }; response: CaptureFileResponse; };
  "reportCaptureFileFailure": { args: { path: { "fileId": string; }; headers: { "X-EduGrade-Worker-Task-ID": string; "X-EduGrade-Worker-Lease-Token": string; "X-EduGrade-Worker-Service": string; "X-EduGrade-Worker-Instance-ID": string; }; body: WorkerSourceFailureRequest; signal?: AbortSignal; }; response: CaptureFileFailureResponse; };
  "reportCaptureFileFailureLegacy": { args: { path: { "fileId": string; }; headers: { "X-EduGrade-Worker-Task-ID": string; "X-EduGrade-Worker-Lease-Token": string; "X-EduGrade-Worker-Service": string; "X-EduGrade-Worker-Instance-ID": string; }; body: WorkerSourceFailureRequest; signal?: AbortSignal; }; response: CaptureFileFailureResponse; };
  "preparePageRegistrationUpload": { args: { path: { "runId": string; }; headers: { "X-EduGrade-Worker-Task-ID": string; "X-EduGrade-Worker-Lease-Token": string; "X-EduGrade-Worker-Service": string; "X-EduGrade-Worker-Instance-ID": string; }; body: RegistrationUploadRequest; signal?: AbortSignal; }; response: CaptureDecodeUploadPrepared; };
  "commitPageRegistrationUpload": { args: { path: { "runId": string; "intentId": string; }; headers: { "X-EduGrade-Worker-Task-ID": string; "X-EduGrade-Worker-Lease-Token": string; "X-EduGrade-Worker-Service": string; "X-EduGrade-Worker-Instance-ID": string; }; body: CaptureDecodeUploadCommitRequest; signal?: AbortSignal; }; response: CaptureDecodeUploadVerified; };
  "completePageRegistration": { args: { path: { "runId": string; }; headers: { "X-EduGrade-Worker-Task-ID": string; "X-EduGrade-Worker-Lease-Token": string; "X-EduGrade-Worker-Service": string; "X-EduGrade-Worker-Instance-ID": string; }; body: CaptureRegistrationResultRequest; signal?: AbortSignal; }; response: CaptureRegistrationCompletionResponse; };
  "reportPageRegistrationFailure": { args: { path: { "runId": string; }; headers: { "X-EduGrade-Worker-Task-ID": string; "X-EduGrade-Worker-Lease-Token": string; "X-EduGrade-Worker-Service": string; "X-EduGrade-Worker-Instance-ID": string; }; body: WorkerSourceFailureRequest; signal?: AbortSignal; }; response: PageRegistrationFailureResponse; };
  "reportPageRegistrationFailureLegacy": { args: { path: { "runId": string; }; headers: { "X-EduGrade-Worker-Task-ID": string; "X-EduGrade-Worker-Lease-Token": string; "X-EduGrade-Worker-Service": string; "X-EduGrade-Worker-Instance-ID": string; }; body: WorkerSourceFailureRequest; signal?: AbortSignal; }; response: PageRegistrationFailureResponse; };
  "reportPageTemplateMatchFailure": { args: { path: { "runId": string; }; headers: { "X-EduGrade-Worker-Task-ID": string; "X-EduGrade-Worker-Lease-Token": string; "X-EduGrade-Worker-Service": string; "X-EduGrade-Worker-Instance-ID": string; }; body: WorkerSourceFailureRequest; signal?: AbortSignal; }; response: PageTemplateMatchFailureResponse; };
  "reportPageTemplateMatchFailureLegacy": { args: { path: { "runId": string; }; headers: { "X-EduGrade-Worker-Task-ID": string; "X-EduGrade-Worker-Lease-Token": string; "X-EduGrade-Worker-Service": string; "X-EduGrade-Worker-Instance-ID": string; }; body: WorkerSourceFailureRequest; signal?: AbortSignal; }; response: PageTemplateMatchFailureResponse; };
  "reportOcrTaskFailure": { args: { path: { "id": string; }; headers: { "X-EduGrade-Worker-Task-ID": string; "X-EduGrade-Worker-Lease-Token": string; "X-EduGrade-Worker-Service": string; "X-EduGrade-Worker-Instance-ID": string; }; body: OcrTaskFailureRequest; signal?: AbortSignal; }; response: OcrTaskFailureResponse; };
  "reportOcrTaskFailureLegacy": { args: { path: { "id": string; }; headers: { "X-EduGrade-Worker-Task-ID": string; "X-EduGrade-Worker-Lease-Token": string; "X-EduGrade-Worker-Service": string; "X-EduGrade-Worker-Instance-ID": string; }; body: OcrTaskFailureRequest; signal?: AbortSignal; }; response: OcrTaskFailureResponse; };
  "reportMathVerificationRuntimeFailure": { args: { path: { "taskId": string; }; headers: { "X-EduGrade-Worker-Task-ID": string; "X-EduGrade-Worker-Lease-Token": string; "X-EduGrade-Worker-Service": string; "X-EduGrade-Worker-Instance-ID": string; }; body: FailMathVerificationRuntimeRequest; signal?: AbortSignal; }; response: MathVerificationFailureResponse; };
  "login": { args: { body: AuthLoginRequest; signal?: AbortSignal; }; response: AuthLoginResponse; };
  "getCurrentUser": { args: { signal?: AbortSignal; }; response: { "user": AuthUser; }; };
  "logout": { args: { headers?: { "X-EduGrade-CSRF"?: "1"; }; signal?: AbortSignal; }; response: { "status": "logged_out"; }; };
  "changePassword": { args: { headers?: { "X-EduGrade-CSRF"?: "1"; }; body: { "current_password": string; "new_password": string; }; signal?: AbortSignal; }; response: { "status": "password_changed"; "revoked_count": number; }; };
  "startWechatLogin": { args: { body: WechatLoginStartRequest; signal?: AbortSignal; }; response: WechatLoginChallenge; };
  "completeWechatAuthorization": { args: { query: { "code": string; "state": string; }; signal?: AbortSignal; }; response: unknown; };
  "pollWechatLogin": { args: { body: WechatLoginPollRequest; signal?: AbortSignal; }; response: WechatLoginStatus; };
  "createAccessToken": { args: { body: AuthLoginRequest; signal?: AbortSignal; }; response: AuthTokenResponse; };
  "lockPublicComputerSession": { args: { signal?: AbortSignal; }; response: SessionLockResponse; };
  "reauthenticateSession": { args: { body: ReauthenticateRequest; signal?: AbortSignal; }; response: ReauthenticateResponse; };
  "listPersonalSecurityEvents": { args: { signal?: AbortSignal; }; response: SecurityEventListResponse; };
  "verifyAccountActivation": { args: { body: OneTimeTokenRequest; signal?: AbortSignal; }; response: ActivationPreviewResponse; };
  "completeAccountActivation": { args: { body: CompleteOneTimePasswordRequest; signal?: AbortSignal; }; response: ActivationCompleteResponse; };
  "verifyCredentialRecovery": { args: { body: OneTimeTokenRequest; signal?: AbortSignal; }; response: RecoveryPreviewResponse; };
  "completeCredentialRecovery": { args: { body: CompleteOneTimePasswordRequest; signal?: AbortSignal; }; response: RecoveryCompleteResponse; };
  "createManagedUserCredentialRecovery": { args: { path: { "id": string; }; signal?: AbortSignal; }; response: ManagedUserRecoveryResponse; };
  "reissueManagedUserActivation": { args: { path: { "id": string; }; signal?: AbortSignal; }; response: ManagedUserActivationDeliveryResponse; };
  "updateManagedUserStatus": { args: { path: { "id": string; }; body: { "status": "active" | "disabled"; }; signal?: AbortSignal; }; response: { "user": { "id": string; "username": string; "display_name": string; "status": "active" | "disabled"; "roles": Array<string>; "school_id"?: string; "phone_masked"?: string; "employee_no"?: string; "activated_at"?: string; "last_login_at"?: string; "created_at"?: string; "class_ids"?: Array<string>; }; }; };
  "listSubmissionPageQualityRuns": { args: { path: { "id": string; }; signal?: AbortSignal; }; response: { "runs": Array<Record<string, unknown>>; }; };
  "recoverCaptureUpload": { args: { path: { "id": string; }; signal?: AbortSignal; }; response: CaptureUploadRecoveryResponse; };
  "recoverCaptureBatchCommand": { args: { path: { "examId": string; "commandId": string; }; signal?: AbortSignal; }; response: CaptureBatchCommandResponse; };
  "listExamCaptureBatches": { args: { path: { "examId": string; }; query?: { "limit"?: number; "cursor"?: string; }; signal?: AbortSignal; }; response: CaptureBatchListResponse; };
  "createCaptureBatch": { args: { path: { "examId": string; }; headers: { "Idempotency-Key": string; }; body: CaptureBatchCreateRequest; signal?: AbortSignal; }; response: CaptureBatchResponse; };
  "getExam": { args: { path: { "id": string; }; signal?: AbortSignal; }; response: ExamDetailResponse; };
  "updateExam": { args: { path: { "id": string; }; body: SingleExamUpdateRequest; signal?: AbortSignal; }; response: ExamDetailResponse; };
  "listExamTemplates": { args: { query?: { "education_stage"?: string; "exam_type"?: string; }; signal?: AbortSignal; }; response: ExamTemplateListResponse; };
  "listExams": { args: { query?: { "limit"?: number; "cursor"?: string; "status"?: string; "school_id"?: string; }; signal?: AbortSignal; }; response: ExamPage; };
  "createExam": { args: { headers: { "Idempotency-Key": string; }; body: SingleExamCreateRequest; signal?: AbortSignal; }; response: ExamDetailResponse; };
  "refreshExamCandidates": { args: { path: { "examId": string; }; signal?: AbortSignal; }; response: CandidateRefreshResponse; };
  "getExamWorkspace": { args: { path: { "examId": string; }; signal?: AbortSignal; }; response: ExamWorkspaceResponse; };
  "getSubmission": { args: { path: { "id": string; }; signal?: AbortSignal; }; response: SubmissionDetailResponse; };
  "listSubmissionPages": { args: { path: { "id": string; }; signal?: AbortSignal; }; response: SubmissionPagesResponse; };
  "addSubmissionPage": { args: { path: { "id": string; }; headers?: { "Idempotency-Key"?: string; }; body: AddSubmissionPageRequest; signal?: AbortSignal; }; response: ReplaceSubmissionPageResponse; };
  "replaceSubmissionPage": { args: { path: { "id": string; "pageNo": number; }; body: ReplaceSubmissionPageRequest; signal?: AbortSignal; }; response: ReplaceSubmissionPageResponse; };
  "listSubmissionOcrTasks": { args: { path: { "id": string; }; query?: { "limit"?: number; "cursor"?: string; }; signal?: AbortSignal; }; response: SubmissionOcrTaskListResponse; };
  "createSubmissionOcrTask": { args: { path: { "id": string; }; headers: { "Idempotency-Key": string; }; body: CreateSubmissionOcrTaskRequest; signal?: AbortSignal; }; response: SubmissionOcrTaskResponse; };
  "listSubmissionAnswerSegments": { args: { path: { "id": string; }; signal?: AbortSignal; }; response: SubmissionAnswerSegmentListResponse; };
  "checkSubmissionPageCompleteness": { args: { path: { "id": string; }; signal?: AbortSignal; }; response: SubmissionQualityCheckResponse; };
  "listExamSubmissions": { args: { path: { "examId": string; }; query?: { "limit"?: number; "cursor"?: string; }; signal?: AbortSignal; }; response: SubmissionPage; };
  "createSubmission": { args: { path: { "examId": string; }; headers: { "Idempotency-Key": string; }; body: CreateSubmissionRequest; signal?: AbortSignal; }; response: SubmissionDetailResponse; };
  "assignReviewTask": { args: { path: { "id": string; }; body: ReviewQueueAssignRequest; signal?: AbortSignal; }; response: ReviewTaskDetailResponse; };
  "batchAssignReviewTasks": { args: { body: ReviewQueueBatchAssignRequest; signal?: AbortSignal; }; response: ReviewQueueBatchAssignResponse; };
  "claimNextReviewTask": { args: { headers: { "Idempotency-Key": string; }; body: ReviewQueueClaimRequest; signal?: AbortSignal; }; response: ReviewTaskDetailResponse; };
  "renewReviewTask": { args: { path: { "id": string; }; signal?: AbortSignal; }; response: ReviewQueueRenewResponse; };
  "releaseReviewTask": { args: { path: { "id": string; }; signal?: AbortSignal; }; response: ReviewTaskDetailResponse; };
  "returnReviewTask": { args: { path: { "id": string; }; body: ReviewQueueReturnRequest; signal?: AbortSignal; }; response: ReviewTaskDetailResponse; };
  "getReviewTask": { args: { path: { "id": string; }; signal?: AbortSignal; }; response: ReviewTaskDetailResponse; };
  "getGatewayHealth": { args: { signal?: AbortSignal; }; response: GatewayHealthResponse; };
  "getSystemStatus": { args: { signal?: AbortSignal; }; response: SystemStatusResponse; };
  "listReviewTasks": { args: { query?: { "limit"?: number; "cursor"?: string; "status"?: string; "assigned_to"?: string; "exam_id"?: string; "question_id"?: string; "q"?: string; "unassigned"?: boolean; "subject"?: string; "statistics"?: boolean; }; signal?: AbortSignal; }; response: ReviewTaskPage; };
  "getReviewTaskContext": { args: { path: { "taskId": string; }; signal?: AbortSignal; }; response: ReviewTaskContextResponse; };
  "listReviewAnnotations": { args: { path: { "taskId": string; }; signal?: AbortSignal; }; response: ReviewAnnotationListResponse; };
  "createReviewAnnotation": { args: { path: { "taskId": string; }; body: CreateReviewAnnotationRequest; signal?: AbortSignal; }; response: ReviewAnnotationResponse; };
  "getReviewAnnotation": { args: { path: { "annotationId": string; }; signal?: AbortSignal; }; response: ReviewAnnotationResponse; };
  "updateReviewAnnotation": { args: { path: { "annotationId": string; }; body: UpdateReviewAnnotationRequest; signal?: AbortSignal; }; response: ReviewAnnotationResponse; };
  "deleteReviewAnnotation": { args: { path: { "annotationId": string; }; body: DeleteRevisionRequest; signal?: AbortSignal; }; response: void; };
  "nominateGoldPaper": { args: { path: { "examId": string; "questionId": string; }; body: NominateGoldPaperRequest; signal?: AbortSignal; }; response: GoldPaperResponse; };
  "getGoldCoverage": { args: { path: { "examId": string; "questionId": string; }; signal?: AbortSignal; }; response: GoldCoverageResponse; };
  "listGoldPapers": { args: { query?: { "exam_id"?: string; "question_id"?: string; "status"?: GoldPaperStatus; }; signal?: AbortSignal; }; response: GoldPaperListResponse; };
  "getGoldPaper": { args: { path: { "goldPaperId": string; }; signal?: AbortSignal; }; response: GoldPaperResponse; };
  "createGoldPaperVersion": { args: { path: { "goldPaperId": string; }; body: CreateGoldPaperVersionRequest; signal?: AbortSignal; }; response: GoldPaperResponse; };
  "approveGoldPaperVersion": { args: { path: { "goldPaperId": string; "version": number; }; signal?: AbortSignal; }; response: GoldPaperResponse; };
  "retireGoldPaper": { args: { path: { "goldPaperId": string; }; body: RetireGoldPaperRequest; signal?: AbortSignal; }; response: GoldPaperResponse; };
  "getCalibrationPolicy": { args: { path: { "examId": string; "questionId": string; }; signal?: AbortSignal; }; response: CalibrationPolicyResponse; };
  "putCalibrationPolicy": { args: { path: { "examId": string; "questionId": string; }; body: PutCalibrationPolicyRequest; signal?: AbortSignal; }; response: CalibrationPolicyResponse; };
  "createCalibrationSession": { args: { path: { "examId": string; "questionId": string; }; body: CreateCalibrationSessionRequest; signal?: AbortSignal; }; response: CalibrationSessionResponse; };
  "getCalibrationSession": { args: { path: { "calibrationSessionId": string; }; signal?: AbortSignal; }; response: CalibrationSessionResponse; };
  "submitCalibrationAttempt": { args: { path: { "calibrationSessionId": string; }; body: SubmitCalibrationAttemptRequest; signal?: AbortSignal; }; response: SubmitCalibrationAttemptResponse; };
  "getGraderQualification": { args: { path: { "examId": string; "questionId": string; }; query?: { "grader_id"?: string; }; signal?: AbortSignal; }; response: GraderQualificationResponse; };
  "buildAnswerGroups": { args: { path: { "examId": string; "questionId": string; }; body: BuildAnswerGroupsRequest; signal?: AbortSignal; }; response: BuildAnswerGroupsResponse; };
  "listAnswerGroups": { args: { path: { "examId": string; "questionId": string; }; signal?: AbortSignal; }; response: AnswerGroupListResponse; };
  "listAnswerGroupSummaries": { args: { path: { "examId": string; "questionId": string; }; query?: { "limit"?: number; "cursor"?: string; }; signal?: AbortSignal; }; response: AnswerGroupSummaryListResponse; };
  "getAnswerGroupMetrics": { args: { path: { "examId": string; "questionId": string; }; signal?: AbortSignal; }; response: AnswerGroupMetricsResponse; };
  "getAnswerGroup": { args: { path: { "groupId": string; }; signal?: AbortSignal; }; response: AnswerGroupResponse; };
  "reviewAnswerGroupSample": { args: { path: { "groupId": string; "segmentId": string; }; body: ReviewAnswerGroupSampleRequest; signal?: AbortSignal; }; response: AnswerGroupMutationResponse; };
  "putAnswerGroupDecision": { args: { path: { "groupId": string; }; body: PutAnswerGroupDecisionRequest; signal?: AbortSignal; }; response: AnswerGroupMutationResponse; };
  "confirmAnswerGroup": { args: { path: { "groupId": string; }; body: ConfirmAnswerGroupRequest; signal?: AbortSignal; }; response: ConfirmAnswerGroupResponse; };
  "rollbackAnswerGroup": { args: { path: { "groupId": string; }; body: RollbackAnswerGroupRequest; signal?: AbortSignal; }; response: RollbackAnswerGroupResponse; };
  "listAppeals": { args: { query?: { "limit"?: number; "cursor"?: string; "exam_id"?: string; "student_id"?: string; "status"?: string; }; signal?: AbortSignal; }; response: AppealPage; };
  "enqueueSubjectiveGradingBatch": { args: { path: { "batchId": string; }; signal?: AbortSignal; }; response: BatchEnqueueResponse; };
  "listAssessmentSubjectProfiles": { args: { query?: { "stage"?: EducationStage; "subject"?: SubjectCode; }; signal?: AbortSignal; }; response: SubjectProfileListResponse; };
  "listAssessmentQuestionArchetypes": { args: { signal?: AbortSignal; }; response: QuestionArchetypeListResponse; };
  "getExamQuestionAssessmentProfile": { args: { path: { "examId": string; "questionId": string; }; signal?: AbortSignal; }; response: QuestionAssessmentProfileResponse; };
  "putExamQuestionAssessmentProfile": { args: { path: { "examId": string; "questionId": string; }; body: PutQuestionAssessmentProfileRequest; signal?: AbortSignal; }; response: QuestionAssessmentProfileResponse; };
  "getExamQuestionAssessmentSnapshot": { args: { path: { "examId": string; "questionId": string; }; signal?: AbortSignal; }; response: ExamQuestionAssessmentSnapshotResponse; };
  "getExamQualityDashboard": { args: { path: { "examId": string; }; signal?: AbortSignal; }; response: QualityDashboardResponse; };
  "getAIEligibilityPolicy": { args: { query?: { "subject_code"?: string; "education_stage"?: string; "archetype_code"?: string; "risk_tier"?: string; "tenant_id"?: string; }; signal?: AbortSignal; }; response: AIEligibilityPolicyResponse; };
  "putAIEligibilityPolicy": { args: { query?: { "tenant_id"?: string; }; body: PutAIEligibilityPolicyRequest; signal?: AbortSignal; }; response: AIEligibilityPolicyResponse; };
  "getAIEligibilityDecision": { args: { path: { "runItemId": string; }; query?: { "tenant_id"?: string; }; signal?: AbortSignal; }; response: AIEligibilityDecisionResponse; };
  "listGradingEvaluations": { args: { query?: { "limit"?: number; "tenant_id"?: string; }; signal?: AbortSignal; }; response: GradingEvaluationRunListResponse; };
  "createGradingEvaluation": { args: { query?: { "tenant_id"?: string; }; body: CreateGradingEvaluationRequest; signal?: AbortSignal; }; response: GradingEvaluationRunResponse; };
  "getGradingEvaluation": { args: { path: { "runId": string; }; query?: { "tenant_id"?: string; }; signal?: AbortSignal; }; response: GradingEvaluationRunResponse; };
  "addGradingEvaluationObservation": { args: { path: { "runId": string; }; query?: { "tenant_id"?: string; }; body: AddGradingEvaluationObservationRequest; signal?: AbortSignal; }; response: GradingEvaluationObservationResponse; };
  "completeGradingEvaluation": { args: { path: { "runId": string; }; query?: { "tenant_id"?: string; }; signal?: AbortSignal; }; response: GradingEvaluationRunResponse; };
  "invalidateGradingEvaluation": { args: { path: { "runId": string; }; query?: { "tenant_id"?: string; }; body: InvalidationReasonRequest; signal?: AbortSignal; }; response: GradingEvaluationRunResponse; };
  "listGradingEvaluationSliceMetrics": { args: { path: { "runId": string; }; query?: { "tenant_id"?: string; }; signal?: AbortSignal; }; response: GradingEvaluationSliceMetricsResponse; };
  "listGradingEvaluationResponseDifficulty": { args: { path: { "runId": string; }; query?: { "tenant_id"?: string; }; signal?: AbortSignal; }; response: GradingEvaluationResponseDifficultyResponse; };
  "getGradingEvaluationQualitySummary": { args: { path: { "runId": string; }; query?: { "tenant_id"?: string; }; signal?: AbortSignal; }; response: GradingEvaluationQualitySummaryResponse; };
  "listModelCalibrations": { args: { query?: { "model_reference"?: string; "prompt_version"?: string; "rubric_version"?: string; "subject"?: string; "archetype"?: string; "slice_key"?: string; "limit"?: number; "tenant_id"?: string; }; signal?: AbortSignal; }; response: ModelCalibrationListResponse; };
  "createModelCalibration": { args: { query?: { "tenant_id"?: string; }; body: CreateModelCalibrationRequest; signal?: AbortSignal; }; response: ModelCalibrationResponse; };
  "getModelCalibration": { args: { path: { "calibrationId": string; }; query?: { "tenant_id"?: string; }; signal?: AbortSignal; }; response: ModelCalibrationResponse; };
  "listModelCalibrationEvidence": { args: { path: { "calibrationId": string; }; query?: { "tenant_id"?: string; }; signal?: AbortSignal; }; response: ModelCalibrationEvidenceListResponse; };
  "addModelCalibrationEvidence": { args: { path: { "calibrationId": string; }; query?: { "tenant_id"?: string; }; body: AddModelCalibrationEvidenceRequest; signal?: AbortSignal; }; response: ModelCalibrationEvidenceResponse; };
  "completeModelCalibration": { args: { path: { "calibrationId": string; }; query?: { "tenant_id"?: string; }; signal?: AbortSignal; }; response: ModelCalibrationResponse; };
  "approveModelCalibration": { args: { path: { "calibrationId": string; }; query?: { "tenant_id"?: string; }; signal?: AbortSignal; }; response: ModelCalibrationResponse; };
  "invalidateModelCalibration": { args: { path: { "calibrationId": string; }; query?: { "tenant_id"?: string; }; body: InvalidationReasonRequest; signal?: AbortSignal; }; response: ModelCalibrationResponse; };
  "recordModelScoreCandidate": { args: { query?: { "tenant_id"?: string; }; body: RecordModelScoreCandidateRequest; signal?: AbortSignal; }; response: ModelScoreCandidateResponse; };
  "listAIHumanDisagreements": { args: { query?: { "exam_id"?: string; "question_id"?: string; "status"?: AIHumanDisagreementStatus; "severity"?: AIHumanDisagreementSeverity; "limit"?: number; "tenant_id"?: string; }; signal?: AbortSignal; }; response: AIHumanDisagreementListResponse; };
  "getAIHumanDisagreementDataset": { args: { query?: { "exam_id"?: string; "question_id"?: string; "status"?: AIHumanDisagreementStatus; "severity"?: AIHumanDisagreementSeverity; "limit"?: number; "tenant_id"?: string; }; signal?: AbortSignal; }; response: AIHumanDisagreementDatasetResponse; };
  "getAIHumanDisagreement": { args: { path: { "id": string; }; query?: { "tenant_id"?: string; }; signal?: AbortSignal; }; response: AIHumanDisagreementResponse; };
  "classifyAIHumanDisagreement": { args: { path: { "id": string; }; query?: { "tenant_id"?: string; }; body: ClassifyAIHumanDisagreementRequest; signal?: AbortSignal; }; response: AIHumanDisagreementResponse; };
  "routeAIHumanDisagreement": { args: { path: { "id": string; }; query?: { "tenant_id"?: string; }; body: RouteAIHumanDisagreementRequest; signal?: AbortSignal; }; response: AIHumanDisagreementResponse; };
  "listScoreReleases": { args: { path: { "examId": string; }; signal?: AbortSignal; }; response: ScoreReleaseListResponse; };
  "createScoreRelease": { args: { path: { "examId": string; }; body: CreateScoreReleaseRequest; signal?: AbortSignal; }; response: ScoreReleaseResponse; };
  "getScoreReleaseGate": { args: { path: { "examId": string; }; signal?: AbortSignal; }; response: ScoreReleaseGateResponse; };
  "getCurrentPublishedScoreRelease": { args: { path: { "examId": string; }; signal?: AbortSignal; }; response: ScoreReleaseDetail; };
  "getScoreRelease": { args: { path: { "id": string; }; query?: { "publication_preview"?: "draft" | "candidate"; }; signal?: AbortSignal; }; response: ScoreReleaseDetail; };
  "getScoreReleaseDiff": { args: { path: { "id": string; }; query?: { "base"?: string; }; signal?: AbortSignal; }; response: ScoreReleaseDiffResponse; };
  "publishScoreRelease": { args: { path: { "id": string; }; body?: ConfirmScorePublicationRequest; signal?: AbortSignal; }; response: ScoreReleaseResponse; };
  "revokeHighScorePaper": { args: { path: { "id": string; }; signal?: AbortSignal; }; response: void; };
  "createScoreReleaseRollback": { args: { path: { "examId": string; }; body: CreateScoreReleaseRollbackRequest; signal?: AbortSignal; }; response: ScoreReleaseResponse; };
  "listStudentPublishedExams": { args: { signal?: AbortSignal; }; response: StudentPublishedExamListResponse; };
  "getStudentPublishedResult": { args: { path: { "examId": string; }; signal?: AbortSignal; }; response: StudentPublishedResultResponse; };
  "getStudentPublishedQuestion": { args: { path: { "examId": string; "questionId": string; }; query?: { "expected_release_id"?: string; }; signal?: AbortSignal; }; response: StudentPublishedQuestionResponse; };
  "listStudentQuestionReviewAnnotations": { args: { path: { "examId": string; "questionId": string; }; query?: { "expected_release_id"?: string; }; signal?: AbortSignal; }; response: StudentQuestionReviewAnnotationListResponse; };
  "getStudentPublishedQuestionAnswerImage": { args: { path: { "examId": string; "questionId": string; }; query?: { "expected_release_id"?: string; }; signal?: AbortSignal; }; response: ApiBlobResponse; };
  "previewRegrade": { args: { path: { "examId": string; "questionId": string; }; body: CreateRegradePreviewRequest; signal?: AbortSignal; }; response: RegradePreviewResponse; };
  "createRegradeJob": { args: { path: { "examId": string; "questionId": string; }; body: CreateRegradeJobRequest; signal?: AbortSignal; }; response: RegradeSummaryResponse; };
  "listRegradeJobs": { args: { query?: { "exam_id"?: string; "question_id"?: string; }; signal?: AbortSignal; }; response: RegradeJobListResponse; };
  "getRegradeJob": { args: { path: { "jobId": string; }; signal?: AbortSignal; }; response: RegradeSummaryResponse; };
  "approveRegradeJob": { args: { path: { "jobId": string; }; signal?: AbortSignal; }; response: RegradeJobResponse; };
  "startRegradeJob": { args: { path: { "jobId": string; }; signal?: AbortSignal; }; response: RegradeJobResponse; };
  "pauseRegradeJob": { args: { path: { "jobId": string; }; signal?: AbortSignal; }; response: RegradeJobResponse; };
  "resumeRegradeJob": { args: { path: { "jobId": string; }; signal?: AbortSignal; }; response: RegradeJobResponse; };
  "finalizeRegradeJob": { args: { path: { "jobId": string; }; signal?: AbortSignal; }; response: RegradeJobResponse; };
  "createRegradeScoreRelease": { args: { path: { "jobId": string; }; body: CreateRegradeScoreReleaseRequest; signal?: AbortSignal; }; response: ScoreReleaseResponse; };
  "listMyRegradeItems": { args: { signal?: AbortSignal; }; response: RegradeWorkItemListResponse; };
  "claimRegradeItem": { args: { path: { "itemId": string; }; signal?: AbortSignal; }; response: RegradeWorkItemResponse; };
  "getRegradeItemContext": { args: { path: { "itemId": string; }; signal?: AbortSignal; }; response: RegradeGraderContextResponse; };
  "downloadRegradeItemSegmentImage": { args: { path: { "itemId": string; }; signal?: AbortSignal; }; response: ApiBlobResponse; };
  "recordRegradeCandidate": { args: { path: { "itemId": string; }; body: RecordRegradeCandidateRequest; signal?: AbortSignal; }; response: RegradeWorkItemResponse; };
  "reviewRegradeItem": { args: { path: { "itemId": string; }; body: ReviewRegradeItemRequest; signal?: AbortSignal; }; response: RegradeItemResponse; };
  "createReleaseGatePolicy": { args: { path: { "examId": string; }; body: CreateReleaseGatePolicyRequest; signal?: AbortSignal; }; response: ReleaseGatePolicyResponse; };
  "previewReleaseGate": { args: { path: { "examId": string; }; body: PreviewReleaseGateRequest; signal?: AbortSignal; }; response: ReleaseGateEvidenceResponse; };
  "getReleaseGateEvidence": { args: { path: { "evidenceId": string; }; signal?: AbortSignal; }; response: ReleaseGateEvidenceResponse; };
  "requestReleaseGateWaiver": { args: { path: { "examId": string; }; body: RequestReleaseGateWaiverRequest; signal?: AbortSignal; }; response: ReleaseGateWaiverResponse; };
  "decideReleaseGateWaiver": { args: { path: { "waiverId": string; }; body: DecideReleaseGateWaiverRequest; signal?: AbortSignal; }; response: ReleaseGateWaiverResponse; };
  "createStudentQuestionAppeal": { args: { path: { "examId": string; }; body: CreatePublishedQuestionAppealRequest; signal?: AbortSignal; }; response: StudentPublishedQuestionAppealResponse; };
  "listStudentQuestionAppeals": { args: { query?: { "exam_id"?: string; "status"?: string; }; signal?: AbortSignal; }; response: StudentPublishedQuestionAppealListResponse; };
  "listQuestionAppeals": { args: { query?: { "exam_id"?: string; "status"?: string; }; signal?: AbortSignal; }; response: PublishedQuestionAppealListResponse; };
  "getQuestionAppeal": { args: { path: { "id": string; }; signal?: AbortSignal; }; response: PublishedQuestionAppealResponse; };
  "getQuestionAppealContext": { args: { path: { "id": string; }; signal?: AbortSignal; }; response: PublishedQuestionAppealContextResponse; };
  "getQuestionAppealAnswerImage": { args: { path: { "id": string; }; signal?: AbortSignal; }; response: ApiBlobResponse; };
  "startQuestionAppealReview": { args: { path: { "id": string; }; body: StartQuestionAppealReviewRequest; signal?: AbortSignal; }; response: PublishedQuestionAppealResponse; };
  "decideQuestionAppeal": { args: { path: { "id": string; }; body: DecideQuestionAppealRequest; signal?: AbortSignal; }; response: PublishedQuestionAppealResponse; };
  "resolveQuestionAppeal": { args: { path: { "id": string; }; body: ResolveQuestionAppealRequest; signal?: AbortSignal; }; response: PublishedQuestionAppealResponse; };
  "listQuestionAppealEvents": { args: { path: { "id": string; }; signal?: AbortSignal; }; response: PublishedQuestionAppealEventsResponse; };
  "initCaptureUpload": { args: { body: CaptureUploadInitRequest; signal?: AbortSignal; }; response: CaptureUploadInitResponse; };
  "putCaptureUploadChunk": { args: { path: { "id": string; }; headers: { "Upload-Offset": number; "X-Chunk-SHA256": string; }; body: Blob | ArrayBuffer | Uint8Array; signal?: AbortSignal; }; response: CaptureUploadChunkResponse; };
  "completeCaptureUpload": { args: { path: { "id": string; }; body: CaptureUploadCompleteRequest; signal?: AbortSignal; }; response: CaptureUploadSession; };
  "getExamProcessingSummary": { args: { path: { "examId": string; }; signal?: AbortSignal; }; response: ProcessingSummaryResponse; };
  "listProcessingExceptions": { args: { query?: { "exam_id"?: string; "severity"?: ProcessingExceptionSeverity; "stage"?: ProcessingStage; "subject"?: string; "status"?: ProcessingExceptionStatus; "limit"?: number; "cursor"?: string; }; signal?: AbortSignal; }; response: ProcessingExceptionListResponse; };
  "retryProcessingException": { args: { path: { "id": string; }; signal?: AbortSignal; }; response: ProcessingRetryResponse; };
  "assignProcessingException": { args: { path: { "id": string; }; body: AssignProcessingExceptionRequest; signal?: AbortSignal; }; response: ProcessingExceptionResponse; };
  "resolveProcessingException": { args: { path: { "id": string; }; body: ResolveProcessingExceptionRequest; signal?: AbortSignal; }; response: ProcessingExceptionResponse; };
  "previewBackmarkBatch": { args: { path: { "examId": string; "questionId": string; }; body: BackmarkPreviewRequest; signal?: AbortSignal; }; response: BackmarkPreviewResponse; };
  "createBackmarkBatch": { args: { path: { "examId": string; "questionId": string; }; body: CreateBackmarkBatchRequest; signal?: AbortSignal; }; response: BackmarkSummaryResponse; };
  "listBackmarkBatches": { args: { query?: { "exam_id"?: string; "question_id"?: string; "limit"?: number; "cursor"?: string; }; signal?: AbortSignal; }; response: BackmarkBatchListResponse; };
  "getBackmarkBatch": { args: { path: { "batchId": string; }; query?: { "limit"?: number; "cursor"?: string; "status"?: "pending" | "in_progress" | "diff_ready" | "arbitration_required" | "regrade_required" | "cancelled"; }; signal?: AbortSignal; }; response: BackmarkSummaryResponse; };
  "previewBackmarkBatchRegrade": { args: { path: { "batchId": string; }; body: BackmarkRegradeInput; signal?: AbortSignal; }; response: RegradePreviewResponse; };
  "createBackmarkBatchRegradeJob": { args: { path: { "batchId": string; }; body: BackmarkRegradeInput; signal?: AbortSignal; }; response: RegradeSummaryResponse; };
  "listMyBackmarkItems": { args: { query?: { "limit"?: number; "cursor"?: string; }; signal?: AbortSignal; }; response: BackmarkGraderItemListResponse; };
  "claimBackmarkItem": { args: { path: { "itemId": string; }; signal?: AbortSignal; }; response: BackmarkGraderItemResponse; };
  "getBackmarkItemContext": { args: { path: { "itemId": string; }; signal?: AbortSignal; }; response: BackmarkGraderContextResponse; };
  "getBackmarkItemSegmentImage": { args: { path: { "itemId": string; }; signal?: AbortSignal; }; response: ApiBlobResponse; };
  "submitBackmarkItem": { args: { path: { "itemId": string; }; body: SubmitBackmarkItemRequest; signal?: AbortSignal; }; response: SubmitBackmarkItemResponse; };
  "listGraderQualityWindows": { args: { path: { "examId": string; "questionId": string; }; query?: { "grader_id"?: string; "limit"?: number; }; signal?: AbortSignal; }; response: GraderQualityWindowListResponse; };
  "recomputeGraderDrift": { args: { path: { "examId": string; "questionId": string; }; body?: RecomputeGraderDriftRequest; signal?: AbortSignal; }; response: RecomputeGraderDriftResponse; };
  "listGradingQualityIncidents": { args: { query?: { "exam_id"?: string; "question_id"?: string; "grader_id"?: string; "status"?: "open" | "acknowledged" | "resolved"; "limit"?: number; "cursor"?: string; }; signal?: AbortSignal; }; response: GradingQualityIncidentListResponse; };
  "resolveGradingQualityIncident": { args: { path: { "id": string; }; signal?: AbortSignal; }; response: GradingQualityIncidentResponse; };
  "getMathUnderstanding": { args: { path: { "segmentId": string; }; signal?: AbortSignal; }; response: MathUnderstandingResponse; };
  "listMathUnderstandingCorrections": { args: { path: { "artifactId": string; }; signal?: AbortSignal; }; response: MathCorrectionListResponse; };
  "createMathUnderstandingCorrection": { args: { path: { "artifactId": string; }; body: CreateMathCorrectionRequest; signal?: AbortSignal; }; response: MathCorrectionResponse; };
  "exportMathUnderstandingCorrections": { args: { query: { "subject": "mathematics" | "physics" | "chemistry"; "limit"?: number; }; signal?: AbortSignal; }; response: MathTrainingExportResponse; };
  "listMathPilotGates": { args: { query?: { "subject"?: "mathematics" | "physics" | "chemistry"; "limit"?: number; }; signal?: AbortSignal; }; response: MathPilotGateListResponse; };
  "evaluateMathPilotGate": { args: { body: EvaluateMathPilotGateRequest; signal?: AbortSignal; }; response: MathPilotGateResponse; };
  "createExamSession": { args: { headers: { "Idempotency-Key": string; }; body: CreateExamSessionRequest; signal?: AbortSignal; }; response: ExamSessionResponse; };
  "recoverExamSessionCommand": { args: { path: { "commandId": string; }; signal?: AbortSignal; }; response: ExamSessionCommandResponse; };
  "listPaperImports": { args: { path: { "examId": string; }; signal?: AbortSignal; }; response: PaperImportListResponse; };
  "createPaperImport": { args: { path: { "examId": string; }; headers: { "Idempotency-Key": string; }; body: CreatePaperImportRequest; signal?: AbortSignal; }; response: PaperImportResponse; };
  "getPaperImport": { args: { path: { "id": string; }; signal?: AbortSignal; }; response: PaperImportResponse; };
  "addPaperImportSources": { args: { path: { "id": string; }; headers: { "Idempotency-Key": string; }; body: AddPaperImportSourcesRequest; signal?: AbortSignal; }; response: PaperImportResponse; };
  "replacePaperImportSources": { args: { path: { "id": string; }; headers: { "Idempotency-Key": string; }; body: ReplacePaperImportSourcesRequest; signal?: AbortSignal; }; response: PaperImportResponse; };
  "suggestPaperImportMathRubricDraft": { args: { path: { "id": string; }; body: MathRubricDraftRequest; signal?: AbortSignal; }; response: MathRubricDraftResponse; };
  "savePaperImportReview": { args: { path: { "id": string; }; body: ReviewPaperImportRequest; signal?: AbortSignal; }; response: PaperImportResponse; };
  "applyPaperImport": { args: { path: { "id": string; }; signal?: AbortSignal; }; response: PaperImportResponse; };
  "retryPaperImportParse": { args: { path: { "id": string; }; query: { "expected_generation": number; }; signal?: AbortSignal; }; response: PaperImportResponse; };
  "cancelPaperImport": { args: { path: { "id": string; }; query: { "expected_generation": number; }; headers: { "Idempotency-Key": string; }; signal?: AbortSignal; }; response: PaperImportResponse; };
  "startScoringRun": { args: { path: { "examId": string; }; headers: { "Idempotency-Key": string; }; body: StartScoringRunRequest; signal?: AbortSignal; }; response: ScoringRunResponse; };
  "recoverScoringCommand": { args: { path: { "examId": string; "commandId": string; }; signal?: AbortSignal; }; response: ScoringCommandRecovery; };
  "createSubjectiveGradingBatch": { args: { headers: { "Idempotency-Key": string; }; body: SubjectiveBatchCreateRequest; signal?: AbortSignal; }; response: SubjectiveBatchResponse; };
  "recoverSubjectiveBatchCommand": { args: { path: { "commandId": string; }; signal?: AbortSignal; }; response: SubjectiveBatchCommandRecovery; };
  "getSubjectiveGradingBatch": { args: { path: { "batchId": string; }; signal?: AbortSignal; }; response: SubjectiveBatchResponse; };
  "recoverSubjectiveEnqueueCommand": { args: { path: { "batchId": string; }; signal?: AbortSignal; }; response: SubjectiveEnqueueCommandRecovery; };
  "submitHumanGrade": { args: { path: { "id": string; }; headers: { "Idempotency-Key": string; }; body: ReviewCommandSubmitGradeInput; signal?: AbortSignal; }; response: ReviewCommandSubmitResult; };
  "listArbitrationTasks": { args: { query?: { "status"?: string; "assigned_to"?: string; "exam_id"?: string; "limit"?: number; "cursor"?: string; }; signal?: AbortSignal; }; response: ArbitrationTaskPage; };
  "createArbitrationTask": { args: { body: ReviewCommandCreateArbitrationTaskInput; signal?: AbortSignal; }; response: ArbitrationTaskResponse; };
  "getArbitrationTask": { args: { path: { "id": string; }; signal?: AbortSignal; }; response: ArbitrationTaskResponse; };
  "assignArbitrationTask": { args: { path: { "id": string; }; body: ReviewCommandAssignArbitrationInput; signal?: AbortSignal; }; response: ArbitrationTaskResponse; };
  "submitArbitration": { args: { path: { "id": string; }; headers: { "Idempotency-Key": string; }; body: ReviewCommandSubmitArbitrationInput; signal?: AbortSignal; }; response: ReviewCommandArbitrationSubmitResult; };
  "confirmExamGrades": { args: { path: { "examId": string; }; headers: { "Idempotency-Key": string; }; body: ScoreCommandConfirmInput; signal?: AbortSignal; }; response: { "grades": Array<ScoreCommandSubmissionGrade>; }; };
  "publishExamGrades": { args: { path: { "examId": string; }; headers: { "Idempotency-Key": string; }; body: ScoreCommandPublishInput; signal?: AbortSignal; }; response: ScoreCommandPublishResult; };
  "recoverReviewCommand": { args: { path: { "commandId": string; }; signal?: AbortSignal; }; response: BusinessCommandReceipt; };
  "recoverScoreCommand": { args: { path: { "commandId": string; }; signal?: AbortSignal; }; response: BusinessCommandReceipt; };
  "recoverReportCommand": { args: { path: { "commandId": string; }; signal?: AbortSignal; }; response: BusinessCommandReceipt; };
  "getReportOverview": { args: { path: { "examId": string; }; signal?: AbortSignal; }; response: ReportOverviewResponse; };
  "listClassReports": { args: { path: { "examId": string; }; signal?: AbortSignal; }; response: ReportClassListResponse; };
  "listQuestionReports": { args: { path: { "examId": string; }; signal?: AbortSignal; }; response: ReportQuestionListResponse; };
  "getGradingQualityReport": { args: { path: { "examId": string; }; signal?: AbortSignal; }; response: ReportGradingQualityResponse; };
  "createExamReportExport": { args: { path: { "examId": string; }; headers: { "Idempotency-Key": string; }; signal?: AbortSignal; }; response: AuditExportReceipt; };
  "getExamReportExport": { args: { path: { "examId": string; "exportId": string; }; signal?: AbortSignal; }; response: AuditExportReceipt; };
  "downloadExamReportExport": { args: { path: { "examId": string; "exportId": string; }; signal?: AbortSignal; }; response: ApiBlobResponse; };
  "exportLearningReport": { args: { path: { "examId": string; }; headers: { "Idempotency-Key": string; }; signal?: AbortSignal; }; response: ApiBlobResponse; };
  "listQuestionBanks": { args: { query?: { "limit"?: number; "offset"?: number; "q"?: string; }; signal?: AbortSignal; }; response: QuestionBankPage; };
  "createQuestionBank": { args: { headers: { "Idempotency-Key": string; }; body: CreateQuestionBankRequest; signal?: AbortSignal; }; response: QuestionBankResponse; };
  "getQuestionBank": { args: { path: { "bankId": string; }; signal?: AbortSignal; }; response: QuestionBankResponse; };
  "updateQuestionBank": { args: { path: { "bankId": string; }; headers: { "Idempotency-Key": string; }; body: UpdateQuestionBankRequest; signal?: AbortSignal; }; response: QuestionBankResponse; };
  "listQuestionBankItems": { args: { path: { "bankId": string; }; query?: { "limit"?: number; "offset"?: number; "q"?: string; }; signal?: AbortSignal; }; response: QuestionBankItemPage; };
  "createQuestionBankItem": { args: { path: { "bankId": string; }; headers: { "Idempotency-Key": string; }; body: CreateQuestionBankItemRequest; signal?: AbortSignal; }; response: QuestionBankItemCreateResponse; };
  "getQuestionBankItem": { args: { path: { "itemId": string; }; signal?: AbortSignal; }; response: QuestionBankItemResponse; };
  "listQuestionBankVersions": { args: { path: { "itemId": string; }; query?: { "limit"?: number; "offset"?: number; }; signal?: AbortSignal; }; response: QuestionBankVersionPage; };
  "createQuestionBankVersion": { args: { path: { "itemId": string; }; headers: { "Idempotency-Key": string; }; body: CreateQuestionBankVersionRequest; signal?: AbortSignal; }; response: QuestionBankVersionResponse; };
  "getQuestionBankVersion": { args: { path: { "versionId": string; }; signal?: AbortSignal; }; response: QuestionBankVersionResponse; };
  "updateQuestionBankVersion": { args: { path: { "versionId": string; }; headers: { "Idempotency-Key": string; }; body: UpdateQuestionBankVersionRequest; signal?: AbortSignal; }; response: QuestionBankVersionResponse; };
  "updateQuestionBankScoring": { args: { path: { "versionId": string; }; headers: { "Idempotency-Key": string; }; body: UpdateQuestionBankScoringRequest; signal?: AbortSignal; }; response: QuestionBankVersionResponse; };
  "listQuestionBankReviews": { args: { path: { "versionId": string; }; signal?: AbortSignal; }; response: QuestionBankReviewsResponse; };
  "bindQuestionBankReviewers": { args: { path: { "bankId": string; }; headers: { "Idempotency-Key": string; }; body: QuestionBankReviewerBindingRequest; signal?: AbortSignal; }; response: QuestionBankResponse; };
  "listQuestionBankRubricTemplates": { args: { query: { "bank_id": string; "limit"?: number; "offset"?: number; "q"?: string; }; signal?: AbortSignal; }; response: QuestionBankItemPage; };
  "createQuestionBankRubricTemplate": { args: { headers: { "Idempotency-Key": string; }; body: CreateQuestionBankRubricTemplateRequest; signal?: AbortSignal; }; response: QuestionBankItemCreateResponse; };
  "materializeQuestionBankVersions": { args: { path: { "examId": string; }; headers: { "Idempotency-Key": string; }; body: MaterializeQuestionBankRequest; signal?: AbortSignal; }; response: MaterializeQuestionBankResponse; };
  "submitQuestionBankReview": { args: { path: { "versionId": string; }; headers: { "Idempotency-Key": string; }; body: QuestionBankReviewRequest; signal?: AbortSignal; }; response: QuestionBankVersionResponse; };
  "approveQuestionBankVersion": { args: { path: { "versionId": string; }; headers: { "Idempotency-Key": string; }; body: QuestionBankReviewRequest; signal?: AbortSignal; }; response: QuestionBankVersionResponse; };
  "returnQuestionBankVersionToDraft": { args: { path: { "versionId": string; }; headers: { "Idempotency-Key": string; }; body: QuestionBankReviewRequest; signal?: AbortSignal; }; response: QuestionBankVersionResponse; };
  "publishQuestionBankVersion": { args: { path: { "versionId": string; }; headers: { "Idempotency-Key": string; }; body: QuestionBankReviewRequest; signal?: AbortSignal; }; response: QuestionBankVersionResponse; };
  "getQuestionBankMetadataSchema": { args: { path: { "bankId": string; }; query?: { "version"?: number; }; signal?: AbortSignal; }; response: QuestionBankMetadataSchemaResponse; };
  "updateQuestionBankMetadataSchema": { args: { path: { "bankId": string; }; headers: { "Idempotency-Key": string; }; body: UpdateQuestionBankMetadataSchemaRequest; signal?: AbortSignal; }; response: QuestionBankMetadataSchemaResponse; };
  "validateQuestionBankMetadata": { args: { path: { "bankId": string; }; body: ValidateQuestionBankMetadataRequest; signal?: AbortSignal; }; response: QuestionBankMetadataValidationResult; };
  "listQuestionBankMembers": { args: { path: { "bankId": string; }; signal?: AbortSignal; }; response: QuestionBankMembersResponse; };
  "getQuestionBankACL": { args: { path: { "bankId": string; }; signal?: AbortSignal; }; response: QuestionBankACLResponse; };
  "updateQuestionBankACL": { args: { path: { "bankId": string; }; headers: { "Idempotency-Key": string; }; body: UpdateQuestionBankACLRequest; signal?: AbortSignal; }; response: QuestionBankACLResponse; };
  "searchQuestionBankItems": { args: { query?: { "q"?: string; "bank_id"?: string; "subject_code"?: SubjectCode; "knowledge_point"?: string; "question_type"?: string; "archetype"?: string; "workflow_status"?: "draft" | "reviewing" | "approved" | "published"; "difficulty_band"?: string; "cognitive_level"?: string; "copyright"?: string; "intended_use"?: string; "use_policy"?: "practice_only" | "exam_allowed"; "metadata_key"?: string; "metadata_value"?: string; "statistics_available"?: boolean; "mode"?: "default" | "published" | "my_drafts" | "all"; "sort"?: "updated_desc" | "created_desc" | "item_code_asc"; "limit"?: number; "offset"?: number; "cursor"?: string; "pending_action"?: "review" | "publish"; }; signal?: AbortSignal; }; response: QuestionBankSearchPage; };
  "retireQuestionBankItem": { args: { path: { "itemId": string; }; headers: { "Idempotency-Key": string; }; body: RetireQuestionBankItemRequest; signal?: AbortSignal; }; response: QuestionBankItemResponse; };
  "previewQuestionBankImports": { args: { body: QuestionBankImportPreviewRequest; signal?: AbortSignal; }; response: QuestionBankImportPreviewBatch; };
  "confirmQuestionBankImportBatch": { args: { body: QuestionBankBatchImportRequest; signal?: AbortSignal; }; response: QuestionBankBatchImportResult; };
  "importQuestionBankItemFromExamQuestion": { args: { path: { "questionId": string; }; headers: { "Idempotency-Key": string; }; body: QuestionBankImportRequest; signal?: AbortSignal; }; response: QuestionBankImportResult; };
  "getOnboardingReadiness": { args: { signal?: AbortSignal; }; response: OnboardingReadiness; };
  "listManagementExams": { args: { query?: { "limit"?: number; "cursor"?: string; "school_id"?: string; "grade_id"?: string; "search"?: string; "exam_type"?: string; "status"?: string; "archive"?: "active" | "archived" | "all"; }; signal?: AbortSignal; }; response: ManagementExamPage; };
  "getManagementExam": { args: { path: { "kind": "session" | "standalone"; "id": string; }; signal?: AbortSignal; }; response: ManagementExamResponse; };
  "updateManagementExam": { args: { path: { "kind": "session" | "standalone"; "id": string; }; headers: { "Idempotency-Key": string; }; body: ManagementUpdateRequest; signal?: AbortSignal; }; response: ManagementExamResponse; };
  "checkManagementArchive": { args: { path: { "kind": "session" | "standalone"; "id": string; }; signal?: AbortSignal; }; response: ManagementArchiveCheckResponse; };
  "archiveManagementExam": { args: { path: { "kind": "session" | "standalone"; "id": string; }; headers: { "Idempotency-Key": string; }; body: ManagementArchiveRequest; signal?: AbortSignal; }; response: ManagementExamResponse; };
  "restoreManagementExam": { args: { path: { "kind": "session" | "standalone"; "id": string; }; headers: { "Idempotency-Key": string; }; body: ManagementArchiveRequest; signal?: AbortSignal; }; response: ManagementExamResponse; };
  "recoverManagementArchiveCommand": { args: { path: { "commandID": string; }; signal?: AbortSignal; }; response: ManagementArchiveCommandResponse; };
  "listManagedOrganizationUsers": { args: { query?: { "q"?: string; "role"?: string; "limit"?: number; "cursor"?: string; }; signal?: AbortSignal; }; response: ManagedOrganizationUserPage; };
  "createManagedOrganizationUser": { args: { body: CreateManagedOrganizationUserRequest; signal?: AbortSignal; }; response: CreateManagedOrganizationUserResponse; };
  "updateManagedUserAccess": { args: { path: { "id": string; }; body: UpdateManagedUserAccessRequest; signal?: AbortSignal; }; response: ManagedOrganizationUserResponse; };
  "getScoreReleaseStudentPreview": { args: { path: { "id": string; }; query: { "student_id": string; "publication_preview"?: "draft" | "candidate"; }; signal?: AbortSignal; }; response: StudentScorePreviewResponse; };
  "listExamPapers": { args: { path: { "examId": string; }; query?: { "purpose"?: "question_paper" | "answer_sheet" | ""; }; signal?: AbortSignal; }; response: ExamPaperListResponse; };
  "registerExamPaper": { args: { path: { "examId": string; }; body: RegisterExamPaperRequest; signal?: AbortSignal; }; response: RegisterExamPaperResponse; };
  "validateExamPaperConfig": { args: { path: { "examId": string; }; signal?: AbortSignal; }; response: ExamPaperValidationResponse; };
  "getExamConfigurationReadiness": { args: { path: { "examId": string; }; signal?: AbortSignal; }; response: ExamConfigurationReadinessReadResponse; };
  "startExamCollection": { args: { path: { "examId": string; }; signal?: AbortSignal; }; response: StartExamCollectionResponse; };
  "confirmExamReadiness": { args: { path: { "examId": string; }; body?: ConfirmExamReadinessRequest; signal?: AbortSignal; }; response: ExamReadinessConfirmationResponse; };
  "getStudentPublishedPaperPageImage": { args: { path: { "examId": string; "questionId": string; }; query?: { "variant"?: "high_score"; "expected_release_id"?: string; "paper_id"?: string; }; signal?: AbortSignal; }; response: ApiBlobResponse; };
  "submitQuestionAppealReviewOpinion": { args: { path: { "id": string; }; body: QuestionAppealReviewOpinionRequest; signal?: AbortSignal; }; response: PublishedQuestionAppealResponse; };
  "listSeedObservations": { args: { query?: { "exam_id"?: string; "question_id"?: string; "grader_id"?: string; "limit"?: number; "cursor"?: string; }; signal?: AbortSignal; }; response: SeedObservationListResponse; };
  "processCaptureBatch": { args: { path: { "id": string; }; headers: { "Idempotency-Key": string; }; signal?: AbortSignal; }; response: CaptureBatchActionResponse; };
  "completeCaptureBatch": { args: { path: { "id": string; }; headers?: { "Idempotency-Key"?: string; }; body: CaptureBatchActionRequest; signal?: AbortSignal; }; response: CaptureBatchActionResponse; };
  "runImageQualityCheck": { args: { path: { "id": string; }; headers?: { "Idempotency-Key"?: string; }; signal?: AbortSignal; }; response: CaptureImageQualityRunsResponse; };
  "overrideCapturePageQuality": { args: { path: { "id": string; }; headers?: { "Idempotency-Key"?: string; }; body: CaptureQualityOverrideRequest; signal?: AbortSignal; }; response: CaptureQualityOverrideResponse; };
  "processSubmissionPages": { args: { path: { "id": string; }; headers?: { "Idempotency-Key"?: string; }; signal?: AbortSignal; }; response: CaptureRegistrationQueueResponse; };
  "confirmRegistration": { args: { path: { "id": string; }; headers?: { "Idempotency-Key"?: string; }; body: CaptureRegistrationConfirmRequest; signal?: AbortSignal; }; response: CaptureRegistrationRunResponse; };
  "retryRegistration": { args: { path: { "id": string; }; headers?: { "Idempotency-Key"?: string; }; signal?: AbortSignal; }; response: CaptureRegistrationRunResponse; };
  "getRegistrationCorrectionContext": { args: { path: { "id": string; }; signal?: AbortSignal; }; response: CaptureRegistrationCorrectionContextResponse; };
  "createRegistrationCorrection": { args: { path: { "id": string; }; headers?: { "Idempotency-Key"?: string; }; body: CaptureRegistrationCorrectionCreateRequest; signal?: AbortSignal; }; response: CaptureRegistrationCorrectionResponse; };
  "getRegistrationCorrection": { args: { path: { "id": string; }; signal?: AbortSignal; }; response: CaptureRegistrationCorrectionResponse; };
  "previewRegistrationCorrection": { args: { path: { "id": string; }; headers?: { "Idempotency-Key"?: string; }; body: CaptureRegistrationCorrectionPreviewRequest; signal?: AbortSignal; }; response: CaptureRegistrationCorrectionResponse; };
  "applyRegistrationCorrection": { args: { path: { "id": string; }; headers?: { "Idempotency-Key"?: string; }; body: CaptureRegistrationCorrectionDecisionRequest; signal?: AbortSignal; }; response: CaptureRegistrationCorrectionResponse; };
  "undoRegistrationCorrection": { args: { path: { "id": string; }; headers?: { "Idempotency-Key"?: string; }; body: CaptureRegistrationCorrectionDecisionRequest; signal?: AbortSignal; }; response: CaptureRegistrationCorrectionResponse; };
  "reopenCaptureBatch": { args: { path: { "id": string; }; headers?: { "Idempotency-Key"?: string; }; body: CaptureBatchActionRequest; signal?: AbortSignal; }; response: CaptureBatchActionResponse; };
  "cancelCaptureBatch": { args: { path: { "id": string; }; headers?: { "Idempotency-Key"?: string; }; body: CaptureBatchActionRequest; signal?: AbortSignal; }; response: CaptureBatchActionResponse; };
  "updateCapturePage": { args: { path: { "id": string; }; headers?: { "Idempotency-Key"?: string; }; body: CapturePageUpdateRequest; signal?: AbortSignal; }; response: CapturePageActionResponse; };
  "confirmCapturePageMatch": { args: { path: { "id": string; }; headers?: { "Idempotency-Key"?: string; }; body: CapturePageMatchRequest; signal?: AbortSignal; }; response: CapturePageActionResponse; };
  "deleteCapturePage": { args: { path: { "id": string; }; headers?: { "Idempotency-Key"?: string; }; body: CapturePageLifecycleRequest; signal?: AbortSignal; }; response: CapturePageActionResponse; };
  "restoreCapturePage": { args: { path: { "id": string; }; headers?: { "Idempotency-Key"?: string; }; body: CapturePageLifecycleRequest; signal?: AbortSignal; }; response: CapturePageActionResponse; };
  "getCaptureBatchDetail": { args: { path: { "id": string; }; query?: { "view"?: "summary" | "scan-progress" | "workbench"; }; signal?: AbortSignal; }; response: CaptureBatchDetailResponse; };
  "listCaptureBatchSubmissions": { args: { path: { "id": string; }; query?: { "limit"?: number; "cursor"?: string; "submission_id"?: string; }; signal?: AbortSignal; }; response: CaptureBatchSubmissionListResponse; };
  "listCaptureBatchUploadGroups": { args: { path: { "id": string; }; query?: { "limit"?: number; "cursor"?: string; }; signal?: AbortSignal; }; response: CaptureBatchUploadGroupListResponse; };
  "legacyGenerateAnswerSegments": { args: { path: { "id": string; }; signal?: AbortSignal; }; response: unknown; };
  "getCaptureSubmissionProcessingSummary": { args: { path: { "id": string; }; signal?: AbortSignal; }; response: CaptureSubmissionProcessingSummary; };
  "listSubmissionPageRegistrationRuns": { args: { path: { "id": string; }; query?: { "limit"?: number; "cursor"?: string; }; signal?: AbortSignal; }; response: CaptureRegistrationRunListResponse; };
  "listCaptureBatchPages": { args: { path: { "id": string; }; query?: { "limit"?: number; "cursor"?: string; "order"?: "created" | "sequence"; "scope"?: "all" | "issues" | "active" | "quality"; "quality"?: "all" | "attention" | "passed" | "pending"; "submission_id"?: string; "page_id"?: string; }; signal?: AbortSignal; }; response: CaptureBatchPageListResponse; };
  "getCaptureScanContext": { args: { path: { "id": string; }; signal?: AbortSignal; }; response: CaptureScanContextResponse; };
  "getExamTemplateBinding": { args: { path: { "examId": string; }; signal?: AbortSignal; }; response: ExamTemplateBindingState; };
  "bindExamTemplate": { args: { path: { "examId": string; }; body: BindExamTemplateRequest; signal?: AbortSignal; }; response: ExamTemplateBindingMutationResponse; };
  "unbindExamTemplate": { args: { path: { "examId": string; }; body: UnbindExamTemplateRequest; signal?: AbortSignal; }; response: ExamTemplateBindingMutationResponse; };
  "createQuestionRubricDraftJob": { args: { path: { "examId": string; "questionId": string; }; headers?: { "Idempotency-Key"?: string; }; body: CreateQuestionRubricDraftJobRequest; signal?: AbortSignal; }; response: QuestionRubricDraftJobResponse; };
  "listQuestionRubricDraftJobs": { args: { path: { "examId": string; }; signal?: AbortSignal; }; response: QuestionRubricDraftJobListResponse; };
  "getQuestionRubricDraftJob": { args: { path: { "examId": string; "jobId": string; }; signal?: AbortSignal; }; response: QuestionRubricDraftJobResponse; };
  "cancelQuestionRubricDraftJob": { args: { path: { "examId": string; "jobId": string; }; headers?: { "Idempotency-Key"?: string; }; signal?: AbortSignal; }; response: QuestionRubricDraftJobResponse; };
  "lockAnswerSheetTemplate": { args: { path: { "id": string; }; body?: LockAnswerSheetTemplateRequest; signal?: AbortSignal; }; response: AnswerSheetTemplateResponse; };
  "publishAnswerSheetTemplateToLibrary": { args: { path: { "id": string; }; headers?: { "Idempotency-Key"?: string; }; body: PublishAnswerSheetTemplateRequest; signal?: AbortSignal; }; response: AnswerSheetTemplateLibraryResponse; };
  "listAnswerSheetTemplateLibrary": { args: { path: { "examId": string; }; signal?: AbortSignal; }; response: AnswerSheetTemplateLibraryListResponse; };
  "instantiateAnswerSheetTemplateLibrary": { args: { path: { "examId": string; "libraryId": string; }; body?: Record<string, never>; signal?: AbortSignal; }; response: AnswerSheetTemplateLibraryInstance; };
  "resolveAnswerSheetTemplateLibrary": { args: { path: { "examId": string; }; body: ResolveAnswerSheetTemplateRequest; signal?: AbortSignal; }; response: AnswerSheetTemplateLibraryResolution; };
  "analyzeAnswerSheetTemplatePage": { args: { path: { "id": string; }; body: AnalyzeAnswerSheetPageRequest; signal?: AbortSignal; }; response: AnalyzeAnswerSheetPageResponse; };
  "savePlatformAnswerSheetModelSelection": { args: { body: AnswerSheetModelSelectionInput; signal?: AbortSignal; }; response: { "selection": AnswerSheetModelSelection; }; };
  "analyzeAnswerSheetObjectiveGrid": { args: { path: { "id": string; }; body: AnalyzeAnswerSheetObjectiveGridRequest; signal?: AbortSignal; }; response: AnalyzeAnswerSheetObjectiveGridResponse; };
  "deleteAnswerSheetSource": { args: { path: { "examId": string; "id": string; }; signal?: AbortSignal; }; response: DeleteAnswerSheetSourceResponse; };
  "analyzeAnswerSheetPageOrder": { args: { path: { "examId": string; }; body: AnalyzeAnswerSheetPageOrderRequest; signal?: AbortSignal; }; response: AnalyzeAnswerSheetPageOrderResponse; };
  "getPlatformChatModelAccess": { args: { query: { "tenant_id": string; }; signal?: AbortSignal; }; response: { "access": ChatModelAccess; }; };
  "savePlatformChatModelAccess": { args: { body: ChatModelAccessInput; signal?: AbortSignal; }; response: { "access": ChatModelAccess; }; };
  "updateOrganizationGrade": { args: { path: { "id": string; }; body: UpdateOrganizationGradeRequest; signal?: AbortSignal; }; response: OrganizationGradeResponse; };
  "deleteOrganizationGrade": { args: { path: { "id": string; }; signal?: AbortSignal; }; response: void; };
  "updateOrganizationClass": { args: { path: { "id": string; }; body: UpdateOrganizationClassRequest; signal?: AbortSignal; }; response: OrganizationClassResponse; };
  "deleteOrganizationClass": { args: { path: { "id": string; }; signal?: AbortSignal; }; response: void; };
  "updateOrganizationStudent": { args: { path: { "id": string; }; body: UpdateOrganizationStudentRequest; signal?: AbortSignal; }; response: OrganizationStudentResponse; };
  "deleteOrganizationStudent": { args: { path: { "id": string; }; signal?: AbortSignal; }; response: DeleteOrganizationStudentResponse; };
  "updateManagedUserProfile": { args: { path: { "id": string; }; body: UpdateManagedUserProfileRequest; signal?: AbortSignal; }; response: ManagedUserProfileResponse; };
  "listPersonalReviewBookmarks": { args: { query?: { "exam_id"?: string; "question_id"?: string; "subject"?: string; "state"?: "all" | "processable" | "submitted"; "q"?: string; "cursor"?: string; "limit"?: number; }; signal?: AbortSignal; }; response: PersonalReviewBookmarkListResponse; };
  "getPersonalReviewBookmarkState": { args: { path: { "taskId": string; }; signal?: AbortSignal; }; response: PersonalReviewBookmarkStateResponse; };
  "putPersonalReviewBookmark": { args: { path: { "taskId": string; }; headers: { "Idempotency-Key": string; }; body: PersonalReviewBookmarkPut; signal?: AbortSignal; }; response: PersonalReviewBookmarkAcknowledgement; };
  "deletePersonalReviewBookmark": { args: { path: { "bookmarkId": string; }; headers: { "Idempotency-Key": string; }; body: PersonalReviewBookmarkDelete; signal?: AbortSignal; }; response: PersonalReviewBookmarkAcknowledgement; };
  "listUnavailablePersonalReviewBookmarks": { args: { signal?: AbortSignal; }; response: PersonalReviewBookmarkCleanupResponse; };
  "getPersonalReviewBookmarkContext": { args: { path: { "bookmarkId": string; }; signal?: AbortSignal; }; response: PersonalReviewBookmarkContext; };
  "getPersonalReviewBookmarkImage": { args: { path: { "bookmarkId": string; }; query: { "version": string; }; signal?: AbortSignal; }; response: ApiBlobResponse; };
  "listReferenceMaterialSources": { args: { path: { "examId": string; }; signal?: AbortSignal; }; response: ReferenceMaterialSourcesResponse; };
  "getReferenceMaterialSourceImage": { args: { path: { "examId": string; "pageRef": string; }; signal?: AbortSignal; }; response: ApiBlobResponse; };
  "createReferenceMaterialCrop": { args: { path: { "examId": string; "questionId": string; }; body: ReferenceMaterialCropRequest; signal?: AbortSignal; }; response: ReferenceMaterialCropResponse; };
  "getReferenceMaterialCropImage": { args: { path: { "examId": string; "questionId": string; "cropRef": string; }; signal?: AbortSignal; }; response: ApiBlobResponse; };
  "getQuestionReferenceMaterials": { args: { path: { "examId": string; "questionId": string; }; signal?: AbortSignal; }; response: ReferenceMaterialsResponse; };
  "saveQuestionReferenceMaterials": { args: { path: { "examId": string; "questionId": string; }; body: SaveReferenceMaterialsRequest; signal?: AbortSignal; }; response: ReferenceMaterialsResponse; };
  "withdrawQuestionReferenceMaterials": { args: { path: { "examId": string; "questionId": string; "manifestId": string; }; body: WithdrawReferenceMaterialsRequest; signal?: AbortSignal; }; response: ReferenceMaterialsResponse; };
  "recoverReferenceMaterialCommand": { args: { path: { "examId": string; "commandId": string; }; signal?: AbortSignal; }; response: ReferenceMaterialCommandResponse; };
  "getTaskReferenceMaterials": { args: { path: { "id": string; }; signal?: AbortSignal; }; response: ReferenceMaterialsResponse; };
  "getTaskReferenceMaterialImage": { args: { path: { "id": string; "itemId": string; }; signal?: AbortSignal; }; response: ApiBlobResponse; };
  "getScoringReferenceMaterials": { args: { path: { "runId": string; "questionId": string; }; signal?: AbortSignal; }; response: ReferenceMaterialsResponse; };
  "getScoringReferenceMaterialImage": { args: { path: { "runId": string; "questionId": string; "itemId": string; }; signal?: AbortSignal; }; response: ApiBlobResponse; };
  "recordMaterialExecutionFact": { args: { path: { "runId": string; "permitId": string; }; body: MaterialPermitRecordRequest; signal?: AbortSignal; }; response: MaterialPermitRecordResponse; };
  "resumeReferenceMaterialCommand": { args: { path: { "examId": string; "questionId": string; "commandId": string; }; signal?: AbortSignal; }; response: ReferenceMaterialCommandResponse; };
  "listCaptureBatchFiles": { args: { path: { "id": string; }; query?: { "limit"?: number; "cursor"?: string; "scope"?: "all" | "failed"; }; signal?: AbortSignal; }; response: CaptureBatchFileListResponse; };
  "registerCaptureFile": { args: { path: { "id": string; }; body: CaptureFileRegisterRequest; signal?: AbortSignal; }; response: CaptureFileResponse; };
  "resumeScoringRun": { args: { path: { "runId": string; }; signal?: AbortSignal; }; response: ScoringRunRetryResponse; };
  "savePlatformGradingModelSelection": { args: { body: AnswerSheetModelSelectionInput; signal?: AbortSignal; }; response: { "selection": AnswerSheetModelSelection; }; };
  "probePlatformGradingModelSelection": { args: { body: { "tenant_id": string; "request_id": string; }; signal?: AbortSignal; }; response: { "capability": { "visual_supported": boolean; "model_version"?: string; "model_binding"?: string; }; }; };
  "getCaptureCollectionSummary": { args: { path: { "examId": string; }; signal?: AbortSignal; }; response: CaptureCollectionResponse; };
  "completeCaptureCollection": { args: { path: { "examId": string; }; body: CompleteCaptureCollectionRequest; signal?: AbortSignal; }; response: CaptureCollectionResponse; };
  "excludeCaptureFile": { args: { path: { "id": string; }; body: ExcludeCaptureFileRequest; signal?: AbortSignal; }; response: CaptureBatchResponse; };
  "getQuestionBankReferenceMaterialImage": { args: { path: { "versionId": string; "itemId": string; }; signal?: AbortSignal; }; response: ApiBlobResponse; };
  "getGoldPaperVersionImage": { args: { path: { "id": string; "version": number; }; signal?: AbortSignal; }; response: ApiBlobResponse; };
  "getCalibrationSampleImage": { args: { path: { "id": string; "goldId": string; }; signal?: AbortSignal; }; response: ApiBlobResponse; };
  "updateManagedModelAPIConfig": { args: { path: { "id": string; }; query: { "tenant_id": string; }; body: ManagedModelAPIConfigUpdateInput; signal?: AbortSignal; }; response: ManagedModelAPIConfigResponse; };
  "deleteManagedModelAPIConfig": { args: { path: { "id": string; }; query: { "tenant_id": string; }; headers?: { "X-EduGrade-CSRF"?: "1"; "Idempotency-Key"?: string; }; signal?: AbortSignal; }; response: void; };
  "assignQuestionBankHandoff": { args: { path: { "versionId": string; }; headers: { "Idempotency-Key": string; }; body: QuestionBankHandoffRequest; signal?: AbortSignal; }; response: QuestionBankVersionResponse; };
  "claimQuestionBankReview": { args: { path: { "versionId": string; }; headers: { "Idempotency-Key": string; }; body: QuestionBankClaimRequest; signal?: AbortSignal; }; response: QuestionBankVersionResponse; };
  "claimQuestionBankPublish": { args: { path: { "versionId": string; }; headers: { "Idempotency-Key": string; }; body: QuestionBankClaimRequest; signal?: AbortSignal; }; response: QuestionBankVersionResponse; };
  "listQuestionBankHandoffEvents": { args: { path: { "versionId": string; }; signal?: AbortSignal; }; response: QuestionBankHandoffEventsResponse; };
  "listAIEligibilityDecisions": { args: { query?: { "tenant_id"?: string; "q"?: string; "cursor"?: string; "limit"?: number; }; signal?: AbortSignal; }; response: AIEligibilityDecisionPage; };
  "listAuditLogs": { args: { query?: { "action"?: string; "actor_id"?: string; "target_type"?: string; "target_id"?: string; "exam_id"?: string; "ip_address"?: string; "created_from"?: string; "created_to"?: string; "q"?: string; "cursor"?: string; "limit"?: number; }; signal?: AbortSignal; }; response: AuditLogPage; };
  "exportAuditLogs": { args: { query?: { "action"?: string; "actor_id"?: string; "target_type"?: string; "target_id"?: string; "exam_id"?: string; "ip_address"?: string; "created_from"?: string; "created_to"?: string; "q"?: string; "limit"?: number; }; signal?: AbortSignal; }; response: ApiBlobResponse; };
  "createAuditLogExport": { args: { query?: { "action"?: string; "actor_id"?: string; "target_type"?: string; "target_id"?: string; "exam_id"?: string; "ip_address"?: string; "created_from"?: string; "created_to"?: string; "q"?: string; "limit"?: number; }; headers: { "Idempotency-Key": string; }; signal?: AbortSignal; }; response: AuditExportReceipt; };
  "getAuditLogExport": { args: { path: { "exportId": string; }; signal?: AbortSignal; }; response: AuditExportReceipt; };
  "downloadAuditLogExport": { args: { path: { "exportId": string; }; signal?: AbortSignal; }; response: ApiBlobResponse; };
  "getPublicSchoolName": { args: { path: { "code": string; }; signal?: AbortSignal; }; response: PublicSchoolNameResponse; };
  "listSubjectiveGradingSources": { args: { path: { "examId": string; }; query?: { "question_id"?: string; "cursor"?: string; "limit"?: number; }; signal?: AbortSignal; }; response: SubjectiveGradingSourcePage; };
  "getQuestionAppealPrivateDraft": { args: { path: { "id": string; }; signal?: AbortSignal; }; response: PrivateOpinionDraftResponse; };
  "saveQuestionAppealPrivateDraft": { args: { path: { "id": string; }; body: PutPrivateOpinionDraftRequest; signal?: AbortSignal; }; response: PrivateOpinionDraftResponse; };
  "deleteQuestionAppealPrivateDraft": { args: { path: { "id": string; }; body: DeletePrivateOpinionDraftRequest; signal?: AbortSignal; }; response: PrivateOpinionDraftResponse; };
  "getAppealStatistics": { args: { query?: { "exam_id"?: string; }; signal?: AbortSignal; }; response: LegacyAppealStatisticsResponse; };
  "getAppeal": { args: { path: { "id": string; }; signal?: AbortSignal; }; response: LegacyAppealResponse; };
  "assignAppeal": { args: { path: { "id": string; }; body: LegacyAppealAssignRequest; signal?: AbortSignal; }; response: LegacyAppealResponse; };
  "submitAppealRecommendation": { args: { path: { "id": string; }; headers: { "Idempotency-Key": string; }; body: LegacyAppealRecommendationRequest; signal?: AbortSignal; }; response: LegacyAppealResponse; };
  "reviewAppeal": { args: { path: { "id": string; }; body: LegacyAppealReviewRequest; signal?: AbortSignal; }; response: LegacyAppealReviewResponse; };
  "getAppealPrivateDraft": { args: { path: { "id": string; }; signal?: AbortSignal; }; response: PrivateOpinionDraftResponse; };
  "saveAppealPrivateDraft": { args: { path: { "id": string; }; body: PutPrivateOpinionDraftRequest; signal?: AbortSignal; }; response: PrivateOpinionDraftResponse; };
  "deleteAppealPrivateDraft": { args: { path: { "id": string; }; body: DeletePrivateOpinionDraftRequest; signal?: AbortSignal; }; response: PrivateOpinionDraftResponse; };
  "getArbitrationPrivateDraft": { args: { path: { "id": string; }; signal?: AbortSignal; }; response: PrivateOpinionDraftResponse; };
  "saveArbitrationPrivateDraft": { args: { path: { "id": string; }; body: PutPrivateOpinionDraftRequest; signal?: AbortSignal; }; response: PrivateOpinionDraftResponse; };
  "deleteArbitrationPrivateDraft": { args: { path: { "id": string; }; body: DeletePrivateOpinionDraftRequest; signal?: AbortSignal; }; response: PrivateOpinionDraftResponse; };
  "listCalibrationSchoolTemplates": { args: { path: { "examId": string; "questionId": string; }; signal?: AbortSignal; }; response: CalibrationSchoolTemplateDirectory; };
  "approveCalibrationSchoolTemplate": { args: { path: { "examId": string; "questionId": string; }; body: ApproveCalibrationSchoolTemplateRequest; signal?: AbortSignal; }; response: CalibrationSchoolTemplateResponse; };
  "withdrawCalibrationSchoolTemplate": { args: { path: { "examId": string; "questionId": string; "templateId": string; }; body: WithdrawCalibrationSchoolTemplateRequest; signal?: AbortSignal; }; response: CalibrationSchoolTemplateResponse; };
  "listOrganizationGrades": { args: { query?: { "school_id"?: string; }; signal?: AbortSignal; }; response: OrganizationGradeListResponse; };
  "createOrganizationGrade": { args: { body: CreateOrganizationGradeRequest; signal?: AbortSignal; }; response: OrganizationGradeResponse; };
  "listOrganizationClasses": { args: { query?: { "grade_id"?: string; }; signal?: AbortSignal; }; response: OrganizationClassListResponse; };
  "createOrganizationClass": { args: { body: CreateOrganizationClassRequest; signal?: AbortSignal; }; response: OrganizationClassResponse; };
  "transferOrganizationStudent": { args: { path: { "id": string; }; body: TransferOrganizationStudentRequest; signal?: AbortSignal; }; response: TransferOrganizationStudentResponse; };
  "getSeedSamplingPolicy": { args: { path: { "examId": string; "questionId": string; }; signal?: AbortSignal; }; response: SeedSamplingPolicyResponse; };
  "putSeedSamplingPolicy": { args: { path: { "examId": string; "questionId": string; }; body: PutSeedSamplingPolicyRequest; signal?: AbortSignal; }; response: SeedSamplingPolicyResponse; };
  "getAccountProfile": { args: { signal?: AbortSignal; }; response: AccountProfileResponse; };
  "updateAccountProfile": { args: { headers?: { "X-EduGrade-CSRF"?: "1"; }; body: UpdateAccountProfileRequest; signal?: AbortSignal; }; response: UpdateAccountProfileResponse; };
  "exportExamGradeReport": { args: { path: { "examId": string; }; signal?: AbortSignal; }; response: ApiBlobResponse; };
  "createExamScoreReleaseExport": { args: { path: { "examId": string; }; headers: { "Idempotency-Key": string; }; signal?: AbortSignal; }; response: AuditExportReceipt; };
  "getExamScoreReleaseExport": { args: { path: { "examId": string; "exportId": string; }; signal?: AbortSignal; }; response: AuditExportReceipt; };
  "downloadExamScoreReleaseExport": { args: { path: { "examId": string; "exportId": string; }; signal?: AbortSignal; }; response: ApiBlobResponse; };
  "exportPublishedExamGrades": { args: { path: { "examId": string; }; query?: { "format"?: "csv" | "xlsx"; }; signal?: AbortSignal; }; response: ApiBlobResponse; };
  "restartQuestionAppealReview": { args: { path: { "id": string; }; body: RestartQuestionAppealReviewRequest; signal?: AbortSignal; }; response: PublishedQuestionAppealResponse; };
  "listOrganizationStudents": { args: { query?: { "class_id"?: string; "q"?: string; "ids"?: string; "limit"?: number; "cursor"?: string; }; signal?: AbortSignal; }; response: OrganizationStudentPage; };
  "createOrganizationStudent": { args: { body: CreateOrganizationStudentRequest; signal?: AbortSignal; }; response: OrganizationStudentResponse; };
  "openOrganizationStudentAccount": { args: { path: { "id": string; }; body: OpenOrganizationStudentAccountRequest; signal?: AbortSignal; }; response: OrganizationStudentResponse; };
  "createAnswerSheetPrintPackageJob": { args: { path: { "id": string; }; signal?: AbortSignal; }; response: PrintPackageRequestReceipt; };
  "getAnswerSheetPrintPackageJob": { args: { path: { "id": string; "exportId": string; }; signal?: AbortSignal; }; response: PrintPackageJobReceipt; };
  "downloadAnswerSheetPrintPackageJob": { args: { path: { "id": string; "exportId": string; }; signal?: AbortSignal; }; response: ApiBlobResponse; };
  "downloadAnswerSheetPrintPackage": { args: { path: { "id": string; }; signal?: AbortSignal; }; response: ApiBlobResponse; };
  "issueStudentBoundAnswerSheetBarcodes": { args: { path: { "id": string; }; headers: { "Idempotency-Key": string; "X-EduGrade-CSRF"?: "1"; }; body: { "student_ids": Array<string> | null; "idempotency_key": string; "qr_layout"?: CaptureStudentPrintLayout; }; signal?: AbortSignal; }; response: { "barcodes": CaptureIssuedStudentBarcodes; }; };
  "reprintStudentBoundAnswerSheet": { args: { path: { "id": string; }; headers: { "Idempotency-Key": string; "X-EduGrade-CSRF"?: "1"; }; body: { "reason": string; "idempotency_key": string; "qr_layout"?: CaptureStudentPrintLayout; }; signal?: AbortSignal; }; response: { "barcodes": CaptureIssuedStudentBarcodes; }; };
  "revokeStudentBoundAnswerSheet": { args: { path: { "id": string; }; headers?: { "Idempotency-Key"?: string; "X-EduGrade-CSRF"?: "1"; }; body: { "reason": string; }; signal?: AbortSignal; }; response: { "sheet": CaptureStudentSheet; }; };
  "getStudentAnswerSheetPrintContext": { args: { path: { "id": string; }; signal?: AbortSignal; }; response: { "print_context": CaptureStudentPrintContext; }; };
  "confirmStudentAnswerSheetPrintLayout": { args: { path: { "id": string; }; headers: { "Idempotency-Key": string; "X-EduGrade-CSRF"?: "1"; }; body: CaptureStudentPrintLayout; signal?: AbortSignal; }; response: { "qr_layout": CaptureStudentPrintLayout; }; };
  "downloadStudentAnswerSheetPrintSource": { args: { path: { "id": string; }; signal?: AbortSignal; }; response: ApiBlobResponse; };
}

export class EduGradeApi {
  constructor(private readonly transport: ApiTransport) {}

  getModelPolicy(args: operations["getModelPolicy"]["args"] = {}): Promise<operations["getModelPolicy"]["response"]> {
    const requestPath = appendQuery("/api/v1/model-policy", args.query);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  updateModelPolicy(args: operations["updateModelPolicy"]["args"]): Promise<operations["updateModelPolicy"]["response"]> {
    const requestPath = appendQuery("/api/v1/model-policy", args.query);
    return this.transport.request(requestPath, { method: "PUT", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body), headers: Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)])) });
  }

  getCurrentRuntimePrompt(args: operations["getCurrentRuntimePrompt"]["args"] = {}): Promise<operations["getCurrentRuntimePrompt"]["response"]> {
    const requestPath = "/api/v1/model-prompts/current";
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  listModelEvaluationRuns(args: operations["listModelEvaluationRuns"]["args"] = {}): Promise<operations["listModelEvaluationRuns"]["response"]> {
    const requestPath = appendQuery("/api/v1/model-evaluation-runs", args.query);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  createModelEvaluationRun(args: operations["createModelEvaluationRun"]["args"]): Promise<operations["createModelEvaluationRun"]["response"]> {
    const requestPath = "/api/v1/model-evaluation-runs";
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body), headers: Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)])) });
  }

  addModelEvaluationCandidate(args: operations["addModelEvaluationCandidate"]["args"]): Promise<operations["addModelEvaluationCandidate"]["response"]> {
    const requestPath = appendQuery(fillPath("/api/v1/model-evaluation-runs/{id}/candidates", args.path), args.query);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body), headers: Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)])) });
  }

  completeModelEvaluationRun(args: operations["completeModelEvaluationRun"]["args"]): Promise<operations["completeModelEvaluationRun"]["response"]> {
    const requestPath = appendQuery(fillPath("/api/v1/model-evaluation-runs/{id}/complete", args.path), args.query);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body), headers: Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)])) });
  }

  invalidateModelEvaluationRun(args: operations["invalidateModelEvaluationRun"]["args"]): Promise<operations["invalidateModelEvaluationRun"]["response"]> {
    const requestPath = appendQuery(fillPath("/api/v1/model-evaluation-runs/{id}/invalidate", args.path), args.query);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body), headers: Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)])) });
  }

  listModelApprovals(args: operations["listModelApprovals"]["args"] = {}): Promise<operations["listModelApprovals"]["response"]> {
    const requestPath = appendQuery("/api/v1/model-approvals", args.query);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  createModelApproval(args: operations["createModelApproval"]["args"]): Promise<operations["createModelApproval"]["response"]> {
    const requestPath = "/api/v1/model-approvals";
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body), headers: Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)])) });
  }

  revokeModelApproval(args: operations["revokeModelApproval"]["args"]): Promise<operations["revokeModelApproval"]["response"]> {
    const requestPath = appendQuery(fillPath("/api/v1/model-approvals/{id}/revoke", args.path), args.query);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body), headers: Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)])) });
  }

  getReviewWorkspace(args: operations["getReviewWorkspace"]["args"]): Promise<operations["getReviewWorkspace"]["response"]> {
    const requestPath = fillPath("/api/v1/review-tasks/{id}/workspace", args.path);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  getReviewDraft(args: operations["getReviewDraft"]["args"]): Promise<operations["getReviewDraft"]["response"]> {
    const requestPath = fillPath("/api/v1/review-tasks/{id}/draft", args.path);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  saveReviewDraft(args: operations["saveReviewDraft"]["args"]): Promise<operations["saveReviewDraft"]["response"]> {
    const requestPath = fillPath("/api/v1/review-tasks/{id}/draft", args.path);
    return this.transport.request(requestPath, { method: "PUT", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body), headers: Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)])) });
  }

  reprocessSegmentScore(args: operations["reprocessSegmentScore"]["args"]): Promise<operations["reprocessSegmentScore"]["response"]> {
    const requestPath = fillPath("/api/v1/answer-segments/{id}/reprocess-score", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body), headers: Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)])) });
  }

  verifyEvidence(args: operations["verifyEvidence"]["args"]): Promise<operations["verifyEvidence"]["response"]> {
    const requestPath = fillPath("/api/v1/ai-grades/{id}/verify-evidence", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body), headers: Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)])) });
  }

  getExamAutomationResults(args: operations["getExamAutomationResults"]["args"]): Promise<operations["getExamAutomationResults"]["response"]> {
    const requestPath = fillPath("/api/v1/exams/{examId}/automation-results", args.path);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  listAnswerSheetTemplates(args: operations["listAnswerSheetTemplates"]["args"]): Promise<operations["listAnswerSheetTemplates"]["response"]> {
    const requestPath = fillPath("/api/v1/exams/{examId}/answer-sheet-templates", args.path);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  createAnswerSheetTemplate(args: operations["createAnswerSheetTemplate"]["args"]): Promise<operations["createAnswerSheetTemplate"]["response"]> {
    const requestPath = fillPath("/api/v1/exams/{examId}/answer-sheet-templates", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body), headers: Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)])) });
  }

  updateAnswerSheetTemplate(args: operations["updateAnswerSheetTemplate"]["args"]): Promise<operations["updateAnswerSheetTemplate"]["response"]> {
    const requestPath = fillPath("/api/v1/answer-sheet-templates/{id}", args.path);
    return this.transport.request(requestPath, { method: "PATCH", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body), headers: Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)])) });
  }

  cloneAnswerSheetTemplate(args: operations["cloneAnswerSheetTemplate"]["args"]): Promise<operations["cloneAnswerSheetTemplate"]["response"]> {
    const requestPath = fillPath("/api/v1/answer-sheet-templates/{id}/clone", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, headers: Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)])) });
  }

  labelOMRCalibrationCase(args: operations["labelOMRCalibrationCase"]["args"]): Promise<operations["labelOMRCalibrationCase"]["response"]> {
    const requestPath = fillPath("/api/v1/omr-calibrations/{id}/cases/{caseId}/label", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body), headers: Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)])) });
  }

  approveOMRCalibration(args: operations["approveOMRCalibration"]["args"]): Promise<operations["approveOMRCalibration"]["response"]> {
    const requestPath = fillPath("/api/v1/omr-calibrations/{id}/approve", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body), headers: Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)])) });
  }

  revokeOMRCalibration(args: operations["revokeOMRCalibration"]["args"]): Promise<operations["revokeOMRCalibration"]["response"]> {
    const requestPath = fillPath("/api/v1/omr-calibrations/{id}/revoke", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body), headers: Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)])) });
  }

  discardOMRCalibration(args: operations["discardOMRCalibration"]["args"]): Promise<operations["discardOMRCalibration"]["response"]> {
    const requestPath = fillPath("/api/v1/omr-calibrations/{id}/discard", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body), headers: Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)])) });
  }

  listManagedModelAPIConfigs(args: operations["listManagedModelAPIConfigs"]["args"]): Promise<operations["listManagedModelAPIConfigs"]["response"]> {
    const requestPath = appendQuery("/api/v1/platform/model-api-configs", args.query);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  createManagedModelAPIConfig(args: operations["createManagedModelAPIConfig"]["args"]): Promise<operations["createManagedModelAPIConfig"]["response"]> {
    const requestPath = "/api/v1/platform/model-api-configs";
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body), headers: Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)])) });
  }

  resolveManagedModelAPIProvider(args: operations["resolveManagedModelAPIProvider"]["args"]): Promise<operations["resolveManagedModelAPIProvider"]["response"]> {
    const requestPath = "/api/v1/platform/model-api-configs/resolve";
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body), headers: Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)])) });
  }

  validateManagedModelAPIConfig(args: operations["validateManagedModelAPIConfig"]["args"]): Promise<operations["validateManagedModelAPIConfig"]["response"]> {
    const requestPath = "/api/v1/platform/model-api-configs/validate";
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body), headers: Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)])) });
  }

  listAvailableManagedModels(args: operations["listAvailableManagedModels"]["args"]): Promise<operations["listAvailableManagedModels"]["response"]> {
    const requestPath = "/api/v1/platform/model-api-configs/models";
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body), headers: Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)])) });
  }

  autoCreateManagedModelAPIConfig(args: operations["autoCreateManagedModelAPIConfig"]["args"]): Promise<operations["autoCreateManagedModelAPIConfig"]["response"]> {
    const requestPath = "/api/v1/platform/model-api-configs/auto";
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body), headers: Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)])) });
  }

  probeManagedModelAPIConfig(args: operations["probeManagedModelAPIConfig"]["args"]): Promise<operations["probeManagedModelAPIConfig"]["response"]> {
    const requestPath = appendQuery(fillPath("/api/v1/platform/model-api-configs/{id}/probe", args.path), args.query);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, headers: Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)])) });
  }

  listExamQuestions(args: operations["listExamQuestions"]["args"]): Promise<operations["listExamQuestions"]["response"]> {
    const requestPath = fillPath("/api/v1/exams/{examId}/questions", args.path);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  createExamQuestion(args: operations["createExamQuestion"]["args"]): Promise<operations["createExamQuestion"]["response"]> {
    const requestPath = fillPath("/api/v1/exams/{examId}/questions", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body), headers: Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)])) });
  }

  updateExamQuestion(args: operations["updateExamQuestion"]["args"]): Promise<operations["updateExamQuestion"]["response"]> {
    const requestPath = fillPath("/api/v1/questions/{id}", args.path);
    return this.transport.request(requestPath, { method: "PATCH", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body), headers: Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)])) });
  }

  deleteExamQuestion(args: operations["deleteExamQuestion"]["args"]): Promise<operations["deleteExamQuestion"]["response"]> {
    const requestPath = fillPath("/api/v1/questions/{id}", args.path);
    return this.transport.request(requestPath, { method: "DELETE", signal: args.signal, headers: Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)])) });
  }

  createExamQuestionRubric(args: operations["createExamQuestionRubric"]["args"]): Promise<operations["createExamQuestionRubric"]["response"]> {
    const requestPath = fillPath("/api/v1/questions/{id}/rubric", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body), headers: Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)])) });
  }

  updateSubmissionStatus(args: operations["updateSubmissionStatus"]["args"]): Promise<operations["updateSubmissionStatus"]["response"]> {
    const requestPath = fillPath("/api/v1/submissions/{id}/status", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body), headers: Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)])) });
  }

  getSubmissionOcrTask(args: operations["getSubmissionOcrTask"]["args"]): Promise<operations["getSubmissionOcrTask"]["response"]> {
    const requestPath = fillPath("/api/v1/ocr-tasks/{id}", args.path);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  getMatchingQueue(args: operations["getMatchingQueue"]["args"]): Promise<operations["getMatchingQueue"]["response"]> {
    const requestPath = appendQuery(fillPath("/api/v1/capture-batches/{id}/matching-queue", args.path), args.query);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  confirmStudentMatch(args: operations["confirmStudentMatch"]["args"]): Promise<operations["confirmStudentMatch"]["response"]> {
    const requestPath = fillPath("/api/v1/submissions/{id}/student-match/confirm", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body), headers: Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)])) });
  }

  markStudentUnknown(args: operations["markStudentUnknown"]["args"]): Promise<operations["markStudentUnknown"]["response"]> {
    const requestPath = fillPath("/api/v1/submissions/{id}/student-match/unknown", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body), headers: Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)])) });
  }

  splitCaptureSubmission(args: operations["splitCaptureSubmission"]["args"]): Promise<operations["splitCaptureSubmission"]["response"]> {
    const requestPath = appendQuery(fillPath("/api/v1/capture-batches/{id}/submissions/split", args.path), args.query);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body), headers: Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)])) });
  }

  mergeCaptureSubmissions(args: operations["mergeCaptureSubmissions"]["args"]): Promise<operations["mergeCaptureSubmissions"]["response"]> {
    const requestPath = appendQuery(fillPath("/api/v1/capture-batches/{id}/submissions/merge", args.path), args.query);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body), headers: Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)])) });
  }

  closeAppeal(args: operations["closeAppeal"]["args"]): Promise<operations["closeAppeal"]["response"]> {
    const requestPath = fillPath("/api/v1/appeals/{id}/close", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  finalizeExamGrades(args: operations["finalizeExamGrades"]["args"]): Promise<operations["finalizeExamGrades"]["response"]> {
    const requestPath = fillPath("/api/v1/exams/{examId}/finalize", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, headers: Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)])) });
  }

  listExamGrades(args: operations["listExamGrades"]["args"]): Promise<operations["listExamGrades"]["response"]> {
    const requestPath = appendQuery(fillPath("/api/v1/exams/{examId}/grades", args.path), args.query);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  checkExamGradeQuality(args: operations["checkExamGradeQuality"]["args"]): Promise<operations["checkExamGradeQuality"]["response"]> {
    const requestPath = appendQuery(fillPath("/api/v1/exams/{examId}/grades/quality", args.path), args.query);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  updateOrganizationTenantStatus(args: operations["updateOrganizationTenantStatus"]["args"]): Promise<operations["updateOrganizationTenantStatus"]["response"]> {
    const requestPath = fillPath("/api/v1/tenants/{id}", args.path);
    return this.transport.request(requestPath, { method: "PATCH", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body), headers: Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)])) });
  }

  importOrganizationStudentsCSV(args: operations["importOrganizationStudentsCSV"]["args"]): Promise<operations["importOrganizationStudentsCSV"]["response"]> {
    const requestPath = "/api/v1/students/import-csv";
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body as BodyInit, headers: { "Content-Type": "text/csv; charset=utf-8", ...Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)])) } });
  }

  listSessions(args: operations["listSessions"]["args"] = {}): Promise<operations["listSessions"]["response"]> {
    const requestPath = "/api/v1/auth/sessions";
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  revokeSession(args: operations["revokeSession"]["args"]): Promise<operations["revokeSession"]["response"]> {
    const requestPath = fillPath("/api/v1/auth/sessions/{id}", args.path);
    return this.transport.request(requestPath, { method: "DELETE", signal: args.signal, headers: Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)])) });
  }

  logoutAll(args: operations["logoutAll"]["args"] = {}): Promise<operations["logoutAll"]["response"]> {
    const requestPath = "/api/v1/auth/logout-all";
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, headers: Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)])) });
  }

  listAssignableRoles(args: operations["listAssignableRoles"]["args"] = {}): Promise<operations["listAssignableRoles"]["response"]> {
    const requestPath = "/api/v1/roles";
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  listOrganizationTenants(args: operations["listOrganizationTenants"]["args"] = {}): Promise<operations["listOrganizationTenants"]["response"]> {
    const requestPath = appendQuery("/api/v1/tenants", args.query);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  createOrganizationTenant(args: operations["createOrganizationTenant"]["args"]): Promise<operations["createOrganizationTenant"]["response"]> {
    const requestPath = "/api/v1/tenants";
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body), headers: Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)])) });
  }

  listOrganizationSchools(args: operations["listOrganizationSchools"]["args"] = {}): Promise<operations["listOrganizationSchools"]["response"]> {
    const requestPath = "/api/v1/schools";
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  createOrganizationSchool(args: operations["createOrganizationSchool"]["args"]): Promise<operations["createOrganizationSchool"]["response"]> {
    const requestPath = "/api/v1/schools";
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body), headers: Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)])) });
  }

  listOrganizationAcademicYears(args: operations["listOrganizationAcademicYears"]["args"] = {}): Promise<operations["listOrganizationAcademicYears"]["response"]> {
    const requestPath = appendQuery("/api/v1/academic-years", args.query);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  listOrganizationGradeCohorts(args: operations["listOrganizationGradeCohorts"]["args"] = {}): Promise<operations["listOrganizationGradeCohorts"]["response"]> {
    const requestPath = appendQuery("/api/v1/grade-cohorts", args.query);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  listOrganizationStudentEnrollments(args: operations["listOrganizationStudentEnrollments"]["args"]): Promise<operations["listOrganizationStudentEnrollments"]["response"]> {
    const requestPath = fillPath("/api/v1/students/{id}/enrollments", args.path);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  getOcrAvailability(args: operations["getOcrAvailability"]["args"] = {}): Promise<operations["getOcrAvailability"]["response"]> {
    const requestPath = "/api/v1/ocr/availability";
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  getAIGradingStatus(args: operations["getAIGradingStatus"]["args"] = {}): Promise<operations["getAIGradingStatus"]["response"]> {
    const requestPath = "/api/v1/ai-grading/status";
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  updateExamStatus(args: operations["updateExamStatus"]["args"]): Promise<operations["updateExamStatus"]["response"]> {
    const requestPath = fillPath("/api/v1/exams/{id}/status", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body), headers: Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)])) });
  }

  /** @deprecated */
  archiveExam(args: operations["archiveExam"]["args"]): Promise<operations["archiveExam"]["response"]> {
    const requestPath = fillPath("/api/v1/exams/{id}/archive", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body), headers: Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)])) });
  }

  getExamRosterReport(args: operations["getExamRosterReport"]["args"]): Promise<operations["getExamRosterReport"]["response"]> {
    const requestPath = fillPath("/api/v1/exams/{examId}/roster", args.path);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  getDashboardSummary(args: operations["getDashboardSummary"]["args"] = {}): Promise<operations["getDashboardSummary"]["response"]> {
    const requestPath = "/api/v1/dashboard/summary";
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  getExamGradingAIPlan(args: operations["getExamGradingAIPlan"]["args"]): Promise<operations["getExamGradingAIPlan"]["response"]> {
    const requestPath = fillPath("/api/v1/exams/{examId}/grading-ai-plan", args.path);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  saveExamGradingAIPlan(args: operations["saveExamGradingAIPlan"]["args"]): Promise<operations["saveExamGradingAIPlan"]["response"]> {
    const requestPath = fillPath("/api/v1/exams/{examId}/grading-ai-plan", args.path);
    return this.transport.request(requestPath, { method: "PUT", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  probeExamGradingAIModel(args: operations["probeExamGradingAIModel"]["args"]): Promise<operations["probeExamGradingAIModel"]["response"]> {
    const requestPath = fillPath("/api/v1/exams/{examId}/grading-ai-plan/probe", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  suggestQuestionMathRubricDraft(args: operations["suggestQuestionMathRubricDraft"]["args"]): Promise<operations["suggestQuestionMathRubricDraft"]["response"]> {
    const requestPath = fillPath("/api/v1/exams/{examId}/questions/{questionId}/rubric-draft", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  getPlatformModelApplications(args: operations["getPlatformModelApplications"]["args"]): Promise<operations["getPlatformModelApplications"]["response"]> {
    const requestPath = appendQuery("/api/v1/platform/model-applications", args.query);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  savePlatformDocumentModelSelection(args: operations["savePlatformDocumentModelSelection"]["args"]): Promise<operations["savePlatformDocumentModelSelection"]["response"]> {
    const requestPath = "/api/v1/platform/document-model-selection";
    return this.transport.request(requestPath, { method: "PUT", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  getRegradeItemReviewContext(args: operations["getRegradeItemReviewContext"]["args"]): Promise<operations["getRegradeItemReviewContext"]["response"]> {
    const requestPath = fillPath("/api/v1/regrade-items/{itemId}/review-context", args.path);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  downloadRegradeItemReviewImage(args: operations["downloadRegradeItemReviewImage"]["args"]): Promise<operations["downloadRegradeItemReviewImage"]["response"]> {
    const requestPath = fillPath("/api/v1/regrade-items/{itemId}/review-segment-image", args.path);
    if (!this.transport.requestBlob) return Promise.reject(new Error("This API transport does not support binary downloads"));
    return this.transport.requestBlob(requestPath, { method: "GET", signal: args.signal });
  }

  getAnswerGroupMemberContext(args: operations["getAnswerGroupMemberContext"]["args"]): Promise<operations["getAnswerGroupMemberContext"]["response"]> {
    const requestPath = fillPath("/api/v1/answer-groups/{groupId}/samples/{segmentId}/context", args.path);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  downloadAnswerGroupMemberImage(args: operations["downloadAnswerGroupMemberImage"]["args"]): Promise<operations["downloadAnswerGroupMemberImage"]["response"]> {
    const requestPath = fillPath("/api/v1/answer-groups/{groupId}/samples/{segmentId}/segment-image", args.path);
    if (!this.transport.requestBlob) return Promise.reject(new Error("This API transport does not support binary downloads"));
    return this.transport.requestBlob(requestPath, { method: "GET", signal: args.signal });
  }

  listExamReviewActors(args: operations["listExamReviewActors"]["args"]): Promise<operations["listExamReviewActors"]["response"]> {
    const requestPath = fillPath("/api/v1/exams/{examId}/review-actors", args.path);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  listExamProcessingActors(args: operations["listExamProcessingActors"]["args"]): Promise<operations["listExamProcessingActors"]["response"]> {
    const requestPath = fillPath("/api/v1/exams/{examId}/processing/actors", args.path);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  getProcessingExceptionContext(args: operations["getProcessingExceptionContext"]["args"]): Promise<operations["getProcessingExceptionContext"]["response"]> {
    const requestPath = fillPath("/api/v1/processing/exceptions/{id}/context", args.path);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  downloadProcessingExceptionPageImage(args: operations["downloadProcessingExceptionPageImage"]["args"]): Promise<operations["downloadProcessingExceptionPageImage"]["response"]> {
    const requestPath = fillPath("/api/v1/processing/exceptions/{id}/page-image", args.path);
    if (!this.transport.requestBlob) return Promise.reject(new Error("This API transport does not support binary downloads"));
    return this.transport.requestBlob(requestPath, { method: "GET", signal: args.signal });
  }

  findExamCaptureTargets(args: operations["findExamCaptureTargets"]["args"]): Promise<operations["findExamCaptureTargets"]["response"]> {
    const requestPath = appendQuery(fillPath("/api/v1/exams/{examId}/capture-targets", args.path), args.query);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  streamSchoolConversation(args: operations["streamSchoolConversation"]["args"]): Promise<operations["streamSchoolConversation"]["response"]> {
    const requestPath = "/api/v1/school-assistant/conversations/stream";
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  getSchoolAssistantCapabilities(args: operations["getSchoolAssistantCapabilities"]["args"] = {}): Promise<operations["getSchoolAssistantCapabilities"]["response"]> {
    const requestPath = "/api/v1/school-assistant/capabilities";
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  streamSchoolAssistantQuery(args: operations["streamSchoolAssistantQuery"]["args"]): Promise<operations["streamSchoolAssistantQuery"]["response"]> {
    const requestPath = "/api/v1/school-assistant/queries/stream";
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  previewPaperStructure(args: operations["previewPaperStructure"]["args"]): Promise<operations["previewPaperStructure"]["response"]> {
    const requestPath = fillPath("/api/v1/paper-imports/{id}/structure-preview", args.path);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  adoptPaperStructure(args: operations["adoptPaperStructure"]["args"]): Promise<operations["adoptPaperStructure"]["response"]> {
    const requestPath = fillPath("/api/v1/paper-imports/{id}/adopt-structure", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  fillPaperImportContent(args: operations["fillPaperImportContent"]["args"]): Promise<operations["fillPaperImportContent"]["response"]> {
    const requestPath = fillPath("/api/v1/paper-imports/{id}/fill-content", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  getExamScoringReadiness(args: operations["getExamScoringReadiness"]["args"]): Promise<operations["getExamScoringReadiness"]["response"]> {
    const requestPath = fillPath("/api/v1/exams/{examId}/scoring-readiness", args.path);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  getExamScoringSummary(args: operations["getExamScoringSummary"]["args"]): Promise<operations["getExamScoringSummary"]["response"]> {
    const requestPath = fillPath("/api/v1/exams/{examId}/scoring-summary", args.path);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  recordSegmentAnswer(args: operations["recordSegmentAnswer"]["args"]): Promise<operations["recordSegmentAnswer"]["response"]> {
    const requestPath = fillPath("/api/v1/answer-segments/{id}/answer", args.path);
    return this.transport.request(requestPath, { method: "PUT", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  createRuleGrade(args: operations["createRuleGrade"]["args"]): Promise<operations["createRuleGrade"]["response"]> {
    const requestPath = fillPath("/api/v1/answer-segments/{id}/rule-grade", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal });
  }

  listSegmentAIGrades(args: operations["listSegmentAIGrades"]["args"]): Promise<operations["listSegmentAIGrades"]["response"]> {
    const requestPath = appendQuery(fillPath("/api/v1/answer-segments/{id}/ai-grades", args.path), args.query);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  listScoringRules(args: operations["listScoringRules"]["args"]): Promise<operations["listScoringRules"]["response"]> {
    const requestPath = fillPath("/api/v1/questions/{id}/scoring-rules", args.path);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  createScoringRule(args: operations["createScoringRule"]["args"]): Promise<operations["createScoringRule"]["response"]> {
    const requestPath = fillPath("/api/v1/questions/{id}/scoring-rules", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  updateScoringRule(args: operations["updateScoringRule"]["args"]): Promise<operations["updateScoringRule"]["response"]> {
    const requestPath = fillPath("/api/v1/scoring-rules/{id}", args.path);
    return this.transport.request(requestPath, { method: "PATCH", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  publishScoringRule(args: operations["publishScoringRule"]["args"]): Promise<operations["publishScoringRule"]["response"]> {
    const requestPath = fillPath("/api/v1/scoring-rules/{id}/publish", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal });
  }

  getScoringRun(args: operations["getScoringRun"]["args"]): Promise<operations["getScoringRun"]["response"]> {
    const requestPath = fillPath("/api/v1/scoring-runs/{runId}", args.path);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  listScoringRunAITrials(args: operations["listScoringRunAITrials"]["args"]): Promise<operations["listScoringRunAITrials"]["response"]> {
    const requestPath = fillPath("/api/v1/scoring-runs/{runId}/ai-trials", args.path);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  createScoringRunAITrial(args: operations["createScoringRunAITrial"]["args"]): Promise<operations["createScoringRunAITrial"]["response"]> {
    const requestPath = fillPath("/api/v1/scoring-runs/{runId}/ai-trials", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  enqueueScoringRunAITrial(args: operations["enqueueScoringRunAITrial"]["args"]): Promise<operations["enqueueScoringRunAITrial"]["response"]> {
    const requestPath = fillPath("/api/v1/scoring-runs/{runId}/ai-trials/{trialId}/enqueue", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal });
  }

  decideScoringRunAITrial(args: operations["decideScoringRunAITrial"]["args"]): Promise<operations["decideScoringRunAITrial"]["response"]> {
    const requestPath = fillPath("/api/v1/scoring-runs/{runId}/ai-trials/{trialId}/decision", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  listScoringRunAIBatches(args: operations["listScoringRunAIBatches"]["args"]): Promise<operations["listScoringRunAIBatches"]["response"]> {
    const requestPath = fillPath("/api/v1/scoring-runs/{runId}/ai-batches", args.path);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  getFailedSubjectiveBatchSegments(args: operations["getFailedSubjectiveBatchSegments"]["args"]): Promise<operations["getFailedSubjectiveBatchSegments"]["response"]> {
    const requestPath = fillPath("/api/v1/subjective-grading-batches/{batchId}/failed-segments", args.path);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  cancelScoringRun(args: operations["cancelScoringRun"]["args"]): Promise<operations["cancelScoringRun"]["response"]> {
    const requestPath = fillPath("/api/v1/scoring-runs/{runId}/cancel", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal });
  }

  retryFailedScoringRun(args: operations["retryFailedScoringRun"]["args"]): Promise<operations["retryFailedScoringRun"]["response"]> {
    const requestPath = fillPath("/api/v1/scoring-runs/{runId}/retry-failed", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal });
  }

  getOMRCalibration(args: operations["getOMRCalibration"]["args"]): Promise<operations["getOMRCalibration"]["response"]> {
    const requestPath = fillPath("/api/v1/omr-calibrations/{id}", args.path);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  listOMRCalibrations(args: operations["listOMRCalibrations"]["args"]): Promise<operations["listOMRCalibrations"]["response"]> {
    const requestPath = fillPath("/api/v1/answer-sheet-templates/{id}/omr-calibrations", args.path);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  createOMRCalibration(args: operations["createOMRCalibration"]["args"]): Promise<operations["createOMRCalibration"]["response"]> {
    const requestPath = fillPath("/api/v1/answer-sheet-templates/{id}/omr-calibrations", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  listPlatformSchools(args: operations["listPlatformSchools"]["args"] = {}): Promise<operations["listPlatformSchools"]["response"]> {
    const requestPath = appendQuery("/api/v1/platform/schools", args.query);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  getPlatformSchool(args: operations["getPlatformSchool"]["args"]): Promise<operations["getPlatformSchool"]["response"]> {
    const requestPath = fillPath("/api/v1/platform/schools/{tenant_id}", args.path);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  listPlatformSchoolMembers(args: operations["listPlatformSchoolMembers"]["args"]): Promise<operations["listPlatformSchoolMembers"]["response"]> {
    const requestPath = appendQuery(fillPath("/api/v1/platform/schools/{tenant_id}/members", args.path), args.query);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  getPlatformSchoolUsage(args: operations["getPlatformSchoolUsage"]["args"]): Promise<operations["getPlatformSchoolUsage"]["response"]> {
    const requestPath = appendQuery(fillPath("/api/v1/platform/schools/{tenant_id}/usage", args.path), args.query);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  getPlatformSchoolModelHealth(args: operations["getPlatformSchoolModelHealth"]["args"]): Promise<operations["getPlatformSchoolModelHealth"]["response"]> {
    const requestPath = fillPath("/api/v1/platform/schools/{tenant_id}/model-health", args.path);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  getPlatformSchoolActivity(args: operations["getPlatformSchoolActivity"]["args"]): Promise<operations["getPlatformSchoolActivity"]["response"]> {
    const requestPath = appendQuery(fillPath("/api/v1/platform/schools/{tenant_id}/activity", args.path), args.query);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  listPlatformPanelModelBindings(args: operations["listPlatformPanelModelBindings"]["args"]): Promise<operations["listPlatformPanelModelBindings"]["response"]> {
    const requestPath = appendQuery("/api/v1/platform/panel-model-bindings", args.query);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  savePlatformPanelModelBinding(args: operations["savePlatformPanelModelBinding"]["args"]): Promise<operations["savePlatformPanelModelBinding"]["response"]> {
    const requestPath = "/api/v1/platform/panel-model-bindings";
    return this.transport.request(requestPath, { method: "PUT", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  getManagedChatModel(args: operations["getManagedChatModel"]["args"] = {}): Promise<operations["getManagedChatModel"]["response"]> {
    const requestPath = "/api/v1/ai-chat/model";
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  createManagedChatCompletion(args: operations["createManagedChatCompletion"]["args"]): Promise<operations["createManagedChatCompletion"]["response"]> {
    const requestPath = "/api/v1/ai-chat/completions";
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  streamManagedChatCompletion(args: operations["streamManagedChatCompletion"]["args"]): Promise<operations["streamManagedChatCompletion"]["response"]> {
    const requestPath = "/api/v1/ai-chat/completions/stream";
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  createSubjectiveAIGrade(args: operations["createSubjectiveAIGrade"]["args"]): Promise<operations["createSubjectiveAIGrade"]["response"]> {
    const requestPath = fillPath("/api/v1/answer-segments/{id}/subjective-ai-grade", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  getMathRubricScore(args: operations["getMathRubricScore"]["args"]): Promise<operations["getMathRubricScore"]["response"]> {
    const requestPath = fillPath("/api/v1/math-answer-segments/{segmentId}/rubric-score", args.path);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  getMathUnderstandingRuntimeInput(args: operations["getMathUnderstandingRuntimeInput"]["args"]): Promise<operations["getMathUnderstandingRuntimeInput"]["response"]> {
    const requestPath = fillPath("/api/v1/internal/math-understanding/tasks/{taskId}/input", args.path);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  completeMathUnderstandingRuntimeTask(args: operations["completeMathUnderstandingRuntimeTask"]["args"]): Promise<operations["completeMathUnderstandingRuntimeTask"]["response"]> {
    const requestPath = fillPath("/api/v1/internal/math-understanding/tasks/{taskId}/complete", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  getMathVerificationRuntimeInput(args: operations["getMathVerificationRuntimeInput"]["args"]): Promise<operations["getMathVerificationRuntimeInput"]["response"]> {
    const requestPath = fillPath("/api/v1/internal/math-verification/tasks/{taskId}/input", args.path);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  completeMathVerificationRuntimeTask(args: operations["completeMathVerificationRuntimeTask"]["args"]): Promise<operations["completeMathVerificationRuntimeTask"]["response"]> {
    const requestPath = fillPath("/api/v1/internal/math-verification/tasks/{taskId}/complete", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  /** @deprecated */
  failMathVerificationRuntimeTask(args: operations["failMathVerificationRuntimeTask"]["args"]): Promise<operations["failMathVerificationRuntimeTask"]["response"]> {
    const requestPath = fillPath("/api/v1/internal/math-verification/tasks/{taskId}/fail", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  prepareWorkerNormalizedUpload(args: operations["prepareWorkerNormalizedUpload"]["args"]): Promise<operations["prepareWorkerNormalizedUpload"]["response"]> {
    const requestPath = "/api/v1/internal/worker/files/upload-intent";
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body), headers: Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)])) });
  }

  commitWorkerNormalizedUpload(args: operations["commitWorkerNormalizedUpload"]["args"]): Promise<operations["commitWorkerNormalizedUpload"]["response"]> {
    const requestPath = fillPath("/api/v1/internal/worker/files/{fileId}/commit", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body), headers: Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)])) });
  }

  reportWorkerTaskFailure(args: operations["reportWorkerTaskFailure"]["args"]): Promise<operations["reportWorkerTaskFailure"]["response"]> {
    const requestPath = fillPath("/api/v1/internal/worker/tasks/{taskId}/failure", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body), headers: Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)])) });
  }

  /** @deprecated */
  reportWorkerTaskFailureLegacy(args: operations["reportWorkerTaskFailureLegacy"]["args"]): Promise<operations["reportWorkerTaskFailureLegacy"]["response"]> {
    const requestPath = fillPath("/api/v1/internal/worker/tasks/{taskId}/fail", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body), headers: Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)])) });
  }

  prepareCaptureDecodeUpload(args: operations["prepareCaptureDecodeUpload"]["args"]): Promise<operations["prepareCaptureDecodeUpload"]["response"]> {
    const requestPath = fillPath("/api/v1/internal/capture/files/{fileId}/upload-intents", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body), headers: Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)])) });
  }

  commitCaptureDecodeUpload(args: operations["commitCaptureDecodeUpload"]["args"]): Promise<operations["commitCaptureDecodeUpload"]["response"]> {
    const requestPath = fillPath("/api/v1/internal/capture/files/{fileId}/upload-intents/{intentId}/commit", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body), headers: Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)])) });
  }

  completeCaptureFileDecode(args: operations["completeCaptureFileDecode"]["args"]): Promise<operations["completeCaptureFileDecode"]["response"]> {
    const requestPath = fillPath("/api/v1/internal/capture/files/{fileId}/result", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body), headers: Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)])) });
  }

  reportCaptureFileFailure(args: operations["reportCaptureFileFailure"]["args"]): Promise<operations["reportCaptureFileFailure"]["response"]> {
    const requestPath = fillPath("/api/v1/internal/capture/files/{fileId}/failure", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body), headers: Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)])) });
  }

  /** @deprecated */
  reportCaptureFileFailureLegacy(args: operations["reportCaptureFileFailureLegacy"]["args"]): Promise<operations["reportCaptureFileFailureLegacy"]["response"]> {
    const requestPath = fillPath("/api/v1/internal/capture/files/{fileId}/fail", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body), headers: Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)])) });
  }

  preparePageRegistrationUpload(args: operations["preparePageRegistrationUpload"]["args"]): Promise<operations["preparePageRegistrationUpload"]["response"]> {
    const requestPath = fillPath("/api/v1/internal/page-registration-runs/{runId}/upload-intents", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body), headers: Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)])) });
  }

  commitPageRegistrationUpload(args: operations["commitPageRegistrationUpload"]["args"]): Promise<operations["commitPageRegistrationUpload"]["response"]> {
    const requestPath = fillPath("/api/v1/internal/page-registration-runs/{runId}/upload-intents/{intentId}/commit", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body), headers: Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)])) });
  }

  completePageRegistration(args: operations["completePageRegistration"]["args"]): Promise<operations["completePageRegistration"]["response"]> {
    const requestPath = fillPath("/api/v1/internal/page-registration-runs/{runId}/result", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body), headers: Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)])) });
  }

  reportPageRegistrationFailure(args: operations["reportPageRegistrationFailure"]["args"]): Promise<operations["reportPageRegistrationFailure"]["response"]> {
    const requestPath = fillPath("/api/v1/internal/page-registration-runs/{runId}/failure", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body), headers: Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)])) });
  }

  /** @deprecated */
  reportPageRegistrationFailureLegacy(args: operations["reportPageRegistrationFailureLegacy"]["args"]): Promise<operations["reportPageRegistrationFailureLegacy"]["response"]> {
    const requestPath = fillPath("/api/v1/internal/page-registration-runs/{runId}/fail", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body), headers: Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)])) });
  }

  reportPageTemplateMatchFailure(args: operations["reportPageTemplateMatchFailure"]["args"]): Promise<operations["reportPageTemplateMatchFailure"]["response"]> {
    const requestPath = fillPath("/api/v1/internal/page-template-match-runs/{runId}/failure", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body), headers: Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)])) });
  }

  /** @deprecated */
  reportPageTemplateMatchFailureLegacy(args: operations["reportPageTemplateMatchFailureLegacy"]["args"]): Promise<operations["reportPageTemplateMatchFailureLegacy"]["response"]> {
    const requestPath = fillPath("/api/v1/internal/page-template-match-runs/{runId}/fail", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body), headers: Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)])) });
  }

  reportOcrTaskFailure(args: operations["reportOcrTaskFailure"]["args"]): Promise<operations["reportOcrTaskFailure"]["response"]> {
    const requestPath = fillPath("/api/v1/ocr-tasks/{id}/failure", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body), headers: Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)])) });
  }

  /** @deprecated */
  reportOcrTaskFailureLegacy(args: operations["reportOcrTaskFailureLegacy"]["args"]): Promise<operations["reportOcrTaskFailureLegacy"]["response"]> {
    const requestPath = fillPath("/api/v1/ocr-tasks/{id}/fail", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body), headers: Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)])) });
  }

  reportMathVerificationRuntimeFailure(args: operations["reportMathVerificationRuntimeFailure"]["args"]): Promise<operations["reportMathVerificationRuntimeFailure"]["response"]> {
    const requestPath = fillPath("/api/v1/internal/math-verification/tasks/{taskId}/failure", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body), headers: Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)])) });
  }

  login(args: operations["login"]["args"]): Promise<operations["login"]["response"]> {
    const requestPath = "/api/v1/auth/login";
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  getCurrentUser(args: operations["getCurrentUser"]["args"] = {}): Promise<operations["getCurrentUser"]["response"]> {
    const requestPath = "/api/v1/auth/me";
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  logout(args: operations["logout"]["args"] = {}): Promise<operations["logout"]["response"]> {
    const requestPath = "/api/v1/auth/logout";
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, headers: Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)])) });
  }

  changePassword(args: operations["changePassword"]["args"]): Promise<operations["changePassword"]["response"]> {
    const requestPath = "/api/v1/auth/password";
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body), headers: Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)])) });
  }

  startWechatLogin(args: operations["startWechatLogin"]["args"]): Promise<operations["startWechatLogin"]["response"]> {
    const requestPath = "/api/v1/auth/wechat/challenges";
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  completeWechatAuthorization(args: operations["completeWechatAuthorization"]["args"]): Promise<operations["completeWechatAuthorization"]["response"]> {
    const requestPath = appendQuery("/api/v1/auth/wechat/callback", args.query);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  pollWechatLogin(args: operations["pollWechatLogin"]["args"]): Promise<operations["pollWechatLogin"]["response"]> {
    const requestPath = "/api/v1/auth/wechat/session";
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  createAccessToken(args: operations["createAccessToken"]["args"]): Promise<operations["createAccessToken"]["response"]> {
    const requestPath = "/api/v1/auth/token";
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  lockPublicComputerSession(args: operations["lockPublicComputerSession"]["args"] = {}): Promise<operations["lockPublicComputerSession"]["response"]> {
    const requestPath = "/api/v1/auth/lock";
    return this.transport.request(requestPath, { method: "POST", signal: args.signal });
  }

  reauthenticateSession(args: operations["reauthenticateSession"]["args"]): Promise<operations["reauthenticateSession"]["response"]> {
    const requestPath = "/api/v1/auth/reauthenticate";
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  listPersonalSecurityEvents(args: operations["listPersonalSecurityEvents"]["args"] = {}): Promise<operations["listPersonalSecurityEvents"]["response"]> {
    const requestPath = "/api/v1/auth/security-events";
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  verifyAccountActivation(args: operations["verifyAccountActivation"]["args"]): Promise<operations["verifyAccountActivation"]["response"]> {
    const requestPath = "/api/v1/auth/activation/verify";
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  completeAccountActivation(args: operations["completeAccountActivation"]["args"]): Promise<operations["completeAccountActivation"]["response"]> {
    const requestPath = "/api/v1/auth/activation/complete";
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  verifyCredentialRecovery(args: operations["verifyCredentialRecovery"]["args"]): Promise<operations["verifyCredentialRecovery"]["response"]> {
    const requestPath = "/api/v1/auth/recovery/verify";
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  completeCredentialRecovery(args: operations["completeCredentialRecovery"]["args"]): Promise<operations["completeCredentialRecovery"]["response"]> {
    const requestPath = "/api/v1/auth/recovery/complete";
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  createManagedUserCredentialRecovery(args: operations["createManagedUserCredentialRecovery"]["args"]): Promise<operations["createManagedUserCredentialRecovery"]["response"]> {
    const requestPath = fillPath("/api/v1/users/{id}/credential-reset", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal });
  }

  reissueManagedUserActivation(args: operations["reissueManagedUserActivation"]["args"]): Promise<operations["reissueManagedUserActivation"]["response"]> {
    const requestPath = fillPath("/api/v1/users/{id}/activation", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal });
  }

  updateManagedUserStatus(args: operations["updateManagedUserStatus"]["args"]): Promise<operations["updateManagedUserStatus"]["response"]> {
    const requestPath = fillPath("/api/v1/users/{id}/status", args.path);
    return this.transport.request(requestPath, { method: "PATCH", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  listSubmissionPageQualityRuns(args: operations["listSubmissionPageQualityRuns"]["args"]): Promise<operations["listSubmissionPageQualityRuns"]["response"]> {
    const requestPath = fillPath("/api/v1/submission-pages/{id}/quality-runs", args.path);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  recoverCaptureUpload(args: operations["recoverCaptureUpload"]["args"]): Promise<operations["recoverCaptureUpload"]["response"]> {
    const requestPath = fillPath("/api/v1/capture/uploads/{id}", args.path);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  recoverCaptureBatchCommand(args: operations["recoverCaptureBatchCommand"]["args"]): Promise<operations["recoverCaptureBatchCommand"]["response"]> {
    const requestPath = fillPath("/api/v1/exams/{examId}/capture-batches/commands/{commandId}", args.path);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  listExamCaptureBatches(args: operations["listExamCaptureBatches"]["args"]): Promise<operations["listExamCaptureBatches"]["response"]> {
    const requestPath = appendQuery(fillPath("/api/v1/exams/{examId}/capture-batches", args.path), args.query);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  createCaptureBatch(args: operations["createCaptureBatch"]["args"]): Promise<operations["createCaptureBatch"]["response"]> {
    const requestPath = fillPath("/api/v1/exams/{examId}/capture-batches", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body), headers: Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)])) });
  }

  getExam(args: operations["getExam"]["args"]): Promise<operations["getExam"]["response"]> {
    const requestPath = fillPath("/api/v1/exams/{id}", args.path);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  updateExam(args: operations["updateExam"]["args"]): Promise<operations["updateExam"]["response"]> {
    const requestPath = fillPath("/api/v1/exams/{id}", args.path);
    return this.transport.request(requestPath, { method: "PATCH", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  listExamTemplates(args: operations["listExamTemplates"]["args"] = {}): Promise<operations["listExamTemplates"]["response"]> {
    const requestPath = appendQuery("/api/v1/exam-templates", args.query);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  listExams(args: operations["listExams"]["args"] = {}): Promise<operations["listExams"]["response"]> {
    const requestPath = appendQuery("/api/v1/exams", args.query);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  createExam(args: operations["createExam"]["args"]): Promise<operations["createExam"]["response"]> {
    const requestPath = "/api/v1/exams";
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body), headers: Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)])) });
  }

  refreshExamCandidates(args: operations["refreshExamCandidates"]["args"]): Promise<operations["refreshExamCandidates"]["response"]> {
    const requestPath = fillPath("/api/v1/exams/{examId}/candidates/refresh", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal });
  }

  getExamWorkspace(args: operations["getExamWorkspace"]["args"]): Promise<operations["getExamWorkspace"]["response"]> {
    const requestPath = fillPath("/api/v1/exams/{examId}/workspace", args.path);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  getSubmission(args: operations["getSubmission"]["args"]): Promise<operations["getSubmission"]["response"]> {
    const requestPath = fillPath("/api/v1/submissions/{id}", args.path);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  listSubmissionPages(args: operations["listSubmissionPages"]["args"]): Promise<operations["listSubmissionPages"]["response"]> {
    const requestPath = fillPath("/api/v1/submissions/{id}/pages", args.path);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  addSubmissionPage(args: operations["addSubmissionPage"]["args"]): Promise<operations["addSubmissionPage"]["response"]> {
    const requestPath = fillPath("/api/v1/submissions/{id}/pages", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body), headers: Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)])) });
  }

  replaceSubmissionPage(args: operations["replaceSubmissionPage"]["args"]): Promise<operations["replaceSubmissionPage"]["response"]> {
    const requestPath = fillPath("/api/v1/submissions/{id}/pages/{pageNo}", args.path);
    return this.transport.request(requestPath, { method: "PUT", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  listSubmissionOcrTasks(args: operations["listSubmissionOcrTasks"]["args"]): Promise<operations["listSubmissionOcrTasks"]["response"]> {
    const requestPath = appendQuery(fillPath("/api/v1/submissions/{id}/ocr-tasks", args.path), args.query);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  createSubmissionOcrTask(args: operations["createSubmissionOcrTask"]["args"]): Promise<operations["createSubmissionOcrTask"]["response"]> {
    const requestPath = fillPath("/api/v1/submissions/{id}/ocr-tasks", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body), headers: Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)])) });
  }

  listSubmissionAnswerSegments(args: operations["listSubmissionAnswerSegments"]["args"]): Promise<operations["listSubmissionAnswerSegments"]["response"]> {
    const requestPath = fillPath("/api/v1/submissions/{id}/answer-segments", args.path);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  checkSubmissionPageCompleteness(args: operations["checkSubmissionPageCompleteness"]["args"]): Promise<operations["checkSubmissionPageCompleteness"]["response"]> {
    const requestPath = fillPath("/api/v1/submissions/{id}/quality-check", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal });
  }

  listExamSubmissions(args: operations["listExamSubmissions"]["args"]): Promise<operations["listExamSubmissions"]["response"]> {
    const requestPath = appendQuery(fillPath("/api/v1/exams/{examId}/submissions", args.path), args.query);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  createSubmission(args: operations["createSubmission"]["args"]): Promise<operations["createSubmission"]["response"]> {
    const requestPath = fillPath("/api/v1/exams/{examId}/submissions", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body), headers: Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)])) });
  }

  assignReviewTask(args: operations["assignReviewTask"]["args"]): Promise<operations["assignReviewTask"]["response"]> {
    const requestPath = fillPath("/api/v1/review-tasks/{id}/assign", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  batchAssignReviewTasks(args: operations["batchAssignReviewTasks"]["args"]): Promise<operations["batchAssignReviewTasks"]["response"]> {
    const requestPath = "/api/v1/review-tasks/batch-assign";
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  claimNextReviewTask(args: operations["claimNextReviewTask"]["args"]): Promise<operations["claimNextReviewTask"]["response"]> {
    const requestPath = "/api/v1/review-tasks/next";
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body), headers: Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)])) });
  }

  renewReviewTask(args: operations["renewReviewTask"]["args"]): Promise<operations["renewReviewTask"]["response"]> {
    const requestPath = fillPath("/api/v1/review-tasks/{id}/renew", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal });
  }

  releaseReviewTask(args: operations["releaseReviewTask"]["args"]): Promise<operations["releaseReviewTask"]["response"]> {
    const requestPath = fillPath("/api/v1/review-tasks/{id}/release", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal });
  }

  returnReviewTask(args: operations["returnReviewTask"]["args"]): Promise<operations["returnReviewTask"]["response"]> {
    const requestPath = fillPath("/api/v1/review-tasks/{id}/return", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  getReviewTask(args: operations["getReviewTask"]["args"]): Promise<operations["getReviewTask"]["response"]> {
    const requestPath = fillPath("/api/v1/review-tasks/{id}", args.path);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  getGatewayHealth(args: operations["getGatewayHealth"]["args"] = {}): Promise<operations["getGatewayHealth"]["response"]> {
    const requestPath = "/health";
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  getSystemStatus(args: operations["getSystemStatus"]["args"] = {}): Promise<operations["getSystemStatus"]["response"]> {
    const requestPath = "/api/v1/system/status";
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  listReviewTasks(args: operations["listReviewTasks"]["args"] = {}): Promise<operations["listReviewTasks"]["response"]> {
    const requestPath = appendQuery("/api/v1/review-tasks", args.query);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  getReviewTaskContext(args: operations["getReviewTaskContext"]["args"]): Promise<operations["getReviewTaskContext"]["response"]> {
    const requestPath = fillPath("/api/v1/review-tasks/{taskId}/context", args.path);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  listReviewAnnotations(args: operations["listReviewAnnotations"]["args"]): Promise<operations["listReviewAnnotations"]["response"]> {
    const requestPath = fillPath("/api/v1/review-tasks/{taskId}/annotations", args.path);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  createReviewAnnotation(args: operations["createReviewAnnotation"]["args"]): Promise<operations["createReviewAnnotation"]["response"]> {
    const requestPath = fillPath("/api/v1/review-tasks/{taskId}/annotations", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  getReviewAnnotation(args: operations["getReviewAnnotation"]["args"]): Promise<operations["getReviewAnnotation"]["response"]> {
    const requestPath = fillPath("/api/v1/review/annotations/{annotationId}", args.path);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  updateReviewAnnotation(args: operations["updateReviewAnnotation"]["args"]): Promise<operations["updateReviewAnnotation"]["response"]> {
    const requestPath = fillPath("/api/v1/review/annotations/{annotationId}", args.path);
    return this.transport.request(requestPath, { method: "PUT", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  deleteReviewAnnotation(args: operations["deleteReviewAnnotation"]["args"]): Promise<operations["deleteReviewAnnotation"]["response"]> {
    const requestPath = fillPath("/api/v1/review/annotations/{annotationId}", args.path);
    return this.transport.request(requestPath, { method: "DELETE", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  nominateGoldPaper(args: operations["nominateGoldPaper"]["args"]): Promise<operations["nominateGoldPaper"]["response"]> {
    const requestPath = fillPath("/api/v1/exams/{examId}/questions/{questionId}/gold-papers", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  getGoldCoverage(args: operations["getGoldCoverage"]["args"]): Promise<operations["getGoldCoverage"]["response"]> {
    const requestPath = fillPath("/api/v1/exams/{examId}/questions/{questionId}/gold-coverage", args.path);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  listGoldPapers(args: operations["listGoldPapers"]["args"] = {}): Promise<operations["listGoldPapers"]["response"]> {
    const requestPath = appendQuery("/api/v1/gold-papers", args.query);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  getGoldPaper(args: operations["getGoldPaper"]["args"]): Promise<operations["getGoldPaper"]["response"]> {
    const requestPath = fillPath("/api/v1/gold-papers/{goldPaperId}", args.path);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  createGoldPaperVersion(args: operations["createGoldPaperVersion"]["args"]): Promise<operations["createGoldPaperVersion"]["response"]> {
    const requestPath = fillPath("/api/v1/gold-papers/{goldPaperId}/versions", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  approveGoldPaperVersion(args: operations["approveGoldPaperVersion"]["args"]): Promise<operations["approveGoldPaperVersion"]["response"]> {
    const requestPath = fillPath("/api/v1/gold-papers/{goldPaperId}/versions/{version}/approve", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal });
  }

  retireGoldPaper(args: operations["retireGoldPaper"]["args"]): Promise<operations["retireGoldPaper"]["response"]> {
    const requestPath = fillPath("/api/v1/gold-papers/{goldPaperId}/retire", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  getCalibrationPolicy(args: operations["getCalibrationPolicy"]["args"]): Promise<operations["getCalibrationPolicy"]["response"]> {
    const requestPath = fillPath("/api/v1/exams/{examId}/questions/{questionId}/calibration-policy", args.path);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  putCalibrationPolicy(args: operations["putCalibrationPolicy"]["args"]): Promise<operations["putCalibrationPolicy"]["response"]> {
    const requestPath = fillPath("/api/v1/exams/{examId}/questions/{questionId}/calibration-policy", args.path);
    return this.transport.request(requestPath, { method: "PUT", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  createCalibrationSession(args: operations["createCalibrationSession"]["args"]): Promise<operations["createCalibrationSession"]["response"]> {
    const requestPath = fillPath("/api/v1/exams/{examId}/questions/{questionId}/calibration-sessions", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  getCalibrationSession(args: operations["getCalibrationSession"]["args"]): Promise<operations["getCalibrationSession"]["response"]> {
    const requestPath = fillPath("/api/v1/calibration-sessions/{calibrationSessionId}", args.path);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  submitCalibrationAttempt(args: operations["submitCalibrationAttempt"]["args"]): Promise<operations["submitCalibrationAttempt"]["response"]> {
    const requestPath = fillPath("/api/v1/calibration-sessions/{calibrationSessionId}/attempts", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  getGraderQualification(args: operations["getGraderQualification"]["args"]): Promise<operations["getGraderQualification"]["response"]> {
    const requestPath = appendQuery(fillPath("/api/v1/exams/{examId}/questions/{questionId}/grader-qualification", args.path), args.query);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  buildAnswerGroups(args: operations["buildAnswerGroups"]["args"]): Promise<operations["buildAnswerGroups"]["response"]> {
    const requestPath = fillPath("/api/v1/exams/{examId}/questions/{questionId}/answer-groups/build", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  listAnswerGroups(args: operations["listAnswerGroups"]["args"]): Promise<operations["listAnswerGroups"]["response"]> {
    const requestPath = fillPath("/api/v1/exams/{examId}/questions/{questionId}/answer-groups", args.path);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  listAnswerGroupSummaries(args: operations["listAnswerGroupSummaries"]["args"]): Promise<operations["listAnswerGroupSummaries"]["response"]> {
    const requestPath = appendQuery(fillPath("/api/v1/exams/{examId}/questions/{questionId}/answer-groups/summary", args.path), args.query);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  getAnswerGroupMetrics(args: operations["getAnswerGroupMetrics"]["args"]): Promise<operations["getAnswerGroupMetrics"]["response"]> {
    const requestPath = fillPath("/api/v1/exams/{examId}/questions/{questionId}/answer-group-metrics", args.path);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  getAnswerGroup(args: operations["getAnswerGroup"]["args"]): Promise<operations["getAnswerGroup"]["response"]> {
    const requestPath = fillPath("/api/v1/answer-groups/{groupId}", args.path);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  reviewAnswerGroupSample(args: operations["reviewAnswerGroupSample"]["args"]): Promise<operations["reviewAnswerGroupSample"]["response"]> {
    const requestPath = fillPath("/api/v1/answer-groups/{groupId}/samples/{segmentId}", args.path);
    return this.transport.request(requestPath, { method: "PUT", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  putAnswerGroupDecision(args: operations["putAnswerGroupDecision"]["args"]): Promise<operations["putAnswerGroupDecision"]["response"]> {
    const requestPath = fillPath("/api/v1/answer-groups/{groupId}/decision", args.path);
    return this.transport.request(requestPath, { method: "PUT", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  confirmAnswerGroup(args: operations["confirmAnswerGroup"]["args"]): Promise<operations["confirmAnswerGroup"]["response"]> {
    const requestPath = fillPath("/api/v1/answer-groups/{groupId}/confirm", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  rollbackAnswerGroup(args: operations["rollbackAnswerGroup"]["args"]): Promise<operations["rollbackAnswerGroup"]["response"]> {
    const requestPath = fillPath("/api/v1/answer-groups/{groupId}/rollback", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  listAppeals(args: operations["listAppeals"]["args"] = {}): Promise<operations["listAppeals"]["response"]> {
    const requestPath = appendQuery("/api/v1/appeals", args.query);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  enqueueSubjectiveGradingBatch(args: operations["enqueueSubjectiveGradingBatch"]["args"]): Promise<operations["enqueueSubjectiveGradingBatch"]["response"]> {
    const requestPath = fillPath("/api/v1/subjective-grading-batches/{batchId}/enqueue", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal });
  }

  listAssessmentSubjectProfiles(args: operations["listAssessmentSubjectProfiles"]["args"] = {}): Promise<operations["listAssessmentSubjectProfiles"]["response"]> {
    const requestPath = appendQuery("/api/v1/assessment/subject-profiles", args.query);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  listAssessmentQuestionArchetypes(args: operations["listAssessmentQuestionArchetypes"]["args"] = {}): Promise<operations["listAssessmentQuestionArchetypes"]["response"]> {
    const requestPath = "/api/v1/assessment/question-archetypes";
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  getExamQuestionAssessmentProfile(args: operations["getExamQuestionAssessmentProfile"]["args"]): Promise<operations["getExamQuestionAssessmentProfile"]["response"]> {
    const requestPath = fillPath("/api/v1/exams/{examId}/questions/{questionId}/assessment-profile", args.path);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  putExamQuestionAssessmentProfile(args: operations["putExamQuestionAssessmentProfile"]["args"]): Promise<operations["putExamQuestionAssessmentProfile"]["response"]> {
    const requestPath = fillPath("/api/v1/exams/{examId}/questions/{questionId}/assessment-profile", args.path);
    return this.transport.request(requestPath, { method: "PUT", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  getExamQuestionAssessmentSnapshot(args: operations["getExamQuestionAssessmentSnapshot"]["args"]): Promise<operations["getExamQuestionAssessmentSnapshot"]["response"]> {
    const requestPath = fillPath("/api/v1/exams/{examId}/questions/{questionId}/assessment-snapshot", args.path);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  getExamQualityDashboard(args: operations["getExamQualityDashboard"]["args"]): Promise<operations["getExamQualityDashboard"]["response"]> {
    const requestPath = fillPath("/api/v1/exams/{examId}/quality-dashboard", args.path);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  getAIEligibilityPolicy(args: operations["getAIEligibilityPolicy"]["args"] = {}): Promise<operations["getAIEligibilityPolicy"]["response"]> {
    const requestPath = appendQuery("/api/v1/ai-eligibility/policy", args.query);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  putAIEligibilityPolicy(args: operations["putAIEligibilityPolicy"]["args"]): Promise<operations["putAIEligibilityPolicy"]["response"]> {
    const requestPath = appendQuery("/api/v1/ai-eligibility/policy", args.query);
    return this.transport.request(requestPath, { method: "PUT", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  getAIEligibilityDecision(args: operations["getAIEligibilityDecision"]["args"]): Promise<operations["getAIEligibilityDecision"]["response"]> {
    const requestPath = appendQuery(fillPath("/api/v1/ai-eligibility/decisions/{runItemId}", args.path), args.query);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  listGradingEvaluations(args: operations["listGradingEvaluations"]["args"] = {}): Promise<operations["listGradingEvaluations"]["response"]> {
    const requestPath = appendQuery("/api/v1/grading-evaluations", args.query);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  createGradingEvaluation(args: operations["createGradingEvaluation"]["args"]): Promise<operations["createGradingEvaluation"]["response"]> {
    const requestPath = appendQuery("/api/v1/grading-evaluations", args.query);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  getGradingEvaluation(args: operations["getGradingEvaluation"]["args"]): Promise<operations["getGradingEvaluation"]["response"]> {
    const requestPath = appendQuery(fillPath("/api/v1/grading-evaluations/{runId}", args.path), args.query);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  addGradingEvaluationObservation(args: operations["addGradingEvaluationObservation"]["args"]): Promise<operations["addGradingEvaluationObservation"]["response"]> {
    const requestPath = appendQuery(fillPath("/api/v1/grading-evaluations/{runId}/observations", args.path), args.query);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  completeGradingEvaluation(args: operations["completeGradingEvaluation"]["args"]): Promise<operations["completeGradingEvaluation"]["response"]> {
    const requestPath = appendQuery(fillPath("/api/v1/grading-evaluations/{runId}/complete", args.path), args.query);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal });
  }

  invalidateGradingEvaluation(args: operations["invalidateGradingEvaluation"]["args"]): Promise<operations["invalidateGradingEvaluation"]["response"]> {
    const requestPath = appendQuery(fillPath("/api/v1/grading-evaluations/{runId}/invalidate", args.path), args.query);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  listGradingEvaluationSliceMetrics(args: operations["listGradingEvaluationSliceMetrics"]["args"]): Promise<operations["listGradingEvaluationSliceMetrics"]["response"]> {
    const requestPath = appendQuery(fillPath("/api/v1/grading-evaluations/{runId}/slice-metrics", args.path), args.query);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  listGradingEvaluationResponseDifficulty(args: operations["listGradingEvaluationResponseDifficulty"]["args"]): Promise<operations["listGradingEvaluationResponseDifficulty"]["response"]> {
    const requestPath = appendQuery(fillPath("/api/v1/grading-evaluations/{runId}/response-difficulty", args.path), args.query);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  getGradingEvaluationQualitySummary(args: operations["getGradingEvaluationQualitySummary"]["args"]): Promise<operations["getGradingEvaluationQualitySummary"]["response"]> {
    const requestPath = appendQuery(fillPath("/api/v1/grading-evaluations/{runId}/quality-summary", args.path), args.query);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  listModelCalibrations(args: operations["listModelCalibrations"]["args"] = {}): Promise<operations["listModelCalibrations"]["response"]> {
    const requestPath = appendQuery("/api/v1/model-calibrations", args.query);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  createModelCalibration(args: operations["createModelCalibration"]["args"]): Promise<operations["createModelCalibration"]["response"]> {
    const requestPath = appendQuery("/api/v1/model-calibrations", args.query);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  getModelCalibration(args: operations["getModelCalibration"]["args"]): Promise<operations["getModelCalibration"]["response"]> {
    const requestPath = appendQuery(fillPath("/api/v1/model-calibrations/{calibrationId}", args.path), args.query);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  listModelCalibrationEvidence(args: operations["listModelCalibrationEvidence"]["args"]): Promise<operations["listModelCalibrationEvidence"]["response"]> {
    const requestPath = appendQuery(fillPath("/api/v1/model-calibrations/{calibrationId}/evidence", args.path), args.query);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  addModelCalibrationEvidence(args: operations["addModelCalibrationEvidence"]["args"]): Promise<operations["addModelCalibrationEvidence"]["response"]> {
    const requestPath = appendQuery(fillPath("/api/v1/model-calibrations/{calibrationId}/evidence", args.path), args.query);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  completeModelCalibration(args: operations["completeModelCalibration"]["args"]): Promise<operations["completeModelCalibration"]["response"]> {
    const requestPath = appendQuery(fillPath("/api/v1/model-calibrations/{calibrationId}/complete", args.path), args.query);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal });
  }

  approveModelCalibration(args: operations["approveModelCalibration"]["args"]): Promise<operations["approveModelCalibration"]["response"]> {
    const requestPath = appendQuery(fillPath("/api/v1/model-calibrations/{calibrationId}/approve", args.path), args.query);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal });
  }

  invalidateModelCalibration(args: operations["invalidateModelCalibration"]["args"]): Promise<operations["invalidateModelCalibration"]["response"]> {
    const requestPath = appendQuery(fillPath("/api/v1/model-calibrations/{calibrationId}/invalidate", args.path), args.query);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  recordModelScoreCandidate(args: operations["recordModelScoreCandidate"]["args"]): Promise<operations["recordModelScoreCandidate"]["response"]> {
    const requestPath = appendQuery("/api/v1/model-score-candidates", args.query);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  listAIHumanDisagreements(args: operations["listAIHumanDisagreements"]["args"] = {}): Promise<operations["listAIHumanDisagreements"]["response"]> {
    const requestPath = appendQuery("/api/v1/ai-human-disagreements", args.query);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  getAIHumanDisagreementDataset(args: operations["getAIHumanDisagreementDataset"]["args"] = {}): Promise<operations["getAIHumanDisagreementDataset"]["response"]> {
    const requestPath = appendQuery("/api/v1/ai-human-disagreements/dataset", args.query);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  getAIHumanDisagreement(args: operations["getAIHumanDisagreement"]["args"]): Promise<operations["getAIHumanDisagreement"]["response"]> {
    const requestPath = appendQuery(fillPath("/api/v1/ai-human-disagreements/{id}", args.path), args.query);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  classifyAIHumanDisagreement(args: operations["classifyAIHumanDisagreement"]["args"]): Promise<operations["classifyAIHumanDisagreement"]["response"]> {
    const requestPath = appendQuery(fillPath("/api/v1/ai-human-disagreements/{id}/classification", args.path), args.query);
    return this.transport.request(requestPath, { method: "PUT", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  routeAIHumanDisagreement(args: operations["routeAIHumanDisagreement"]["args"]): Promise<operations["routeAIHumanDisagreement"]["response"]> {
    const requestPath = appendQuery(fillPath("/api/v1/ai-human-disagreements/{id}/route", args.path), args.query);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  listScoreReleases(args: operations["listScoreReleases"]["args"]): Promise<operations["listScoreReleases"]["response"]> {
    const requestPath = fillPath("/api/v1/exams/{examId}/score-releases", args.path);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  createScoreRelease(args: operations["createScoreRelease"]["args"]): Promise<operations["createScoreRelease"]["response"]> {
    const requestPath = fillPath("/api/v1/exams/{examId}/score-releases", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  getScoreReleaseGate(args: operations["getScoreReleaseGate"]["args"]): Promise<operations["getScoreReleaseGate"]["response"]> {
    const requestPath = fillPath("/api/v1/exams/{examId}/release-gate", args.path);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  getCurrentPublishedScoreRelease(args: operations["getCurrentPublishedScoreRelease"]["args"]): Promise<operations["getCurrentPublishedScoreRelease"]["response"]> {
    const requestPath = fillPath("/api/v1/exams/{examId}/score-releases/current-published", args.path);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  getScoreRelease(args: operations["getScoreRelease"]["args"]): Promise<operations["getScoreRelease"]["response"]> {
    const requestPath = appendQuery(fillPath("/api/v1/score-releases/{id}", args.path), args.query);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  getScoreReleaseDiff(args: operations["getScoreReleaseDiff"]["args"]): Promise<operations["getScoreReleaseDiff"]["response"]> {
    const requestPath = appendQuery(fillPath("/api/v1/score-releases/{id}/diff", args.path), args.query);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  publishScoreRelease(args: operations["publishScoreRelease"]["args"]): Promise<operations["publishScoreRelease"]["response"]> {
    const requestPath = fillPath("/api/v1/score-releases/{id}/publish", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  revokeHighScorePaper(args: operations["revokeHighScorePaper"]["args"]): Promise<operations["revokeHighScorePaper"]["response"]> {
    const requestPath = fillPath("/api/v1/score-releases/{id}/high-score-paper/revoke", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal });
  }

  createScoreReleaseRollback(args: operations["createScoreReleaseRollback"]["args"]): Promise<operations["createScoreReleaseRollback"]["response"]> {
    const requestPath = fillPath("/api/v1/exams/{examId}/score-releases/rollback", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  listStudentPublishedExams(args: operations["listStudentPublishedExams"]["args"] = {}): Promise<operations["listStudentPublishedExams"]["response"]> {
    const requestPath = "/api/v1/student/exams";
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  getStudentPublishedResult(args: operations["getStudentPublishedResult"]["args"]): Promise<operations["getStudentPublishedResult"]["response"]> {
    const requestPath = fillPath("/api/v1/student/exams/{examId}/result", args.path);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  getStudentPublishedQuestion(args: operations["getStudentPublishedQuestion"]["args"]): Promise<operations["getStudentPublishedQuestion"]["response"]> {
    const requestPath = appendQuery(fillPath("/api/v1/student/exams/{examId}/questions/{questionId}", args.path), args.query);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  listStudentQuestionReviewAnnotations(args: operations["listStudentQuestionReviewAnnotations"]["args"]): Promise<operations["listStudentQuestionReviewAnnotations"]["response"]> {
    const requestPath = appendQuery(fillPath("/api/v1/student/exams/{examId}/questions/{questionId}/annotations", args.path), args.query);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  getStudentPublishedQuestionAnswerImage(args: operations["getStudentPublishedQuestionAnswerImage"]["args"]): Promise<operations["getStudentPublishedQuestionAnswerImage"]["response"]> {
    const requestPath = appendQuery(fillPath("/api/v1/student/exams/{examId}/questions/{questionId}/answer-image", args.path), args.query);
    if (!this.transport.requestBlob) return Promise.reject(new Error("This API transport does not support binary downloads"));
    return this.transport.requestBlob(requestPath, { method: "GET", signal: args.signal });
  }

  previewRegrade(args: operations["previewRegrade"]["args"]): Promise<operations["previewRegrade"]["response"]> {
    const requestPath = fillPath("/api/v1/exams/{examId}/questions/{questionId}/regrade-preview", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  createRegradeJob(args: operations["createRegradeJob"]["args"]): Promise<operations["createRegradeJob"]["response"]> {
    const requestPath = fillPath("/api/v1/exams/{examId}/questions/{questionId}/regrade-jobs", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  listRegradeJobs(args: operations["listRegradeJobs"]["args"] = {}): Promise<operations["listRegradeJobs"]["response"]> {
    const requestPath = appendQuery("/api/v1/regrade-jobs", args.query);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  getRegradeJob(args: operations["getRegradeJob"]["args"]): Promise<operations["getRegradeJob"]["response"]> {
    const requestPath = fillPath("/api/v1/regrade-jobs/{jobId}", args.path);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  approveRegradeJob(args: operations["approveRegradeJob"]["args"]): Promise<operations["approveRegradeJob"]["response"]> {
    const requestPath = fillPath("/api/v1/regrade-jobs/{jobId}/approve", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal });
  }

  startRegradeJob(args: operations["startRegradeJob"]["args"]): Promise<operations["startRegradeJob"]["response"]> {
    const requestPath = fillPath("/api/v1/regrade-jobs/{jobId}/start", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal });
  }

  pauseRegradeJob(args: operations["pauseRegradeJob"]["args"]): Promise<operations["pauseRegradeJob"]["response"]> {
    const requestPath = fillPath("/api/v1/regrade-jobs/{jobId}/pause", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal });
  }

  resumeRegradeJob(args: operations["resumeRegradeJob"]["args"]): Promise<operations["resumeRegradeJob"]["response"]> {
    const requestPath = fillPath("/api/v1/regrade-jobs/{jobId}/resume", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal });
  }

  finalizeRegradeJob(args: operations["finalizeRegradeJob"]["args"]): Promise<operations["finalizeRegradeJob"]["response"]> {
    const requestPath = fillPath("/api/v1/regrade-jobs/{jobId}/finalize", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal });
  }

  createRegradeScoreRelease(args: operations["createRegradeScoreRelease"]["args"]): Promise<operations["createRegradeScoreRelease"]["response"]> {
    const requestPath = fillPath("/api/v1/regrade-jobs/{jobId}/score-release", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  listMyRegradeItems(args: operations["listMyRegradeItems"]["args"] = {}): Promise<operations["listMyRegradeItems"]["response"]> {
    const requestPath = "/api/v1/regrade-items/mine";
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  claimRegradeItem(args: operations["claimRegradeItem"]["args"]): Promise<operations["claimRegradeItem"]["response"]> {
    const requestPath = fillPath("/api/v1/regrade-items/{itemId}/claim", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal });
  }

  getRegradeItemContext(args: operations["getRegradeItemContext"]["args"]): Promise<operations["getRegradeItemContext"]["response"]> {
    const requestPath = fillPath("/api/v1/regrade-items/{itemId}/context", args.path);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  downloadRegradeItemSegmentImage(args: operations["downloadRegradeItemSegmentImage"]["args"]): Promise<operations["downloadRegradeItemSegmentImage"]["response"]> {
    const requestPath = fillPath("/api/v1/regrade-items/{itemId}/segment-image", args.path);
    if (!this.transport.requestBlob) return Promise.reject(new Error("This API transport does not support binary downloads"));
    return this.transport.requestBlob(requestPath, { method: "GET", signal: args.signal });
  }

  recordRegradeCandidate(args: operations["recordRegradeCandidate"]["args"]): Promise<operations["recordRegradeCandidate"]["response"]> {
    const requestPath = fillPath("/api/v1/regrade-items/{itemId}/candidate", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  reviewRegradeItem(args: operations["reviewRegradeItem"]["args"]): Promise<operations["reviewRegradeItem"]["response"]> {
    const requestPath = fillPath("/api/v1/regrade-items/{itemId}/review", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  createReleaseGatePolicy(args: operations["createReleaseGatePolicy"]["args"]): Promise<operations["createReleaseGatePolicy"]["response"]> {
    const requestPath = fillPath("/api/v1/exams/{examId}/release-gate/policies", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  previewReleaseGate(args: operations["previewReleaseGate"]["args"]): Promise<operations["previewReleaseGate"]["response"]> {
    const requestPath = fillPath("/api/v1/exams/{examId}/release-gate/preview", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  getReleaseGateEvidence(args: operations["getReleaseGateEvidence"]["args"]): Promise<operations["getReleaseGateEvidence"]["response"]> {
    const requestPath = fillPath("/api/v1/release-gate-evidence/{evidenceId}", args.path);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  requestReleaseGateWaiver(args: operations["requestReleaseGateWaiver"]["args"]): Promise<operations["requestReleaseGateWaiver"]["response"]> {
    const requestPath = fillPath("/api/v1/exams/{examId}/release-gate/waivers", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  decideReleaseGateWaiver(args: operations["decideReleaseGateWaiver"]["args"]): Promise<operations["decideReleaseGateWaiver"]["response"]> {
    const requestPath = fillPath("/api/v1/release-gate-waivers/{waiverId}/decision", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  createStudentQuestionAppeal(args: operations["createStudentQuestionAppeal"]["args"]): Promise<operations["createStudentQuestionAppeal"]["response"]> {
    const requestPath = fillPath("/api/v1/student/exams/{examId}/question-appeals", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  listStudentQuestionAppeals(args: operations["listStudentQuestionAppeals"]["args"] = {}): Promise<operations["listStudentQuestionAppeals"]["response"]> {
    const requestPath = appendQuery("/api/v1/student/question-appeals", args.query);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  listQuestionAppeals(args: operations["listQuestionAppeals"]["args"] = {}): Promise<operations["listQuestionAppeals"]["response"]> {
    const requestPath = appendQuery("/api/v1/question-appeals", args.query);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  getQuestionAppeal(args: operations["getQuestionAppeal"]["args"]): Promise<operations["getQuestionAppeal"]["response"]> {
    const requestPath = fillPath("/api/v1/question-appeals/{id}", args.path);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  getQuestionAppealContext(args: operations["getQuestionAppealContext"]["args"]): Promise<operations["getQuestionAppealContext"]["response"]> {
    const requestPath = fillPath("/api/v1/question-appeals/{id}/context", args.path);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  getQuestionAppealAnswerImage(args: operations["getQuestionAppealAnswerImage"]["args"]): Promise<operations["getQuestionAppealAnswerImage"]["response"]> {
    const requestPath = fillPath("/api/v1/question-appeals/{id}/answer-image", args.path);
    if (!this.transport.requestBlob) return Promise.reject(new Error("This API transport does not support binary downloads"));
    return this.transport.requestBlob(requestPath, { method: "GET", signal: args.signal });
  }

  startQuestionAppealReview(args: operations["startQuestionAppealReview"]["args"]): Promise<operations["startQuestionAppealReview"]["response"]> {
    const requestPath = fillPath("/api/v1/question-appeals/{id}/start-review", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  decideQuestionAppeal(args: operations["decideQuestionAppeal"]["args"]): Promise<operations["decideQuestionAppeal"]["response"]> {
    const requestPath = fillPath("/api/v1/question-appeals/{id}/decide", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  resolveQuestionAppeal(args: operations["resolveQuestionAppeal"]["args"]): Promise<operations["resolveQuestionAppeal"]["response"]> {
    const requestPath = fillPath("/api/v1/question-appeals/{id}/resolve", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  listQuestionAppealEvents(args: operations["listQuestionAppealEvents"]["args"]): Promise<operations["listQuestionAppealEvents"]["response"]> {
    const requestPath = fillPath("/api/v1/question-appeals/{id}/events", args.path);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  initCaptureUpload(args: operations["initCaptureUpload"]["args"]): Promise<operations["initCaptureUpload"]["response"]> {
    const requestPath = "/api/v1/capture/uploads:init";
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  putCaptureUploadChunk(args: operations["putCaptureUploadChunk"]["args"]): Promise<operations["putCaptureUploadChunk"]["response"]> {
    const requestPath = fillPath("/api/v1/capture/uploads/{id}/chunks", args.path);
    return this.transport.request(requestPath, { method: "PUT", signal: args.signal, body: args.body as BodyInit, headers: { "Content-Type": "application/octet-stream", ...Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)])) } });
  }

  completeCaptureUpload(args: operations["completeCaptureUpload"]["args"]): Promise<operations["completeCaptureUpload"]["response"]> {
    const requestPath = fillPath("/api/v1/capture/uploads/{id}/complete", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  getExamProcessingSummary(args: operations["getExamProcessingSummary"]["args"]): Promise<operations["getExamProcessingSummary"]["response"]> {
    const requestPath = fillPath("/api/v1/exams/{examId}/processing/summary", args.path);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  listProcessingExceptions(args: operations["listProcessingExceptions"]["args"] = {}): Promise<operations["listProcessingExceptions"]["response"]> {
    const requestPath = appendQuery("/api/v1/processing/exceptions", args.query);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  retryProcessingException(args: operations["retryProcessingException"]["args"]): Promise<operations["retryProcessingException"]["response"]> {
    const requestPath = fillPath("/api/v1/processing/exceptions/{id}/retry", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal });
  }

  assignProcessingException(args: operations["assignProcessingException"]["args"]): Promise<operations["assignProcessingException"]["response"]> {
    const requestPath = fillPath("/api/v1/processing/exceptions/{id}/assign", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  resolveProcessingException(args: operations["resolveProcessingException"]["args"]): Promise<operations["resolveProcessingException"]["response"]> {
    const requestPath = fillPath("/api/v1/processing/exceptions/{id}/resolve", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  previewBackmarkBatch(args: operations["previewBackmarkBatch"]["args"]): Promise<operations["previewBackmarkBatch"]["response"]> {
    const requestPath = fillPath("/api/v1/exams/{examId}/questions/{questionId}/backmark-preview", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  createBackmarkBatch(args: operations["createBackmarkBatch"]["args"]): Promise<operations["createBackmarkBatch"]["response"]> {
    const requestPath = fillPath("/api/v1/exams/{examId}/questions/{questionId}/backmark-batches", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  listBackmarkBatches(args: operations["listBackmarkBatches"]["args"] = {}): Promise<operations["listBackmarkBatches"]["response"]> {
    const requestPath = appendQuery("/api/v1/backmark-batches", args.query);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  getBackmarkBatch(args: operations["getBackmarkBatch"]["args"]): Promise<operations["getBackmarkBatch"]["response"]> {
    const requestPath = appendQuery(fillPath("/api/v1/backmark-batches/{batchId}", args.path), args.query);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  previewBackmarkBatchRegrade(args: operations["previewBackmarkBatchRegrade"]["args"]): Promise<operations["previewBackmarkBatchRegrade"]["response"]> {
    const requestPath = fillPath("/api/v1/backmark-batches/{batchId}/regrade-preview", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  createBackmarkBatchRegradeJob(args: operations["createBackmarkBatchRegradeJob"]["args"]): Promise<operations["createBackmarkBatchRegradeJob"]["response"]> {
    const requestPath = fillPath("/api/v1/backmark-batches/{batchId}/regrade-jobs", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  listMyBackmarkItems(args: operations["listMyBackmarkItems"]["args"] = {}): Promise<operations["listMyBackmarkItems"]["response"]> {
    const requestPath = appendQuery("/api/v1/backmark-items/mine", args.query);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  claimBackmarkItem(args: operations["claimBackmarkItem"]["args"]): Promise<operations["claimBackmarkItem"]["response"]> {
    const requestPath = fillPath("/api/v1/backmark-items/{itemId}/claim", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal });
  }

  getBackmarkItemContext(args: operations["getBackmarkItemContext"]["args"]): Promise<operations["getBackmarkItemContext"]["response"]> {
    const requestPath = fillPath("/api/v1/backmark-items/{itemId}/context", args.path);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  getBackmarkItemSegmentImage(args: operations["getBackmarkItemSegmentImage"]["args"]): Promise<operations["getBackmarkItemSegmentImage"]["response"]> {
    const requestPath = fillPath("/api/v1/backmark-items/{itemId}/segment-image", args.path);
    if (!this.transport.requestBlob) return Promise.reject(new Error("This API transport does not support binary downloads"));
    return this.transport.requestBlob(requestPath, { method: "GET", signal: args.signal });
  }

  submitBackmarkItem(args: operations["submitBackmarkItem"]["args"]): Promise<operations["submitBackmarkItem"]["response"]> {
    const requestPath = fillPath("/api/v1/backmark-items/{itemId}/submit", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  listGraderQualityWindows(args: operations["listGraderQualityWindows"]["args"]): Promise<operations["listGraderQualityWindows"]["response"]> {
    const requestPath = appendQuery(fillPath("/api/v1/exams/{examId}/questions/{questionId}/grader-quality-windows", args.path), args.query);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  recomputeGraderDrift(args: operations["recomputeGraderDrift"]["args"]): Promise<operations["recomputeGraderDrift"]["response"]> {
    const requestPath = fillPath("/api/v1/exams/{examId}/questions/{questionId}/grader-drift/recompute", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  listGradingQualityIncidents(args: operations["listGradingQualityIncidents"]["args"] = {}): Promise<operations["listGradingQualityIncidents"]["response"]> {
    const requestPath = appendQuery("/api/v1/grading-quality-incidents", args.query);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  resolveGradingQualityIncident(args: operations["resolveGradingQualityIncident"]["args"]): Promise<operations["resolveGradingQualityIncident"]["response"]> {
    const requestPath = fillPath("/api/v1/grading-quality-incidents/{id}/resolve", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal });
  }

  getMathUnderstanding(args: operations["getMathUnderstanding"]["args"]): Promise<operations["getMathUnderstanding"]["response"]> {
    const requestPath = fillPath("/api/v1/math-answer-segments/{segmentId}/understanding", args.path);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  listMathUnderstandingCorrections(args: operations["listMathUnderstandingCorrections"]["args"]): Promise<operations["listMathUnderstandingCorrections"]["response"]> {
    const requestPath = fillPath("/api/v1/math-understanding/{artifactId}/corrections", args.path);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  createMathUnderstandingCorrection(args: operations["createMathUnderstandingCorrection"]["args"]): Promise<operations["createMathUnderstandingCorrection"]["response"]> {
    const requestPath = fillPath("/api/v1/math-understanding/{artifactId}/corrections", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  exportMathUnderstandingCorrections(args: operations["exportMathUnderstandingCorrections"]["args"]): Promise<operations["exportMathUnderstandingCorrections"]["response"]> {
    const requestPath = appendQuery("/api/v1/math-understanding/training-export", args.query);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  listMathPilotGates(args: operations["listMathPilotGates"]["args"] = {}): Promise<operations["listMathPilotGates"]["response"]> {
    const requestPath = appendQuery("/api/v1/math-pilot-gates", args.query);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  evaluateMathPilotGate(args: operations["evaluateMathPilotGate"]["args"]): Promise<operations["evaluateMathPilotGate"]["response"]> {
    const requestPath = "/api/v1/math-pilot-gates/evaluate";
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  createExamSession(args: operations["createExamSession"]["args"]): Promise<operations["createExamSession"]["response"]> {
    const requestPath = "/api/v1/exam-sessions";
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body), headers: Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)])) });
  }

  recoverExamSessionCommand(args: operations["recoverExamSessionCommand"]["args"]): Promise<operations["recoverExamSessionCommand"]["response"]> {
    const requestPath = fillPath("/api/v1/exam-sessions/commands/{commandId}", args.path);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  listPaperImports(args: operations["listPaperImports"]["args"]): Promise<operations["listPaperImports"]["response"]> {
    const requestPath = fillPath("/api/v1/exams/{examId}/paper-imports", args.path);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  createPaperImport(args: operations["createPaperImport"]["args"]): Promise<operations["createPaperImport"]["response"]> {
    const requestPath = fillPath("/api/v1/exams/{examId}/paper-imports", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body), headers: Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)])) });
  }

  getPaperImport(args: operations["getPaperImport"]["args"]): Promise<operations["getPaperImport"]["response"]> {
    const requestPath = fillPath("/api/v1/paper-imports/{id}", args.path);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  addPaperImportSources(args: operations["addPaperImportSources"]["args"]): Promise<operations["addPaperImportSources"]["response"]> {
    const requestPath = fillPath("/api/v1/paper-imports/{id}/sources", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body), headers: Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)])) });
  }

  replacePaperImportSources(args: operations["replacePaperImportSources"]["args"]): Promise<operations["replacePaperImportSources"]["response"]> {
    const requestPath = fillPath("/api/v1/paper-imports/{id}/sources", args.path);
    return this.transport.request(requestPath, { method: "PUT", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body), headers: Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)])) });
  }

  suggestPaperImportMathRubricDraft(args: operations["suggestPaperImportMathRubricDraft"]["args"]): Promise<operations["suggestPaperImportMathRubricDraft"]["response"]> {
    const requestPath = fillPath("/api/v1/paper-imports/{id}/rubric-draft", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  savePaperImportReview(args: operations["savePaperImportReview"]["args"]): Promise<operations["savePaperImportReview"]["response"]> {
    const requestPath = fillPath("/api/v1/paper-imports/{id}/review", args.path);
    return this.transport.request(requestPath, { method: "PUT", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  applyPaperImport(args: operations["applyPaperImport"]["args"]): Promise<operations["applyPaperImport"]["response"]> {
    const requestPath = fillPath("/api/v1/paper-imports/{id}/apply", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal });
  }

  retryPaperImportParse(args: operations["retryPaperImportParse"]["args"]): Promise<operations["retryPaperImportParse"]["response"]> {
    const requestPath = appendQuery(fillPath("/api/v1/paper-imports/{id}/retry-parse", args.path), args.query);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal });
  }

  cancelPaperImport(args: operations["cancelPaperImport"]["args"]): Promise<operations["cancelPaperImport"]["response"]> {
    const requestPath = appendQuery(fillPath("/api/v1/paper-imports/{id}/cancel", args.path), args.query);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, headers: Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)])) });
  }

  startScoringRun(args: operations["startScoringRun"]["args"]): Promise<operations["startScoringRun"]["response"]> {
    const requestPath = fillPath("/api/v1/exams/{examId}/scoring-runs", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body), headers: Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)])) });
  }

  recoverScoringCommand(args: operations["recoverScoringCommand"]["args"]): Promise<operations["recoverScoringCommand"]["response"]> {
    const requestPath = fillPath("/api/v1/exams/{examId}/scoring-runs/commands/{commandId}", args.path);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  createSubjectiveGradingBatch(args: operations["createSubjectiveGradingBatch"]["args"]): Promise<operations["createSubjectiveGradingBatch"]["response"]> {
    const requestPath = "/api/v1/subjective-grading-batches";
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body), headers: Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)])) });
  }

  recoverSubjectiveBatchCommand(args: operations["recoverSubjectiveBatchCommand"]["args"]): Promise<operations["recoverSubjectiveBatchCommand"]["response"]> {
    const requestPath = fillPath("/api/v1/subjective-grading-batch-commands/{commandId}", args.path);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  getSubjectiveGradingBatch(args: operations["getSubjectiveGradingBatch"]["args"]): Promise<operations["getSubjectiveGradingBatch"]["response"]> {
    const requestPath = fillPath("/api/v1/subjective-grading-batches/{batchId}", args.path);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  recoverSubjectiveEnqueueCommand(args: operations["recoverSubjectiveEnqueueCommand"]["args"]): Promise<operations["recoverSubjectiveEnqueueCommand"]["response"]> {
    const requestPath = fillPath("/api/v1/subjective-grading-batches/{batchId}/enqueue-command", args.path);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  submitHumanGrade(args: operations["submitHumanGrade"]["args"]): Promise<operations["submitHumanGrade"]["response"]> {
    const requestPath = fillPath("/api/v1/review-tasks/{id}/submit", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body), headers: Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)])) });
  }

  listArbitrationTasks(args: operations["listArbitrationTasks"]["args"] = {}): Promise<operations["listArbitrationTasks"]["response"]> {
    const requestPath = appendQuery("/api/v1/arbitration-tasks", args.query);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  createArbitrationTask(args: operations["createArbitrationTask"]["args"]): Promise<operations["createArbitrationTask"]["response"]> {
    const requestPath = "/api/v1/arbitration-tasks";
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  getArbitrationTask(args: operations["getArbitrationTask"]["args"]): Promise<operations["getArbitrationTask"]["response"]> {
    const requestPath = fillPath("/api/v1/arbitration-tasks/{id}", args.path);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  assignArbitrationTask(args: operations["assignArbitrationTask"]["args"]): Promise<operations["assignArbitrationTask"]["response"]> {
    const requestPath = fillPath("/api/v1/arbitration-tasks/{id}/assign", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  submitArbitration(args: operations["submitArbitration"]["args"]): Promise<operations["submitArbitration"]["response"]> {
    const requestPath = fillPath("/api/v1/arbitration-tasks/{id}/submit", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body), headers: Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)])) });
  }

  confirmExamGrades(args: operations["confirmExamGrades"]["args"]): Promise<operations["confirmExamGrades"]["response"]> {
    const requestPath = fillPath("/api/v1/exams/{examId}/confirm-grades", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body), headers: Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)])) });
  }

  /** @deprecated */
  publishExamGrades(args: operations["publishExamGrades"]["args"]): Promise<operations["publishExamGrades"]["response"]> {
    const requestPath = fillPath("/api/v1/exams/{examId}/publish", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body), headers: Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)])) });
  }

  recoverReviewCommand(args: operations["recoverReviewCommand"]["args"]): Promise<operations["recoverReviewCommand"]["response"]> {
    const requestPath = fillPath("/api/v1/review-commands/{commandId}", args.path);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  recoverScoreCommand(args: operations["recoverScoreCommand"]["args"]): Promise<operations["recoverScoreCommand"]["response"]> {
    const requestPath = fillPath("/api/v1/score-commands/{commandId}", args.path);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  recoverReportCommand(args: operations["recoverReportCommand"]["args"]): Promise<operations["recoverReportCommand"]["response"]> {
    const requestPath = fillPath("/api/v1/report-commands/{commandId}", args.path);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  getReportOverview(args: operations["getReportOverview"]["args"]): Promise<operations["getReportOverview"]["response"]> {
    const requestPath = fillPath("/api/v1/exams/{examId}/reports/overview", args.path);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  listClassReports(args: operations["listClassReports"]["args"]): Promise<operations["listClassReports"]["response"]> {
    const requestPath = fillPath("/api/v1/exams/{examId}/reports/classes", args.path);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  listQuestionReports(args: operations["listQuestionReports"]["args"]): Promise<operations["listQuestionReports"]["response"]> {
    const requestPath = fillPath("/api/v1/exams/{examId}/reports/questions", args.path);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  getGradingQualityReport(args: operations["getGradingQualityReport"]["args"]): Promise<operations["getGradingQualityReport"]["response"]> {
    const requestPath = fillPath("/api/v1/exams/{examId}/reports/grading-quality", args.path);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  createExamReportExport(args: operations["createExamReportExport"]["args"]): Promise<operations["createExamReportExport"]["response"]> {
    const requestPath = fillPath("/api/v1/exams/{examId}/report-exports", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, headers: Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)])) });
  }

  getExamReportExport(args: operations["getExamReportExport"]["args"]): Promise<operations["getExamReportExport"]["response"]> {
    const requestPath = fillPath("/api/v1/exams/{examId}/report-exports/{exportId}", args.path);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  downloadExamReportExport(args: operations["downloadExamReportExport"]["args"]): Promise<operations["downloadExamReportExport"]["response"]> {
    const requestPath = fillPath("/api/v1/exams/{examId}/report-exports/{exportId}/download", args.path);
    if (!this.transport.requestBlob) return Promise.reject(new Error("This API transport does not support binary downloads"));
    return this.transport.requestBlob(requestPath, { method: "GET", signal: args.signal });
  }

  exportLearningReport(args: operations["exportLearningReport"]["args"]): Promise<operations["exportLearningReport"]["response"]> {
    const requestPath = fillPath("/api/v1/exams/{examId}/reports/export", args.path);
    if (!this.transport.requestBlob) return Promise.reject(new Error("This API transport does not support binary downloads"));
    return this.transport.requestBlob(requestPath, { method: "POST", signal: args.signal, headers: Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)])) });
  }

  listQuestionBanks(args: operations["listQuestionBanks"]["args"] = {}): Promise<operations["listQuestionBanks"]["response"]> {
    const requestPath = appendQuery("/api/v1/question-banks", args.query);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  createQuestionBank(args: operations["createQuestionBank"]["args"]): Promise<operations["createQuestionBank"]["response"]> {
    const requestPath = "/api/v1/question-banks";
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body), headers: Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)])) });
  }

  getQuestionBank(args: operations["getQuestionBank"]["args"]): Promise<operations["getQuestionBank"]["response"]> {
    const requestPath = fillPath("/api/v1/question-banks/{bankId}", args.path);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  updateQuestionBank(args: operations["updateQuestionBank"]["args"]): Promise<operations["updateQuestionBank"]["response"]> {
    const requestPath = fillPath("/api/v1/question-banks/{bankId}", args.path);
    return this.transport.request(requestPath, { method: "PATCH", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body), headers: Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)])) });
  }

  listQuestionBankItems(args: operations["listQuestionBankItems"]["args"]): Promise<operations["listQuestionBankItems"]["response"]> {
    const requestPath = appendQuery(fillPath("/api/v1/question-banks/{bankId}/items", args.path), args.query);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  createQuestionBankItem(args: operations["createQuestionBankItem"]["args"]): Promise<operations["createQuestionBankItem"]["response"]> {
    const requestPath = fillPath("/api/v1/question-banks/{bankId}/items", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body), headers: Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)])) });
  }

  getQuestionBankItem(args: operations["getQuestionBankItem"]["args"]): Promise<operations["getQuestionBankItem"]["response"]> {
    const requestPath = fillPath("/api/v1/question-bank/items/{itemId}", args.path);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  listQuestionBankVersions(args: operations["listQuestionBankVersions"]["args"]): Promise<operations["listQuestionBankVersions"]["response"]> {
    const requestPath = appendQuery(fillPath("/api/v1/question-bank/items/{itemId}/versions", args.path), args.query);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  createQuestionBankVersion(args: operations["createQuestionBankVersion"]["args"]): Promise<operations["createQuestionBankVersion"]["response"]> {
    const requestPath = fillPath("/api/v1/question-bank/items/{itemId}/versions", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body), headers: Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)])) });
  }

  getQuestionBankVersion(args: operations["getQuestionBankVersion"]["args"]): Promise<operations["getQuestionBankVersion"]["response"]> {
    const requestPath = fillPath("/api/v1/question-bank/versions/{versionId}", args.path);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  updateQuestionBankVersion(args: operations["updateQuestionBankVersion"]["args"]): Promise<operations["updateQuestionBankVersion"]["response"]> {
    const requestPath = fillPath("/api/v1/question-bank/versions/{versionId}", args.path);
    return this.transport.request(requestPath, { method: "PATCH", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body), headers: Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)])) });
  }

  updateQuestionBankScoring(args: operations["updateQuestionBankScoring"]["args"]): Promise<operations["updateQuestionBankScoring"]["response"]> {
    const requestPath = fillPath("/api/v1/question-bank/versions/{versionId}/scoring", args.path);
    return this.transport.request(requestPath, { method: "PUT", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body), headers: Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)])) });
  }

  listQuestionBankReviews(args: operations["listQuestionBankReviews"]["args"]): Promise<operations["listQuestionBankReviews"]["response"]> {
    const requestPath = fillPath("/api/v1/question-bank/versions/{versionId}/reviews", args.path);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  bindQuestionBankReviewers(args: operations["bindQuestionBankReviewers"]["args"]): Promise<operations["bindQuestionBankReviewers"]["response"]> {
    const requestPath = fillPath("/api/v1/question-banks/{bankId}/reviewers", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body), headers: Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)])) });
  }

  listQuestionBankRubricTemplates(args: operations["listQuestionBankRubricTemplates"]["args"]): Promise<operations["listQuestionBankRubricTemplates"]["response"]> {
    const requestPath = appendQuery("/api/v1/question-bank/rubric-templates", args.query);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  createQuestionBankRubricTemplate(args: operations["createQuestionBankRubricTemplate"]["args"]): Promise<operations["createQuestionBankRubricTemplate"]["response"]> {
    const requestPath = "/api/v1/question-bank/rubric-templates";
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body), headers: Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)])) });
  }

  materializeQuestionBankVersions(args: operations["materializeQuestionBankVersions"]["args"]): Promise<operations["materializeQuestionBankVersions"]["response"]> {
    const requestPath = fillPath("/api/v1/exams/{examId}/questions/materialize-from-bank", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body), headers: Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)])) });
  }

  submitQuestionBankReview(args: operations["submitQuestionBankReview"]["args"]): Promise<operations["submitQuestionBankReview"]["response"]> {
    const requestPath = fillPath("/api/v1/question-bank/versions/{versionId}/submit-review", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body), headers: Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)])) });
  }

  approveQuestionBankVersion(args: operations["approveQuestionBankVersion"]["args"]): Promise<operations["approveQuestionBankVersion"]["response"]> {
    const requestPath = fillPath("/api/v1/question-bank/versions/{versionId}/approve", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body), headers: Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)])) });
  }

  returnQuestionBankVersionToDraft(args: operations["returnQuestionBankVersionToDraft"]["args"]): Promise<operations["returnQuestionBankVersionToDraft"]["response"]> {
    const requestPath = fillPath("/api/v1/question-bank/versions/{versionId}/return-to-draft", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body), headers: Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)])) });
  }

  publishQuestionBankVersion(args: operations["publishQuestionBankVersion"]["args"]): Promise<operations["publishQuestionBankVersion"]["response"]> {
    const requestPath = fillPath("/api/v1/question-bank/versions/{versionId}/publish", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body), headers: Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)])) });
  }

  getQuestionBankMetadataSchema(args: operations["getQuestionBankMetadataSchema"]["args"]): Promise<operations["getQuestionBankMetadataSchema"]["response"]> {
    const requestPath = appendQuery(fillPath("/api/v1/question-banks/{bankId}/metadata-schema", args.path), args.query);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  updateQuestionBankMetadataSchema(args: operations["updateQuestionBankMetadataSchema"]["args"]): Promise<operations["updateQuestionBankMetadataSchema"]["response"]> {
    const requestPath = fillPath("/api/v1/question-banks/{bankId}/metadata-schema", args.path);
    return this.transport.request(requestPath, { method: "PUT", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body), headers: Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)])) });
  }

  validateQuestionBankMetadata(args: operations["validateQuestionBankMetadata"]["args"]): Promise<operations["validateQuestionBankMetadata"]["response"]> {
    const requestPath = fillPath("/api/v1/question-banks/{bankId}/metadata-schema/validate", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  listQuestionBankMembers(args: operations["listQuestionBankMembers"]["args"]): Promise<operations["listQuestionBankMembers"]["response"]> {
    const requestPath = fillPath("/api/v1/question-banks/{bankId}/members", args.path);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  getQuestionBankACL(args: operations["getQuestionBankACL"]["args"]): Promise<operations["getQuestionBankACL"]["response"]> {
    const requestPath = fillPath("/api/v1/question-banks/{bankId}/acl", args.path);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  updateQuestionBankACL(args: operations["updateQuestionBankACL"]["args"]): Promise<operations["updateQuestionBankACL"]["response"]> {
    const requestPath = fillPath("/api/v1/question-banks/{bankId}/acl", args.path);
    return this.transport.request(requestPath, { method: "PUT", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body), headers: Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)])) });
  }

  searchQuestionBankItems(args: operations["searchQuestionBankItems"]["args"] = {}): Promise<operations["searchQuestionBankItems"]["response"]> {
    const requestPath = appendQuery("/api/v1/question-bank/items", args.query);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  retireQuestionBankItem(args: operations["retireQuestionBankItem"]["args"]): Promise<operations["retireQuestionBankItem"]["response"]> {
    const requestPath = fillPath("/api/v1/question-bank/items/{itemId}/retire", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body), headers: Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)])) });
  }

  previewQuestionBankImports(args: operations["previewQuestionBankImports"]["args"]): Promise<operations["previewQuestionBankImports"]["response"]> {
    const requestPath = "/api/v1/question-bank/imports/preview";
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  confirmQuestionBankImportBatch(args: operations["confirmQuestionBankImportBatch"]["args"]): Promise<operations["confirmQuestionBankImportBatch"]["response"]> {
    const requestPath = "/api/v1/question-bank/imports/confirm";
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  importQuestionBankItemFromExamQuestion(args: operations["importQuestionBankItemFromExamQuestion"]["args"]): Promise<operations["importQuestionBankItemFromExamQuestion"]["response"]> {
    const requestPath = fillPath("/api/v1/question-bank/items/import-from-question/{questionId}", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body), headers: Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)])) });
  }

  getOnboardingReadiness(args: operations["getOnboardingReadiness"]["args"] = {}): Promise<operations["getOnboardingReadiness"]["response"]> {
    const requestPath = "/api/v1/onboarding/readiness";
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  listManagementExams(args: operations["listManagementExams"]["args"] = {}): Promise<operations["listManagementExams"]["response"]> {
    const requestPath = appendQuery("/api/v1/exam-management", args.query);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  getManagementExam(args: operations["getManagementExam"]["args"]): Promise<operations["getManagementExam"]["response"]> {
    const requestPath = fillPath("/api/v1/exam-management/{kind}/{id}", args.path);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  updateManagementExam(args: operations["updateManagementExam"]["args"]): Promise<operations["updateManagementExam"]["response"]> {
    const requestPath = fillPath("/api/v1/exam-management/{kind}/{id}", args.path);
    return this.transport.request(requestPath, { method: "PATCH", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body), headers: Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)])) });
  }

  checkManagementArchive(args: operations["checkManagementArchive"]["args"]): Promise<operations["checkManagementArchive"]["response"]> {
    const requestPath = fillPath("/api/v1/exam-management/{kind}/{id}/archive-check", args.path);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  archiveManagementExam(args: operations["archiveManagementExam"]["args"]): Promise<operations["archiveManagementExam"]["response"]> {
    const requestPath = fillPath("/api/v1/exam-management/{kind}/{id}/archive", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body), headers: Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)])) });
  }

  restoreManagementExam(args: operations["restoreManagementExam"]["args"]): Promise<operations["restoreManagementExam"]["response"]> {
    const requestPath = fillPath("/api/v1/exam-management/{kind}/{id}/restore", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body), headers: Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)])) });
  }

  recoverManagementArchiveCommand(args: operations["recoverManagementArchiveCommand"]["args"]): Promise<operations["recoverManagementArchiveCommand"]["response"]> {
    const requestPath = fillPath("/api/v1/exam-management/commands/{commandID}", args.path);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  listManagedOrganizationUsers(args: operations["listManagedOrganizationUsers"]["args"] = {}): Promise<operations["listManagedOrganizationUsers"]["response"]> {
    const requestPath = appendQuery("/api/v1/users", args.query);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  createManagedOrganizationUser(args: operations["createManagedOrganizationUser"]["args"]): Promise<operations["createManagedOrganizationUser"]["response"]> {
    const requestPath = "/api/v1/users";
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  updateManagedUserAccess(args: operations["updateManagedUserAccess"]["args"]): Promise<operations["updateManagedUserAccess"]["response"]> {
    const requestPath = fillPath("/api/v1/users/{id}/access", args.path);
    return this.transport.request(requestPath, { method: "PATCH", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  getScoreReleaseStudentPreview(args: operations["getScoreReleaseStudentPreview"]["args"]): Promise<operations["getScoreReleaseStudentPreview"]["response"]> {
    const requestPath = appendQuery(fillPath("/api/v1/score-releases/{id}/student-preview", args.path), args.query);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  listExamPapers(args: operations["listExamPapers"]["args"]): Promise<operations["listExamPapers"]["response"]> {
    const requestPath = appendQuery(fillPath("/api/v1/exams/{examId}/papers", args.path), args.query);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  registerExamPaper(args: operations["registerExamPaper"]["args"]): Promise<operations["registerExamPaper"]["response"]> {
    const requestPath = fillPath("/api/v1/exams/{examId}/papers", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  validateExamPaperConfig(args: operations["validateExamPaperConfig"]["args"]): Promise<operations["validateExamPaperConfig"]["response"]> {
    const requestPath = fillPath("/api/v1/exams/{examId}/validate-paper-config", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal });
  }

  getExamConfigurationReadiness(args: operations["getExamConfigurationReadiness"]["args"]): Promise<operations["getExamConfigurationReadiness"]["response"]> {
    const requestPath = fillPath("/api/v1/exams/{examId}/readiness", args.path);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  startExamCollection(args: operations["startExamCollection"]["args"]): Promise<operations["startExamCollection"]["response"]> {
    const requestPath = fillPath("/api/v1/exams/{examId}/start-collection", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal });
  }

  confirmExamReadiness(args: operations["confirmExamReadiness"]["args"]): Promise<operations["confirmExamReadiness"]["response"]> {
    const requestPath = fillPath("/api/v1/exams/{examId}/readiness/confirm", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  getStudentPublishedPaperPageImage(args: operations["getStudentPublishedPaperPageImage"]["args"]): Promise<operations["getStudentPublishedPaperPageImage"]["response"]> {
    const requestPath = appendQuery(fillPath("/api/v1/student/exams/{examId}/questions/{questionId}/page-image", args.path), args.query);
    if (!this.transport.requestBlob) return Promise.reject(new Error("This API transport does not support binary downloads"));
    return this.transport.requestBlob(requestPath, { method: "GET", signal: args.signal });
  }

  submitQuestionAppealReviewOpinion(args: operations["submitQuestionAppealReviewOpinion"]["args"]): Promise<operations["submitQuestionAppealReviewOpinion"]["response"]> {
    const requestPath = fillPath("/api/v1/question-appeals/{id}/review-opinion", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  listSeedObservations(args: operations["listSeedObservations"]["args"] = {}): Promise<operations["listSeedObservations"]["response"]> {
    const requestPath = appendQuery("/api/v1/seed-observations", args.query);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  processCaptureBatch(args: operations["processCaptureBatch"]["args"]): Promise<operations["processCaptureBatch"]["response"]> {
    const requestPath = fillPath("/api/v1/capture-batches/{id}/process", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, headers: Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)])) });
  }

  completeCaptureBatch(args: operations["completeCaptureBatch"]["args"]): Promise<operations["completeCaptureBatch"]["response"]> {
    const requestPath = fillPath("/api/v1/capture-batches/{id}/complete", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body), headers: Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)])) });
  }

  runImageQualityCheck(args: operations["runImageQualityCheck"]["args"]): Promise<operations["runImageQualityCheck"]["response"]> {
    const requestPath = fillPath("/api/v1/submissions/{id}/run-quality-check", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, headers: Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)])) });
  }

  overrideCapturePageQuality(args: operations["overrideCapturePageQuality"]["args"]): Promise<operations["overrideCapturePageQuality"]["response"]> {
    const requestPath = fillPath("/api/v1/submission-pages/{id}/quality-override", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body), headers: Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)])) });
  }

  processSubmissionPages(args: operations["processSubmissionPages"]["args"]): Promise<operations["processSubmissionPages"]["response"]> {
    const requestPath = fillPath("/api/v1/submissions/{id}/process-pages", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, headers: Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)])) });
  }

  confirmRegistration(args: operations["confirmRegistration"]["args"]): Promise<operations["confirmRegistration"]["response"]> {
    const requestPath = fillPath("/api/v1/page-registration-runs/{id}/confirm", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body), headers: Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)])) });
  }

  retryRegistration(args: operations["retryRegistration"]["args"]): Promise<operations["retryRegistration"]["response"]> {
    const requestPath = fillPath("/api/v1/page-registration-runs/{id}/retry", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, headers: Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)])) });
  }

  getRegistrationCorrectionContext(args: operations["getRegistrationCorrectionContext"]["args"]): Promise<operations["getRegistrationCorrectionContext"]["response"]> {
    const requestPath = fillPath("/api/v1/page-registration-runs/{id}/correction-context", args.path);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  createRegistrationCorrection(args: operations["createRegistrationCorrection"]["args"]): Promise<operations["createRegistrationCorrection"]["response"]> {
    const requestPath = fillPath("/api/v1/page-registration-runs/{id}/corrections", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body), headers: Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)])) });
  }

  getRegistrationCorrection(args: operations["getRegistrationCorrection"]["args"]): Promise<operations["getRegistrationCorrection"]["response"]> {
    const requestPath = fillPath("/api/v1/page-registration-corrections/{id}", args.path);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  previewRegistrationCorrection(args: operations["previewRegistrationCorrection"]["args"]): Promise<operations["previewRegistrationCorrection"]["response"]> {
    const requestPath = fillPath("/api/v1/page-registration-corrections/{id}/preview", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body), headers: Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)])) });
  }

  applyRegistrationCorrection(args: operations["applyRegistrationCorrection"]["args"]): Promise<operations["applyRegistrationCorrection"]["response"]> {
    const requestPath = fillPath("/api/v1/page-registration-corrections/{id}/apply", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body), headers: Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)])) });
  }

  undoRegistrationCorrection(args: operations["undoRegistrationCorrection"]["args"]): Promise<operations["undoRegistrationCorrection"]["response"]> {
    const requestPath = fillPath("/api/v1/page-registration-corrections/{id}/undo", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body), headers: Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)])) });
  }

  reopenCaptureBatch(args: operations["reopenCaptureBatch"]["args"]): Promise<operations["reopenCaptureBatch"]["response"]> {
    const requestPath = fillPath("/api/v1/capture-batches/{id}/reopen", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body), headers: Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)])) });
  }

  cancelCaptureBatch(args: operations["cancelCaptureBatch"]["args"]): Promise<operations["cancelCaptureBatch"]["response"]> {
    const requestPath = fillPath("/api/v1/capture-batches/{id}/cancel", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body), headers: Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)])) });
  }

  updateCapturePage(args: operations["updateCapturePage"]["args"]): Promise<operations["updateCapturePage"]["response"]> {
    const requestPath = fillPath("/api/v1/capture-pages/{id}", args.path);
    return this.transport.request(requestPath, { method: "PATCH", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body), headers: Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)])) });
  }

  confirmCapturePageMatch(args: operations["confirmCapturePageMatch"]["args"]): Promise<operations["confirmCapturePageMatch"]["response"]> {
    const requestPath = fillPath("/api/v1/capture-pages/{id}/page-match/confirm", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body), headers: Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)])) });
  }

  deleteCapturePage(args: operations["deleteCapturePage"]["args"]): Promise<operations["deleteCapturePage"]["response"]> {
    const requestPath = fillPath("/api/v1/capture-pages/{id}/delete", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body), headers: Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)])) });
  }

  restoreCapturePage(args: operations["restoreCapturePage"]["args"]): Promise<operations["restoreCapturePage"]["response"]> {
    const requestPath = fillPath("/api/v1/capture-pages/{id}/restore", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body), headers: Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)])) });
  }

  getCaptureBatchDetail(args: operations["getCaptureBatchDetail"]["args"]): Promise<operations["getCaptureBatchDetail"]["response"]> {
    const requestPath = appendQuery(fillPath("/api/v1/capture-batches/{id}", args.path), args.query);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  listCaptureBatchSubmissions(args: operations["listCaptureBatchSubmissions"]["args"]): Promise<operations["listCaptureBatchSubmissions"]["response"]> {
    const requestPath = appendQuery(fillPath("/api/v1/capture-batches/{id}/submissions", args.path), args.query);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  listCaptureBatchUploadGroups(args: operations["listCaptureBatchUploadGroups"]["args"]): Promise<operations["listCaptureBatchUploadGroups"]["response"]> {
    const requestPath = appendQuery(fillPath("/api/v1/capture-batches/{id}/upload-groups", args.path), args.query);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  /** @deprecated */
  legacyGenerateAnswerSegments(args: operations["legacyGenerateAnswerSegments"]["args"]): Promise<operations["legacyGenerateAnswerSegments"]["response"]> {
    const requestPath = fillPath("/api/v1/submissions/{id}/segment-answers", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal });
  }

  getCaptureSubmissionProcessingSummary(args: operations["getCaptureSubmissionProcessingSummary"]["args"]): Promise<operations["getCaptureSubmissionProcessingSummary"]["response"]> {
    const requestPath = fillPath("/api/v1/submissions/{id}/processing-summary", args.path);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  listSubmissionPageRegistrationRuns(args: operations["listSubmissionPageRegistrationRuns"]["args"]): Promise<operations["listSubmissionPageRegistrationRuns"]["response"]> {
    const requestPath = appendQuery(fillPath("/api/v1/submission-pages/{id}/registration-runs", args.path), args.query);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  listCaptureBatchPages(args: operations["listCaptureBatchPages"]["args"]): Promise<operations["listCaptureBatchPages"]["response"]> {
    const requestPath = appendQuery(fillPath("/api/v1/capture-batches/{id}/pages", args.path), args.query);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  getCaptureScanContext(args: operations["getCaptureScanContext"]["args"]): Promise<operations["getCaptureScanContext"]["response"]> {
    const requestPath = fillPath("/api/v1/capture-batches/{id}/scan-context", args.path);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  getExamTemplateBinding(args: operations["getExamTemplateBinding"]["args"]): Promise<operations["getExamTemplateBinding"]["response"]> {
    const requestPath = fillPath("/api/v1/exams/{examId}/answer-sheet-template-binding", args.path);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  bindExamTemplate(args: operations["bindExamTemplate"]["args"]): Promise<operations["bindExamTemplate"]["response"]> {
    const requestPath = fillPath("/api/v1/exams/{examId}/answer-sheet-template-binding", args.path);
    return this.transport.request(requestPath, { method: "PUT", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  unbindExamTemplate(args: operations["unbindExamTemplate"]["args"]): Promise<operations["unbindExamTemplate"]["response"]> {
    const requestPath = fillPath("/api/v1/exams/{examId}/answer-sheet-template-binding", args.path);
    return this.transport.request(requestPath, { method: "DELETE", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  createQuestionRubricDraftJob(args: operations["createQuestionRubricDraftJob"]["args"]): Promise<operations["createQuestionRubricDraftJob"]["response"]> {
    const requestPath = fillPath("/api/v1/exams/{examId}/questions/{questionId}/rubric-draft-jobs", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body), headers: Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)])) });
  }

  listQuestionRubricDraftJobs(args: operations["listQuestionRubricDraftJobs"]["args"]): Promise<operations["listQuestionRubricDraftJobs"]["response"]> {
    const requestPath = fillPath("/api/v1/exams/{examId}/rubric-draft-jobs", args.path);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  getQuestionRubricDraftJob(args: operations["getQuestionRubricDraftJob"]["args"]): Promise<operations["getQuestionRubricDraftJob"]["response"]> {
    const requestPath = fillPath("/api/v1/exams/{examId}/rubric-draft-jobs/{jobId}", args.path);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  cancelQuestionRubricDraftJob(args: operations["cancelQuestionRubricDraftJob"]["args"]): Promise<operations["cancelQuestionRubricDraftJob"]["response"]> {
    const requestPath = fillPath("/api/v1/exams/{examId}/rubric-draft-jobs/{jobId}/cancel", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, headers: Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)])) });
  }

  lockAnswerSheetTemplate(args: operations["lockAnswerSheetTemplate"]["args"]): Promise<operations["lockAnswerSheetTemplate"]["response"]> {
    const requestPath = fillPath("/api/v1/answer-sheet-templates/{id}/lock", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  publishAnswerSheetTemplateToLibrary(args: operations["publishAnswerSheetTemplateToLibrary"]["args"]): Promise<operations["publishAnswerSheetTemplateToLibrary"]["response"]> {
    const requestPath = fillPath("/api/v1/answer-sheet-templates/{id}/library", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body), headers: Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)])) });
  }

  listAnswerSheetTemplateLibrary(args: operations["listAnswerSheetTemplateLibrary"]["args"]): Promise<operations["listAnswerSheetTemplateLibrary"]["response"]> {
    const requestPath = fillPath("/api/v1/exams/{examId}/answer-sheet-template-library", args.path);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  instantiateAnswerSheetTemplateLibrary(args: operations["instantiateAnswerSheetTemplateLibrary"]["args"]): Promise<operations["instantiateAnswerSheetTemplateLibrary"]["response"]> {
    const requestPath = fillPath("/api/v1/exams/{examId}/answer-sheet-template-library/{libraryId}/instantiate", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  resolveAnswerSheetTemplateLibrary(args: operations["resolveAnswerSheetTemplateLibrary"]["args"]): Promise<operations["resolveAnswerSheetTemplateLibrary"]["response"]> {
    const requestPath = fillPath("/api/v1/exams/{examId}/answer-sheet-template-library/resolve", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  analyzeAnswerSheetTemplatePage(args: operations["analyzeAnswerSheetTemplatePage"]["args"]): Promise<operations["analyzeAnswerSheetTemplatePage"]["response"]> {
    const requestPath = fillPath("/api/v1/answer-sheet-templates/{id}/analyze-page", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  savePlatformAnswerSheetModelSelection(args: operations["savePlatformAnswerSheetModelSelection"]["args"]): Promise<operations["savePlatformAnswerSheetModelSelection"]["response"]> {
    const requestPath = "/api/v1/platform/answer-sheet-model-selection";
    return this.transport.request(requestPath, { method: "PUT", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  analyzeAnswerSheetObjectiveGrid(args: operations["analyzeAnswerSheetObjectiveGrid"]["args"]): Promise<operations["analyzeAnswerSheetObjectiveGrid"]["response"]> {
    const requestPath = fillPath("/api/v1/answer-sheet-templates/{id}/analyze-objective-grid", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  deleteAnswerSheetSource(args: operations["deleteAnswerSheetSource"]["args"]): Promise<operations["deleteAnswerSheetSource"]["response"]> {
    const requestPath = fillPath("/api/v1/exams/{examId}/papers/{id}", args.path);
    return this.transport.request(requestPath, { method: "DELETE", signal: args.signal });
  }

  analyzeAnswerSheetPageOrder(args: operations["analyzeAnswerSheetPageOrder"]["args"]): Promise<operations["analyzeAnswerSheetPageOrder"]["response"]> {
    const requestPath = fillPath("/api/v1/exams/{examId}/answer-sheet-page-order", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  getPlatformChatModelAccess(args: operations["getPlatformChatModelAccess"]["args"]): Promise<operations["getPlatformChatModelAccess"]["response"]> {
    const requestPath = appendQuery("/api/v1/platform/chat-model-access", args.query);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  savePlatformChatModelAccess(args: operations["savePlatformChatModelAccess"]["args"]): Promise<operations["savePlatformChatModelAccess"]["response"]> {
    const requestPath = "/api/v1/platform/chat-model-access";
    return this.transport.request(requestPath, { method: "PUT", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  updateOrganizationGrade(args: operations["updateOrganizationGrade"]["args"]): Promise<operations["updateOrganizationGrade"]["response"]> {
    const requestPath = fillPath("/api/v1/grades/{id}", args.path);
    return this.transport.request(requestPath, { method: "PATCH", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  deleteOrganizationGrade(args: operations["deleteOrganizationGrade"]["args"]): Promise<operations["deleteOrganizationGrade"]["response"]> {
    const requestPath = fillPath("/api/v1/grades/{id}", args.path);
    return this.transport.request(requestPath, { method: "DELETE", signal: args.signal });
  }

  updateOrganizationClass(args: operations["updateOrganizationClass"]["args"]): Promise<operations["updateOrganizationClass"]["response"]> {
    const requestPath = fillPath("/api/v1/classes/{id}", args.path);
    return this.transport.request(requestPath, { method: "PATCH", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  deleteOrganizationClass(args: operations["deleteOrganizationClass"]["args"]): Promise<operations["deleteOrganizationClass"]["response"]> {
    const requestPath = fillPath("/api/v1/classes/{id}", args.path);
    return this.transport.request(requestPath, { method: "DELETE", signal: args.signal });
  }

  updateOrganizationStudent(args: operations["updateOrganizationStudent"]["args"]): Promise<operations["updateOrganizationStudent"]["response"]> {
    const requestPath = fillPath("/api/v1/students/{id}", args.path);
    return this.transport.request(requestPath, { method: "PATCH", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  deleteOrganizationStudent(args: operations["deleteOrganizationStudent"]["args"]): Promise<operations["deleteOrganizationStudent"]["response"]> {
    const requestPath = fillPath("/api/v1/students/{id}", args.path);
    return this.transport.request(requestPath, { method: "DELETE", signal: args.signal });
  }

  updateManagedUserProfile(args: operations["updateManagedUserProfile"]["args"]): Promise<operations["updateManagedUserProfile"]["response"]> {
    const requestPath = fillPath("/api/v1/users/{id}/profile", args.path);
    return this.transport.request(requestPath, { method: "PATCH", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  listPersonalReviewBookmarks(args: operations["listPersonalReviewBookmarks"]["args"] = {}): Promise<operations["listPersonalReviewBookmarks"]["response"]> {
    const requestPath = appendQuery("/api/v1/me/review-bookmarks", args.query);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  getPersonalReviewBookmarkState(args: operations["getPersonalReviewBookmarkState"]["args"]): Promise<operations["getPersonalReviewBookmarkState"]["response"]> {
    const requestPath = fillPath("/api/v1/me/review-bookmarks/by-task/{taskId}", args.path);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  putPersonalReviewBookmark(args: operations["putPersonalReviewBookmark"]["args"]): Promise<operations["putPersonalReviewBookmark"]["response"]> {
    const requestPath = fillPath("/api/v1/me/review-bookmarks/by-task/{taskId}", args.path);
    return this.transport.request(requestPath, { method: "PUT", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body), headers: Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)])) });
  }

  deletePersonalReviewBookmark(args: operations["deletePersonalReviewBookmark"]["args"]): Promise<operations["deletePersonalReviewBookmark"]["response"]> {
    const requestPath = fillPath("/api/v1/me/review-bookmarks/{bookmarkId}", args.path);
    return this.transport.request(requestPath, { method: "DELETE", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body), headers: Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)])) });
  }

  listUnavailablePersonalReviewBookmarks(args: operations["listUnavailablePersonalReviewBookmarks"]["args"] = {}): Promise<operations["listUnavailablePersonalReviewBookmarks"]["response"]> {
    const requestPath = "/api/v1/me/review-bookmarks/cleanup";
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  getPersonalReviewBookmarkContext(args: operations["getPersonalReviewBookmarkContext"]["args"]): Promise<operations["getPersonalReviewBookmarkContext"]["response"]> {
    const requestPath = fillPath("/api/v1/me/review-bookmarks/{bookmarkId}/context", args.path);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  getPersonalReviewBookmarkImage(args: operations["getPersonalReviewBookmarkImage"]["args"]): Promise<operations["getPersonalReviewBookmarkImage"]["response"]> {
    const requestPath = appendQuery(fillPath("/api/v1/me/review-bookmarks/{bookmarkId}/image", args.path), args.query);
    if (!this.transport.requestBlob) return Promise.reject(new Error("This API transport does not support binary downloads"));
    return this.transport.requestBlob(requestPath, { method: "GET", signal: args.signal });
  }

  listReferenceMaterialSources(args: operations["listReferenceMaterialSources"]["args"]): Promise<operations["listReferenceMaterialSources"]["response"]> {
    const requestPath = fillPath("/api/v1/exams/{examId}/reference-material-sources", args.path);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  getReferenceMaterialSourceImage(args: operations["getReferenceMaterialSourceImage"]["args"]): Promise<operations["getReferenceMaterialSourceImage"]["response"]> {
    const requestPath = fillPath("/api/v1/exams/{examId}/reference-material-sources/{pageRef}/image", args.path);
    if (!this.transport.requestBlob) return Promise.reject(new Error("This API transport does not support binary downloads"));
    return this.transport.requestBlob(requestPath, { method: "GET", signal: args.signal });
  }

  createReferenceMaterialCrop(args: operations["createReferenceMaterialCrop"]["args"]): Promise<operations["createReferenceMaterialCrop"]["response"]> {
    const requestPath = fillPath("/api/v1/exams/{examId}/questions/{questionId}/reference-material-crops", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  getReferenceMaterialCropImage(args: operations["getReferenceMaterialCropImage"]["args"]): Promise<operations["getReferenceMaterialCropImage"]["response"]> {
    const requestPath = fillPath("/api/v1/exams/{examId}/questions/{questionId}/reference-material-crops/{cropRef}/image", args.path);
    if (!this.transport.requestBlob) return Promise.reject(new Error("This API transport does not support binary downloads"));
    return this.transport.requestBlob(requestPath, { method: "GET", signal: args.signal });
  }

  getQuestionReferenceMaterials(args: operations["getQuestionReferenceMaterials"]["args"]): Promise<operations["getQuestionReferenceMaterials"]["response"]> {
    const requestPath = fillPath("/api/v1/exams/{examId}/questions/{questionId}/reference-materials", args.path);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  saveQuestionReferenceMaterials(args: operations["saveQuestionReferenceMaterials"]["args"]): Promise<operations["saveQuestionReferenceMaterials"]["response"]> {
    const requestPath = fillPath("/api/v1/exams/{examId}/questions/{questionId}/reference-materials", args.path);
    return this.transport.request(requestPath, { method: "PUT", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  withdrawQuestionReferenceMaterials(args: operations["withdrawQuestionReferenceMaterials"]["args"]): Promise<operations["withdrawQuestionReferenceMaterials"]["response"]> {
    const requestPath = fillPath("/api/v1/exams/{examId}/questions/{questionId}/reference-materials/{manifestId}/withdraw", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  recoverReferenceMaterialCommand(args: operations["recoverReferenceMaterialCommand"]["args"]): Promise<operations["recoverReferenceMaterialCommand"]["response"]> {
    const requestPath = fillPath("/api/v1/exams/{examId}/reference-material-commands/{commandId}", args.path);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  getTaskReferenceMaterials(args: operations["getTaskReferenceMaterials"]["args"]): Promise<operations["getTaskReferenceMaterials"]["response"]> {
    const requestPath = fillPath("/api/v1/review-tasks/{id}/reference-materials", args.path);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  getTaskReferenceMaterialImage(args: operations["getTaskReferenceMaterialImage"]["args"]): Promise<operations["getTaskReferenceMaterialImage"]["response"]> {
    const requestPath = fillPath("/api/v1/review-tasks/{id}/reference-materials/{itemId}/image", args.path);
    if (!this.transport.requestBlob) return Promise.reject(new Error("This API transport does not support binary downloads"));
    return this.transport.requestBlob(requestPath, { method: "GET", signal: args.signal });
  }

  getScoringReferenceMaterials(args: operations["getScoringReferenceMaterials"]["args"]): Promise<operations["getScoringReferenceMaterials"]["response"]> {
    const requestPath = fillPath("/api/v1/scoring-runs/{runId}/questions/{questionId}/reference-materials", args.path);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  getScoringReferenceMaterialImage(args: operations["getScoringReferenceMaterialImage"]["args"]): Promise<operations["getScoringReferenceMaterialImage"]["response"]> {
    const requestPath = fillPath("/api/v1/scoring-runs/{runId}/questions/{questionId}/reference-materials/{itemId}/image", args.path);
    if (!this.transport.requestBlob) return Promise.reject(new Error("This API transport does not support binary downloads"));
    return this.transport.requestBlob(requestPath, { method: "GET", signal: args.signal });
  }

  recordMaterialExecutionFact(args: operations["recordMaterialExecutionFact"]["args"]): Promise<operations["recordMaterialExecutionFact"]["response"]> {
    const requestPath = fillPath("/api/v1/internal/subjective-grading/runs/{runId}/material-permits/{permitId}/record", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  resumeReferenceMaterialCommand(args: operations["resumeReferenceMaterialCommand"]["args"]): Promise<operations["resumeReferenceMaterialCommand"]["response"]> {
    const requestPath = fillPath("/api/v1/exams/{examId}/questions/{questionId}/reference-material-commands/{commandId}/resume", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal });
  }

  listCaptureBatchFiles(args: operations["listCaptureBatchFiles"]["args"]): Promise<operations["listCaptureBatchFiles"]["response"]> {
    const requestPath = appendQuery(fillPath("/api/v1/capture-batches/{id}/files", args.path), args.query);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  registerCaptureFile(args: operations["registerCaptureFile"]["args"]): Promise<operations["registerCaptureFile"]["response"]> {
    const requestPath = fillPath("/api/v1/capture-batches/{id}/files", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  resumeScoringRun(args: operations["resumeScoringRun"]["args"]): Promise<operations["resumeScoringRun"]["response"]> {
    const requestPath = fillPath("/api/v1/scoring-runs/{runId}/resume", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal });
  }

  savePlatformGradingModelSelection(args: operations["savePlatformGradingModelSelection"]["args"]): Promise<operations["savePlatformGradingModelSelection"]["response"]> {
    const requestPath = "/api/v1/platform/grading-model-selection";
    return this.transport.request(requestPath, { method: "PUT", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  probePlatformGradingModelSelection(args: operations["probePlatformGradingModelSelection"]["args"]): Promise<operations["probePlatformGradingModelSelection"]["response"]> {
    const requestPath = "/api/v1/platform/grading-model-selection/probe";
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  getCaptureCollectionSummary(args: operations["getCaptureCollectionSummary"]["args"]): Promise<operations["getCaptureCollectionSummary"]["response"]> {
    const requestPath = fillPath("/api/v1/exams/{examId}/capture-summary", args.path);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  completeCaptureCollection(args: operations["completeCaptureCollection"]["args"]): Promise<operations["completeCaptureCollection"]["response"]> {
    const requestPath = fillPath("/api/v1/exams/{examId}/complete-collection", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  excludeCaptureFile(args: operations["excludeCaptureFile"]["args"]): Promise<operations["excludeCaptureFile"]["response"]> {
    const requestPath = fillPath("/api/v1/capture-files/{id}/exclude", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  getQuestionBankReferenceMaterialImage(args: operations["getQuestionBankReferenceMaterialImage"]["args"]): Promise<operations["getQuestionBankReferenceMaterialImage"]["response"]> {
    const requestPath = fillPath("/api/v1/question-bank/versions/{versionId}/reference-materials/{itemId}/image", args.path);
    if (!this.transport.requestBlob) return Promise.reject(new Error("This API transport does not support binary downloads"));
    return this.transport.requestBlob(requestPath, { method: "GET", signal: args.signal });
  }

  getGoldPaperVersionImage(args: operations["getGoldPaperVersionImage"]["args"]): Promise<operations["getGoldPaperVersionImage"]["response"]> {
    const requestPath = fillPath("/api/v1/gold-papers/{id}/versions/{version}/image", args.path);
    if (!this.transport.requestBlob) return Promise.reject(new Error("This API transport does not support binary downloads"));
    return this.transport.requestBlob(requestPath, { method: "GET", signal: args.signal });
  }

  getCalibrationSampleImage(args: operations["getCalibrationSampleImage"]["args"]): Promise<operations["getCalibrationSampleImage"]["response"]> {
    const requestPath = fillPath("/api/v1/calibration-sessions/{id}/samples/{goldId}/image", args.path);
    if (!this.transport.requestBlob) return Promise.reject(new Error("This API transport does not support binary downloads"));
    return this.transport.requestBlob(requestPath, { method: "GET", signal: args.signal });
  }

  updateManagedModelAPIConfig(args: operations["updateManagedModelAPIConfig"]["args"]): Promise<operations["updateManagedModelAPIConfig"]["response"]> {
    const requestPath = appendQuery(fillPath("/api/v1/platform/model-api-configs/{id}", args.path), args.query);
    return this.transport.request(requestPath, { method: "PATCH", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  deleteManagedModelAPIConfig(args: operations["deleteManagedModelAPIConfig"]["args"]): Promise<operations["deleteManagedModelAPIConfig"]["response"]> {
    const requestPath = appendQuery(fillPath("/api/v1/platform/model-api-configs/{id}", args.path), args.query);
    return this.transport.request(requestPath, { method: "DELETE", signal: args.signal, headers: Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)])) });
  }

  assignQuestionBankHandoff(args: operations["assignQuestionBankHandoff"]["args"]): Promise<operations["assignQuestionBankHandoff"]["response"]> {
    const requestPath = fillPath("/api/v1/question-bank/versions/{versionId}/handoff", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body), headers: Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)])) });
  }

  claimQuestionBankReview(args: operations["claimQuestionBankReview"]["args"]): Promise<operations["claimQuestionBankReview"]["response"]> {
    const requestPath = fillPath("/api/v1/question-bank/versions/{versionId}/claim-review", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body), headers: Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)])) });
  }

  claimQuestionBankPublish(args: operations["claimQuestionBankPublish"]["args"]): Promise<operations["claimQuestionBankPublish"]["response"]> {
    const requestPath = fillPath("/api/v1/question-bank/versions/{versionId}/claim-publish", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body), headers: Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)])) });
  }

  listQuestionBankHandoffEvents(args: operations["listQuestionBankHandoffEvents"]["args"]): Promise<operations["listQuestionBankHandoffEvents"]["response"]> {
    const requestPath = fillPath("/api/v1/question-bank/versions/{versionId}/handoff-events", args.path);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  listAIEligibilityDecisions(args: operations["listAIEligibilityDecisions"]["args"] = {}): Promise<operations["listAIEligibilityDecisions"]["response"]> {
    const requestPath = appendQuery("/api/v1/ai-eligibility/decisions", args.query);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  listAuditLogs(args: operations["listAuditLogs"]["args"] = {}): Promise<operations["listAuditLogs"]["response"]> {
    const requestPath = appendQuery("/api/v1/audit-logs", args.query);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  exportAuditLogs(args: operations["exportAuditLogs"]["args"] = {}): Promise<operations["exportAuditLogs"]["response"]> {
    const requestPath = appendQuery("/api/v1/audit-logs/export", args.query);
    if (!this.transport.requestBlob) return Promise.reject(new Error("This API transport does not support binary downloads"));
    return this.transport.requestBlob(requestPath, { method: "POST", signal: args.signal });
  }

  createAuditLogExport(args: operations["createAuditLogExport"]["args"]): Promise<operations["createAuditLogExport"]["response"]> {
    const requestPath = appendQuery("/api/v1/audit-log-exports", args.query);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, headers: Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)])) });
  }

  getAuditLogExport(args: operations["getAuditLogExport"]["args"]): Promise<operations["getAuditLogExport"]["response"]> {
    const requestPath = fillPath("/api/v1/audit-log-exports/{exportId}", args.path);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  downloadAuditLogExport(args: operations["downloadAuditLogExport"]["args"]): Promise<operations["downloadAuditLogExport"]["response"]> {
    const requestPath = fillPath("/api/v1/audit-log-exports/{exportId}/download", args.path);
    if (!this.transport.requestBlob) return Promise.reject(new Error("This API transport does not support binary downloads"));
    return this.transport.requestBlob(requestPath, { method: "GET", signal: args.signal });
  }

  getPublicSchoolName(args: operations["getPublicSchoolName"]["args"]): Promise<operations["getPublicSchoolName"]["response"]> {
    const requestPath = fillPath("/api/v1/public/schools/{code}", args.path);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  listSubjectiveGradingSources(args: operations["listSubjectiveGradingSources"]["args"]): Promise<operations["listSubjectiveGradingSources"]["response"]> {
    const requestPath = appendQuery(fillPath("/api/v1/exams/{examId}/subjective-grading-sources", args.path), args.query);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  getQuestionAppealPrivateDraft(args: operations["getQuestionAppealPrivateDraft"]["args"]): Promise<operations["getQuestionAppealPrivateDraft"]["response"]> {
    const requestPath = fillPath("/api/v1/question-appeals/{id}/private-draft", args.path);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  saveQuestionAppealPrivateDraft(args: operations["saveQuestionAppealPrivateDraft"]["args"]): Promise<operations["saveQuestionAppealPrivateDraft"]["response"]> {
    const requestPath = fillPath("/api/v1/question-appeals/{id}/private-draft", args.path);
    return this.transport.request(requestPath, { method: "PUT", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  deleteQuestionAppealPrivateDraft(args: operations["deleteQuestionAppealPrivateDraft"]["args"]): Promise<operations["deleteQuestionAppealPrivateDraft"]["response"]> {
    const requestPath = fillPath("/api/v1/question-appeals/{id}/private-draft", args.path);
    return this.transport.request(requestPath, { method: "DELETE", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  getAppealStatistics(args: operations["getAppealStatistics"]["args"] = {}): Promise<operations["getAppealStatistics"]["response"]> {
    const requestPath = appendQuery("/api/v1/appeals/statistics", args.query);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  getAppeal(args: operations["getAppeal"]["args"]): Promise<operations["getAppeal"]["response"]> {
    const requestPath = fillPath("/api/v1/appeals/{id}", args.path);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  assignAppeal(args: operations["assignAppeal"]["args"]): Promise<operations["assignAppeal"]["response"]> {
    const requestPath = fillPath("/api/v1/appeals/{id}/assign", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  submitAppealRecommendation(args: operations["submitAppealRecommendation"]["args"]): Promise<operations["submitAppealRecommendation"]["response"]> {
    const requestPath = fillPath("/api/v1/appeals/{id}/recommendation", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body), headers: Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)])) });
  }

  reviewAppeal(args: operations["reviewAppeal"]["args"]): Promise<operations["reviewAppeal"]["response"]> {
    const requestPath = fillPath("/api/v1/appeals/{id}/review", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  getAppealPrivateDraft(args: operations["getAppealPrivateDraft"]["args"]): Promise<operations["getAppealPrivateDraft"]["response"]> {
    const requestPath = fillPath("/api/v1/appeals/{id}/private-draft", args.path);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  saveAppealPrivateDraft(args: operations["saveAppealPrivateDraft"]["args"]): Promise<operations["saveAppealPrivateDraft"]["response"]> {
    const requestPath = fillPath("/api/v1/appeals/{id}/private-draft", args.path);
    return this.transport.request(requestPath, { method: "PUT", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  deleteAppealPrivateDraft(args: operations["deleteAppealPrivateDraft"]["args"]): Promise<operations["deleteAppealPrivateDraft"]["response"]> {
    const requestPath = fillPath("/api/v1/appeals/{id}/private-draft", args.path);
    return this.transport.request(requestPath, { method: "DELETE", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  getArbitrationPrivateDraft(args: operations["getArbitrationPrivateDraft"]["args"]): Promise<operations["getArbitrationPrivateDraft"]["response"]> {
    const requestPath = fillPath("/api/v1/arbitration-tasks/{id}/private-draft", args.path);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  saveArbitrationPrivateDraft(args: operations["saveArbitrationPrivateDraft"]["args"]): Promise<operations["saveArbitrationPrivateDraft"]["response"]> {
    const requestPath = fillPath("/api/v1/arbitration-tasks/{id}/private-draft", args.path);
    return this.transport.request(requestPath, { method: "PUT", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  deleteArbitrationPrivateDraft(args: operations["deleteArbitrationPrivateDraft"]["args"]): Promise<operations["deleteArbitrationPrivateDraft"]["response"]> {
    const requestPath = fillPath("/api/v1/arbitration-tasks/{id}/private-draft", args.path);
    return this.transport.request(requestPath, { method: "DELETE", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  listCalibrationSchoolTemplates(args: operations["listCalibrationSchoolTemplates"]["args"]): Promise<operations["listCalibrationSchoolTemplates"]["response"]> {
    const requestPath = fillPath("/api/v1/exams/{examId}/questions/{questionId}/calibration-templates", args.path);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  approveCalibrationSchoolTemplate(args: operations["approveCalibrationSchoolTemplate"]["args"]): Promise<operations["approveCalibrationSchoolTemplate"]["response"]> {
    const requestPath = fillPath("/api/v1/exams/{examId}/questions/{questionId}/calibration-templates", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  withdrawCalibrationSchoolTemplate(args: operations["withdrawCalibrationSchoolTemplate"]["args"]): Promise<operations["withdrawCalibrationSchoolTemplate"]["response"]> {
    const requestPath = fillPath("/api/v1/exams/{examId}/questions/{questionId}/calibration-templates/{templateId}/withdraw", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  listOrganizationGrades(args: operations["listOrganizationGrades"]["args"] = {}): Promise<operations["listOrganizationGrades"]["response"]> {
    const requestPath = appendQuery("/api/v1/grades", args.query);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  createOrganizationGrade(args: operations["createOrganizationGrade"]["args"]): Promise<operations["createOrganizationGrade"]["response"]> {
    const requestPath = "/api/v1/grades";
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  listOrganizationClasses(args: operations["listOrganizationClasses"]["args"] = {}): Promise<operations["listOrganizationClasses"]["response"]> {
    const requestPath = appendQuery("/api/v1/classes", args.query);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  createOrganizationClass(args: operations["createOrganizationClass"]["args"]): Promise<operations["createOrganizationClass"]["response"]> {
    const requestPath = "/api/v1/classes";
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  transferOrganizationStudent(args: operations["transferOrganizationStudent"]["args"]): Promise<operations["transferOrganizationStudent"]["response"]> {
    const requestPath = fillPath("/api/v1/students/{id}/enrollment", args.path);
    return this.transport.request(requestPath, { method: "PUT", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  getSeedSamplingPolicy(args: operations["getSeedSamplingPolicy"]["args"]): Promise<operations["getSeedSamplingPolicy"]["response"]> {
    const requestPath = fillPath("/api/v1/exams/{examId}/questions/{questionId}/seed-policy", args.path);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  putSeedSamplingPolicy(args: operations["putSeedSamplingPolicy"]["args"]): Promise<operations["putSeedSamplingPolicy"]["response"]> {
    const requestPath = fillPath("/api/v1/exams/{examId}/questions/{questionId}/seed-policy", args.path);
    return this.transport.request(requestPath, { method: "PUT", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  getAccountProfile(args: operations["getAccountProfile"]["args"] = {}): Promise<operations["getAccountProfile"]["response"]> {
    const requestPath = "/api/v1/auth/profile";
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  updateAccountProfile(args: operations["updateAccountProfile"]["args"]): Promise<operations["updateAccountProfile"]["response"]> {
    const requestPath = "/api/v1/auth/profile";
    return this.transport.request(requestPath, { method: "PATCH", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body), headers: Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)])) });
  }

  exportExamGradeReport(args: operations["exportExamGradeReport"]["args"]): Promise<operations["exportExamGradeReport"]["response"]> {
    const requestPath = fillPath("/api/v1/exams/{examId}/grades/export/report", args.path);
    if (!this.transport.requestBlob) return Promise.reject(new Error("This API transport does not support binary downloads"));
    return this.transport.requestBlob(requestPath, { method: "GET", signal: args.signal });
  }

  createExamScoreReleaseExport(args: operations["createExamScoreReleaseExport"]["args"]): Promise<operations["createExamScoreReleaseExport"]["response"]> {
    const requestPath = fillPath("/api/v1/exams/{examId}/score-release-exports", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, headers: Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)])) });
  }

  getExamScoreReleaseExport(args: operations["getExamScoreReleaseExport"]["args"]): Promise<operations["getExamScoreReleaseExport"]["response"]> {
    const requestPath = fillPath("/api/v1/exams/{examId}/score-release-exports/{exportId}", args.path);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  downloadExamScoreReleaseExport(args: operations["downloadExamScoreReleaseExport"]["args"]): Promise<operations["downloadExamScoreReleaseExport"]["response"]> {
    const requestPath = fillPath("/api/v1/exams/{examId}/score-release-exports/{exportId}/download", args.path);
    if (!this.transport.requestBlob) return Promise.reject(new Error("This API transport does not support binary downloads"));
    return this.transport.requestBlob(requestPath, { method: "GET", signal: args.signal });
  }

  exportPublishedExamGrades(args: operations["exportPublishedExamGrades"]["args"]): Promise<operations["exportPublishedExamGrades"]["response"]> {
    const requestPath = appendQuery(fillPath("/api/v1/exams/{examId}/score-releases/export", args.path), args.query);
    if (!this.transport.requestBlob) return Promise.reject(new Error("This API transport does not support binary downloads"));
    return this.transport.requestBlob(requestPath, { method: "GET", signal: args.signal });
  }

  restartQuestionAppealReview(args: operations["restartQuestionAppealReview"]["args"]): Promise<operations["restartQuestionAppealReview"]["response"]> {
    const requestPath = fillPath("/api/v1/question-appeals/{id}/restart-review", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  listOrganizationStudents(args: operations["listOrganizationStudents"]["args"] = {}): Promise<operations["listOrganizationStudents"]["response"]> {
    const requestPath = appendQuery("/api/v1/students", args.query);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  createOrganizationStudent(args: operations["createOrganizationStudent"]["args"]): Promise<operations["createOrganizationStudent"]["response"]> {
    const requestPath = "/api/v1/students";
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  openOrganizationStudentAccount(args: operations["openOrganizationStudentAccount"]["args"]): Promise<operations["openOrganizationStudentAccount"]["response"]> {
    const requestPath = fillPath("/api/v1/students/{id}/account", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body) });
  }

  createAnswerSheetPrintPackageJob(args: operations["createAnswerSheetPrintPackageJob"]["args"]): Promise<operations["createAnswerSheetPrintPackageJob"]["response"]> {
    const requestPath = fillPath("/api/v1/answer-sheet-print-batches/{id}/package-jobs", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal });
  }

  getAnswerSheetPrintPackageJob(args: operations["getAnswerSheetPrintPackageJob"]["args"]): Promise<operations["getAnswerSheetPrintPackageJob"]["response"]> {
    const requestPath = fillPath("/api/v1/answer-sheet-print-batches/{id}/package-jobs/{exportId}", args.path);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  downloadAnswerSheetPrintPackageJob(args: operations["downloadAnswerSheetPrintPackageJob"]["args"]): Promise<operations["downloadAnswerSheetPrintPackageJob"]["response"]> {
    const requestPath = fillPath("/api/v1/answer-sheet-print-batches/{id}/package-jobs/{exportId}/download", args.path);
    if (!this.transport.requestBlob) return Promise.reject(new Error("This API transport does not support binary downloads"));
    return this.transport.requestBlob(requestPath, { method: "GET", signal: args.signal });
  }

  downloadAnswerSheetPrintPackage(args: operations["downloadAnswerSheetPrintPackage"]["args"]): Promise<operations["downloadAnswerSheetPrintPackage"]["response"]> {
    const requestPath = fillPath("/api/v1/answer-sheet-print-batches/{id}/package.pdf", args.path);
    if (!this.transport.requestBlob) return Promise.reject(new Error("This API transport does not support binary downloads"));
    return this.transport.requestBlob(requestPath, { method: "GET", signal: args.signal });
  }

  issueStudentBoundAnswerSheetBarcodes(args: operations["issueStudentBoundAnswerSheetBarcodes"]["args"]): Promise<operations["issueStudentBoundAnswerSheetBarcodes"]["response"]> {
    const requestPath = fillPath("/api/v1/answer-sheet-templates/{id}/student-barcodes", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body), headers: Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)])) });
  }

  reprintStudentBoundAnswerSheet(args: operations["reprintStudentBoundAnswerSheet"]["args"]): Promise<operations["reprintStudentBoundAnswerSheet"]["response"]> {
    const requestPath = fillPath("/api/v1/answer-sheet-print-sheets/{id}/reprint", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body), headers: Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)])) });
  }

  revokeStudentBoundAnswerSheet(args: operations["revokeStudentBoundAnswerSheet"]["args"]): Promise<operations["revokeStudentBoundAnswerSheet"]["response"]> {
    const requestPath = fillPath("/api/v1/answer-sheet-print-sheets/{id}/revoke", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body), headers: Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)])) });
  }

  getStudentAnswerSheetPrintContext(args: operations["getStudentAnswerSheetPrintContext"]["args"]): Promise<operations["getStudentAnswerSheetPrintContext"]["response"]> {
    const requestPath = fillPath("/api/v1/answer-sheet-templates/{id}/print-context", args.path);
    return this.transport.request(requestPath, { method: "GET", signal: args.signal });
  }

  confirmStudentAnswerSheetPrintLayout(args: operations["confirmStudentAnswerSheetPrintLayout"]["args"]): Promise<operations["confirmStudentAnswerSheetPrintLayout"]["response"]> {
    const requestPath = fillPath("/api/v1/answer-sheet-print-batches/{id}/confirm-layout", args.path);
    return this.transport.request(requestPath, { method: "POST", signal: args.signal, body: args.body === undefined ? undefined : JSON.stringify(args.body), headers: Object.fromEntries(Object.entries(args.headers ?? {}).map(([name, value]) => [name, String(value)])) });
  }

  downloadStudentAnswerSheetPrintSource(args: operations["downloadStudentAnswerSheetPrintSource"]["args"]): Promise<operations["downloadStudentAnswerSheetPrintSource"]["response"]> {
    const requestPath = fillPath("/api/v1/answer-sheet-templates/{id}/print-source", args.path);
    if (!this.transport.requestBlob) return Promise.reject(new Error("This API transport does not support binary downloads"));
    return this.transport.requestBlob(requestPath, { method: "GET", signal: args.signal });
  }
}
