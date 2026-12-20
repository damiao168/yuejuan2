// Generated from services/api-gateway/openapi/edugrade-api.openapi.json. DO NOT EDIT.

export type ModelPolicyMode = "local_only" | "shadow_compare" | "cloud_suggestion" | "hybrid_escalation" | "dual_provider_review";

export type TenantModelPolicy = { "id": string; "tenant_id": string; "policy_key": string; "display_name"?: string; "mode": ModelPolicyMode; "external_enabled": boolean; "text_export_enabled": boolean; "image_export_enabled": boolean; "allowed_model_config_ids": Array<string>; "max_cost_micros_per_question": number; "max_cost_micros_per_exam": number; "fallback_mode": "manual_only" | "approved_deployment_only"; "allowed_deployments": Array<string>; "status": string; "version": number; "updated_at": string; };

export type UpdateTenantModelPolicyInput = { "display_name": string; "mode": ModelPolicyMode; "external_enabled": boolean; "text_export_enabled": boolean; "image_export_enabled": boolean; "allowed_model_config_ids": Array<string>; "max_cost_micros_per_question": number; "max_cost_micros_per_exam": number; "fallback_mode": "manual_only" | "approved_deployment_only"; "expected_version": number; "reason": string; };

export type TenantModelPolicyResponse = { "policy": TenantModelPolicy; };

export type RuntimePromptComponent = { "key": string; "filename": string; "sha256": string; "content": string; };

export type RuntimePrompt = { "prompt_version": string; "bundle_sha256": string; "components": Array<RuntimePromptComponent>; "activation_mode": "deployment_manifest"; "mutable_at_runtime": false; };

export type RuntimePromptResponse = { "prompt": RuntimePrompt; };

export type ModelEvaluationEvidenceClass = "protocol_fixture" | "authorized_frozen_set";

export type ModelEvaluationMetrics = { "teacher_acceptance_rate": number; "serious_error_rate": number; "evidence_validity_rate": number; "stability_rate": number; "average_cost_micros": number; };

export type ModelEvaluationCandidate = { "id": string; "tenant_id"?: string; "run_id": string; "deployment_id": string; "model_config_id"?: string; "provider_key": string; "deployment_key": string; "model_name": string; "model_version": string; "prompt_version": string; "rubric_version": string; "evaluated_samples": number; "teacher_reviewed_samples": number; "teacher_accepted_samples": number; "serious_error_samples": number; "evidence_valid_samples": number; "repeat_comparisons": number; "stable_repeat_samples": number; "p95_latency_ms": number; "total_cost_micros": number; "metrics": ModelEvaluationMetrics; "created_at": string; };

export type ModelEvaluationRun = { "id": string; "tenant_id"?: string; "run_key": string; "display_name": string; "evidence_class": ModelEvaluationEvidenceClass; "dataset_reference": string; "dataset_sha256": string; "authorization_reference"?: string; "subject": string; "grade": string; "question_type": string; "modality": "text" | "image"; "sample_count": number; "repeat_count": number; "status": GradingEvaluationRunStatus; "candidates": Array<ModelEvaluationCandidate>; "completed_at"?: string; "invalidated_at"?: string; "created_at": string; };

export type CreateModelEvaluationRunInput = { "tenant_id"?: string; "run_key": string; "display_name": string; "evidence_class": ModelEvaluationEvidenceClass; "dataset_reference": string; "dataset_sha256": string; "authorization_reference"?: string; "subject": string; "grade": string; "question_type": string; "modality": "text" | "image"; "sample_count": number; "repeat_count": number; "reason": string; };

export type AddModelEvaluationCandidateInput = { "model_config_id": string; "prompt_version": string; "rubric_version": string; "evaluated_samples": number; "teacher_reviewed_samples": number; "teacher_accepted_samples": number; "serious_error_samples": number; "evidence_valid_samples": number; "repeat_comparisons": number; "stable_repeat_samples": number; "p95_latency_ms": number; "total_cost_micros": number; "reason": string; };

export type ModelEvaluationTransitionInput = (InvalidationReasonRequest) & ({ "reason": string; });

export type ModelEvaluationRunPage = { "evaluation_runs": Array<ModelEvaluationRun>; "next_cursor": string; "has_more": boolean; };

export type ModelEvaluationRunResponse = { "evaluation_run": ModelEvaluationRun; };

export type ModelEvaluationCandidateResponse = { "candidate": ModelEvaluationCandidate; };

export type ModelApproval = { "id": string; "tenant_id"?: string; "evaluation_run_id": string; "manual_review_rate": number; "decision_reference": string; "expires_at": string; "evaluation_candidate_id": string; "deployment_id": string; "model_config_id"?: string; "provider_key": string; "deployment_key": string; "model_name": string; "model_version": string; "prompt_version": string; "rubric_version": string; "dataset_reference": string; "dataset_sha256": string; "authorization_reference": string; "subject": string; "grade": string; "question_type": string; "modality": "text" | "image"; "revoked_at"?: string; "revision": number; "created_at": string; };

export type CreateModelApprovalInput = { "tenant_id"?: string; "evaluation_run_id": string; "manual_review_rate": number; "decision_reference": string; "expires_at": string; "model_config_id": string; "reason": string; };

export type RevokeModelApprovalInput = { "reason": string; "expected_revision": number; };

export type ModelApprovalList = { "model_approvals": Array<ModelApproval>; };

export type ModelApprovalResponse = { "model_approval": ModelApproval; };

export type ReviewWorkspaceAISuggestion = (ReviewAISuggestionHistoryItem) & ({ "ai_grade_id"?: string; "tenant_id"?: string; "question_id"?: string; "exam_question_snapshot_id"?: string; "question_no"?: string; "question_type"?: string; "answer_version"?: string; "input_binding"?: Record<string, unknown> | null; "raw_output"?: Record<string, unknown> | null; "grader_type"?: string; "rule_version"?: string | null; "model_version"?: string | null; "prompt_version"?: string | null; "matched_points"?: Array<SubjectiveGradePointResult>; "missing_points"?: Array<SubjectiveGradePointResult>; "evidence"?: Array<SubjectiveGradeEvidence>; "risk_flags"?: Array<string>; "auto_pass"?: boolean; "failure_reason"?: string; "student_feedback"?: string; "teacher_note"?: string; "created_by"?: string; "suggestion_history"?: Array<ReviewAISuggestionHistoryItem>; });

export type ReviewWorkspaceContext = { "exam_id": string; "submission_id": string; "answer_segment_id": string; "anonymous_code": string; "assessment_snapshot": ExamQuestionAssessmentSnapshot; "question": ReviewQuestion; "rubric": FrozenReviewRubric; "raw_answer": string; "ocr_text": string; "ai_suggestion": ReviewWorkspaceAISuggestion | null; "automation_result"?: ReviewAutomationResult; };

export type ReviewWorkspace = { "task": ReviewTask; "context": ReviewWorkspaceContext; "segment_image_url": string; "original_image_url"?: string; "segment_status": string; "segment_confidence"?: number; };

export type ReviewWorkspaceResponse = { "workspace": ReviewWorkspace; };

export type ReviewDraftResponse = { "draft": ReviewDraft | null; };

export type SaveReviewDraftRequest = { "score"?: number | null; "rubric_selections"?: Array<ReviewCommandRubricSelection> | null; "comments"?: string; "private_note"?: string; "student_feedback"?: string; "viewer_state"?: Record<string, unknown> | null; "expected_revision"?: number; "client_updated_at"?: string | null; };

export type SaveReviewDraftResponse = { "draft": ReviewDraft; };

export type ArbitrationTaskPage = { "arbitration_tasks": Array<ReviewCommandArbitrationTask>; "next_cursor": string; "has_more": boolean; };

export type EvidenceIssue = { "code": string; "message": string; };

export type EvidenceResult = { "passed": boolean; "failed": Array<EvidenceIssue>; "warnings": Array<EvidenceIssue>; "corrected_flags": Array<string>; "needs_human_review": boolean; };

export type EvidenceJob = { "id": string; "tenant_id": string; "job_type": "evidence_check"; "target_type": "ai_grade"; "target_id": string; "status": "passed" | "warning" | "failed"; "result": EvidenceResult; "needs_human_review": boolean; "created_by": string; "created_at": string; };

export type EvidenceJobResponse = { "job": EvidenceJob; };

export type ExamAutomationResults = { "items": Array<ScoringRunItem>; };

export type ReprocessSegmentScoreRequest = { "idempotency_key": string; "expected_plan_hash"?: string; };

export type TemplateOMRReference = { "source": "exam_paper"; "file_asset_id": string; "hash_sha256": string; "content_type": string; };

export type TemplateOMRProfile = { "mode": "manual_only" | "template_difference"; "version": "opencv-fill-v1" | "opencv-template-difference-bubble-v1"; "reference"?: TemplateOMRReference; };

export type EditableAnswerSheetLayout = (AnswerSheetTemplateLayout) & ({ "omr_profile"?: TemplateOMRProfile; });

export type EditableAnswerSheetTemplate = (AnswerSheetTemplate) & ({ "layout": EditableAnswerSheetLayout; });

export type EditableAnswerSheetTemplateList = { "templates": Array<EditableAnswerSheetTemplate>; };

export type EditableAnswerSheetTemplateResponse = { "template": EditableAnswerSheetTemplate; };

export type CreateAnswerSheetTemplateRequest = { "exam_paper_id": string; "name": string; "page_count": number; "layout": EditableAnswerSheetLayout; };

export type UpdateAnswerSheetTemplateRequest = { "name": string; "page_count": number; "layout": EditableAnswerSheetLayout; "expected_revision": number; };

export type OMRCalibrationListResponse = { "calibrations": Array<OMRCalibrationSession>; };

export type LabelOMRCalibrationCaseRequest = (Record<string, unknown>) & ({ "expected_options": Array<string>; } | { "expected_option": string; });

export type ApproveOMRCalibrationRequest = { "approval_note": string; };

export type EndOMRCalibrationRequest = { "reason": string; };

export type ManagedAPIProbeMode = "quick" | "text" | "structured" | "capability";

export type ManagedAPIProbeStatus = "untested" | "success" | "failed" | "temporary_unavailable";

export type ManagedAPICheckResult = { "ok": boolean; "code"?: string; "message"?: string; };

export type ManagedAPIProbeUsage = { "input_tokens": number; "cached_input_tokens": number; "output_tokens": number; "reasoning_tokens": number; "total_tokens": number; };

export type ManagedAPIProbeDiagnostic = { "finish_reason"?: string; "response_format"?: string; "content_length"?: number; "content_sha256"?: string; "content_preview"?: string; };

export type ManagedAPIConnectionDiagnostic = { "attempts"?: number; "dns_ms"?: number; "connect_ms"?: number; "tls_ms"?: number; "ttfb_ms"?: number; "failure_stage"?: "dns" | "connect" | "tls" | "ttfb" | "response" | "body" | "request"; };

export type ManagedAPIProbeResult = { "ok": boolean; "probe_mode": ManagedAPIProbeMode; "generated_request": boolean; "reused"?: boolean; "coalesced"?: boolean; "provider"?: string; "model"?: string; "status_code"?: number; "latency_ms": number; "message": string; "error_code"?: string; "credential_check": ManagedAPICheckResult; "model_check": ManagedAPICheckResult; "text_check": ManagedAPICheckResult; "capability_check": ManagedAPICheckResult; "usage": ManagedAPIProbeUsage; "diagnostic": ManagedAPIProbeDiagnostic; "connection_diagnostic": ManagedAPIConnectionDiagnostic; };

export type ManagedAPIProviderDefinition = { "key": string; "display_name": string; "base_url": string; "adapter_type": "openai_compatible" | "dashscope_native"; "region": string; };

export type ManagedModelAPIConfigDetail = (ManagedModelAPIConfig) & ({ "provider_key": string; "adapter_type": "openai_compatible" | "dashscope_native"; "modalities": Array<string> | null; "capability_profile": string; "pricing_policy": Record<string, unknown> | null; "data_policy": Record<string, unknown> | null; "context_policy": ManagedModelContextPolicy; "health_state": string; "status": "active" | "disabled"; "last_test_status": ManagedAPIProbeStatus; "last_test_message"?: string; "last_test_latency_ms"?: number; "last_tested_at"?: string; "last_successful_tested_at"?: string; "last_probe_mode"?: ManagedAPIProbeMode; "last_text_status": ManagedAPIProbeStatus; "last_text_message"?: string; "last_text_tested_at"?: string; "last_text_usage": ManagedAPIProbeUsage; "last_text_diagnostic": (ManagedAPIProbeDiagnostic) & (unknown); "last_capability_status": ManagedAPIProbeStatus; "last_capability_message"?: string; "last_capability_tested_at"?: string; "last_capability_probe_version"?: string; "last_capability_usage": ManagedAPIProbeUsage; "last_capability_diagnostic": (ManagedAPIProbeDiagnostic) & (unknown); "config_source": "auto" | "manual" | "imported"; "created_at": string; });

export type ResolveManagedModelAPIProviderInput = ({ "model_name"?: string; "provider"?: string; "base_url"?: string; }) & ({ "model_name": string; } | { "provider": string; });

export type AutoManagedModelAPIConfigInput = (AutoManagedModelAPIInput) & ({ "model_name": string; });

export type ManagedModelAPIConfigList = { "configs": Array<ManagedModelAPIConfigDetail>; };

export type ManagedModelAPICreated = { "config": ManagedModelAPIConfigDetail; "validation": ManagedAPIProbeResult; };

export type ResolvedManagedModelAPIProvider = { "provider": ManagedAPIProviderDefinition; "model_name": string; "registry_version": string; };

export type ManagedModelAPIValidation = { "provider": ManagedAPIProviderDefinition; "validation": ManagedAPIProbeResult; };

export type ManagedModelDiscoveryResult = { "provider": ManagedAPIProviderDefinition; "models": Array<string> | null; "latency_ms": number; };

export type ManagedModelAPIProbeResponse = { "result": ManagedAPIProbeResult; "config": ManagedModelAPIConfigDetail; };

export type ManagedModelAPIProviderUnknown = (ErrorResponse) & ({ "model_name": string; "providers": Array<ManagedAPIProviderDefinition>; });

export type ManagedModelAPIValidationFailure = (ErrorResponse) & ({ "validation": ManagedAPIProbeResult; });

export type ExamPaperAnswerKeyInput = { "standard_answer"?: unknown; "equivalent_answers"?: Array<unknown> | null; "tolerance"?: unknown; };

export type CreateExamQuestionRequest = { "parent_question_no"?: string | null; "subquestion_no"?: string | null; "options"?: Array<string> | null; "question_no": string; "question_type": "single_choice" | "multiple_choice" | "true_false" | "fill_blank" | "numeric" | "formula" | "short_answer" | "calculation" | "essay" | "discussion" | "coding"; "score": number; "stem"?: string | null; "knowledge_points"?: Array<string> | null; "answer_area"?: Record<string, unknown> | null; "sort_order"?: number | null; "answer_key"?: ExamPaperAnswerKeyInput | null; "exam_paper_id"?: string | null; };

export type UpdateExamQuestionRequest = { "parent_question_no"?: string | null; "subquestion_no"?: string | null; "options"?: Array<string> | null; "question_no"?: string | null; "question_type"?: "single_choice" | "multiple_choice" | "true_false" | "fill_blank" | "numeric" | "formula" | "short_answer" | "calculation" | "essay" | "discussion" | "coding" | null; "score"?: number | null; "stem"?: string | null; "knowledge_points"?: Array<string> | null; "answer_area"?: Record<string, unknown> | null; "sort_order"?: number | null; "answer_key"?: ExamPaperAnswerKeyInput | null; };

export type ExamPaperQuestion = { "id": string; "tenant_id": string; "exam_id": string; "exam_paper_id"?: string; "question_no": string; "question_type": string; "score": number; "score_source"?: "human" | "preset" | "material" | "missing"; "stem"?: string; "options": Array<string> | null; "parent_question_no"?: string; "subquestion_no"?: string; "knowledge_points": Array<string> | null; "answer_area"?: Record<string, unknown>; "sort_order": number; "status": string; "assessment_archetype"?: string; "paper_import_id"?: string; "paper_import_candidate_id"?: string; "paper_import_source_refs"?: Array<PaperImportSourceRef>; "source_type"?: string; "source_bank_item_id"?: string; "source_bank_item_version_id"?: string; "source_content_hash"?: string; "bank_content"?: Record<string, unknown>; "answer_key"?: QuestionMathRubricDraftAnswerKey; "solution"?: QuestionMathRubricDraftSolution; "rubric"?: QuestionMathRubricDraftRubric; "reference_materials"?: ReferenceMaterialBinding; };

export type ExamPaperQuestionListResponse = { "questions": Array<ExamPaperQuestion>; };

export type ExamPaperQuestionResponse = { "question": ExamPaperQuestion; };

export type DeleteExamQuestionResponse = { "status": "deleted"; };

export type CreateExamQuestionRubricRequest = { "status"?: "" | "draft" | "pending_review" | "approved" | "locked" | null; "max_score"?: number | null; "points"?: Array<PaperImportRubricPoint> | null; "deductions"?: Array<unknown> | null; "examples"?: Array<unknown> | null; };

export type ExamPaperRubricResponse = { "rubric": QuestionMathRubricDraftRubric; };

export type CreateSubmissionRequest = { "student_id"?: string; "candidate_no"?: string; "source_type": "scanner_upload" | "image_upload" | "pdf_upload" | "mobile_capture" | "lms_import" | "manual_import"; "expected_page_count"?: number; };

export type AddSubmissionPageRequest = { "file_asset_id": string; "page_no": number; };

export type UpdateSubmissionStatusRequest = { "status": "pages_uploaded" | "ready_for_ocr" | "rejected"; "expected_revision": number; };

export type CreateSubmissionOcrTaskRequest = { "engine"?: string; "engine_version"?: string; "min_confidence"?: number; "idempotency_key"?: string; };

export type SubmissionOcrTaskResponse = { "task": SubmissionOcrTask; };

export type CaptureStudentCandidate = { "id": string; "student_no": string; "name": string; "class_id": string; "class_name": string; };

export type CaptureMatchingIdentity = { "id": string; "student_id"?: string; "candidate_no"?: string; "identity_status": "unassigned" | "matched" | "unknown" | "conflict"; "identity_revision": number; };

export type CaptureMatchingSubmission = (CaptureMatchingIdentity) & ({ "identity_evidence": Record<string, unknown>; "pages": Array<CaptureBatchPage>; });

export type CaptureMatchingSubmissionSummary = (CaptureMatchingIdentity) & ({ "student_name"?: string; "student_no"?: string; "student_class_name"?: string; "page_count": number; });

export type CaptureMatchingQueue = { "batch_id": string; "exam_id": string; "submissions": Array<CaptureMatchingSubmission>; "candidates": Array<CaptureStudentCandidate>; };

export type CaptureMatchingSubmissionPage = { "view": "submissions"; "batch_id": string; "exam_id": string; "submissions": Array<CaptureMatchingSubmissionSummary>; "has_more": boolean; "next_cursor": string; };

export type CaptureMatchingCandidatePage = { "view": "candidates"; "batch_id": string; "exam_id": string; "candidates": Array<CaptureStudentCandidate>; "has_more": boolean; "next_cursor": string; };

export type CaptureMatchingQueueResponse = CaptureMatchingSubmissionPage | CaptureMatchingCandidatePage | CaptureMatchingQueue;

export type CaptureStudentMatchRequest = { "student_id": string; "revision": number; "reason"?: string; };

export type CaptureStudentUnknownRequest = { "revision": number; "reason": string; };

export type CaptureStudentMatchResponse = { "submission": (CaptureMatchingIdentity) & ({ "identity_evidence": Record<string, unknown>; "pages": null; }); };

export type CaptureSubmissionSplitRequest = { "submission_id": string; "page_ids": Array<string>; "reason": string; };

export type CaptureSubmissionsMergeRequest = { "target_submission_id": string; "source_submission_id": string; "reason": string; };

export type CaptureSubmissionSplitChanges = { "view": "changes"; "batch_id": string; "exam_id": string; "submissions": Array<CaptureMatchingSubmission>; "candidates": Array<CaptureStudentCandidate>; };

export type CaptureSubmissionsMergeChanges = { "view": "changes"; "batch_id": string; "exam_id": string; "submissions": Array<CaptureMatchingSubmission>; "candidates": Array<CaptureStudentCandidate>; "removed_submission_id": string; };

export type LegacyAppealCloseRequest = { "reason": string; "expected_revision": number; };

export type ScoreGradeQualityReport = (ScoreCommandQualityReport) & ({ "issues": Array<ScoreCommandQualityIssue>; });

export type ScoreFinalizeResult = { "status": "pending_confirmation"; "created_finals": number; "submission_grades": Array<ScoreCommandSubmissionGrade>; "quality": ScoreGradeQualityReport; "available_statuses": Array<"calculating" | "pending_confirmation" | "confirmed" | "pending_publish" | "published" | "locked">; };

export type ScoreGradePage = { "grades": Array<ScoreCommandSubmissionGrade>; "total": number; "filtered_total": number; "all_locked": boolean; "next_cursor": string; "has_more": boolean; };

export type ScoreGradeQualityCheckResult = { "stage": "confirmation" | "publish"; "can_publish": boolean; "quality": ScoreGradeQualityReport; };

export type CreateOrganizationTenantRequest = { "name": string; "code": string; "admin_username": string; "admin_display_name": string; "admin_password": string; "status"?: string; };

export type OrganizationTenantResponse = { "tenant": OrganizationTenant; };

export type UpdateOrganizationTenantStatusRequest = { "status": string; };

export type CreateOrganizationSchoolRequest = { "name": string; "code": string; "status"?: string; };

export type OrganizationSchoolResponse = { "school": OrganizationSchool; };

export type OrganizationStudentImportError = { "row": number; "message": string; };

export type OrganizationStudentImportResult = { "created": number; "skipped": number; "committed": boolean; "errors": Array<OrganizationStudentImportError>; };

export type OrganizationStudentImportResponse = { "result": OrganizationStudentImportResult; };

export type DeviceSession = { "id": string; "session_type": "standard" | "remembered_device" | "public_device" | "desktop_device" | "service"; "device_name": string; "created_at": string; "last_seen_at": string; "expires_at": string; "current": boolean; };

export type DeviceSessionListResponse = { "sessions": Array<DeviceSession>; };

export type RevokeSessionResponse = { "status": "revoked"; };

export type LogoutAllResponse = { "status": "logged_out_all"; "revoked_count": number; };

export type AssignableRole = { "code": string; "name": string; "scope_type": string; "description"?: string; };

export type AssignableRoleListResponse = { "roles": Array<AssignableRole>; };

export type OrganizationTenant = { "id": string; "name": string; "code": string; "status": string; };

export type OrganizationTenantPage = { "tenants": Array<OrganizationTenant>; "next_cursor": string; "has_more": boolean; };

export type OrganizationSchool = { "id": string; "tenant_id": string; "name": string; "code": string; "education_stages": Array<"junior" | "senior"> | null; "status": string; "current_academic_year_start": number; };

export type OrganizationSchoolListResponse = { "schools": Array<OrganizationSchool>; };

export type OrganizationAcademicYear = { "id": string; "tenant_id": string; "school_id": string; "name": string; "start_year": number; "end_year": number; "starts_at": string; "ends_at": string; "is_current": boolean; "status": string; };

export type OrganizationAcademicYearListResponse = { "academic_years": Array<OrganizationAcademicYear>; };

export type OrganizationGradeCohort = { "id": string; "tenant_id": string; "school_id": string; "education_stage": "junior" | "senior"; "entry_year": number; "expected_graduation_year": number; "name": string; "status": string; };

export type OrganizationGradeCohortListResponse = { "grade_cohorts": Array<OrganizationGradeCohort>; };

export type OrganizationStudentEnrollmentListResponse = { "enrollments": Array<OrganizationStudentEnrollment>; };

export type OcrAvailability = { "generated_at": string; "worker": SystemWorkerServiceStatus; };

export type AIGradingStatusResponse = { "ai_grading": AIGradingRuntimeStatus; };

export type AIGradingRuntimeStatus = { "enabled": boolean; "available": boolean; "mode": "disabled" | "mock" | "real" | "custom"; "error_code"?: string; "model_version"?: string; "prompt_version"?: string; };

export type SingleExamStatusRequest = { "status": "draft" | "configured" | "ready" | "collecting" | "grading" | "reviewing" | "finalized" | "published" | "archived"; "expected_revision": number; };

export type ManagedModelContextPolicy = { "context_window_tokens"?: (number) & (0 | unknown); "max_input_tokens"?: (number) & (0 | unknown); "max_output_tokens"?: (number) & (0 | unknown); "tokenizer"?: "utf8_bytes" | "cl100k_base" | "o200k_base"; };

export type SchoolConversationContextBudget = { "phase": string; "estimated_input_tokens": number; "actual_input_tokens"?: number; "input_budget_tokens": number; "max_output_tokens": number; "context_window_tokens": number; "dropped_messages": number; "estimation_method": string; "memory_used": boolean; "memory_omitted": boolean; "accepted": boolean; };

export type SchoolConversationGenerationMetrics = { "model_config_id"?: string; "output_tokens": number; "duration_ms": number; "tokens_per_second": number; };

export type SchoolConversationMemory = { "version": 2; "entries": Array<SchoolConversationMemoryEntry>; };

export type SchoolConversationMemoryEntry = { "source_id": string; "order": number; "content": string; "pinned"?: boolean; };

export type CreateManagedModelAPIInput = { "tenant_id": string; "provider_key": string; "display_name": string; "adapter_type": "openai_compatible" | "dashscope_native"; "base_url": string; "model_name": string; "model_version": string; "region"?: string; "api_key": string; "status"?: "active" | "disabled"; "is_default"?: boolean; "context_policy"?: ManagedModelContextPolicy; };

export type AutoManagedModelAPIInput = ({ "tenant_id": string; "api_key"?: string; "credential_source_id"?: string; "model_name"?: string; "provider"?: string; "base_url"?: string; "context_policy"?: ManagedModelContextPolicy; }) & ({ "api_key": string; } | { "credential_source_id": string; });

export type ScoreRosterEntry = { "key": string; "student_id"?: string; "student_no"?: string; "student_name"?: string; "class_id"?: string; "class_name"?: string; "submission_id"?: string; "candidate_no"?: string; "status": "graded" | "submitted" | "absent" | "unmatched" | "missing_pages"; "resolution_code": string; "expected_page_count": number; "actual_page_count": number; "total_score"?: number; "max_score"?: number; "attendance_reason"?: string; "marked_by"?: string; "marked_at"?: string; };

export type ScoreRosterSummary = { "expected": number; "received": number; "graded": number; "absent": number; "unresolved": number; "missing_pages": number; "unidentified": number; };

export type ReportEmptyState = { "empty": boolean; "reason"?: string; };

export type ReportMetric = { "available": boolean; "value": number; "numerator"?: number; "denominator"?: number; "reason"?: string; };

export type ScoreDistributionBucket = { "label": string; "min": number; "max": number; "count": number; };

export type ScoreStats = { "count": number; "average": number; "highest": number; "lowest": number; "median": number; "stddev": number; "pass_rate": number; "excellent_rate": number; "distribution": Array<ScoreDistributionBucket> | null; };

export type ClassComparison = { "class_id": string; "class_name": string; "student_count": number; "average": number; "median": number; "pass_rate": number; "excellent_rate": number; };

export type OptionCount = { "option": string; "count": number; };

export type ErrorClue = { "source": string; "text": string; "question_id"?: string; "question_no"?: string; "count"?: number; };

export type KnowledgeMastery = { "knowledge_point": string; "score": number; "max_score": number; "mastery_rate": number; "question_count": number; };

export type QuestionWeakness = { "question_id": string; "question_no": string; "wrong_count": number; "score_rate": number; };

export type QuestionAnalysis = { "question_id": string; "question_no": string; "question_type": string; "max_score": number; "average_score": number; "score_rate": number; "correct_rate": number; "difficulty": number; "discrimination": number; "knowledge_points": Array<string> | null; "option_distribution"?: Array<OptionCount>; "option_empty"?: ReportEmptyState; "frequent_errors"?: Array<ErrorClue>; };

export type OverviewReport = { "exam_id": string; "student_count": number; "published_count": number; "stats": ScoreStats; "class_comparisons": Array<ClassComparison> | null; "question_score_rates": Array<QuestionAnalysis> | null; "empty"?: ReportEmptyState; };

export type ClassReport = { "class_id": string; "class_name": string; "student_count": number; "stats": ScoreStats; "frequent_wrong_questions": Array<QuestionWeakness>; "weak_knowledge_points": Array<KnowledgeMastery>; };

export type GradingQualityReport = { "exam_id": string; "total_segments": number; "ai_grade_count": number; "ai_accepted_count": number; "ai_adoption_rate": ReportMetric; "human_comparable_count": number; "human_modified_count": number; "human_modification_rate": ReportMetric; "double_mark_session_count": number; "average_double_mark_diff": ReportMetric; "max_double_mark_diff": ReportMetric; "arbitration_count": number; "ocr_task_count": number; "ocr_failed_count": number; "ocr_failure_rate": ReportMetric; "low_confidence_review_count": number; };

export type ReportOverviewResponse = { "overview": OverviewReport; };

export type ReportClassListResponse = { "classes": Array<ClassReport>; };

export type ReportQuestionListResponse = { "questions": Array<QuestionAnalysis>; };

export type ReportGradingQualityResponse = { "grading_quality": GradingQualityReport; };

export type ScoreRosterReport = { "entries": Array<ScoreRosterEntry>; "summary": ScoreRosterSummary; };

export type ScoreRosterResponse = { "roster": ScoreRosterReport; };

export type DashboardScope = { "tenant_id": string; "school_id"?: string; };

export type DashboardStatistics = { "active_exam_count": number; "collecting_exam_count": number; "pending_review_question_count": number; "pending_review_submission_count": number; "pending_arbitration_count": number; "pending_arbitration_submission_count": number; "failed_submission_count": number; "unmatched_submission_count": number; "quality_issue_submission_count": number; "finalized_exam_count": number; "preparing_exam_count"?: number; "grading_exam_count"?: number; };

export type DashboardOrganizationStatistics = { "active_student_count": number; "grade_count": number; "class_count": number; "teacher_count": number; "grader_count": number; "empty_class_count": number; "unassigned_teacher_count": number; };

export type DashboardBlockingIssue = { "code": string; "label": string; "count": number; "unit": string; "impact": string; "action": string; "drilldown_path": string; };

export type DashboardActiveExam = { "id": string; "name": string; "subject": string; "status": string; "submission_count": number; "failed_count": number; "quality_issue_count": number; "unmatched_count": number; "created_at": string; "pending_arbitration_count"?: number; "review_task_count"?: number; "review_done_count"?: number; "roster_count"?: number | null; "roster_submitted_count"?: number | null; };

export type DashboardRecentActivity = { "id": string; "action": string; "target_type": string; "target_id"?: string; "title"?: string; "summary"?: string; "severity"?: string; "reason"?: string; "created_at": string; "drilldown_path"?: string; };

export type DashboardReviewTeacher = { "user_id": string; "username": string; "display_name": string; "teaching_subjects": Array<SubjectCode>; "assigned_count": number; "in_progress_count": number; "returned_count": number; "submitted_count": number; "remaining_count": number; "is_online": boolean; "last_active_at"?: string; };

export type DashboardReviewTeacherSummary = { "teacher_count": number; "online_count": number; "online_window_seconds": number; "task_counting_note": string; "online_note": string; };

export type DashboardSummary = { "scope": DashboardScope; "updated_at": string; "organization_statistics": DashboardOrganizationStatistics; "statistics": DashboardStatistics; "blocking_issues": Array<DashboardBlockingIssue>; "active_exams": Array<DashboardActiveExam>; "recent_activities": Array<DashboardRecentActivity>; "warnings": Array<string>; "review_teachers": Array<DashboardReviewTeacher>; "review_teacher_summary": DashboardReviewTeacherSummary; "grading_progress"?: DashboardGradingProgress | null; "appeal_statistics"?: DashboardAppealStatistics; };

export type DashboardGradingProgress = { "window_seconds": number; "questions": Array<DashboardGradingQuestionProgress>; };

export type DashboardGradingQuestionProgress = { "exam_id": string; "question_id": string; "question_no": string; "task_count": number; "done_count": number; "remaining_count": number; "recent_done_count": number; };

export type DashboardAppealStatistics = { "pending_assignment_count": number; "pending_decision_count": number; };

export type GradingAIRoleSelectionInput = { "model_config_id"?: string | ""; "strength_rank"?: number; };

export type GradingAIRoleSelection = { "model_config_id": string | ""; "strength_rank": number; };

export type GradingAIDecisionConfigInput = { "primary_allowed_diff_points"?: number | null; "teacher_allowed_diff_points"?: number | null; "aggregation_version": "dual-conditional-arbiter-v1"; "rounding": "ceil_final"; };

export type GradingAIDecisionConfig = { "primary_allowed_diff_points": number | null; "teacher_allowed_diff_points": number | null; "aggregation_version": "dual-conditional-arbiter-v1"; "rounding": "ceil_final"; };

export type GradingAIPlanInput = { "expected_revision": string | "absent"; "fallback_model_config_id"?: string | ""; "roles"?: { "primary_a"?: GradingAIRoleSelectionInput; "primary_b"?: GradingAIRoleSelectionInput; "arbiter"?: GradingAIRoleSelectionInput; } | null; "decision_config": GradingAIDecisionConfigInput; };

export type GradingAIModel = { "model_config_id": string; "display_name": string; "provider_key": string; "adapter_type": string; "model_name": string; "model_version": string; "config_revision": string; "binding_revision": string | "absent"; "strength_rank"?: number; "vision_probe_status"?: string; "vision_probe_reason"?: string; };

export type GradingAIPlan = { "version": 1; "revision": string | "absent"; "fallback_model_config_id": string | ""; "roles": { "primary_a"?: GradingAIRoleSelection; "primary_b"?: GradingAIRoleSelection; "arbiter"?: GradingAIRoleSelection; }; "decision_config": GradingAIDecisionConfig; "effective_mode": "single" | "dual" | "dual_conditional_arbiter" | "unconfigured"; "reason_codes": Array<string>; "resolved_roles": { "primary_a"?: GradingAIModel; "primary_b"?: GradingAIModel; "arbiter"?: GradingAIModel; }; "single_model"?: GradingAIModel; "independent_model_count": number; "confirmed_by"?: string; "confirmed_at"?: string; };

export type GradingAIPlanDetail = { "plan": GradingAIPlan; "available_models": Array<GradingAIModel>; "can_configure": boolean; };

export type ProbeGradingAIModelRequest = { "model_config_id": string; "request_id": string; "expected_config_revision"?: string; "expected_binding_revision"?: string; };

export type GradingVisionProbe = { "model_config_id": string; "vision_probe_status": string; "vision_probe_reason": string; "cache_hit": boolean; };

export type QuestionMathRubricDraftRequest = { "expected_question": QuestionMathRubricDraftExpectedQuestion; "solution_segments"?: Array<QuestionRubricSolutionSegment> | null; };

export type QuestionRubricSolutionSegment = { "spans": Array<QuestionRubricSolutionSpan>; };

export type QuestionRubricSolutionSpan = { "source_id": string; "start": number; "end": number; };

export type QuestionRubricDraftEvidenceRequirement = { "type": string; "target"?: string; "minimum"?: number; "children"?: Array<QuestionRubricDraftEvidenceRequirement> | null; };

export type QuestionRubricDraftPoint = { "id": string; "description": string; "score": number; "required": boolean; "evidence_requirements"?: Array<QuestionRubricDraftEvidenceRequirement> | null; };

export type TaskMaterialQuestion = ({ "id": string; "exam_id": string; "question_no": string; "question_type": string; "score": number; "stem"?: string; "knowledge_points"?: Array<string>; "options"?: Array<string>; "answer_key"?: ReviewFrozenAnswerKey; "solution"?: ReviewFrozenSolution; "rubric"?: FrozenReviewRubric; } & Record<string, unknown>);

export type RegradeReviewContext = { "item": RegradeItem; "context": RegradeGraderContext; };

export type RegradeReviewContextResponse = { "regrade_review_context": RegradeReviewContext; };

export type AnswerGroupMemberContext = { "group_id": string; "member": AnswerGroupMember; "expected_revision": number; "question": TaskMaterialQuestion; "answer_text": string; "segment_image_url": string; "manual_review"?: { "task_id": string; "status": string; "assigned": boolean; }; };

export type AnswerGroupMemberContextResponse = { "member_context": AnswerGroupMemberContext; };

export type WorkflowActor = { "id": string; "username": string; "display_name": string; };

export type WorkflowActorsResponse = { "actors": Array<WorkflowActor>; };

export type ProcessingExceptionContext = { "exception": ProcessingException; "submission_id": string; "candidate_no": string; "page_no": number; "capture_batch_id"?: string; "capture_page_id"?: string; "image_url": string; };

export type ProcessingExceptionContextResponse = { "exception_context": ProcessingExceptionContext; };

export type CaptureObjectTarget = { "batch_id": string; "submission_id": string; "page_id": string; "candidate_no": string; };

export type CaptureObjectTargetsResponse = { "targets": Array<CaptureObjectTarget>; };

export type SchoolAssistantIntent = "exam_progress" | "publish_diagnosis";

export type SchoolAssistantResultStatus = "completed" | "partial" | "needs_clarification" | "failed" | "cancelled";

export type SchoolAssistantContextHint = { "exam_id"?: string; "class_ids"?: Array<string>; "origin_module"?: string; "origin_section"?: string; "revision"?: number; "release_channel"?: "student_portal"; };

export type SchoolAssistantQueryRequest = { "request_id": string; "question": string; "preset_intent": SchoolAssistantIntent; "context_hint": SchoolAssistantContextHint; "previous_scope_hint"?: SchoolAssistantContextHint; };

export type SchoolAssistantCapability = { "intent": SchoolAssistantIntent; "label": string; "available": boolean; "required_permission": string; "reason"?: string; };

export type SchoolAssistantCapabilities = { "mode": "school_business"; "model_required": false; "intents": Array<SchoolAssistantCapability>; "web_search"?: { "available": boolean; "message": string; }; };

export type SchoolConversationContext = { "exam_id"?: string; "origin_module"?: string; "origin_section"?: string; };

export type SchoolConversationRequest = ({ "messages": Array<ManagedChatMessage>; "context"?: SchoolConversationContext; "model_config_id"?: string; "web_search"?: boolean; "memory"?: SchoolConversationMemory; }) & (unknown);

export type SchoolConversationEvent = { "type": "model"; "request_id": string; "seq": number; "model": ManagedChatModelStatus; } | { "type": "progress"; "request_id": string; "seq": number; "phase": "understanding" | "searching" | "reading" | "reviewing" | "answering"; } | { "type": "tool_started"; "request_id": string; "seq": number; "call_id": string; "tool_name": string; "label": string; } | { "type": "tool_finished"; "request_id": string; "seq": number; "call_id": string; "tool_name": string; "label": string; "status": "completed" | "failed"; "message"?: string; } | { "type": "delta"; "request_id": string; "seq": number; "channel": "content" | "reasoning"; "delta": string; } | { "type": "sources"; "request_id": string; "seq": number; "sources": Array<SchoolAssistantSource>; "actions": Array<SchoolAssistantAction>; "scope"?: SchoolAssistantScope; } | { "type": "done"; "request_id": string; "seq": number; "completion": ManagedChatCompletion; "generation_metrics"?: SchoolConversationGenerationMetrics; } | { "type": "error"; "request_id": string; "seq": number; "code": string; "message": string; } | { "type": "context"; "request_id": string; "seq": number; "context_budget": SchoolConversationContextBudget; };

export type SchoolAssistantScope = { "exam_id"?: string; "exam_name"?: string; "subject"?: string; "class_ids": Array<string>; "release_channel"?: "student_portal"; "data_basis": "workspace_live" | "exam_live"; "scope_label": string; };

export type SchoolAssistantSource = { "id": string; "kind": "workspace" | "release_gate" | "current_release" | "exam_search" | "web"; "status": "available" | "partial" | "empty" | "unavailable" | "forbidden"; "label": string; "read_at": string; "revision"?: string; "release_id"?: string; "release_version"?: number; "consistency": "source_local"; "scope_label": string; "note"?: string; "url"?: string; "excerpt"?: string; "site_name"?: string; };

export type SchoolAssistantFact = { "id": string; "source_id": string; "metric_key": string; "label": string; "available": boolean; "value": number | null; "unit": "count"; "definition_id": string; "reason"?: string; };

export type SchoolAssistantIssue = { "code": string; "label": string; "message": string; "severity": "blocker" | "warning" | "info"; "count"?: number; "unit"?: string; "source_id": string; "action_id"?: string; };

export type SchoolAssistantBlock = { "type": "summary" | "issues" | "notice" | "table"; "title"?: string; "text"?: string; "rows"?: Array<SchoolAssistantIssue>; };

export type SchoolAssistantNavigationTarget = { "kind": "exam_section"; "exam_id": string; "section": string; };

export type SchoolAssistantAction = { "id": string; "label": string; "target": SchoolAssistantNavigationTarget; };

export type SchoolAssistantResult = { "request_id": string; "intent": SchoolAssistantIntent; "status": SchoolAssistantResultStatus; "scope": SchoolAssistantScope; "facts": Array<SchoolAssistantFact>; "blocks": Array<SchoolAssistantBlock>; "sources": Array<SchoolAssistantSource>; "actions": Array<SchoolAssistantAction>; "limitations": Array<string>; };

export type SchoolAssistantEvent = { "type": "scope_resolved"; "request_id": string; "seq": number; "scope": SchoolAssistantScope; } | { "type": "source_started"; "request_id": string; "seq": number; "source_id": string; "label": string; } | { "type": "source_finished"; "request_id": string; "seq": number; "source": SchoolAssistantSource; "duration_ms"?: number; } | { "type": "result"; "request_id": string; "seq": number; "result": SchoolAssistantResult; } | { "type": "done"; "request_id": string; "seq": number; "status": SchoolAssistantResultStatus; "duration_ms"?: number; } | { "type": "error"; "request_id": string; "seq": number; "code": string; "message": string; "retryable"?: boolean; };

export type PaperStructureChange = { "question_no": string; "question_id"?: string; "previous_type"?: string; "question_type"?: string; "reason"?: string; "action": "add" | "remove" | "update" | "keep" | "conflict"; "previous_score"?: number; "score"?: number; };

export type PaperStructurePreview = { "import_id": string; "preview_hash": string; "generation": number; "current_count": number; "recognized_count": number; "expected_total": number; "recognized_total": number; "missing_scores": Array<string>; "blocked_reasons": Array<string>; "changes": Array<PaperStructureChange>; "paper_detected": boolean; "confirmed": boolean; };

export type AdoptPaperStructureRequest = { "expected_generation": number; "preview_hash": string; "complete_paper_confirmed": boolean; };

export type FillPaperImportContentRequest = { "expected_generation": number; };

export type PaperImportContentResult = { "filled_questions": Array<string>; "missing_answers": Array<string>; "skipped": Array<{ "question_no": string; "reason": string; }>; };

export type RecordSegmentAnswerInput = { "answer_text"?: string; "answer_payload"?: Record<string, unknown>; "source"?: "manual_entry" | "ocr_text" | "imported_answer"; "confidence"?: number; };

export type SegmentAnswer = { "id": string; "tenant_id": string; "answer_segment_id": string; "answer_text": string; "answer_payload": Record<string, unknown>; "source": string; "confidence"?: number; "recorded_by": string; "created_at": string; };

export type ObjectiveGrade = { "id": string; "tenant_id": string; "answer_segment_id": string; "question_id": string; "question_no": string; "question_type": string; "answer_version": string; "grader_type": string; "rule_version": string; "suggested_score": number; "max_score": number; "confidence": number; "matched_points": Array<ObjectiveGradePoint>; "missing_points": Array<ObjectiveGradePoint>; "evidence": Array<ObjectiveGradeEvidence>; "risk_flags": Array<string>; "needs_human_review": boolean; "auto_pass": boolean; "mock": boolean; "raw_output": Record<string, unknown>; "created_by": string; "created_at": string; };

export type ObjectiveGradePoint = { "code": string; "label": string; "score": number; "evidence_ids"?: Array<string>; "reason"?: string; };

export type ObjectiveGradeEvidence = { "type": string; "evidence_id"?: string; "rubric_point_id"?: string; "answer_segment_id"?: string; "answer_text"?: string; "standard_answer"?: string; "rule"?: string; "location"?: string; "confidence"?: number; "bbox"?: Array<number>; };

export type ScoringRule = { "id": string; "tenant_id": string; "exam_id": string; "question_id": string; "version": number; "rule_type": string; "config": Record<string, unknown>; "status": "draft" | "published" | "retired"; "revision": number; "content_hash": string; "created_by": string; "published_by"?: string; "published_at"?: string; "created_at": string; "updated_at": string; };

export type PlatformSchoolAdministrator = { "id"?: string; "display_name"?: string; "username"?: string; "admin_count": number; "last_login_at"?: string; };

export type PlatformSchoolMemberCounts = { "accounts": number; "active_accounts": number; "administrators": number; "teachers": number; "graders": number; "students": number; "classes": number; };

export type PlatformSchoolUsageSummary = { "input_tokens": number; "output_tokens": number; "cached_input_tokens": number; "reasoning_tokens": number; "total_tokens": number; "requests": number; "arbitration_requests": number; "estimated_cost_microusd": number; "window_days": number; };

export type PlatformSchoolModelHealth = { "status": "healthy" | "warning" | "unconfigured"; "config_id"?: string; "config_status"?: string; "display_name"?: string; "provider_key"?: string; "model_name"?: string; "credential_hint"?: string; "connection_status"?: string; "connection_message"?: string; "text_status"?: string; "text_message"?: string; "last_text_tested_at"?: string; "capability_status"?: string; "capability_version"?: string; "capability_message"?: string; "latency_ms"?: number; "last_tested_at"?: string; "last_capability_tested_at"?: string; };

export type PlatformSchoolSummary = { "tenant_id": string; "school_id": string; "name": string; "code": string; "status": "active" | "disabled"; "created_at": string; "last_activity_at"?: string; "administrator": PlatformSchoolAdministrator; "members": PlatformSchoolMemberCounts; "usage": PlatformSchoolUsageSummary; "model_health": PlatformSchoolModelHealth; "exam_count": number; "attention_reasons": Array<string>; };

export type PlatformSchoolListResponse = { "schools": Array<PlatformSchoolSummary>; "summary": { "total": number; "active": number; "disabled": number; }; "next_cursor": string; "has_more": boolean; };

export type PlatformSchoolResponse = { "school": PlatformSchoolSummary; };

export type PlatformSchoolMember = { "id": string; "username": string; "display_name": string; "phone_masked"?: string; "employee_no"?: string; "status": string; "roles": Array<string>; "school_id"?: string; "created_at": string; "activated_at"?: string; "last_login_at"?: string; "activation_expires_at"?: string; };

export type PlatformSchoolMembersResponse = { "members": Array<PlatformSchoolMember>; "summary": { "total": number; "active": number; "disabled": number; "admins": number; "teachers": number; "graders": number; "invited"?: number; "unknown"?: number; }; };

export type PlatformSchoolUsageResponse = { "summary": PlatformSchoolUsageSummary; "trend": Array<{ "date": string; "total_tokens": number; "input_tokens": number; "output_tokens": number; "requests": number; }>; "by_feature": Array<PlatformSchoolUsageBreakdown>; "by_model": Array<PlatformSchoolUsageBreakdown>; "start_date": string; "end_date": string; };

export type PlatformSchoolUsageBreakdown = { "key": string; "label": string; "total_tokens": number; "requests": number; "share": number; "estimated_cost_microusd": number; };

export type PlatformSchoolModelHealthResponse = { "default_model": PlatformSchoolModelHealth; "roles": Array<{ "agent_role": "primary_a" | "primary_b" | "arbiter"; "model_name": string; "provider_key": string; "status": string; }>; };

export type PlatformSchoolActivityResponse = { "activities": Array<{ "id": string; "event_type": string; "severity": string; "title": string; "summary": string; "actor_name"?: string; "happened_at": string; }>; "security": { "active_admins": number; "active_sessions": number; "last_login_at"?: string; }; };

export type DocumentModelSelection = { "revision": string; "mode": "follow_chat" | "model"; "model_config_id"?: string; "updated_at"?: string; };

export type DocumentModelSelectionInput = { "tenant_id": string; "expected_revision": string; "mode": "follow_chat" | "model"; "model_config_id"?: string; };

export type ModelApplications = { "document_selection": DocumentModelSelection; "grading_model_ids": Array<string>; "grading_uses": Array<{ "model_config_id": string; "education_stage": "junior" | "senior"; "subject_code": string; "archetype_code": string; "agent_role": "primary_a" | "primary_b" | "arbiter"; }>; "answer_sheet_selection"?: AnswerSheetModelSelection; "grading_selection"?: AnswerSheetModelSelection; };

export type PanelModelRoleBindingInput = { "tenant_id": string; "education_stage": "junior" | "senior"; "subject_code": "chinese" | "mathematics" | "english" | "physics" | "chemistry" | "biology" | "history" | "geography" | "ethics_politics"; "archetype_code": string; "agent_role": "primary_a" | "primary_b" | "arbiter"; "managed_model_api_config_id": string; "prompt_version": string; "strength_rank": number; "status": "active" | "disabled"; "expected_revision": string; };

export type PanelModelRoleBinding = { "id": string; "tenant_id": string; "education_stage": "junior" | "senior"; "subject_code": "chinese" | "mathematics" | "english" | "physics" | "chemistry" | "biology" | "history" | "geography" | "ethics_politics"; "archetype_code": string; "agent_role": "primary_a" | "primary_b" | "arbiter"; "managed_model_api_config_id": string; "prompt_version": string; "strength_rank": number; "status": "active" | "disabled"; "created_by": string; "created_at": string; "updated_at": string; "revision": string; };

export type PanelModelRoleBindingList = { "bindings": Array<PanelModelRoleBinding>; };

export type PanelModelRoleBindingResponse = { "binding": PanelModelRoleBinding; };

export type ManagedChatAttachment = { "name": string; "media_type": string; "content": string; "size": number; };

export type ManagedChatMessage = { "role": "user" | "assistant"; "content": string; "reasoning_content"?: string; "attachments"?: Array<ManagedChatAttachment>; };

export type ManagedChatRequest = { "messages": Array<ManagedChatMessage>; "model_config_id"?: string; };

export type ManagedChatModelStatus = { "available": boolean; "display_name"?: string; "model_name"?: string; "provider_key"?: string; "context_window_tokens"?: number; "message": string; "id"?: string; };

export type ManagedChatModelResponse = { "model": ManagedChatModelStatus; "models"?: Array<ManagedChatModelStatus>; };

export type ManagedChatUsage = { "input_tokens": number; "cached_input_tokens": number; "output_tokens": number; "reasoning_tokens": number; "total_tokens": number; };

export type ManagedChatCompletion = { "message": ManagedChatMessage; "model_name": string; "display_name": string; "provider_key": string; "finish_reason"?: string; "usage": ManagedChatUsage; };

export type ManagedChatCompletionResponse = { "completion": ManagedChatCompletion; };

export type OnboardingNextAction = { "code": string; "path": string; };

export type OnboardingCheck = { "key": string; "state": "ready" | "action_required" | "warning" | "optional" | "unavailable"; "severity": "blocking" | "recommended" | "optional"; "title": string; "description"?: string; "action_code"?: string; "action_path"?: string; "metadata"?: Record<string, unknown>; };

export type OnboardingReadiness = { "scope": "platform" | "school"; "ready_for_use": boolean; "completed_count": number; "total_required": number; "checks": Array<OnboardingCheck>; "next_action"?: OnboardingNextAction; };

export type OrganizationScope = { "tenant_wide": boolean; "school_ids": Array<string>; "grade_ids": Array<string>; "class_ids": Array<string>; };

export type AuthUser = { "id": string; "tenant_id": string; "tenant_code": string; "username": string; "display_name": string; "status": string; "roles": Array<string>; "permissions": Array<string>; "data_scope": Record<string, unknown>; "organization_scope"?: OrganizationScope; "current_session_type"?: "standard" | "remembered_device" | "public_device" | "desktop_device" | "service"; "must_change_password"?: boolean; };

export type AuthLoginRequest = { "tenant_code"?: string; "tenant_hint"?: string; "username"?: string; "identifier"?: string; "password": string; "remember_device"?: boolean; "public_device"?: boolean; "device_name"?: string; "client_type"?: "desktop" | "service"; };

export type AuthLoginResponse = { "expires_at": string; "user": AuthUser; };

export type WechatLoginStartRequest = { "tenant_code"?: string; "tenant_hint"?: string; "remember_device"?: boolean; "public_device"?: boolean; };

export type WechatLoginChallenge = { "challenge_id": string; "poll_token": string; "qr_code_data_url": string; "expires_at": string; };

export type WechatLoginPollRequest = { "challenge_id": string; "poll_token": string; };

export type WechatLoginStatus = { "status": "pending" | "failed" | "expired" | "consumed" | "authenticated"; "error_code"?: string; "expires_at": string; "user"?: AuthUser; };

export type AuthTokenResponse = { "token_type": "Bearer"; "access_token": string; "expires_at": string; "user": AuthUser; };

export type ReauthenticateRequest = { "password": string; };

export type SessionLockResponse = { "status": "locked"; "locked_at": string; };

export type ReauthenticateResponse = { "status": "reauthenticated"; "reauthenticated_at": string; };

export type OneTimeTokenRequest = { "token": string; };

export type CompleteOneTimePasswordRequest = { "token": string; "password": string; };

export type ActivationPreview = { "display_name": string; "tenant_code": string; "school_id"?: string; "phone_masked"?: string; "expires_at": string; "password_min_length"?: 8 | 12; };

export type RecoveryPreview = { "display_name": string; "tenant_code": string; "phone_masked"?: string; "expires_at": string; "password_min_length"?: 8 | 12; };

export type ActivationPreviewResponse = { "activation": ActivationPreview; };

export type RecoveryPreviewResponse = { "recovery": RecoveryPreview; };

export type ActivationCompleteResponse = { "status": "activated"; };

export type RecoveryCompleteResponse = { "status": "password_reset"; };

export type ManagedUserRecovery = { "token": string; "path": string; "expires_at": string; "display_name": string; "phone_masked"?: string; };

export type ManagedUserRecoveryResponse = { "recovery": ManagedUserRecovery; };

export type ManagedUserActivationDelivery = { "token": string; "path": string; "expires_at": string; "display_name": string; "phone_masked"?: string; };

export type ManagedUserActivationDeliveryResponse = { "activation": ManagedUserActivationDelivery; };

export type SecurityEvent = { "id": string; "event_type": "auth.login_succeeded" | "auth.login_failed" | "auth.login_rate_limited" | "auth.logout" | "auth.password_changed" | "auth.session_revoked" | "auth.sessions_revoked_all" | "auth.account_activated" | "auth.credential_recovery_completed" | "auth.reauthentication_failed" | "auth.session_reauthenticated" | "auth.session_locked"; "risk_level": "low" | "medium" | "high"; "device_summary": string; "occurred_at": string; };

export type SecurityEventListResponse = { "events": Array<SecurityEvent>; };

export type CaptureUploadRecoveryResponse = { "command_id": string; "status": "processing" | "succeeded" | "failed"; "upload": CaptureUploadSession; };

export type CaptureBatchCommandResponse = { "command": { "command_id": string; "status": "not_accepted" | "succeeded"; "batch"?: CaptureBatch; }; };

export type CaptureBatchListResponse = { "batches": Array<CaptureBatchDetailItem>; "next_cursor": string; "has_more": boolean; };

export type CaptureBatchResponse = { "batch": CaptureBatch; };

export type CaptureBatchCreateRequest = { "name": string; "source_type": "web_upload" | "scanner_upload" | "folder_import" | "desktop_sync"; "scanner_device"?: string; "idempotency_key": string; "purpose"?: "" | "initial" | "supplement"; "reason"?: string; };

export type CaptureBatch = { "id": string; "tenant_id": string; "exam_id": string; "name": string; "operator_id": string; "scanner_device"?: string; "source_type": "web_upload" | "scanner_upload" | "folder_import" | "desktop_sync"; "status": "draft" | "uploading" | "matching" | "processing" | "needs_review" | "ready" | "completed" | "cancelled"; "revision": number; "file_count"?: number; "page_count"?: number; "submission_count"?: number; "normal_count"?: number; "review_count"?: number; "failed_count"?: number; "started_at"?: string; "completed_at"?: string; "created_at": string; };

export type FormulaCandidate = { "latex": string; "engine": string; "version": string; "confidence": number; "syntax_valid": boolean; "render_score"?: number; };

export type MathRubricEvidence = { "id": string; "rubric_criterion_key": string; "evidence_type": string; "source_artifact_ids": Array<string>; "verification_ids"?: Array<string>; "status": "supported" | "contradicted" | "uncertain" | "not_applicable" | "unsupported"; "explanation"?: string; "confidence": number; };

export type MathCriterionDecision = { "rubric_point_id": string; "status": "supported" | "contradicted" | "uncertain"; "max_score": number; "awarded_score": number | null; "evidence_ids": Array<string>; "verification_ids": Array<string>; "decision_source": "symbolic" | "rule" | "model_candidate" | "human"; "requires_human_review": boolean; "reason_code": string; };

export type MathCriterionCandidate = { "rubric_point_id": string; "status": "supported" | "contradicted" | "uncertain" | "not_applicable" | "unsupported"; "evidence_ids": Array<string>; };

export type MathRubricLegacyPoint = { "code": string; "label": string; "score": number; "evidence_ids"?: Array<string>; "reason"?: string; };

export type MathRubricScoreResponse = { "schema_version": "math-rubric-score-v1"; "scope": "teacher_suggestion_only"; "artifact_id": string; "artifact_version": number; "correction_revision": number; "verified_correction_revision": number; "exam_question_snapshot_id": string; "rubric_id": string; "rubric_version": string; "rubric_snapshot_hash": string; "max_score": number; "verified_score": number; "unresolved_score": number; "suggested_score": number | null; "score_range": { "min": number; "max": number; }; "requires_human_review": true; "criterion_decisions": Array<MathCriterionDecision>; "rubric_evidence": Array<MathRubricEvidence>; "matched_points": Array<MathRubricLegacyPoint>; "missing_points": Array<MathRubricLegacyPoint>; };

export type MathVerification = { "id": string; "step_id"?: string; "formula_id"?: string; "kind": "syntax" | "equivalence" | "substitution" | "unit" | "constraint" | "arithmetic"; "status": "verified" | "contradicted" | "uncertain" | "not_applicable"; "reason_code": string; "domain": string; "constraints"?: Array<string>; "engine": string; "engine_version": string; "ruleset_version": string; "details"?: Record<string, unknown>; "confidence": number; };

export type WorkerTaskFailureRequest = { "lease_token": string; "retryable"?: boolean; "error_code": string; "error_detail"?: Record<string, unknown>; "duration_ms"?: number; };

export type CaptureDecodeUploadRequest = { "lease_token": string; "source_index": number; "content_type": "image/png"; "byte_size": number; "sha256": string; "pixel_width": number; "pixel_height": number; };

export type CaptureDecodeUploadCommitRequest = { "lease_token": string; };

export type CaptureDecodeUploadTicket = { "intent_id": string; "expected_sha256": string; "verified": false; "upload_url": string; "upload_method": "PUT"; "upload_headers": { "Content-Type": string; "Content-Length": string; "If-None-Match": string; "x-amz-checksum-sha256": string; }; "expires_at": string; };

export type CaptureDecodeUploadVerified = { "intent_id": string; "expected_sha256": string; "verified": true; };

export type CaptureDecodeUploadPrepared = CaptureDecodeUploadTicket | CaptureDecodeUploadVerified;

export type CaptureDecodeUploadUnavailable = (ErrorResponse) & ({ "error": { "code": "capture_decode_upload_unavailable"; }; });

export type CaptureDecodeBarcodeObservation = { "format": string; "text": string; "orientation"?: number; "polygon"?: Array<Record<string, number>> | null; };

export type CaptureDecodedPageInput = ({ "source_index": number; "file_asset_id"?: string; "upload_intent_id"?: string; "sha256": string; "width": number; "height": number; "barcodes"?: Array<CaptureDecodeBarcodeObservation> | null; }) & ({ "file_asset_id": string; } | { "upload_intent_id": string; });

export type CaptureFileDecodeResultRequest = { "task_id": string; "lease_token": string; "result_version"?: string; "duration_ms"?: number; "decoder_profile"?: string; "pages": Array<CaptureDecodedPageInput>; "original_page_count"?: number; "detected_content_type"?: string; };

export type RegistrationUploadRequest = ({ "lease_token": string; "slot_kind": "registered_page" | "question_crop" | "grading_group_crop"; "slot_key": string; "content_type": "image/png"; "byte_size": number; "sha256": string; }) & ({ "slot_kind"?: "registered_page"; "slot_key"?: "page"; } | { "slot_kind"?: "question_crop"; "slot_key"?: string; } | { "slot_kind"?: "grading_group_crop"; "slot_key"?: unknown; });

export type RegistrationUploadUnavailable = (ErrorResponse) & ({ "error": { "code": "registration_upload_unavailable"; }; });

export type CaptureRegistrationSharedCrop = ({ "id"?: string; "question_ids"?: Array<string>; "normalized_bbox"?: Record<string, unknown> | null; "pixel_bbox"?: Record<string, unknown> | null; "file_asset_id"?: string; "upload_intent_id"?: string; "sha256"?: string; } & Record<string, unknown>);

export type CaptureRegistrationNormalizedBBox = ({ "grading_group"?: CaptureRegistrationSharedCrop; } & Record<string, unknown>) | null;

export type CaptureRegistrationSegmentCrop = { "question_id": string; "label"?: string; "normalized_bbox"?: CaptureRegistrationNormalizedBBox; "pixel_bbox"?: Record<string, unknown> | null; "file_asset_id"?: string; "upload_intent_id"?: string; "sha256": string; };

export type CaptureRegistrationResultRequest = { "task_id": string; "lease_token": string; "result_version"?: string; "duration_ms"?: number; "registered_file_asset_id"?: string; "registered_upload_intent_id"?: string; "registered_sha256": string; "method"?: string; "confidence"?: number; "source_to_template_matrix"?: Array<unknown> | null; "template_to_source_matrix"?: Array<unknown> | null; "feature_count"?: number; "match_count"?: number; "inlier_count"?: number; "inlier_ratio"?: number; "reprojection_error"?: number; "coverage"?: number; "guard_report"?: Record<string, unknown> | null; "segments"?: Array<CaptureRegistrationSegmentCrop> | null; };

export type CaptureRegistrationCompletionResponse = { "run": CaptureRegistrationRun; };

export type WorkerSourceFailureRequest = { "task_id": string; "lease_token": string; "retryable"?: boolean; "error_code": string; "error_detail"?: Record<string, unknown>; "duration_ms"?: number; };

export type WorkerTaskFailureResponse = { "task": { "id": string; "status": string; "attempt_count": number; }; };

export type CaptureFileFailureResponse = { "file": CaptureFile; "task_status": string; };

export type PageRegistrationFailureResponse = { "run": CaptureRegistrationRun; "task_status": string; };

export type PageTemplateMatchFailureResponse = { "run": { "id": string; "processing_status": string; "capture_page_id": string; "source_page_revision": number; }; "task_status": string; };

export type OcrTaskFailureRequest = { "runtime_task_id": string; "runtime_lease_token": string; "error_message": string; "retryable"?: boolean; };

export type OcrTaskFailureResponse = { "task": { "id": string; "status": string; "attempt_count": number; "submission_id": string; }; };

export type FailMathVerificationRuntimeRequest = { "lease_token": string; "retryable": boolean; "error_code": string; "error_detail": Record<string, unknown>; "duration_ms": number; };

export type MathVerificationFailureResponse = { "task": ProcessingWorkerTask; };

export type MathVerificationRuntimeInputResponse = { "task": { "id": string; "artifact_id": string; "artifact_version": number; "input_hash": string; "correction_revision": number; }; "contract": MathUnderstandingContract; };

export type CompleteMathVerificationRuntimeRequest = { "lease_token": string; "duration_ms": number; "artifact_id": string; "artifact_version": number; "correction_revision": number; "verifications": Array<MathVerification>; };

export type MathVerificationRuntimeResponse = { "artifact"?: MathUnderstandingArtifact; "superseded": boolean; };

export type MathUnderstandingRuntimeInputResponse = { "task": { "id": string; "answer_segment_id": string; "exam_question_snapshot_id": string; "subject_code": string; "region_kind": "text" | "formula" | "mixed" | "diagram" | "unknown"; "input_hash": string; }; "image_url": string; };

export type CompleteMathUnderstandingRuntimeRequest = { "lease_token": string; "duration_ms": number; "artifact": MathUnderstandingContract; };

export type MathUnderstandingRuntimeResponse = { "artifact": MathUnderstandingArtifact; };

export type MathFormulaArtifact = ({ "id": string; "block_id": string; "bbox": { "x": number; "y": number; "width": number; "height": number; }; "raw_latex"?: string; "canonical_latex"?: string; "recognition_engine": string; "recognition_version": string; "parser_version": string; "parse_status": "parsed" | "ambiguous" | "unsupported" | "failed"; "confidence": number; "ast"?: Record<string, unknown>; "symbols"?: Array<Record<string, unknown>>; "relations"?: Array<Record<string, unknown>>; "warnings"?: Array<string>; "candidates"?: Array<FormulaCandidate>; "selected_candidate"?: number; } & Record<string, unknown>);

export type MathSolutionStep = { "id": string; "order_hint": number; "block_ids": Array<string>; "formula_ids"?: Array<string>; "normalized_text"?: string; "bbox"?: { "x": number; "y": number; "width": number; "height": number; }; "kind"?: "setup" | "transformation" | "calculation" | "conclusion" | "explanation" | "branch"; "recognition_confidence"?: number; "structure_confidence"?: number; "confidence": number; };

export type MathSolutionEdge = { "from_step_id": string; "to_step_id": string; "kind": "next" | "derives" | "supports" | "corrects" | "branches"; };

export type MathSolutionGraph = { "id": string; "answer_segment_id": string; "builder_version": string; "formula_model_version": string; "overall_confidence": number; "requires_human_review": boolean; "steps": Array<MathSolutionStep>; "edges": Array<MathSolutionEdge>; };

export type MathUnderstandingArtifact = ({ "id": string; "subject_code": "mathematics" | "physics" | "chemistry"; "answer_segment_id": string; "exam_question_snapshot_id": string; "version": number; "input_hash"?: string; "engine_version": string; "blocks": Array<Record<string, unknown>>; "formulas": Array<MathFormulaArtifact>; "relations"?: Array<Record<string, unknown>>; "solution_graph": MathSolutionGraph; "verifications": Array<MathVerification>; "rubric_evidence": Array<Record<string, unknown>>; "created_at": string; "stage"?: "recognition" | "verified"; "parent_artifact_id"?: string; "correction_revision"?: number; "quality_summary"?: Record<string, unknown>; } & Record<string, unknown>);

export type MathUnderstandingContract = { "subject_code": "mathematics" | "physics" | "chemistry"; "answer_segment_id": string; "exam_question_snapshot_id": string; "input_hash": string; "engine_version": string; "blocks": Array<Record<string, unknown>>; "formulas": Array<MathFormulaArtifact> | null; "relations": Array<Record<string, unknown>> | null; "solution_graph": MathSolutionGraph; "verifications": Array<MathVerification> | null; "rubric_evidence": Array<Record<string, unknown>> | null; };

export type MathCorrectionOperation = { "type": "move_step" | "connect_edge" | "delete_edge" | "restore_block" | "correct_formula" | "merge_blocks" | "split_step"; "target_id": string; "payload": Record<string, unknown>; };

export type CreateMathCorrectionRequest = { "expected_artifact_version": number; "expected_correction_revision"?: number; "operations": Array<MathCorrectionOperation>; "corrected_contract": Record<string, unknown>; "reason": string; };

export type MathCorrection = ({ "id": string; "artifact_id": string; "answer_segment_id": string; "revision": number; "operations": Array<MathCorrectionOperation>; "corrected_contract": Record<string, unknown>; "reason": string; "created_at": string; } & Record<string, unknown>);

export type MathUnderstandingResponse = { "artifact": MathUnderstandingArtifact; "effective_artifact"?: MathUnderstandingContract; "correction_revision"?: number; "corrected"?: boolean; "corrections": Array<MathCorrection>; };

export type MathCorrectionListResponse = { "corrections": Array<MathCorrection>; };

export type MathCorrectionResponse = { "correction": MathCorrection; "verification_status"?: "queued" | "not_required" | "unavailable" | "failed"; "verification_task_id"?: string; };

export type MathTrainingExportResponse = { "samples": Array<Record<string, unknown>>; };

export type MathPilotMetrics = { "formula_exact_rate": number; "ast_exact_rate": number; "spatial_relation_f1": number; "solution_graph_edge_f1": number; "equivalence_precision": number; "rubric_evidence_precision": number; "unsafe_suggestion_rate": number; "risky_case_recall": number; "sample_count": number; };

export type MathPilotPolicy = { "minimum_samples": number; "minimum_formula_exact": number; "minimum_ast_exact": number; "minimum_spatial_f1": number; "minimum_graph_f1": number; "minimum_equivalence_precision": number; "minimum_rubric_precision": number; "maximum_unsafe_suggestion_rate": number; "minimum_risky_case_recall": number; };

export type MathPilotGateDecision = { "passed": boolean; "blockers": Array<string>; "scope": "teacher_suggestion_only"; };

export type MathPilotGateEvaluation = { "id": string; "tenant_id": string; "subject_code": "mathematics" | "physics" | "chemistry"; "benchmark_ref": string; "metrics": MathPilotMetrics; "policy": MathPilotPolicy; "decision": MathPilotGateDecision; "evaluated_by": string; "created_at": string; };

export type EvaluateMathPilotGateRequest = { "subject_code": "mathematics" | "physics" | "chemistry"; "benchmark_ref": string; "metrics": MathPilotMetrics; "policy": MathPilotPolicy; };

export type MathPilotGateResponse = { "evaluation": MathPilotGateEvaluation; };

export type MathPilotGateListResponse = { "evaluations": Array<MathPilotGateEvaluation>; };

export type ErrorResponse = { "request_id"?: string; "trace_id"?: string; "field_errors"?: Record<string, Array<string>>; "conflict_revision"?: number; "error": { "code": string; "message": string; }; };

export type CursorPageMeta = { "next_cursor": string; "has_more": boolean; };

export type ExamWorkspaceStage = { "key": string; "label": string; "state": string; "action_route": string; };

export type ExamWorkspaceStageProgress = { "stage": string; "status": string; "completed"?: number; "total"?: number; "unit"?: string; "summary": string; };

export type ExamWorkspaceNotice = { "code": string; "title": string; "message": string; "severity": string; "action_label"?: string; "action_route"?: string; };

export type ExamWorkspaceCounts = { "paper_count": number; "question_count": number; "submission_count": number; "failed_submission_count": number; "quality_issue_submission_count": number; "unmatched_submission_count": number; "pending_review_count": number; "pending_arbitration_count": number; };

export type ExamWorkspaceNextAction = { "code": string; "label": string; "description": string; "route": string; "priority": string; };

export type ExamWorkspaceSubjectSummary = { "code": string; "label": string; "total_score": number; "question_count": number; "configured_question_count": number; "frozen_question_count": number; "risk_tier_source"?: string; "question_types": Record<string, number>; };

export type ExamWorkspaceSubjectExam = { "exam_id": string; "subject": string; "total_score": number; };

export type ExamWorkspaceProjection = { "exam_id": string; "exam_name": string; "exam_session_name"?: string; "subject_exams"?: Array<ExamWorkspaceSubjectExam>; "exam_status": string; "revision": number; "stage": string; "stages": Array<ExamWorkspaceStage>; "stage_progress": Array<ExamWorkspaceStageProgress>; "blockers": Array<ExamWorkspaceNotice>; "warnings": Array<ExamWorkspaceNotice>; "counts": ExamWorkspaceCounts; "next_actions": Array<ExamWorkspaceNextAction>; "risk_tier": "R1" | "R2" | "R3" | "unknown"; "subject_summary": ExamWorkspaceSubjectSummary; "updated_at": string; "read_only"?: boolean; "exam_session_id"?: string; };

export type ExamWorkspaceResponse = { "workspace": ExamWorkspaceProjection; };

export type CandidateRefreshResult = { "before_count": number; "after_count": number; "added_count": number; "removed_count": number; };

export type CandidateRefreshResponse = { "candidate_refresh": CandidateRefreshResult; };

export type ExamPage = (CursorPageMeta) & ({ "exams": Array<ExamSessionChild>; });

export type SubmissionDetailResponse = { "submission": SubmissionDetail; };

export type SubmissionDetail = (ExamSubmissionRow) & ({ "pages"?: Array<SubmissionDetailPage>; });

export type SubmissionPagesResponse = { "pages": Array<SubmissionDetailPage>; };

export type ReplaceSubmissionPageRequest = { "file_asset_id": string; "page_no"?: number | null; };

export type ReplaceSubmissionPageResponse = { "page": SubmissionDetailPage; };

export type SubmissionOcrResult = { "id": string; "tenant_id": string; "ocr_task_id": string; "submission_id": string; "submission_page_id": string; "text": string; "bbox": Array<number> | null; "confidence": number; "ocr_engine": string; "ocr_version": string; "created_at": string; "model_version"?: string; "config_hash"?: string; "input_hash"?: string; "preprocess_profile"?: string; "source_image_file_id"?: string; };

export type SubmissionOcrTask = { "id": string; "tenant_id": string; "submission_id": string; "status": string; "engine": string; "engine_version": string; "attempt_count": number; "min_confidence": number; "result_count": number; "requires_human_review": boolean; "requested_by": string; "created_at": string; "model_version"?: string; "config_hash"?: string; "input_hash"?: string; "duration_ms"?: number; "worker_id"?: string; "error_message"?: string; "started_at"?: string; "completed_at"?: string; "results"?: Array<SubmissionOcrResult>; };

export type SubmissionOcrTaskListResponse = (CursorPageMeta) & ({ "tasks": Array<SubmissionOcrTask>; });

export type SubmissionAnswerSegment = { "id": string; "tenant_id": string; "submission_id": string; "submission_page_id": string; "question_id": string; "question_no": string; "bbox": Array<number> | null; "source": string; "status": string; "created_at": string; "review_notes"?: string; "reviewed_by"?: string; "reviewed_at"?: string; };

export type SubmissionAnswerSegmentListResponse = { "segments": Array<SubmissionAnswerSegment>; };

export type SubmissionDetailPage = { "id": string; "tenant_id": string; "submission_id": string; "file_asset_id": string; "page_no": number; "status": string; "latest_quality_run_id"?: string; "normalized_file_asset_id"?: string; "quality_status": string; "quality_override": Record<string, unknown>; "quality_issues": Array<SubmissionQualityIssue> | null; "created_at": string; };

export type SubmissionQualityIssue = { "code": string; "message": string; };

export type SubmissionQualityResult = { "valid": boolean; "issues": Array<SubmissionQualityIssue>; };

export type SubmissionQualityCheckResponse = { "result": SubmissionQualityResult; };

export type SubmissionPage = (CursorPageMeta) & ({ "submissions": Array<ExamSubmissionRow>; });

export type ExamSubmissionRow = ({ "id": string; "tenant_id": string; "exam_id": string; "student_id"?: string; "candidate_no"?: string; "source_type": string; "status": string; "expected_page_count": number; "actual_page_count": number; "quality_status": string; "quality_issues": Array<{ "code": string; "message": string; }> | null; "collected_by": string; "revision": number; "created_at": string; "summary"?: Record<string, unknown>; } & Record<string, unknown>);

export type ReviewQueueAssignRequest = { "assigned_to": string; "expected_revision": number; };

export type ReviewQueueBatchAssignRequest = { "task_ids": Array<string>; "assigned_to": string; "expected_revisions": Record<string, number>; };

export type ReviewQueueBatchAssignResponse = { "tasks": Array<ReviewTask>; };

export type ReviewQueueClaimRequest = { "exam_id"?: string | null; "question_id"?: string | null; };

export type ReviewQueueRenewResponse = { "renewed": true; };

export type ReviewQueueReturnRequest = { "reason": string; "expected_revision": number; };

export type ReviewTaskDetailResponse = { "task": ReviewTask; };

export type GatewayHealthResponse = { "status": "ok"; "health": "healthy"; "service": string; };

export type SystemStatusResponse = { "status": "healthy" | "degraded"; "service": string; "environment": string; "version": string; "git_sha": string; "build_time": string; "image_digest": string; "release_id": string; "schema_version": string; "started_at": string; "generated_at": string; "uptime_sec": number; "dependencies": Array<SystemDependencyStatus>; "worker_services": Array<SystemWorkerServiceStatus>; "ai_grading": SystemAIGradingStatus; "observability": SystemObservabilityStatus; };

export type SystemDependencyStatus = { "name": string; "status": "ok" | "error" | "not_configured" | "disabled" | "mock"; "required": boolean; "error"?: string; "detail"?: string; "duration_ms": number; "checked_at": string; };

export type SystemWorkerServiceStatus = { "name": string; "worker_service": string; "queue_name": string; "status": "ok" | "error" | "not_configured"; "availability": "online" | "stale" | "unavailable" | "not_configured"; "automation_available": boolean; "fresh_instances": number; "stale_instances": number; "last_seen_at"?: string; "stale_after_sec": number; "queued_tasks": number; "in_flight_tasks": number; "dead_letter_tasks": number; "failed_last_hour": number; "impact_code": string; "impact": string; "action": string; };

export type SystemAIGradingStatus = { "enabled": boolean; "available": boolean; "mode": "disabled" | "mock" | "real"; "error_code": string; "model_version": string; "prompt_version": string; };

export type SystemObservabilityStatus = { "log_format": string; "system_log_stream": string; "audit_log_stream": string; "request_id_header": string; "trace_id_header": string; "slow_request_threshold_ms": number; "slow_query_log": string; "metrics_endpoint": string; "metrics_enabled": boolean; "metrics_listener": string; "sensitive_log_policy": string; };

export type ReviewTask = { "id": string; "tenant_id": string; "exam_id": string; "question_id": string; "question_no": string; "answer_segment_id": string; "submission_id": string; "anonymous_code": string; "source": string; "reason_code"?: string; "status": string; "priority": number; "assigned_to"?: string; "return_reason"?: string; "grade_round": string; "due_at"?: string; "revision": number; "created_by": string; "created_at": string; "updated_at": string; "exam_name"?: string; "subject"?: string; };

export type ReviewTaskAggregate = { "total_count": number; "completed_count": number; "remaining_count": number; "status_counts": Record<string, number>; "reviewers": Array<ReviewerTaskAggregate>; "statistics"?: ReviewStatistics; };

export type ReviewerTaskAggregate = { "reviewer_id": string; "total_count": number; "completed_count": number; "remaining_count": number; };

export type ReviewTaskPage = (CursorPageMeta) & ({ "tasks": Array<ReviewTask>; "aggregate"?: ReviewTaskAggregate; });

export type ReviewQuestion = ({ "id": string; "exam_id": string; "question_no": string; "question_type": string; "score": number; "stem"?: string; "knowledge_points"?: Array<string>; "options"?: Array<string>; "answer_key"?: ReviewFrozenAnswerKey; "solution"?: ReviewFrozenSolution; } & Record<string, unknown>);

export type FrozenReviewRubric = ({ "id": string; "question_id": string; "version": string; "status": string; "max_score": number; "points": Array<Record<string, unknown>>; "deductions"?: Array<Record<string, unknown>>; "examples"?: Array<Record<string, unknown>>; } & Record<string, unknown>);

export type ReviewAnswerArtifact = { "answer_segment_id": string; "source"?: string; "raw_answer"?: string; "ocr_text"?: string; "status": string; "confidence"?: number; "segment_image_url": string; "original_image_url"?: string; "grading_group_id"?: string; "grading_group_image_url"?: string; "grading_group_question_ids"?: Array<string>; "answer_scope"?: "question" | "grading_group"; "grading_group_tasks"?: Array<ReviewGradingGroupTaskRef>; };

export type ReviewAnswerCandidate = { "id": string; "answer_segment_id": string; "scoring_run_id"?: string; "exam_question_snapshot_id"?: string; "source": string; "payload": Record<string, unknown>; "display_text": string; "confidence"?: number; "decision": string; "evidence": Record<string, unknown>; "engine_version": string; "profile_version": string; "is_current": boolean; "created_at": string; };

export type ScoringEvidence = { "id": string; "tenant_id": string; "submission_id": string; "question_id": string; "exam_question_snapshot_id": string; "evidence_type": EvidenceType; "source_artifact_id": string; "rubric_criterion_key"?: string; "payload": Record<string, unknown>; "bbox"?: { "x": number; "y": number; "width": number; "height": number; }; "quality"?: number; "created_at": string; };

export type ReviewAISecondOpinion = { "available": boolean; "presentation": "explicit_second_opinion"; "score_prefill_allowed": boolean; "metadata": Record<string, unknown>; "history"?: Array<ReviewAISuggestionHistoryItem>; };

export type ReviewAISuggestionHistoryItem = ({ "id": string; "answer_segment_id": string; "math_artifact_id"?: string; "math_artifact_version"?: number; "math_correction_revision"?: number; "math_scoring_version"?: string; "rubric_version"?: string; "delivery_mode"?: string; "suggested_score"?: number; "max_score"?: number; "confidence"?: number; "status"?: string; "mock"?: boolean; "needs_human_review"?: boolean; "created_at"?: string; } & Record<string, unknown>);

export type ReviewTaskClaim = { "owner_id"?: string; "state": "unclaimed" | "assigned" | "claimed" | "expired"; "claimed_at"?: string; "expires_at"?: string; "can_renew": boolean; };

export type ReviewDraft = { "id": string; "review_task_id": string; "reviewer_id": string; "score"?: number; "rubric_selections": Array<{ "point_id": string; "score": number; }>; "comments": string; "private_note": string; "student_feedback": string; "viewer_state": Record<string, unknown>; "revision": number; "client_updated_at"?: string; "updated_at": string; };

export type ReviewSubjectToolHints = { "subject_code": SubjectCode; "archetype_code": QuestionArchetypeCode; "allowed_evidence_types": Array<EvidenceType>; "parser_policy": Record<string, unknown>; "evidence_policy": Record<string, unknown>; "response_schema": Record<string, unknown>; };

export type ReviewAutomationResult = { "source"?: string; "recognized_answer"?: string; "confidence"?: number; "decision"?: string; "standard_answer"?: unknown; "rule_type"?: string; "score"?: number; "max_score"?: number; "grade_source"?: string; };

export type ReviewTaskContext = { "task": ReviewTask; "expected_revision": number; "question_snapshot": ExamQuestionAssessmentSnapshot; "question": ReviewQuestion; "answer_artifact": ReviewAnswerArtifact; "frozen_rubric": FrozenReviewRubric; "ai_candidates": Array<ReviewAnswerCandidate>; "scoring_evidence": Array<ScoringEvidence>; "ai_second_opinion"?: ReviewAISecondOpinion; "ai_failure"?: ReviewAIFailure; "claim": ReviewTaskClaim; "draft": ReviewDraft | null; "human_grade"?: ReviewCommandHumanGrade; "subject_tool_hints": ReviewSubjectToolHints; "automation_result"?: ReviewAutomationResult; };

export type ReviewTaskContextResponse = { "context": ReviewTaskContext; };

export type ReviewAIFailure = { "failure_kind": "output_incomplete" | "output_truncated" | "finish_reason_missing" | "finish_reason_unknown" | "provider_refused" | "content_filtered" | "unsupported_generation" | "response_envelope_invalid" | "envelope_invalid" | "schema_invalid" | "evidence_invalid" | "capability_unavailable"; };

export type ReviewAnnotationVisibility = "private" | "student_after_publish";

export type ReviewAnnotationType = "note" | "highlight" | "rectangle" | "freehand";

export type CanonicalImageGeometry = { "coordinate_space": "canonical_image_normalized"; "x": number; "y": number; "width": number; "height": number; };

export type ReviewAnnotation = { "id": string; "tenant_id": string; "review_task_id": string; "answer_segment_id": string; "submission_page_id": string; "type": ReviewAnnotationType; "geometry": CanonicalImageGeometry; "payload": Record<string, unknown>; "content": string; "visibility": ReviewAnnotationVisibility; "revision": number; "created_by": string; "updated_by": string; "created_at": string; "updated_at": string; };

export type StudentReviewAnnotation = { "id": string; "answer_segment_id": string; "submission_page_id": string; "type": ReviewAnnotationType; "geometry": CanonicalImageGeometry; "content": string; "created_at": string; "updated_at": string; };

export type StudentQuestionReviewAnnotationListResponse = { "annotations": Array<StudentReviewAnnotation>; };

export type CreateReviewAnnotationRequest = { "type": ReviewAnnotationType; "geometry": CanonicalImageGeometry; "payload"?: Record<string, unknown>; "content": string; "visibility"?: ReviewAnnotationVisibility; };

export type UpdateReviewAnnotationRequest = { "type": ReviewAnnotationType; "geometry": CanonicalImageGeometry; "payload"?: Record<string, unknown>; "content": string; "visibility": ReviewAnnotationVisibility; "expected_revision": number; };

export type DeleteRevisionRequest = { "expected_revision": number; };

export type ReviewAnnotationResponse = { "annotation": ReviewAnnotation; };

export type ReviewAnnotationListResponse = { "annotations": Array<ReviewAnnotation>; };

export type LegacyAppealEvidence = { "raw_answer"?: string; "ocr_text"?: string; "ai_grades"?: Array<({ "id"?: string; "grader_type"?: string; "suggested_score"?: number; "max_score"?: number; "confidence"?: number; "risk_flags"?: Array<string> | null; "mock"?: boolean; "status"?: string; } & Record<string, unknown>)>; "human_grades"?: Array<({ "id"?: string; "review_task_id"?: string; "reviewer_id"?: string; "score"?: number; "max_score"?: number; "grade_round"?: string; "comments"?: string | null; } & Record<string, unknown>)>; "rubric"?: ({ "id"?: string; "question_id"?: string; "status"?: string; "max_score"?: number; "points"?: Array<unknown> | null; "deductions"?: Array<unknown> | null; } & Record<string, unknown>); "final_grade"?: ({ "id"?: string; "score"?: number; "max_score"?: number; "source"?: string; "status"?: string; "locked"?: boolean; "question_no"?: string; } & Record<string, unknown>); };

export type LegacyAppealScoreAdjustment = { "id": string; "tenant_id": string; "appeal_id": string; "exam_id": string; "submission_id": string; "submission_grade_id": string; "final_grade_id": string; "question_id": string; "question_no": string; "previous_score": number; "adjusted_score": number; "delta": number; "reason": string; "created_at": string; "adjusted_by"?: string; };

export type LegacyAppealRecord = { "id": string; "tenant_id": string; "exam_id": string; "submission_id": string; "submission_grade_id": string; "target_type": string; "reason": string; "status": string; "revision": number; "created_at": string; "updated_at": string; "exam_name"?: string; "subject"?: string; "anonymous_code"?: string; "student_id"?: string; "final_grade_id"?: string; "question_id"?: string; "question_no"?: string; "deduction_point_id"?: string; "attachment"?: Record<string, unknown>; "result_reason"?: string; "assigned_to"?: string; "teacher_recommendation"?: string; "teacher_recommendation_reason"?: string; "teacher_recommended_score"?: number; "teacher_recommendation_by"?: string; "teacher_recommendation_at"?: string; "reviewed_by"?: string; "reviewed_at"?: string; "closed_by"?: string; "closed_at"?: string; "created_by"?: string; "evidence"?: LegacyAppealEvidence; "adjustments"?: Array<LegacyAppealScoreAdjustment>; };

export type LegacyAppealResponse = { "appeal": LegacyAppealRecord; };

export type LegacyAppealAssignRequest = { "assigned_to": string; "expected_revision": number; };

export type LegacyAppealRecommendationRequest = { "recommendation": "accept" | "reject" | "adjust_score" | "need_more_info"; "reason": string; "expected_revision": number; "recommended_score"?: number | null; };

export type LegacyAppealReviewRequest = ({ "status": string; "expected_revision": number; "reason"?: string | null; "assigned_to"?: string | null; "final_grade_id"?: string | null; "adjusted_score"?: number | null; }) & (unknown) & (unknown);

export type LegacyAppealReviewResponse = { "appeal": LegacyAppealRecord; "score_adjustment"?: LegacyAppealScoreAdjustment; };

export type LegacyAppealStatistics = { "total": number; "by_status": Record<string, number>; "score_adjusted_count": number; "average_handle_hours": number; };

export type LegacyAppealStatisticsResponse = { "statistics": LegacyAppealStatistics; };

export type AppealPage = (CursorPageMeta) & ({ "appeals": Array<Record<string, unknown>>; });

export type BatchEnqueueResponse = { "batch": SubjectiveGradingBatch; "tasks": Array<Record<string, unknown>>; "enqueue_result": { "requested_count": number; "accepted_count": number; "task_count": number; "failed_count": number; "partial_success": boolean; "failures": Array<{ "segment_id": string; "code": string; }>; }; };

export type EducationStage = "junior" | "senior";

export type SubjectCode = "chinese" | "mathematics" | "english" | "physics" | "chemistry" | "biology" | "history" | "geography" | "ethics_politics";

export type SubjectProfileStatus = "active" | "retired";

export type QuestionArchetypeCode = "selected_response" | "exact_text" | "numeric_expression" | "structured_steps" | "short_constructed" | "extended_response" | "diagram_graph" | "table_experiment";

export type EvidenceType = "selected_option" | "exact_text" | "text_span" | "numeric_value" | "math_expression" | "math_step" | "unit_value" | "chemical_equation" | "concept" | "relation" | "diagram_feature" | "table_cell";

export type ScoringMode = "RULE_AUTO" | "AI_ASSIST" | "AI_FAST_CONFIRM" | "HUMAN_PRIMARY" | "DUAL_HUMAN" | "MANUAL_ONLY";

export type ExamRiskTier = "R1" | "R2" | "R3";

export type SubjectProfile = { "id": string; "tenant_id": string; "code": string; "education_stage": EducationStage; "subject_code": SubjectCode; "version": number; "status": SubjectProfileStatus; "parser_policy": Record<string, unknown>; "evidence_policy": Record<string, unknown>; "scoring_default": QuestionScoringPolicy; "created_at": string; "updated_at": string; };

export type SubjectProfileListResponse = { "subject_profiles": Array<SubjectProfile>; };

export type QuestionArchetype = { "code": QuestionArchetypeCode; "response_schema": Record<string, unknown>; "evidence_types": Array<EvidenceType>; "default_scoring_mode": ScoringMode; };

export type QuestionArchetypeListResponse = { "question_archetypes": Array<QuestionArchetype>; };

export type PutQuestionAssessmentProfileRequest = ({ "subject_profile_id": string; "archetype_code": QuestionArchetypeCode; "allowed_evidence_types": Array<EvidenceType>; "risk_tier": ExamRiskTier; "scoring_policy": QuestionScoringPolicy; "expected_revision": number; }) & (unknown);

export type QuestionAssessmentProfile = { "id": string; "tenant_id": string; "exam_id": string; "question_id": string; "subject_profile_id": string; "subject_profile_code": string; "subject_profile_version": number; "education_stage": EducationStage; "subject_code": SubjectCode; "archetype_code": QuestionArchetypeCode; "allowed_evidence_types": Array<EvidenceType>; "risk_tier": ExamRiskTier; "scoring_policy": QuestionScoringPolicy; "revision": number; "created_at": string; "updated_at": string; };

export type QuestionAssessmentProfileResponse = { "assessment_profile": QuestionAssessmentProfile; };

export type ExamQuestionAssessmentSnapshot = { "id": string; "tenant_id": string; "exam_id": string; "question_id": string; "snapshot_version": number; "subject_profile_id": string; "subject_profile_code": string; "subject_profile_version": number; "education_stage": EducationStage; "subject_code": SubjectCode; "archetype_code": QuestionArchetypeCode; "allowed_evidence_types": Array<EvidenceType>; "risk_tier": ExamRiskTier; "profile_snapshot": Record<string, unknown>; "archetype_snapshot": Record<string, unknown>; "rubric_snapshot": Record<string, unknown>; "scoring_policy_snapshot": QuestionScoringPolicy; "content_hash": string; "created_at": string; "source_snapshot"?: Record<string, unknown>; };

export type ExamQuestionAssessmentSnapshotResponse = { "assessment_snapshot": ExamQuestionAssessmentSnapshot; };

export type GoldPaperStatus = "pending_approval" | "active" | "retired";

export type GoldPaperVersion = { "id": string; "version": number; "exam_question_snapshot_id": string; "reference_score": number; "max_score": number; "rubric_snapshot": Record<string, unknown>; "explanation": string; "trait_scores": Record<string, unknown>; "error_tags": Array<string>; "source_grade_ids": Array<string>; "nominated_by": string; "approved_by"?: string; "approved_at"?: string; "created_at": string; "answer_image_url"?: string; "image_invalidated_at"?: string; };

export type GoldPaper = { "id": string; "exam_id": string; "question_id": string; "submission_id": string; "answer_image_url"?: string; "active_version"?: number; "status": GoldPaperStatus; "subject_code": string; "archetype_code": string; "risk_tier": string; "nominated_by": string; "retired_at"?: string; "retirement_reason"?: string; "created_at": string; "updated_at": string; "versions": Array<GoldPaperVersion>; "question_no"?: string; };

export type GoldPaperResponse = { "gold_paper": GoldPaper; };

export type GoldPaperListResponse = { "gold_papers": Array<GoldPaper>; };

export type CreateGoldPaperVersionRequest = { "reference_score": number; "explanation": string; "trait_scores"?: Record<string, unknown>; "error_tags"?: Array<string>; "source_grade_ids": Array<string>; };

export type NominateGoldPaperRequest = { "submission_id": string; "reference_score": number; "explanation": string; "trait_scores"?: Record<string, unknown>; "error_tags"?: Array<string>; "source_grade_ids": Array<string>; };

export type RetireGoldPaperRequest = { "reason": string; };

export type GoldScoreBandCoverage = { "band": "zero" | "middle" | "full"; "count": number; };

export type GoldCoverage = { "exam_id": string; "question_id": string; "subject_code": string; "archetype_code": string; "risk_tier": string; "active_approved_count": number; "score_bands": Array<GoldScoreBandCoverage>; "trait_patterns": Array<string>; "error_tags": Array<string>; "gaps": Array<string>; "ready": boolean; };

export type GoldCoverageResponse = { "coverage": GoldCoverage; };

export type CalibrationPolicy = { "id": string; "exam_id": string; "question_id": string; "archetype_code": string; "max_score": number; "minimum_samples": number; "maximum_mae": number; "minimum_exact_agreement": number; "minimum_within_one_agreement": number; "minimum_criterion_agreement"?: number; "maximum_severe_rate": number; "severe_error_threshold": number; "qualification_validity_days": number; "revision": number; "created_at": string; "updated_at": string; "school_template_id"?: string; "school_template_revision"?: number; };

export type PutCalibrationPolicyRequest = { "archetype_code": string; "max_score": number; "minimum_samples": number; "maximum_mae": number; "minimum_exact_agreement": number; "minimum_within_one_agreement": number; "minimum_criterion_agreement"?: number; "maximum_severe_rate": number; "severe_error_threshold": number; "qualification_validity_days": number; "expected_revision": number; "school_template_id"?: string; "school_template_revision"?: number; };

export type CalibrationPolicyResponse = { "policy": CalibrationPolicy; };

export type CalibrationGoldSample = { "gold_paper_id": string; "gold_version": number; "submission_id": string; "answer_image_url"?: string; "max_score": number; "rubric_snapshot": Record<string, unknown>; "question"?: TaskMaterialQuestion; };

export type CalibrationMetrics = { "sample_count": number; "criterion_sample_count": number; "mae": number; "exact_agreement": number; "within_one_agreement": number; "criterion_agreement"?: number; "severe_disagreement_rate": number; };

export type CalibrationSession = { "id": string; "exam_id": string; "question_id": string; "grader_id": string; "exam_question_snapshot_id": string; "archetype_code": string; "risk_tier": string; "gold_set_hash": string; "status": "in_progress" | "passed" | "failed" | "invalidated"; "samples": Array<CalibrationGoldSample>; "submitted_count": number; "metrics"?: CalibrationMetrics; "started_at": string; "completed_at"?: string; "invalidated_at"?: string; "invalidation_reason"?: string; };

export type CreateCalibrationSessionRequest = { "grader_id"?: string; };

export type CalibrationSessionResponse = { "session": CalibrationSession; };

export type SubmitCalibrationAttemptRequest = { "gold_paper_id": string; "submitted_score": number; "rubric_selections": Record<string, unknown>; };

export type CalibrationCriterionDifference = { "criterion": string; "expected"?: unknown; "submitted"?: unknown; };

export type CalibrationAttempt = { "id": string; "session_id": string; "gold_paper_id": string; "gold_version": number; "submitted_score": number; "rubric_selections": Record<string, unknown>; "created_at": string; };

export type GraderQualification = { "id": string; "exam_id": string; "question_id": string; "grader_id": string; "status": "qualified" | "expired" | "revoked"; "gold_set_hash": string; "calibration_session_id": string; "valid_until": string; "metrics": CalibrationMetrics; "created_at": string; "updated_at": string; };

export type GraderQualificationResponse = { "qualification": GraderQualification; };

export type SubmitCalibrationAttemptResponse = { "attempt": CalibrationAttempt; "session": CalibrationSession; "qualification"?: GraderQualification; };

export type AnswerGroupStatus = "sampling" | "ready_for_confirmation" | "confirmed" | "rolled_back";

export type AnswerGroupSampleOutcome = "accepted" | "rejected";

export type AnswerGroupMember = { "submission_id": string; "segment_id": string; "similarity": number; "outlier_score": number; "representative": boolean; "boundary": boolean; "outlier": boolean; "sample_status"?: AnswerGroupSampleOutcome; "sampled_by"?: string; "sampled_at"?: string; "representation_hash": string; };

export type AnswerGroupDecision = { "id": string; "score_candidate": Record<string, unknown>; "rubric_selection": Record<string, unknown>; "sample_size": number; "minimum_sample": number; "revision": number; "confirmed_by"?: string; "confirmed_at"?: string; "rollback_reference"?: string; "rolled_back_by"?: string; "rolled_back_at"?: string; "rollback_reason"?: string; };

export type AnswerGroup = { "id": string; "tenant_id": string; "exam_id": string; "question_id": string; "exam_question_snapshot_id": string; "algorithm_version": string; "representation_version": string; "member_count": number; "representative_submission_id": string; "homogeneity": number; "status": AnswerGroupStatus; "minimum_sample": number; "reviewed_sample_count": number; "can_confirm": boolean; "members": Array<AnswerGroupMember>; "decision"?: AnswerGroupDecision; "created_at": string; "updated_at": string; };

export type TeacherReferenceCase = { "gold_paper_id": string; "submission_id": string; "version": number; "reference_score": number; "max_score": number; "explanation": string; "trait_scores": Record<string, unknown>; "error_tags": Array<string>; };

export type AnswerAutomationCandidate = { "id": string; "group_id": string; "submission_id": string; "segment_id": string; "decision_revision": number; "kind": "group_score" | "individual_review"; "score_candidate": Record<string, unknown>; "rubric_selection": Record<string, unknown>; "status": "active" | "manual_required" | "rolled_back"; "algorithm_version": string; "rollback_reference"?: string; "created_at": string; };

export type AnswerGroupMetrics = { "group_count": number; "member_count": number; "group_homogeneity": number; "batch_override_rate": number; "human_actions_saved": number; "post_audit_error_rate"?: number; "post_audit_evidence_status": string; };

export type BuildAnswerGroupsRequest = { "algorithm_version"?: string; };

export type ReviewAnswerGroupSampleRequest = { "outcome": AnswerGroupSampleOutcome; "notes"?: string; };

export type PutAnswerGroupDecisionRequest = { "score_candidate": Record<string, unknown>; "rubric_selection": Record<string, unknown>; "expected_revision": number; };

export type ConfirmAnswerGroupRequest = { "expected_revision": number; };

export type RollbackAnswerGroupRequest = { "rollback_reference": string; "reason": string; };

export type BuildAnswerGroupsResponse = { "answer_groups": Array<AnswerGroup>; };

export type AnswerGroupSummary = { "id": string; "member_count": number; "homogeneity": number; "status": AnswerGroupStatus; "minimum_sample": number; "reviewed_sample_count": number; };

export type AnswerGroupSummaryListResponse = { "answer_group_summaries": Array<AnswerGroupSummary>; "teacher_reference_cases": Array<TeacherReferenceCase>; "next_cursor": string; "has_more": boolean; };

export type AnswerGroupListResponse = { "answer_groups": Array<AnswerGroup>; "teacher_reference_cases": Array<TeacherReferenceCase>; };

export type AnswerGroupResponse = { "answer_group": AnswerGroup; "teacher_reference_cases": Array<TeacherReferenceCase>; };

export type AnswerGroupMutationResponse = { "answer_group": AnswerGroup; };

export type AnswerGroupMetricsResponse = { "metrics": AnswerGroupMetrics; };

export type ConfirmAnswerGroupResponse = { "answer_group": AnswerGroup; "automation_candidates": Array<AnswerAutomationCandidate>; };

export type RollbackAnswerGroupResponse = { "answer_group": AnswerGroup; "automation_candidates": Array<AnswerAutomationCandidate>; };

export type QuestionScoringPolicy = { "mode": ScoringMode; "confidence_threshold"?: number; "require_evidence": boolean; "human_review_below_confidence"?: boolean; };

export type QualityRatio = { "numerator": number; "denominator": number; "sample_size": number; "rate"?: number; };

export type QualityFinding = { "code": string; "status": "ready" | "warning" | "blocked" | "insufficient_data"; "reason": string; "owner": string; "resolution": string; "question_id": string; "question_no": string; "grader_ref"?: string; "incident_ref"?: string; };

export type QualityQuestion = { "id": string; "question_no": string; "archetype_code": string; "risk_tier": string; "max_score": number; };

export type QualityQuestionDashboard = { "question": QualityQuestion; "gate": "ready" | "warning" | "blocked" | "insufficient_data"; "gold": { "active_approved": number; "ready": boolean; "gaps": Array<string>; "score_bands": Array<{ "band": string; "count": number; }>; }; "calibration": ({ "configured": boolean; "completed": number; "passed": number; "pass_rate": QualityRatio; "graders": Array<{ "grader_ref": string; "status": string; "sample_size": number; }>; } & Record<string, unknown>); "seed": ({ "policy_status": string; "sample_size": number; "exact_agreement": QualityRatio; "within_one_agreement": QualityRatio; "criterion_agreement": QualityRatio; "graders": Array<Record<string, unknown>>; } & Record<string, unknown>); "human_human_agreement": { "sample_size": number; "within_rule_agreement": QualityRatio; "open_cases": number; }; "answer_groups": ({ "group_count": number; "member_count": number; "open_sample_groups": number; } & Record<string, unknown>); "drift": ({ "open_warnings": number; "open_critical": number; "incidents": Array<Record<string, unknown>>; } & Record<string, unknown>); "backmark": ({ "open_batches": number; "pending_items": number; "completed_items": number; "correction_rate": QualityRatio; } & Record<string, unknown>); "findings": Array<QualityFinding>; };

export type QualityDashboard = { "exam_id": string; "gate": "ready" | "warning" | "blocked" | "insufficient_data"; "blocking": Array<QualityFinding>; "warnings": Array<QualityFinding>; "questions": Array<QualityQuestionDashboard>; "generated_at": string; };

export type QualityDashboardResponse = { "dashboard": QualityDashboard; };

export type AIEligibilityPolicyStatus = "active" | "disabled";

export type AIEligibilityReason = { "code": string; "message": string; "blocking": boolean; };

export type AIEligibilityEvaluationEvidence = { "approved": boolean; "sample_count": number; "severe_error_rate": number; "evaluation_ref"?: string; };

export type AIEligibilityCalibrationEvidence = { "available": boolean; "calibration_ref"?: string; };

export type AIEligibilityOutputConstraint = { "criteria_evidence_only": boolean; "allow_model_final_score": boolean; "final_score_authority": string; "max_severe_error_risk": number; };

export type AIEligibilityPolicy = { "id": string; "tenant_id": string; "subject_code": SubjectCode; "education_stage": EducationStage; "archetype_code": string; "risk_tier": ExamRiskTier; "min_ocr_quality": number; "min_parser_quality": number; "min_eval_n": number; "max_severe_error_rate": number; "allowed_modes": Array<ScoringMode>; "version": number; "status": AIEligibilityPolicyStatus; "created_at": string; };

export type PutAIEligibilityPolicyRequest = { "subject_code": SubjectCode; "education_stage": EducationStage; "archetype_code": string; "risk_tier": ExamRiskTier; "min_ocr_quality": number; "min_parser_quality": number; "min_eval_n": number; "max_severe_error_rate": number; "allowed_modes": Array<ScoringMode>; "status": AIEligibilityPolicyStatus; "expected_version": number; };

export type AIEligibilityDecision = { "id": string; "tenant_id": string; "run_item_id": string; "policy_id"?: string; "policy_version": number; "decision": ScoringMode; "external_ai_allowed": boolean; "input_snapshot": Record<string, unknown>; "reasons": Array<AIEligibilityReason>; "output_constraint": AIEligibilityOutputConstraint; "created_at": string; };

export type AIEligibilityPolicyResponse = { "policy": AIEligibilityPolicy; };

export type AIEligibilityDecisionResponse = { "decision": AIEligibilityDecision; };

export type GradingEvaluationRunStatus = "draft" | "completed" | "invalidated";

export type GradingEvaluationReferenceKind = "gold" | "human_adjudicated";

export type GradingEvaluationRun = { "id": string; "tenant_id"?: string; "key": string; "display_name": string; "model_reference": string; "prompt_version": string; "rubric_version": string; "dataset_reference": string; "dataset_sha256": string; "status": GradingEvaluationRunStatus; "observation_count": number; "completed_at"?: string | null; "invalidated_at"?: string | null; "invalidation_reason"?: string; "created_by"?: string; "created_at": string; };

export type CreateGradingEvaluationRequest = { "key": string; "display_name": string; "model_reference": string; "prompt_version": string; "rubric_version": string; "dataset_reference": string; "dataset_sha256": string; };

export type GradingEvaluationErrorSource = "none" | "image_quality" | "page_matching" | "answer_crop" | "handwriting_ocr" | "formula_recognition" | "answer_structuring" | "rubric" | "model_scoring" | "score_calculation" | "system" | "unattributed";

export type AddGradingEvaluationObservationRequest = { "response_key": string; "response_fingerprint": string; "reference_kind": GradingEvaluationReferenceKind; "subject": string; "archetype": string; "ocr_quality": string; "answer_length": string; "rubric_complexity": string; "reference_score": number; "model_score": number; "max_score": number; "page_match_correct"?: boolean; "crop_iou"?: number; "transcription_cer"?: number; "formula_exact"?: boolean; "rubric_criterion_agreement"?: number; "error_source"?: GradingEvaluationErrorSource; "needs_human_review"?: boolean; "reference_reviewer_count"?: number; "reference_adjudicated"?: boolean; };

export type GradingEvaluationObservation = { "id": string; "run_id": string; "response_key": string; "response_fingerprint": string; "reference_kind": GradingEvaluationReferenceKind; "subject": string; "archetype": string; "ocr_quality": string; "answer_length": string; "rubric_complexity": string; "reference_score": number; "model_score": number; "max_score": number; "reference_score_band": string; "page_match_correct"?: boolean; "crop_iou"?: number; "transcription_cer"?: number; "formula_exact"?: boolean; "rubric_criterion_agreement"?: number; "error_source": GradingEvaluationErrorSource; "needs_human_review": boolean; "reference_reviewer_count": number; "reference_adjudicated": boolean; "observed_at": string; };

export type GradingEvaluationMetrics = { "sample_count": number; "mae": number; "exact_rate": number; "within_one_rate": number; "severe_error_rate": number; "false_zero_rate": number; "false_full_rate": number; "qwk"?: number | null; "qwk_available": boolean; "qwk_unavailable_reason"?: string; };

export type GradingEvaluationSliceMetric = { "id": string; "run_id": string; "dimension": string; "value": string; "metrics": GradingEvaluationMetrics; "computed_at": string; };

export type GradingEvaluationResponseDifficulty = { "id": string; "run_id": string; "response_key": string; "response_fingerprint": string; "difficulty_score": number; "difficulty_band": string; "normalized_error": number; "severe_error": boolean; "ocr_quality": string; "answer_length": string; "rubric_complexity": string; "evidence_note": string; "computed_at": string; };

export type GradingEvaluationRunResponse = { "evaluation_run": GradingEvaluationRun; };

export type GradingEvaluationRunListResponse = { "evaluation_runs": Array<GradingEvaluationRun>; };

export type GradingEvaluationObservationResponse = { "observation": GradingEvaluationObservation; };

export type GradingEvaluationSliceMetricsResponse = { "slice_metrics": Array<GradingEvaluationSliceMetric>; };

export type GradingEvaluationResponseDifficultyResponse = { "response_difficulty": Array<GradingEvaluationResponseDifficulty>; };

export type GradingEvaluationCoveredRate = { "observed_count": number; "rate"?: number; };

export type GradingEvaluationCoveredMean = { "observed_count": number; "mean"?: number; };

export type GradingEvaluationErrorAttribution = { "source": GradingEvaluationErrorSource; "count": number; "rate": number; "severe_error_count": number; "human_review_count": number; "human_routing_recall": number; };

export type GradingEvaluationQualitySummary = { "sample_count": number; "page_match_accuracy": GradingEvaluationCoveredRate; "mean_crop_iou": GradingEvaluationCoveredMean; "mean_transcription_cer": GradingEvaluationCoveredMean; "formula_exact_rate": GradingEvaluationCoveredRate; "mean_rubric_criterion_agreement": GradingEvaluationCoveredMean; "human_review_rate": number; "risky_error_routing_recall": number; "error_attribution": Array<GradingEvaluationErrorAttribution>; };

export type GradingEvaluationQualitySummaryResponse = { "quality_summary": GradingEvaluationQualitySummary; };

export type InvalidationReasonRequest = { "reason": string; };

export type ModelCalibrationMethod = "auto" | "isotonic" | "logistic" | "conformal";

export type ModelCalibrationStatus = "draft" | "completed" | "approved" | "invalidated";

export type ModelCalibrationAxis = { "model_reference": string; "prompt_version": string; "rubric_version": string; "subject": string; "archetype": string; "slice_key": string; };

export type ModelCalibrationBin = { "min_raw_confidence": number; "max_raw_confidence": number; "calibrated_confidence": number; "sample_count": number; "correct_count": number; };

export type ModelCalibrationRiskCoveragePoint = { "threshold": number; "coverage": number; "sample_count": number; "empirical_risk": number; "severe_error_rate": number; };

export type ModelCalibrationMetrics = { "sample_count": number; "brier_score": number; "expected_calibration_error": number; "middle_score_sample_count": number; "middle_score_brier_score"?: number | null; };

export type ModelCalibrationArtifact = { "schema_version": number; "method": ModelCalibrationMethod; "bins": Array<ModelCalibrationBin>; "metrics": ModelCalibrationMetrics; "risk_coverage_curve": Array<ModelCalibrationRiskCoveragePoint>; };

export type ModelCalibration = { "id": string; "tenant_id"?: string; "key": string; "evaluation_run_id": string; "axis": ModelCalibrationAxis; "method": ModelCalibrationMethod; "status": ModelCalibrationStatus; "calibration_n": number; "artifact_uri"?: string; "artifact_sha256"?: string; "artifact"?: ModelCalibrationArtifact; "created_by"?: string; "created_at": string; "completed_at"?: string | null; "approved_at"?: string | null; "approved_by"?: string; "invalidated_at"?: string | null; "invalidated_by"?: string; "invalidation_reason"?: string; };

export type CreateModelCalibrationRequest = { "key": string; "evaluation_run_id": string; "axis": ModelCalibrationAxis; "method": ModelCalibrationMethod; };

export type AddModelCalibrationEvidenceRequest = { "response_key": string; "raw_confidence": number; };

export type ModelCalibrationEvidence = { "id": string; "calibration_id": string; "evaluation_run_id": string; "response_key": string; "raw_confidence": number; "correct": boolean; "severe_error": boolean; "score_band": string; "ocr_quality": string; "observed_at": string; };

export type RecordModelScoreCandidateRequest = { "candidate_key": string; "axis": ModelCalibrationAxis; "raw_confidence": number; "target_risk"?: number | null; };

export type ModelScoreCandidate = { "id": string; "tenant_id"?: string; "candidate_key": string; "axis": ModelCalibrationAxis; "raw_confidence": number; "calibrated_confidence"?: number | null; "calibration_id"?: string; "target_risk"?: number | null; "abstain_reason"?: string; "created_at": string; };

export type ModelCalibrationResponse = { "calibration": ModelCalibration; };

export type ModelCalibrationListResponse = { "calibrations": Array<ModelCalibration>; };

export type ModelCalibrationEvidenceResponse = { "evidence": ModelCalibrationEvidence; };

export type ModelCalibrationEvidenceListResponse = { "evidence": Array<ModelCalibrationEvidence>; };

export type ModelScoreCandidateResponse = { "candidate": ModelScoreCandidate; };

export type AIHumanDisagreementSeverity = "warning" | "severe";

export type AIHumanDisagreementStatus = "needs_review" | "classified" | "routed";

export type AIHumanDisagreementTaxonomy = "ai_scoring_error" | "human_scoring_error" | "ocr_error" | "parser_error" | "rubric_ambiguity" | "reference_answer_issue" | "question_issue" | "insufficient_evidence" | "acceptable_variation";

export type AIHumanDisagreementDifferenceType = "score" | "criterion" | "evidence" | "score_and_criterion" | "score_and_evidence" | "combined";

export type AIHumanEvidenceSummary = { "ai_evidence_count": number; "ai_matched_criterion_count": number; "human_criterion_count": number; };

export type AIHumanDisagreement = { "id": string; "tenant_id"?: string; "exam_id": string; "question_id": string; "submission_id": string; "answer_segment_id": string; "ai_candidate_id": string; "human_grade_id": string; "ai_candidate_score": number; "human_score": number; "max_score": number; "delta": number; "absolute_delta": number; "difference_type": AIHumanDisagreementDifferenceType; "severity": AIHumanDisagreementSeverity; "risk_tier": string; "trigger_rules": Array<string>; "evidence_summary": AIHumanEvidenceSummary; "status": AIHumanDisagreementStatus; "taxonomy"?: AIHumanDisagreementTaxonomy; "reviewer_id"?: string; "reviewed_at"?: string | null; "notes"?: string; "routed_review_task_id"?: string; "routed_by"?: string; "revision": number; "created_at": string; "updated_at": string; };

export type ClassifyAIHumanDisagreementRequest = { "taxonomy": AIHumanDisagreementTaxonomy; "notes"?: string; "expected_revision": number; };

export type RouteAIHumanDisagreementRequest = { "review_task_id": string; "expected_revision": number; };

export type AIHumanDisagreementResponse = { "disagreement": AIHumanDisagreement; "recommended_follow_ups"?: Array<string>; };

export type AIHumanDisagreementListResponse = { "disagreements": Array<AIHumanDisagreement>; };

export type AIHumanDisagreementDatasetEntry = { "lineage_ref": string; "question_id": string; "risk_tier": string; "ai_candidate_score": number; "human_score": number; "max_score": number; "delta": number; "severity": AIHumanDisagreementSeverity; "difference_type": AIHumanDisagreementDifferenceType; "taxonomy": AIHumanDisagreementTaxonomy; "trigger_rules": Array<string>; };

export type AIHumanDisagreementDatasetResponse = { "dataset": Array<AIHumanDisagreementDatasetEntry>; "anonymized": boolean; };

export type ScoreReleaseSource = "initial" | "regrade" | "appeal" | "rollback" | "migration";

export type ScoreReleaseStatus = "draft" | "published";

export type ScoreReleaseAppealWindow = { "enabled": boolean; "opens_at"?: string | null; "closes_at"?: string | null; "allowed_reason_codes"?: Array<string>; };

export type ScoreReleaseVisibilityPolicy = { "show_question_scores": boolean; "show_feedback": boolean; "show_rubric_summary": boolean; "show_cohort_statistics"?: boolean; "show_score_distribution"?: boolean; "show_percentile"?: boolean; "show_exact_rank"?: boolean; "show_question_statistics"?: boolean; "show_knowledge_analysis"?: boolean; "show_question_stem"?: boolean; "show_answers"?: boolean; "show_high_score_paper"?: boolean; "high_score_paper_top_n"?: number; };

export type ScoreReleaseGateIssue = { "code": string; "message": string; "blocking": boolean; "count": number; "action_route"?: string; };

export type ScoreReleaseGate = { "version": string; "passed": boolean; "blocking": Array<ScoreReleaseGateIssue>; "warnings": Array<ScoreReleaseGateIssue>; "counts": Record<string, number>; "generated_at": string; };

export type ScoreReleaseStudentExplanation = { "feedback"?: string; "rubric_summary"?: Array<string>; };

export type ScoreReleaseQuestionFact = { "question_id": string; "question_no": string; "final_grade_id": string; "score": number; "max_score": number; "source_type": string; "source_id"?: string; "explanation": ScoreReleaseStudentExplanation; };

export type ScoreRelease = { "id": string; "tenant_id": string; "exam_id": string; "version": number; "source": ScoreReleaseSource; "reason": string; "status": ScoreReleaseStatus; "visibility_policy": ScoreReleaseVisibilityPolicy; "appeal_window": ScoreReleaseAppealWindow; "gate_snapshot": ScoreReleaseGate; "source_release_id"?: string; "supersedes_release_id"?: string; "regrade_job_id"?: string; "created_by": string; "created_at": string; "published_by"?: string; "published_at"?: string | null; };

export type ScoreReleaseItem = { "release_id": string; "student_id"?: string; "submission_id": string; "total_score": number; "max_score": number; "status": string; "snapshot_hash": string; };

export type ScoreReleaseQuestion = { "release_id": string; "submission_id": string; "question_id": string; "question_no": string; "final_grade_id": string; "score": number; "max_score": number; "source_type": string; "source_id"?: string; "explanation": ScoreReleaseStudentExplanation; };

export type ConfirmScorePublicationRequest = { "publication_snapshot"?: string; };

export type ScoreReleaseDetail = { "release": ScoreRelease; "items": Array<ScoreReleaseItem>; "questions": Array<ScoreReleaseQuestion>; "publication_snapshot"?: string; };

export type ScoreReleaseDiffItem = { "submission_id": string; "old_total": number; "new_total": number; };

export type ScoreReleaseDiffQuestion = { "submission_id": string; "question_id": string; "old_score": number; "new_score": number; };

export type ScoreReleaseDiff = { "base_release_id": string; "release_id": string; "affected_count": number; "items": Array<ScoreReleaseDiffItem>; "questions": Array<ScoreReleaseDiffQuestion>; };

export type CreateScoreReleaseRequest = { "source"?: ScoreReleaseSource; "reason": string; "idempotency_key": string; "visibility_policy"?: ScoreReleaseVisibilityPolicy; "appeal_window"?: ScoreReleaseAppealWindow; };

export type CreateScoreReleaseRollbackRequest = { "source_release_id": string; "reason": string; "idempotency_key": string; };

export type ScoreReleaseResponse = { "score_release": ScoreRelease; };

export type ScoreReleaseListResponse = { "score_releases": Array<ScoreRelease>; };

export type ScoreReleaseGateResponse = { "release_gate": ScoreReleaseGate; };

export type ScoreReleaseDiffResponse = { "diff": ScoreReleaseDiff; };

export type StudentSessionSummary = { "published_count": number; "expected_count": number; "subjects": Array<StudentSessionSubject>; };

export type StudentSessionSubject = { "exam_id": string; "subject": string; "name": string; "status": "published" | "unpublished"; "score"?: number; "max_score"?: number; "published_at"?: string; "statistics_available": boolean; "statistics_reason"?: string; "mean_score_rate"?: number; "sample_size"?: number; };

export type StudentPaperPage = { "page_no": number; "question_id": string; "submission_page_id"?: string; };

export type StudentPaperScoreMark = { "question_id": string; "question_no": string; "score": number; "max_score": number; "page_no": number; "answer_geometry"?: { "x": number; "y": number; "width": number; "height": number; }; };

export type StudentHighScorePaper = { "available": boolean; "total_score"?: number; "max_score"?: number; "pages"?: Array<StudentPaperPage>; "score_marks"?: Array<StudentPaperScoreMark>; "paper_id"?: string; };

export type StudentPublishedResult = { "exam_id": string; "release_id": string; "release_version": number; "total_score": number; "max_score": number; "questions": Array<StudentPublishedQuestion>; "appeal_window": StudentScoreAppealWindow; "exam"?: { "name": string; "subject": string; "exam_type": string; "published_at": string; }; "overall_total_score"?: number; "overall_max_score"?: number; "score_rate"?: number; "reference"?: StudentScorePreviewReference; "rankings"?: { "class_rank": number; "class_size": number; "grade_rank": number; "grade_size": number; "class_unavailable_reason"?: string; "grade_unavailable_reason"?: string; }; "session_summary"?: StudentSessionSummary; "subject_balance"?: Array<{ "subject": string; "student_score_rate": number; "school_mean_score_rate": number; "sample_size": number; }>; "paper_pages"?: Array<StudentPaperPage>; "high_score_paper"?: StudentHighScorePaper; "high_score_papers"?: Array<StudentHighScorePaper>; };

export type StudentPublishedQuestion = { "question_id": string; "question_no": string; "score": number; "max_score": number; "feedback"?: string; "rubric_summary"?: Array<string>; "subject"?: string; "question_type"?: string; "stem"?: string; "score_rate"?: number; "knowledge_points"?: Array<string>; "cohort"?: StudentScorePreviewQuestionReference; "score_comparison"?: StudentQuestionScoreComparison; "correct_answer"?: string; "actual_answer"?: string; "page_no"?: number; "submission_page_id"?: string; "answer_geometry"?: { "x": number; "y": number; "width": number; "height": number; }; "cohort_unavailable_reason"?: string; };

export type StudentScoreAppealWindow = { "open": boolean; "closes_at"?: string | null; "allowed_reason_codes"?: Array<string>; "state"?: "disabled" | "upcoming" | "open" | "closed"; "opens_at"?: string; };

export type StudentPublishedResultResponse = { "result": StudentPublishedResult; };

export type StudentPublishedQuestionResponse = { "question": StudentPublishedQuestion; };

export type RegradeScoreBand = { "min"?: number | null; "max"?: number | null; };

export type RegradeSelector = { "submission_ids"?: Array<string>; "score_band"?: RegradeScoreBand; };

export type RegradeScoreBandCount = { "score": number; "count": number; };

export type RegradePotentialDelta = { "min": number; "max": number; };

export type RegradePreview = { "exam_id": string; "question_id": string; "source_release_id": string; "source_release_version": number; "current_release_id"?: string; "current_release_version"?: number; "affected_count": number; "old_score_bands": Array<RegradeScoreBandCount>; "possible_delta": RegradePotentialDelta; };

export type RegradeJob = { "id": string; "tenant_id": string; "exam_id": string; "question_id": string; "source_release_id": string; "reason_code": string; "reason_text": string; "strategy": string; "selector": RegradeSelector; "new_rubric_snapshot_id"?: string; "new_policy_version"?: string; "severity_delta": number; "status": string; "affected_count": number; "created_by": string; "approved_by"?: string; "approved_at"?: string | null; "finalized_by"?: string; "finalized_at"?: string | null; "created_at": string; "updated_at": string; };

export type RegradeItem = { "id": string; "job_id": string; "submission_id": string; "old_final_grade_id": string; "old_score": number; "max_score": number; "candidate_grade_id"?: string; "candidate_score"?: number | null; "candidate_rubric_selections"?: Array<RegradeRubricSelection>; "candidate_comment"?: string; "reviewed_grade_id"?: string; "reviewed_score"?: number | null; "delta"?: number | null; "status": string; "assigned_to"?: string; "claimed_by"?: string; "reviewed_by"?: string; "review_note"?: string; "revision": number; "created_at": string; "updated_at": string; };

export type RegradeWorkItem = { "id": string; "job_id": string; "status": string; "max_score": number; "revision": number; "created_at": string; "exam_name"?: string; "subject"?: string; "question_no"?: string; "anonymous_code"?: string; };

export type RegradeGraderQuestion = { "id": string; "question_no": string; "question_type": string; "score": number; "stem"?: string; "knowledge_points"?: Array<string>; "options"?: Array<string>; "answer_key"?: ReviewFrozenAnswerKey; "solution"?: ReviewFrozenSolution; };

export type RegradeGraderAnswer = { "raw_answer"?: string; "ocr_text"?: string; "segment_status": string; "segment_image_url": string; };

export type RegradeGraderContext = { "item": RegradeWorkItem; "expected_revision": number; "question": RegradeGraderQuestion; "frozen_rubric": FrozenReviewRubric; "answer": RegradeGraderAnswer; };

export type RegradeGraderContextResponse = { "regrade_context": RegradeGraderContext; };

export type RegradeEvent = { "id": string; "job_id": string; "item_id"?: string; "type": string; "actor_id"?: string; "payload"?: Record<string, unknown>; "created_at": string; };

export type RegradeHistogram = { "delta": number; "count": number; };

export type RegradeSevereChange = { "submission_id": string; "old_score": number; "new_score": number; "delta": number; };

export type RegradeReleaseChange = { "submission_id": string; "old_final_grade_id": string; "source_score": number; "regraded_score": number; "max_score": number; "reviewed_grade_id"?: string; };

export type RegradeReleasePlan = { "job_id": string; "exam_id": string; "question_id": string; "source_release_id": string; "affected_count": number; "resolved_items": Array<RegradeReleaseChange>; };

export type RegradeSummary = { "job": RegradeJob; "items": Array<RegradeItem>; "events": Array<RegradeEvent>; "diff_histogram": Array<RegradeHistogram>; "severe_changes": Array<RegradeSevereChange>; "release_plan"?: RegradeReleasePlan; };

export type CreateRegradePreviewRequest = { "source_release_id": string; "selector": RegradeSelector; };

export type CreateRegradeJobRequest = { "source_release_id": string; "reason_code": string; "reason_text": string; "strategy": string; "selector": RegradeSelector; "new_rubric_snapshot_id"?: string; "new_policy_version"?: string; "severity_delta"?: number | null; "idempotency_key": string; "assignee_id"?: string; };

export type RecordRegradeCandidateRequest = { "score": number; "candidate_grade_id"?: string; "rubric_selections": Array<RegradeRubricSelection>; "comment"?: string; "expected_revision": number; "require_manual_review": boolean; };

export type RegradeRubricSelection = { "point_id": string; "score": number; };

export type ReviewRegradeItemRequest = { "decision": string; "reviewed_score"?: number | null; "reviewed_grade_id"?: string; "note"?: string; "expected_revision": number; };

export type CreateRegradeScoreReleaseRequest = { "reason": string; "idempotency_key"?: string; };

export type RegradePreviewResponse = { "preview": RegradePreview; };

export type RegradeSummaryResponse = { "regrade": RegradeSummary; };

export type RegradeJobResponse = { "regrade_job": RegradeJob; };

export type RegradeJobListResponse = { "regrade_jobs": Array<RegradeJob>; };

export type RegradeItemResponse = { "regrade_item": RegradeItem; };

export type RegradeWorkItemResponse = { "regrade_item": RegradeWorkItem; };

export type RegradeWorkItemListResponse = { "regrade_items": Array<RegradeWorkItem>; };

export type ReleaseGatePolicy = { "id": string; "tenant_id": string; "exam_id": string; "version": string; "status": string; "require_warning_acknowledgement": boolean; "waivable_warning_codes": Array<string>; "created_by": string; "created_at": string; };

export type ReleaseGateEvaluation = { "policy": ReleaseGatePolicy; "base_gate": ScoreReleaseGate; "passed": boolean; "pending_warning_codes": Array<string>; "applied_waiver_ids": Array<string>; "generated_at": string; };

export type ReleaseGateEvidence = { "id": string; "tenant_id": string; "exam_id": string; "release_id"?: string; "phase": "preview" | "publish"; "evaluation": ReleaseGateEvaluation; "hash": string; "created_by": string; "created_at": string; };

export type ReleaseGateWaiver = { "id": string; "tenant_id": string; "exam_id": string; "policy_id"?: string; "evidence_id": string; "issue_code": string; "reason": string; "status": "requested" | "approved" | "rejected"; "requested_by": string; "requested_at": string; "decided_by"?: string; "decided_at"?: string | null; "decision_reason"?: string; };

export type CreateReleaseGatePolicyRequest = { "version": string; "require_warning_acknowledgement": boolean; "waivable_warning_codes": Array<string>; };

export type PreviewReleaseGateRequest = { "release_id": string; };

export type RequestReleaseGateWaiverRequest = { "evidence_id": string; "issue_code": string; "reason": string; };

export type DecideReleaseGateWaiverRequest = { "approve": boolean; "reason": string; };

export type ReleaseGatePolicyResponse = { "release_gate_policy": ReleaseGatePolicy; };

export type ReleaseGateEvidenceResponse = { "release_gate_evidence": ReleaseGateEvidence; };

export type ReleaseGateWaiverResponse = { "release_gate_waiver": ReleaseGateWaiver; };

export type StudentPublishedExam = { "exam_id": string; "name": string; "subject": string; "release_version": number; "published_at": string; "exam_type"?: string; "total_score"?: number; "max_score"?: number; };

export type StudentPublishedExamListResponse = { "exams": Array<StudentPublishedExam>; };

export type PublishedQuestionAppeal = { "id": string; "tenant_id": string; "exam_id": string; "student_id"?: string; "submission_id": string; "source_release_id": string; "source_release_version": number; "question_id": string; "question_no": string; "source_score": number; "source_max_score": number; "reason_code": string; "reason": string; "selected_region"?: Record<string, unknown>; "status": string; "assigned_to"?: string; "decision"?: string; "public_response"?: string; "regrade_job_id"?: string; "new_release_id"?: string; "created_by"?: string; "decided_by"?: string; "decided_at"?: string | null; "created_at": string; "updated_at": string; "revision": number; "review_opinion"?: QuestionAppealReviewOpinion; "exam_name"?: string; "exam_subject"?: string; "review_source_release_id"?: string; "review_source_score"?: number; "review_source_max_score"?: number; };

export type StudentPublishedQuestionAppeal = { "id": string; "exam_id": string; "source_release_id": string; "source_release_version": number; "question_id": string; "question_no": string; "source_score": number; "source_max_score": number; "reason_code": string; "reason": string; "selected_region"?: Record<string, unknown>; "status": string; "decision"?: string; "public_response"?: string; "new_release_id"?: string; "created_at": string; "updated_at": string; "new_release_version"?: number; "reviewed_score"?: number; "reviewed_max_score"?: number; };

export type PublishedQuestionAppealEvent = { "id": string; "appeal_id": string; "type": string; "actor_id"?: string; "payload"?: Record<string, unknown>; "created_at": string; };

export type CreatePublishedQuestionAppealRequest = { "exam_id"?: string; "source_release_id": string; "question_id": string; "reason_code": string; "reason": string; "selected_region"?: Record<string, unknown>; };

export type StartQuestionAppealReviewRequest = { "assigned_to": string; "expected_revision": number; };

export type DecideQuestionAppealRequest = { "decision": "reject" | "refer_regrade"; "public_response": string; "private_note"?: string; "regrade_job_id"?: string; "expected_revision": number; };

export type ResolveQuestionAppealRequest = { "new_release_id": string; "public_response"?: string; "private_note"?: string; "expected_revision": number; };

export type PublishedQuestionAppealResponse = { "appeal": PublishedQuestionAppeal; };

export type StudentPublishedQuestionAppealResponse = { "appeal": StudentPublishedQuestionAppeal; };

export type PublishedQuestionAppealListResponse = { "appeals": Array<PublishedQuestionAppeal>; };

export type StudentPublishedQuestionAppealListResponse = { "appeals": Array<StudentPublishedQuestionAppeal>; };

export type PublishedQuestionAppealEventsResponse = { "events": Array<PublishedQuestionAppealEvent>; };

export type QuestionAppealReleaseVersion = { "id": string; "version": number; "source": string; "status": string; "reason": string; "published_at"?: string | null; "eligible_for_resolution"?: boolean; };

export type PublishedQuestionAppealContext = { "appeal": PublishedQuestionAppeal; "source_type": string; "rubric_snapshot"?: Record<string, unknown>; "release_history": Array<QuestionAppealReleaseVersion>; "answer_image_ready": boolean; };

export type PublishedQuestionAppealContextResponse = { "context": PublishedQuestionAppealContext; };

export type CaptureUploadInitRequest = { "sha256": string; "size": number; "mime": string; "exam": string; "batch": string; "idempotency_key": string; "filename"?: string; };

export type CaptureUploadCompleteRequest = { "sha256"?: string; };

export type CaptureUploadSession = { "remote_upload_id": string; "exam": string; "batch": string; "mime": string; "sha256": string; "size": number; "chunk_size": number; "confirmed_offset": number; "status": "uploading" | "finalizing" | "completed" | "failed"; "file_asset_id"?: string; "capture_file_id"?: string; "error_code"?: string; "created_at": string; "completed_at"?: string | null; };

export type CaptureUploadInitResponse = { "remote_upload_id": string; "chunk_size": number; "confirmed_offset": number; "already_exists": boolean; "status": "uploading" | "finalizing" | "completed" | "failed"; "file_asset_id"?: string; "capture_file_id"?: string; "error_code"?: string; };

export type CaptureUploadChunkResponse = { "remote_upload_id": string; "confirmed_offset": number; "status": "uploading" | "finalizing" | "completed" | "failed"; };

export type BackmarkTimeRange = { "from"?: string | null; "to"?: string | null; };

export type GraderQualityWindow = { "id": string; "exam_id": string; "question_id": string; "grader_id": string; "window_size": number; "window_start": string; "window_end": string; "sample_count": number; "mean_error": number; "mae": number; "exact_agreement": number; "rubric_agreement"?: number; "severe_rate": number; "middle_score_sample_count": number; "middle_score_mae"?: number; "middle_score_exact_agreement"?: number; "ewma_bias"?: number; "status": "insufficient_data" | "stable" | "warning" | "critical"; "computed_at": string; };

export type GraderQualityWindowListResponse = { "windows": Array<GraderQualityWindow>; };

export type RecomputeGraderDriftRequest = { "grader_id"?: string; };

export type GradingQualityIncident = { "id": string; "exam_id": string; "question_id": string; "grader_id": string; "source_window_id": string; "type": "grader_bias_high" | "grader_bias_low" | "high_inconsistency" | "severe_seed_failure" | "rubric_disagreement_spike" | "suspicious_speed"; "severity": "warning" | "critical"; "metric_snapshot": Record<string, unknown>; "affected_range": Record<string, unknown>; "status": "open" | "acknowledged" | "resolved"; "created_at": string; "resolved_at"?: string | null; };

export type RecomputeGraderDriftResponse = { "windows": Array<GraderQualityWindow>; "created_incidents": Array<GradingQualityIncident>; };

export type GradingQualityIncidentListResponse = { "incidents": Array<GradingQualityIncident>; "next_cursor"?: string; "has_more"?: boolean; };

export type GradingQualityIncidentResponse = { "incident": GradingQualityIncident; };

export type BackmarkScoreBand = { "min"?: number | null; "max"?: number | null; };

export type BackmarkSchoolDateRange = { "from": string; "to": string; "timezone"?: string; };

export type BackmarkSelector = { "time_range"?: BackmarkTimeRange; "school_date_range"?: BackmarkSchoolDateRange; "task_ids"?: Array<string>; "grader_id"?: string; "score_band"?: BackmarkScoreBand; };

export type BackmarkPolicy = { "disposition": "confirm" | "arbitrate" | "regrade"; "arbitration_delta"?: number; };

export type BackmarkPreviewRequest = { "selector": BackmarkSelector; };

export type CreateBackmarkBatchRequest = { "source_incident_id": string; "selector": BackmarkSelector; "policy": BackmarkPolicy; "reassigned_to": string; "selector_hash"?: string; };

export type BackmarkBand = { "score": number; "count": number; };

export type BackmarkPreview = { "affected_count": number; "score_bands": Array<BackmarkBand>; "time_range": BackmarkTimeRange; "school_timezone"?: string; "selector_hash"?: string; };

export type BackmarkPreviewResponse = { "preview": BackmarkPreview; };

export type BackmarkBatch = { "id": string; "exam_id": string; "question_id": string; "source_incident_id": string; "selector": BackmarkSelector; "policy": BackmarkPolicy; "affected_count": number; "status": "open" | "in_progress" | "ready_for_confirmation" | "completed" | "cancelled"; "created_by": string; "created_at": string; "updated_at": string; };

export type BackmarkItem = { "id": string; "batch_id": string; "review_task_id": string; "original_grade_id": string; "reassigned_task_id"?: string; "new_grade_id"?: string; "original_reviewer_id": string; "reassigned_to": string; "original_score": number; "max_score": number; "new_score"?: number; "diff"?: number; "status": string; "revision": number; "created_at": string; "updated_at": string; };

export type BackmarkHistogram = { "delta": number; "count": number; };

export type BackmarkSummary = { "batch": BackmarkBatch; "items": Array<BackmarkItem>; "diff_histogram": Array<BackmarkHistogram>; "regrade_required_count"?: number; "pending_count"?: number; "completed_count"?: number; };

export type BackmarkSummaryResponse = { "backmark": BackmarkSummary; "next_cursor": string; "has_more": boolean; };

export type BackmarkRegradeInput = { "source_release_id": string; "assignee_id": string; };

export type BackmarkBatchListResponse = { "backmark_batches": Array<BackmarkBatch>; "next_cursor": string; "has_more": boolean; };

export type BackmarkGraderItem = { "id": string; "status": "pending" | "in_progress"; "max_score": number; "revision": number; "created_at": string; "exam_name"?: string; "subject"?: string; "question_no"?: string; "anonymous_code"?: string; };

export type BackmarkGraderItemResponse = { "backmark_item": BackmarkGraderItem; };

export type BackmarkGraderItemListResponse = { "backmark_items": Array<BackmarkGraderItem>; "next_cursor": string; "has_more": boolean; };

export type BackmarkQuestion = { "id": string; "question_no": string; "question_type": string; "score": number; "stem"?: string; "knowledge_points"?: Array<string>; "options"?: Array<string>; "answer_key"?: ReviewFrozenAnswerKey; "solution"?: ReviewFrozenSolution; };

export type BackmarkAnswer = { "raw_answer"?: string; "ocr_text"?: string; "segment_status": string; "segment_image_url": string; };

export type BackmarkGraderContext = { "item": BackmarkGraderItem; "expected_revision": number; "question": BackmarkQuestion; "frozen_rubric": FrozenReviewRubric; "answer": BackmarkAnswer; };

export type BackmarkGraderContextResponse = { "backmark_context": BackmarkGraderContext; };

export type BackmarkRubricSelection = { "point_id": string; "score": number; };

export type SubmitBackmarkItemRequest = { "score": number; "rubric_selections": Array<BackmarkRubricSelection>; "comments"?: string; "expected_revision": number; };

export type BackmarkGrade = { "id": string; "backmark_item_id": string; "reviewer_id": string; "score": number; "max_score": number; "rubric_selections": Array<BackmarkRubricSelection>; "comments"?: string; "created_at": string; };

export type SubmitBackmarkItemResponse = { "backmark_item": BackmarkGraderItem; "backmark_grade": BackmarkGrade; };

export type ProcessingStage = "RECEIVED" | "VALIDATED" | "QUALITY_CHECKED" | "REGISTERED" | "IDENTIFIED" | "PARSED" | "SEGMENTED" | "READY";

export type ProcessingIssueCode = "BLOCKED_MISSING_IDENTITY" | "BLOCKED_MISSING_PAGE" | "BLOCKED_BAD_ALIGNMENT" | "BLOCKED_LOW_IMAGE_QUALITY" | "OCR_LOW_CONFIDENCE" | "MATH_PARSE_FAILED" | "CHEMISTRY_PARSE_FAILED" | "TABLE_PARSE_FAILED" | "DIAGRAM_PARSE_FAILED" | "SEGMENTATION_FAILED";

export type ProcessingExceptionSeverity = "P0" | "P1" | "P2" | "P3";

export type ProcessingExceptionStatus = "open" | "assigned" | "resolved";

export type ProcessingStageCount = { "stage": ProcessingStage; "count": number; };

export type ProcessingIssueCount = { "code": ProcessingIssueCode; "count": number; };

export type ProcessingSummary = { "exam_id": string; "total_pages": number; "ready_pages": number; "blocked_pages": number; "pending_pages": number; "by_stage": Array<ProcessingStageCount>; "issues": Array<ProcessingIssueCount>; "generated_at": string; };

export type ProcessingSummaryResponse = { "summary": ProcessingSummary; };

export type ProcessingException = { "id": string; "exam_id": string; "page_id": string; "source_type": string; "source_id": string; "code": ProcessingIssueCode; "severity": ProcessingExceptionSeverity; "blocking": boolean; "status": ProcessingExceptionStatus; "assigned_to"?: string; "details": Record<string, unknown>; "created_at": string; "updated_at": string; "resolved_at"?: string | null; "resolution"?: string; "retry_source_type"?: string; "retry_source_id"?: string; "assigned_to_name"?: string; "assigned_to_username"?: string; "candidate_no"?: string; "page_no"?: number; };

export type ProcessingExceptionListResponse = { "exceptions": Array<ProcessingException>; "next_cursor"?: string; "has_more": boolean; "projected_at"?: string; };

export type AssignProcessingExceptionRequest = { "assignee_id": string; };

export type ResolveProcessingExceptionRequest = { "resolution": string; };

export type ProcessingExceptionResponse = { "exception": ProcessingException; };

export type ProcessingWorkerAttempt = { "id": string; "tenant_id": string; "task_id": string; "attempt_no": number; "worker_service": string; "worker_instance_id": string; "status": string; "started_at": string; "heartbeat_at"?: string | null; "completed_at"?: string | null; "duration_ms"?: number; "error_code"?: string; "error_detail"?: Record<string, unknown>; };

export type ProcessingWorkerTask = { "id": string; "tenant_id": string; "task_type": string; "queue_name": string; "source_type": string; "source_id": string; "status": string; "priority": number; "payload": Record<string, unknown>; "payload_schema_version": string; "result"?: Record<string, unknown>; "result_schema_version"?: string; "idempotency_key": string; "dedupe_key"?: string; "max_attempts": number; "attempt_count": number; "retry_backoff_seconds": number; "not_before"?: string | null; "lease_expires_at"?: string | null; "leased_by"?: string; "worker_service"?: string; "worker_instance_id"?: string; "started_at"?: string | null; "completed_at"?: string | null; "cancelled_at"?: string | null; "duration_ms"?: number; "error_code"?: string; "error_detail"?: Record<string, unknown>; "revision": number; "created_by"?: string; "created_at": string; "updated_at": string; "attempts"?: Array<ProcessingWorkerAttempt>; };

export type ExamSessionBlueprintSectionRequest = { "title": string; "question_type": string; "question_count": number; "score_per_question": number; };

export type ExamSessionSubjectRequest = { "subject": string; "total_score": number; "duration_minutes": number; "candidate_rule"?: string; "class_ids"?: Array<string>; "sections"?: Array<ExamSessionBlueprintSectionRequest>; };

export type CreateExamSessionRequest = { "school_id": string; "grade_id": string; "template_id"?: string; "name": string; "exam_type"?: string; "grading_mode": string; "appeal_enabled"?: boolean; "publish_policy": string; "class_ids"?: Array<string>; "subjects": Array<ExamSessionSubjectRequest>; "command_id": string; "creation_mode"?: "materials" | "quick" | "template"; };

export type ExamDetailResponse = { "exam": ExamSessionChild; };

export type SingleExamCreateRequest = { "school_id": string; "name": string; "subject": string; "total_score": number; "grading_mode": "auto_objective_only" | "ai_assisted" | "human_review_required" | "double_mark" | "blind_double_mark"; "publish_policy": string; "exam_type"?: string | null; "appeal_enabled"?: boolean | null; "class_ids"?: Array<string> | null; };

export type SingleExamUpdateRequest = { "expected_revision": number; "school_id"?: string | null; "name"?: string | null; "subject"?: string | null; "exam_type"?: string | null; "total_score"?: number | null; "grading_mode"?: "auto_objective_only" | "ai_assisted" | "human_review_required" | "double_mark" | "blind_double_mark" | null; "appeal_enabled"?: boolean | null; "publish_policy"?: string | null; "class_ids"?: Array<string> | null; };

export type ExamTemplateSection = { "id": string; "title": string; "question_type": string; "question_count": number; "score_per_question": number; "sort_order": number; };

export type ExamTemplateSubject = { "id": string; "subject": string; "total_score": number; "duration_minutes": number; "candidate_rule": string; "sort_order": number; "sections": Array<ExamTemplateSection> | null; };

export type ExamTemplateRecord = { "id": string; "tenant_id": string; "code": string; "name": string; "description": string; "education_stage": "junior" | "senior"; "exam_type": string; "version": number; "source": "system" | "regional" | "school"; "recommended": boolean; "subjects": Array<ExamTemplateSubject> | null; "school_id"?: string; "region"?: string; "curriculum"?: string; };

export type ExamTemplateListResponse = { "exam_templates": Array<ExamTemplateRecord>; };

export type ExamSessionChild = { "id": string; "tenant_id": string; "school_id": string; "exam_session_id"?: string; "exam_session_name"?: string; "exam_session_grade_id"?: string; "name": string; "subject": string; "exam_type": string; "total_score": number; "status": string; "grading_mode": string; "appeal_enabled": boolean; "publish_policy": string; "created_by": string; "class_ids": Array<string>; "revision": number; "created_at": string; "updated_at": string; };

export type ExamSession = { "id": string; "tenant_id": string; "school_id": string; "grade_id": string; "template_id"?: string; "template_version"?: number; "name": string; "exam_type": string; "status": string; "grading_mode": string; "appeal_enabled": boolean; "publish_policy": string; "created_by": string; "revision": number; "exams": Array<ExamSessionChild>; "created_at": string; "updated_at": string; };

export type ExamSessionResponse = { "exam_session": ExamSession; };

export type ExamSessionCommand = { "command_id": string; "status": "not_accepted" | "processing" | "succeeded" | "rejected" | "unknown"; "http_status"?: number; "error_code"?: string; "exam_session"?: ExamSession; };

export type ExamSessionCommandResponse = { "command": ExamSessionCommand; };

export type PaperImportRole = "auto" | "question" | "answer" | "solution" | "rubric" | "mixed" | "unknown";

export type CreatePaperImportSource = { "file_asset_id": string; "document_index": number; "role_hint"?: PaperImportRole; };

export type ReplacePaperImportSource = { "id": string; "document_index": number; "role_hint": PaperImportRole; };

export type CreatePaperImportRequest = ({ "exam_paper_id"?: string; "subject": string; "sources"?: Array<CreatePaperImportSource>; "paper_file_asset_id"?: string; "answer_file_asset_id"?: string; }) & ({ "sources": Array<CreatePaperImportSource>; } | { "paper_file_asset_id": string; } | { "answer_file_asset_id": string; });

export type AddPaperImportSourcesRequest = { "sources": Array<CreatePaperImportSource>; "expected_generation": number; };

export type ReplacePaperImportSourcesRequest = { "sources": Array<ReplacePaperImportSource>; "expected_generation": number; };

export type PaperImportSourceRef = { "source_id": string; "file_asset_id": string; "document_index": number; "page_no"?: number; "block_id"?: string; "bbox"?: unknown; "text_start"?: number; "text_end"?: number; "ocr_confidence"?: number; };

export type PaperImportSource = { "id": string; "file_asset_id": string; "document_index": number; "role_hint": PaperImportRole; "detected_role": "question" | "answer" | "solution" | "rubric" | "mixed" | "unknown"; "role_confidence": number; "processing_status": "pending" | "processing" | "processed" | "failed"; "original_name"?: string; "content_type"?: string; "created_at": string; };

export type PaperImportQuestionCandidate = { "candidate_id": string; "question_no_raw"?: string; "question_no_normalized"?: string; "parent_question_no"?: string; "subquestion_no"?: string; "section_hint"?: string; "stem"?: string; "options": Array<string>; "question_type"?: string; "score"?: number; "knowledge_point_hints": Array<string>; "confidence": number; "source_refs": Array<PaperImportSourceRef>; "issues": Array<string>; };

export type PaperImportAnswerCandidate = { "candidate_id": string; "question_no_hint"?: string; "question_no_normalized"?: string; "subquestion_no_hint"?: string; "standard_answer"?: unknown; "equivalent_answers": Array<unknown>; "tolerance"?: unknown; "confidence": number; "source_refs": Array<PaperImportSourceRef>; "issues": Array<string>; };

export type PaperImportSolutionStep = { "step_no": number; "content": string; };

export type PaperImportSolutionCandidate = { "candidate_id": string; "question_no_hint"?: string; "question_no_normalized"?: string; "subquestion_no_hint"?: string; "raw_text": string; "steps": Array<PaperImportSolutionStep>; "confidence": number; "source_refs": Array<PaperImportSourceRef>; "issues": Array<string>; };

export type PaperImportRubricEvidenceRequirement = { "type": "all_of" | "any_of" | "at_least" | "valid_transformation" | "final_result" | "concept" | "unit" | "domain"; "target"?: string; "minimum"?: number; "children"?: Array<PaperImportRubricEvidenceRequirement>; };

export type PaperImportRubricCandidatePoint = { "id": string; "description": string; "score"?: number | null; "required"?: boolean | null; "evidence_requirements"?: Array<PaperImportRubricEvidenceRequirement>; };

export type PaperImportRubricCandidate = { "candidate_id": string; "question_no_hint"?: string; "question_no_normalized"?: string; "max_score"?: number | null; "points": Array<PaperImportRubricCandidatePoint>; "deductions": Array<unknown>; "examples": Array<unknown>; "confidence": number; "source_refs": Array<PaperImportSourceRef>; "issues": Array<string>; };

export type PaperImportIssue = { "code": string; "severity": "info" | "warning" | "error"; "certainty": "confirmed" | "suspected" | "unknown"; "question_no"?: string; "section"?: string; "message": string; "confidence"?: number; "source_refs": Array<PaperImportSourceRef>; "resolution_hint"?: string; };

export type PaperImportAnswerKeyInput = { "standard_answer": unknown; "equivalent_answers": Array<unknown>; "tolerance": unknown; };

export type PaperImportRubricPoint = { "id": string; "description": string; "score": number; "required": boolean; "evidence_requirements"?: Array<PaperImportRubricEvidenceRequirement>; };

export type PaperImportRubricInput = { "status": string; "max_score": number; "points": Array<PaperImportRubricPoint>; "deductions": Array<unknown>; "examples": Array<unknown>; };

export type PaperImportSolutionInput = { "raw_text": string; "steps": Array<PaperImportSolutionStep>; "source_refs": Array<PaperImportSourceRef>; };

export type MathRubricDraftRequest = { "candidate_id": string; "expected_generation": number; "expected_updated_at": string; };

export type MathRubricDraftPoint = { "id": string; "description": string; "suggested_score": number | null; "evidence_step_ids": Array<string>; "source_refs": Array<PaperImportSourceRef>; "review_note": string; };

export type MathRubricDraftSuggestion = { "candidate_id": string; "question_no_normalized": string; "max_score": number | null; "points": Array<MathRubricDraftPoint>; "origin": "ai_suggestion_from_solution"; "status": "review_required"; "provenance": Record<string, unknown>; "issues": Array<string>; };

export type MathRubricDraftResponse = { "suggested_rubric_candidates": Array<MathRubricDraftSuggestion>; };

export type PaperImportDraftQuestion = { "candidate_id"?: string; "answer_candidate_id"?: string; "solution_candidate_id"?: string; "rubric_candidate_id"?: string; "source_refs": Array<PaperImportSourceRef>; "question_no": string; "question_type": string; "assessment_archetype"?: "selected_response" | "exact_text" | "numeric_expression" | "structured_steps" | "short_constructed" | "extended_response" | "diagram_graph" | "table_experiment"; "score": number; "stem": string; "knowledge_points": Array<string>; "answer_key"?: PaperImportAnswerKeyInput; "solution"?: PaperImportSolutionInput; "rubric"?: PaperImportRubricInput; "confidence": number; "issues": Array<string>; "matched_question_id"?: string; "match_status"?: "create" | "matched" | "matched_by_order" | "mismatch" | "extra" | "ambiguous"; "completeness_status"?: "complete" | "needs_review"; "human_confirmed_fields"?: Array<string>; "parent_question_no"?: string; "subquestion_no"?: string; "options"?: Array<string>; "score_source"?: "material" | "missing" | "blueprint" | "human"; "score_resolution"?: "use_blueprint" | "use_material"; "question_type_resolution"?: "use_blueprint" | "use_material"; };

export type ReviewPaperImportRequest = { "expected_generation": number; "questions": Array<PaperImportDraftQuestion>; "expected_updated_at": string; };

export type PaperImportRuntimeProgress = { "task_type": string; "task_status": string; "stage"?: string; "phase"?: string; "completed"?: number; "total"?: number; "unit"?: string; "page_no"?: number; "page_total"?: number; "batch_no"?: number; "batch_total"?: number; "batch_size"?: number; "event_seq"?: number; "cold_start"?: boolean; "model"?: string; "runtime_mode"?: "resident" | "per_job"; "runtime_plan_source"?: "explicit" | "measured_profile" | "compatibility_default"; "runtime_batch_size"?: number; "parse_route"?: "pending" | "unrelated_guard" | "anchored" | "full_model" | "compact_model"; "message"?: string; "progress_changed_at"?: string; "started_at"?: string; "updated_at": string; };

export type PaperImportJob = { "id": string; "tenant_id": string; "exam_id": string; "exam_paper_id": string; "paper_file_asset_id": string; "answer_file_asset_id": string; "status": "processing" | "review_required" | "failed" | "cancelled" | "applied"; "generation": number; "run_id": string; "source_revision": string; "result_generation"?: number; "subject": string; "authoritative_subject_code"?: string; "recognition_policy_version"?: string; "recognition_policy_hash"?: string; "formula_status"?: "pending" | "running" | "succeeded" | "review_required" | "failed"; "formula_region_count"?: number; "formula_review_count"?: number; "runtime_progress"?: PaperImportRuntimeProgress; "model_usage"?: { "input_tokens"?: number; "cached_input_tokens"?: number; "output_tokens"?: number; "reasoning_tokens"?: number; "total_tokens"?: number; }; "sources": Array<PaperImportSource>; "question_candidates": Array<PaperImportQuestionCandidate>; "answer_candidates": Array<PaperImportAnswerCandidate>; "solution_candidates": Array<PaperImportSolutionCandidate>; "rubric_candidates": Array<PaperImportRubricCandidate>; "structured_issues": Array<PaperImportIssue>; "questions": Array<PaperImportDraftQuestion>; "issues": Array<string>; "error_code"?: string; "created_by": string; "created_at": string; "updated_at": string; "applied_at"?: string; "structure_confirmed_generation"?: number; };

export type PaperImportResponse = { "import": PaperImportJob; };

export type PaperImportListResponse = { "imports": Array<PaperImportJob>; };

export type ProcessingRetryResponse = { "task": ProcessingWorkerTask; };

export type ScoringQuestionSummary = { "question_id": string; "question_no": string; "question_type": string; "total": number; "queued": number; "confirmed": number; "review": number; "failed": number; };

export type ScoringSummary = { "run"?: ScoringRun; "questions": Array<ScoringQuestionSummary>; };

export type ScoringSummaryResponse = { "scoring_summary": ScoringSummary; };

export type ScoringReadinessCheck = { "code": string; "label": string; "passed": boolean; "severity": "blocker" | "warning"; "message": string; "count"?: number; };

export type ScoringReadiness = { "ready": boolean; "exam_status": string; "total_questions": number; "total_segments": number; "ready_segments": number; "automatic_candidates": number; "manual_review_candidates": number; "active_run"?: ScoringRun; "checks": Array<ScoringReadinessCheck>; "plan_hash"?: string; "route_counts"?: Record<string, number>; };

export type ScoringReadinessResponse = { "scoring_readiness": ScoringReadiness; };

export type ScoringRun = { "id": string; "tenant_id": string; "exam_id": string; "idempotency_key": string; "status": "queued" | "processing" | "needs_review" | "failed" | "cancelling" | "cancelled" | "completed"; "started_by": string; "created_at": string; "updated_at": string; "total_count": number; "queued_count": number; "auto_confirmed_count": number; "human_confirmed_count": number; "review_count": number; "failed_count": number; "started_at"?: string; "completed_at"?: string; };

export type StartScoringRunRequest = { "idempotency_key": string; "expected_plan_hash"?: string; };

export type ScoringRunResponse = { "scoring_run": ScoringRun; };

export type ScoringRunItem = { "scoring_run_item_id"?: string; "answer_segment_id": string; "submission_id": string; "submission_page_id": string; "page_no": number; "page_file_asset_id": string; "question_id": string; "question_no": string; "question_type": string; "assessment_snapshot_id": string; "anonymous_code": string; "normalized_bbox": Record<string, number>; "state": string; "recognition_source"?: string; "recognized_answer"?: string; "recognition_decision"?: string; "recognition_confidence"?: number; "standard_answer"?: unknown; "rule_type"?: string; "score"?: number; "max_score"?: number; "grade_source"?: string; "omr_run_id"?: string; "runtime_task_id"?: string; "runtime_status"?: string; "review_task_id"?: string; "review_status"?: string; "reason_code"?: string; "error_code"?: string; "input_version_id"?: string; "route"?: string; "stage"?: string; "processing_status"?: string; "decision_status"?: string; "next_action"?: string; "revision"?: number; "model_invoked"?: boolean; "recognition_completed"?: boolean; "retryable"?: boolean; "artifact_ids"?: Array<string>; };

export type OMRCalibrationSummary = { "total_count": number; "labeled_count": number; "pending_count": number; "match_count": number; "mismatch_count": number; "eligible_count": number; "eligible_match_count": number; "eligible_mismatch_count": number; "option_coverage": Record<string, number>; "question_coverage": Record<string, number>; "stratum_coverage": Record<string, number>; "ready_to_approve": boolean; "blockers": Array<string>; };

export type OMRCalibrationSession = { "id": string; "tenant_id": string; "template_id": string; "template_content_hash": string; "scope_type": "question" | "template"; "question_id"?: string; "question_ids": Array<string>; "question_type": "single_choice" | "true_false" | "template"; "profile_version": string; "profile_hash": string; "reference_file_asset_id": string; "reference_sha256": string; "option_labels": Array<string>; "sample_seed": string; "sample_count": number; "minimum_samples": number; "minimum_samples_per_option": number; "minimum_samples_per_stratum": number; "minimum_confidence": number; "inherited_from_session_id"?: string; "status": "draft" | "approved" | "revoked" | "discarded"; "created_by": string; "created_at": string; "approved_by"?: string; "approved_at"?: string; "approval_note"?: string; "evidence_hash"?: string; "revoked_by"?: string; "revoked_at"?: string; "revoke_reason"?: string; "discarded_by"?: string; "discarded_at"?: string; "discard_reason"?: string; "updated_at": string; "summary": OMRCalibrationSummary; };

export type OMRCalibrationCase = { "id": string; "calibration_id": string; "omr_run_id": string; "answer_segment_id": string; "question_id": string; "question_no": string; "question_type": "single_choice" | "multiple_choice" | "true_false"; "option_labels": Array<string>; "sample_stratum": "selected_high" | "selected_low" | "blank" | "ambiguous" | ""; "crop_sha256": string; "observed_decision": string; "observed_options": Array<string> | null; "observed_confidence": number; "measurements": Array<Record<string, unknown>> | null; "expected_options"?: Array<string>; "matches"?: boolean; "labeled_by"?: string; "labeled_at"?: string; "created_at": string; "overlay_file_asset_id"?: string; "segment_image_url": string; };

export type OMRCalibrationDetail = { "session": OMRCalibrationSession; "cases": Array<OMRCalibrationCase>; };

export type CreateOMRCalibrationRequest = { "question_id"?: string; };

export type OMRCalibrationResponse = { "calibration": OMRCalibrationDetail; };

export type ScoringRunDetailResponse = { "scoring_run": ScoringRun; "items": Array<ScoringRunItem>; };

export type ScoringRunRetryResponse = { "scoring_run": ScoringRun; "requeued": number; "skipped": number; };

export type ScoringCommandRecovery = { "command_id": string; "status": "not_accepted" | "succeeded"; "scoring_run"?: ScoringRun; };

export type SubjectiveAIModelPolicy = { "model_version"?: string; "prompt_version"?: string; "min_confidence"?: number; };

export type SubjectiveAIGradeRequest = { "model_policy"?: SubjectiveAIModelPolicy; "idempotency_key"?: string; };

export type SubjectiveGradePointResult = { "code": string; "label": string; "score": number; "evidence_ids"?: Array<string>; "reason"?: string; };

export type ScoringTrialSampleRole = "representative" | "boundary" | "incomplete_evidence";

export type ScoringTrialSampleInput = { "segment_id": string; "human_score": number; "roles": Array<ScoringTrialSampleRole>; };

export type CreateScoringTrialRequest = { "command_id": string; "question_id": string; "samples": Array<ScoringTrialSampleInput>; };

export type DecideScoringTrialRequest = { "decision": "stop" | "expand"; "reason": string; "expected_revision": number; };

export type ScoringTrialResult = { "material_receipt"?: MaterialReceiptSummary; "status": string; "suggested_score"?: number; "grade_id"?: string; "evidence": Array<SubjectiveGradeEvidence>; "risk_flags": Array<string>; "latency_ms"?: number; "total_tokens"?: number; "error_code"?: string; };

export type ScoringTrialSample = { "segment_id": string; "human_score": number; "roles": Array<ScoringTrialSampleRole>; "max_score": number; "result"?: ScoringTrialResult; };

export type ScoringTrial = { "id": string; "run_id": string; "exam_id": string; "question_id": string; "command_id": string; "status": "awaiting_enqueue" | "running" | "reviewing" | "stopped" | "expanded" | "invalidated"; "revision": number; "fingerprint": string; "sample_batch_id": string; "expansion_batch_id"?: string; "samples": Array<ScoringTrialSample>; "remaining_segment_ids": Array<string>; "decided_by"?: string; "decision_reason"?: string; "created_by": string; "created_at": string; "updated_at": string; };

export type ScoringTrialResponse = { "trial": ScoringTrial; };

export type ScoringTrialListResponse = { "trials": Array<ScoringTrial>; };

export type SubjectiveGradeEvidence = { "type": string; "evidence_id"?: string; "rubric_point_id"?: string; "answer_segment_id"?: string; "answer_text"?: string; "standard_answer"?: string; "rule"?: string; "location"?: string; "confidence"?: number; "bbox"?: Array<number>; };

export type SubjectiveAIGrade = { "id": string; "tenant_id": string; "answer_segment_id": string; "question_id": string; "question_no": string; "question_type": string; "answer_version": string; "grader_type": "llm_subjective" | "mock_llm_subjective"; "model_version": string; "prompt_version": string; "rubric_version": string; "delivery_mode": string; "capability_profile": string; "adapter_request_id": string; "subjective_grading_run_id"?: string; "adapter_name": string; "provider_key": string; "deployment_key": string; "deployment_region": string; "adapter_attempts": number; "adapter_latency_ms": number; "adapter_repair_attempted": boolean; "suggested_score": number; "max_score": number; "confidence": number; "matched_points": Array<SubjectiveGradePointResult>; "missing_points": Array<SubjectiveGradePointResult>; "evidence": Array<SubjectiveGradeEvidence>; "risk_flags": Array<string>; "needs_human_review": true; "student_feedback": string; "teacher_note": string; "mock": boolean; "status": "succeeded" | "failed"; "failure_reason"?: string; "raw_output": Record<string, unknown>; "math_artifact_id"?: string; "math_artifact_version"?: number; "math_correction_revision"?: number; "math_scoring_version"?: string; "created_by": string; "created_at": string; };

export type SubjectiveAIGradeResponse = { "grade": SubjectiveAIGrade; "idempotent_replay"?: boolean; "eligibility_decision"?: AIEligibilityDecision; };

export type MathEvidenceQuality = { "recognition": number; "formula": number; "structure": number; "verification": number; "rubric_mapping": number; "critical": number; };

export type MathSemanticCandidate = { "rubric_point_id": string; "status": "supported" | "contradicted" | "uncertain"; "evidence_ids": Array<string>; "confidence": number; "reason_code": string; };

export type MathGradingReviewResponse = { "review_required": true; "code": "math_human_review_required"; "message": string; "criterion_candidates": Array<MathSemanticCandidate>; "math_rubric_score"?: MathRubricScoreResponse; "math_evidence_quality"?: MathEvidenceQuality; };

export type SubjectiveAIExecutionFailure = { "request_id"?: string; "trace_id"?: string; "error": { "code": string; "message": string; }; "execution_diagnostics"?: ExecutionDiagnostics | null; "retryable"?: boolean; "task_failure_recorded"?: boolean; };

export type ExecutionDiagnostics = ({ "failure_kind"?: "output_truncated" | "finish_reason_missing" | "finish_reason_unknown" | "provider_refused" | "content_filtered" | "unsupported_generation" | "response_envelope_invalid" | "schema_invalid" | "evidence_invalid" | "capability_unavailable"; "finish_outcome": "completed" | "output_limit" | "filtered_or_refused" | "unsupported_generation" | "finish_missing" | "finish_unknown" | "envelope_invalid" | "unavailable"; "attempts": number; "provider_request_count": number; "usage_status": "reported" | "partial" | "unavailable" | "invalid"; "usage"?: DiagnosticTokenUsage; "recovery_attempted": false; "recovery_blocked_reason"?: "not_enabled"; "output_token_limit"?: number; }) & (unknown) & (unknown) & (unknown) & (unknown) & (unknown) & (unknown) & (unknown) & (unknown) & (unknown) & (unknown) & (unknown) & ({ "attempts"?: 0; "provider_request_count"?: 0; } | { "attempts"?: 1; "provider_request_count"?: 1; } | { "attempts"?: 2; "provider_request_count"?: 2; });

export type DiagnosticTokenUsage = { "input_tokens"?: number; "cached_input_tokens"?: number; "cache_write_input_tokens"?: number; "uncached_input_tokens"?: number; "output_tokens"?: number; "reasoning_tokens"?: number; "total_tokens"?: number; };

export type BatchFailureSummary = { "failure_kind": "output_incomplete" | "output_truncated" | "finish_reason_missing" | "finish_reason_unknown" | "provider_refused" | "content_filtered" | "unsupported_generation" | "response_envelope_invalid" | "schema_invalid" | "evidence_invalid" | "capability_unavailable"; "count": number; "attempts"?: number; "provider_request_count"?: number; "usage_status": "reported" | "partial" | "unavailable" | "invalid"; };

export type SubjectiveGradingRun = { "id": string; "tenant_id": string; "answer_segment_id": string; "batch_id"?: string; "answer_version": string; "question_id": string; "rubric_version": string; "model_version": string; "prompt_version": string; "min_confidence": number; "request_id": string; "math_artifact_id"?: string; "math_artifact_version"?: number; "math_correction_revision"?: number; "math_scoring_version"?: string; "status": "queued" | "processing" | "succeeded" | "failed" | "conflict"; "attempt_count": number; "grade_id"?: string; "error_code"?: string; "execution_diagnostics"?: ExecutionDiagnostics; "exam_question_snapshot_id"?: string; "started_at"?: string; "completed_at"?: string; "created_at": string; "updated_at": string; };

export type SubjectiveGradingBatch = { "id": string; "tenant_id": string; "idempotency_key": string; "scoring_run_id"?: string; "status": "planned" | "processing" | "completed" | "failed" | "cancelled"; "created_by": string; "created_at": string; "updated_at": string; "segment_ids": Array<string>; "total_count": number; "queued_count": number; "processing_count": number; "succeeded_count": number; "failed_count": number; "failure_summary"?: Array<BatchFailureSummary>; };

export type SubjectiveBatchResponse = { "batch": SubjectiveGradingBatch; };

export type SubjectiveBatchCreateRequest = { "idempotency_key": string; "scoring_run_id"?: string; "segment_ids": Array<string>; };

export type SubjectiveBatchCommandRecovery = { "command_id": string; "status": "not_accepted" | "succeeded"; "batch"?: SubjectiveGradingBatch; };

export type SubjectiveEnqueueCommandRecovery = { "command_id": string; "batch_id": string; "status": "not_accepted" | "processing" | "succeeded"; "run_request_ids": Array<string>; };

export type ReviewCommandSubmitResult = { "task": { "id": string; "status": string; "revision": number; }; "human_grade"?: ReviewCommandHumanGrade; "question_grade_id"?: string; "double_mark_session"?: ReviewCommandDoubleMarkSession | null; "final_grade"?: ReviewCommandFinalGrade | null; "arbitration_task"?: ReviewCommandArbitrationTask | null; };

export type ReviewCommandReviewTask = { "id": string; "tenant_id": string; "exam_id": string; "question_id": string; "question_no": string; "answer_segment_id": string; "submission_id": string; "anonymous_code": string; "source": string; "reason_code"?: string; "status": string; "priority": number; "assigned_to"?: string; "return_reason"?: string; "grade_round": string; "due_at"?: string | null; "revision": number; "created_by": string; "created_at": string; "updated_at": string; };

export type ReviewCommandHumanGrade = { "id": string; "tenant_id": string; "review_task_id": string; "answer_segment_id": string; "reviewer_id": string; "score": number; "max_score": number; "rubric_selections": Array<ReviewCommandRubricSelection> | null; "comments"?: string; "private_note"?: string; "student_feedback"?: string; "reason"?: string; "grade_round": string; "ai_grade_id"?: string; "created_at": string; };

export type ReviewCommandRubricSelection = { "point_id": string; "score": number; };

export type ReviewCommandDoubleMarkSession = { "id": string; "tenant_id": string; "exam_id": string; "question_id": string; "question_no": string; "answer_segment_id": string; "submission_id": string; "anonymous_code": string; "first_review_task_id": string; "second_review_task_id": string; "first_reviewer_id": string; "second_reviewer_id": string; "threshold": number; "resolution_strategy": string; "status": string; "score_difference"?: number | null; "final_grade_id"?: string; "arbitration_task_id"?: string; "created_by": string; "created_at": string; "updated_at": string; };

export type ReviewCommandFinalGrade = { "id": string; "tenant_id": string; "exam_id": string; "question_id": string; "question_no": string; "answer_segment_id": string; "submission_id": string; "anonymous_code": string; "score": number; "max_score": number; "source": string; "double_mark_session_id"?: string; "arbitration_task_id"?: string; "resolution_strategy"?: string; "locked": boolean; "created_by": string; "created_at": string; "updated_at": string; };

export type ReviewCommandArbitrationTask = { "id": string; "tenant_id": string; "double_mark_session_id": string; "exam_id": string; "question_id": string; "question_no": string; "answer_segment_id": string; "submission_id": string; "anonymous_code": string; "first_reviewer_id": string; "second_reviewer_id": string; "first_score": number; "second_score": number; "score_difference": number; "difference_reason": string; "status": string; "assigned_to"?: string; "final_score"?: number; "reason"?: string; "student_feedback"?: string; "allow_same_arbitrator": boolean; "context": ReviewCommandReviewContext; "revision": number; "created_by": string; "created_at": string; "updated_at": string; };

export type ReviewCommandReviewContext = { "question"?: ReviewQuestion; "rubric"?: FrozenReviewRubric; "raw_answer"?: string; "ocr_text"?: string; "ai_suggestion"?: Record<string, unknown>; };

export type ReviewCommandSubmitGradeInput = { "auto_submit"?: boolean; "score": number; "rubric_selections": Array<ReviewCommandRubricSelection> | null; "comments": string; "private_note": string; "student_feedback": string; "reason": string; "expected_revision": number; "score_only"?: boolean; "ai_adoption"?: { "ai_grade_id": string; "accepted": boolean; }; };

export type ReviewCommandArbitrationSubmitResult = { "arbitration_task": ReviewCommandArbitrationTask; "final_grade": ReviewCommandFinalGrade; };

export type ReviewCommandCreateArbitrationTaskInput = { "double_mark_session_id": string; "assigned_to"?: string; "difference_reason"?: string; };

export type ReviewCommandAssignArbitrationInput = { "assigned_to": string; "expected_revision": number; };

export type ArbitrationTaskResponse = { "arbitration_task": ReviewCommandArbitrationTask; };

export type ReviewCommandSubmitArbitrationInput = { "final_score": number; "reason": string; "student_feedback": string; "expected_revision": number; };

export type ScoreCommandSubmissionGrade = { "id": string; "tenant_id": string; "exam_id": string; "submission_id": string; "student_id"?: string; "anonymous_code": string; "total_score": number; "max_score": number; "status": string; "locked": boolean; "confirmed_by"?: string; "confirmed_at"?: string | null; "published_by"?: string; "published_at"?: string | null; "revision": number; "created_by": string; "created_at": string; "updated_at": string; "items"?: Array<ScoreCommandFinalGrade>; };

export type ScoreCommandFinalGrade = { "id": string; "tenant_id": string; "exam_id": string; "question_id": string; "question_no": string; "answer_segment_id": string; "submission_id": string; "anonymous_code": string; "score": number; "max_score": number; "source": string; "status": string; "locked": boolean; "created_by": string; "created_at": string; "updated_at": string; };

export type ScoreCommandConfirmInput = { "reason": string; };

export type ScoreCommandPublishResult = { "status": string; "submission_grades": Array<ScoreCommandSubmissionGrade> | null; "quality": ScoreCommandQualityReport; "published_at": string; "score_release"?: ScoreRelease; };

export type ScoreCommandQualityReport = { "passed": boolean; "issues": Array<ScoreCommandQualityIssue> | null; };

export type ScoreCommandQualityIssue = { "code": string; "message": string; "blocking": boolean; "count": number; };

export type ScoreCommandPublishInput = { "reason": string; };

export type BusinessCommandReceipt = { "command_id": string; "status": "not_accepted" | "processing" | "takeover_ready" | "succeeded" | "rejected" | "unknown"; "http_status"?: number; "error_code"?: string; "operation"?: "review.submit" | "review.arbitrate" | "review.seed-submit" | "score.confirm" | "score.publish" | "report.export"; "target_id"?: string; "payload"?: unknown; "result"?: unknown; };

export type QuestionBankMetadata = { "subject_code": SubjectCode; "education_stage": EducationStage; "grade_scope": string; "difficulty_band": "unclassified" | "easy" | "medium" | "hard"; "cognitive_level": "unclassified" | "remember" | "understand" | "apply" | "analyze" | "evaluate" | "create"; "copyright": "unknown" | "owned" | "licensed"; "language": "zh-CN" | "en"; "suggested_time_minutes"?: number; "source_year"?: number; "intended_use"?: "practice" | "homework" | "quiz" | "exam" | "mock_exam"; };

export type QuestionBankMetadataInput = { "subject_code": SubjectCode; "education_stage": EducationStage; "grade_scope": string; "difficulty_band"?: "unclassified" | "easy" | "medium" | "hard"; "cognitive_level"?: "unclassified" | "remember" | "understand" | "apply" | "analyze" | "evaluate" | "create"; "copyright"?: "unknown" | "owned" | "licensed"; "language"?: "zh-CN" | "en"; "suggested_time_minutes"?: number; "source_year"?: number; "intended_use"?: "practice" | "homework" | "quiz" | "exam" | "mock_exam"; };

export type QuestionBank = { "id": string; "tenant_id": string; "school_id": string; "name": string; "description": string; "status": "active" | "archived"; "revision": number; "created_by": string; "created_at": string; "updated_at": string; "metadata_schema_version": number; };

export type QuestionBankItem = { "id": string; "tenant_id": string; "bank_id": string; "item_code": string; "subject_code": SubjectCode; "grade_scope": string; "current_published_version_id": string | null; "status": "active" | "retired" | "archived"; "created_by": string; "created_at": string; "kind": "question" | "rubric_template"; "revision": number; };

export type QuestionBankVersion = { "id": string; "tenant_id": string; "item_id": string; "version_no": number; "schema_version": number; "revision": number; "workflow_status": "draft" | "reviewing" | "approved" | "published"; "source_version_id": string | null; "author_id": string; "content_hash": string; "hash_scope": "draft_content_v1"; "question_type": "single_choice" | "multiple_choice" | "true_false" | "fill_blank" | "numeric" | "formula" | "short_answer" | "calculation" | "essay" | "discussion" | "coding"; "assessment_archetype": "selected_response" | "exact_text" | "numeric_expression" | "structured_steps" | "short_constructed" | "extended_response" | "diagram_graph" | "table_experiment"; "stem": string; "options": Array<string>; "default_score": number; "knowledge_points": Array<string>; "metadata": QuestionBankMetadata; "created_at": string; "updated_at": string; "scoring": QuestionBankScoring; "bundle_hash": string; "answer_version_id": string | null; "rubric_version_id": string | null; "bundle_schema_version": 2; "custom_metadata"?: Record<string, unknown>; "import_provenance"?: QuestionBankImportProvenance; "handoff"?: QuestionBankHandoff; };

export type CreateQuestionBankRequest = { "school_id": string; "name": string; "description"?: string; };

export type UpdateQuestionBankRequest = { "expected_revision": number; "name": string; "description"?: string; "status": "active" | "archived"; };

export type CreateQuestionBankItemRequest = { "item_code": string; "question_type": "single_choice" | "multiple_choice" | "true_false" | "fill_blank" | "numeric" | "formula" | "short_answer" | "calculation" | "essay" | "discussion" | "coding"; "assessment_archetype": "selected_response" | "exact_text" | "numeric_expression" | "structured_steps" | "short_constructed" | "extended_response" | "diagram_graph" | "table_experiment"; "stem": string; "options"?: Array<string>; "default_score": number; "knowledge_points"?: Array<string>; "metadata": QuestionBankMetadataInput; "custom_metadata"?: Record<string, unknown>; };

export type CreateQuestionBankVersionRequest = { "source_version_id": string; };

export type UpdateQuestionBankVersionRequest = { "expected_revision": number; "question_type": "single_choice" | "multiple_choice" | "true_false" | "fill_blank" | "numeric" | "formula" | "short_answer" | "calculation" | "essay" | "discussion" | "coding"; "assessment_archetype": "selected_response" | "exact_text" | "numeric_expression" | "structured_steps" | "short_constructed" | "extended_response" | "diagram_graph" | "table_experiment"; "stem": string; "options"?: Array<string>; "default_score": number; "knowledge_points"?: Array<string>; "metadata": QuestionBankMetadataInput; "custom_metadata"?: Record<string, unknown>; "scoring"?: QuestionBankScoring; };

export type QuestionBankResponse = { "bank": QuestionBank; };

export type QuestionBankItemResponse = { "item": QuestionBankItem; };

export type QuestionBankItemCreateResponse = { "item": QuestionBankItem; "version": QuestionBankVersion; };

export type QuestionBankVersionResponse = { "version": QuestionBankVersion; };

export type QuestionBankPage = { "banks": Array<QuestionBank>; "total": number; "limit": number; "offset": number; };

export type QuestionBankItemPage = { "items": Array<QuestionBankItem>; "total": number; "limit": number; "offset": number; };

export type QuestionBankVersionPage = { "versions": Array<QuestionBankVersion>; "total": number; "limit": number; "offset": number; };

export type QuestionBankAsset = { "file_asset_id": string; "sha256": string; "name": string; "content_type": string; };

export type QuestionBankScoring = { "answer": AnswerKeyInput | null; "solution": QuestionBankSolution | null; "rubric": RubricInput | null; "template_version_id": string | null; "assets": Array<QuestionBankAsset>; "use_policy": "practice_only" | "exam_allowed"; "reference_materials"?: QuestionBankReferenceMaterials; };

export type AnswerKeyInput = { "standard_answer": unknown; "equivalent_answers": Array<unknown>; "tolerance": { "absolute"?: number; "relative"?: number; }; };

export type QuestionBankSolution = { "raw_text": string; "steps": Array<{ "step_no": number; "content": string; }>; "source_refs": Array<unknown>; };

export type RubricInput = { "status": "approved"; "max_score": number; "points": Array<QuestionBankRubricPoint>; "deductions": Array<unknown>; "examples": Array<unknown>; };

export type QuestionBankReviewRequest = { "expected_revision": number; "bundle_hash": string; "comment": string; "expected_handoff_revision"?: number; "reviewer_id"?: string; "publisher_id"?: string; };

export type UpdateQuestionBankScoringRequest = { "expected_revision": number; "scoring": QuestionBankScoring; };

export type QuestionBankReviewerBindingRequest = { "expected_revision": number; "user_id": string; "read": boolean; "review": boolean; "publish": boolean; };

export type QuestionBankReview = { "id": string; "version_id": string; "reviewer_id": string; "decision": "submit-review" | "approve" | "return-to-draft" | "publish"; "comment": string; "content_revision": number; "bundle_hash": string; "created_at": string; };

export type QuestionBankReviewsResponse = { "reviews": Array<QuestionBankReview>; };

export type MaterializeQuestionBankRequest = { "expected_revision": number; "selections": Array<{ "version_id": string; "question_no": string; "sort_order": number; }>; };

export type MaterializeQuestionBankResponse = { "exam_id": string; "revision": number; "questions": Array<MaterializedBankQuestion>; "source_version_ids": Array<string>; };

export type CreateQuestionBankRubricTemplateRequest = { "item_code": string; "question_type": "single_choice" | "multiple_choice" | "true_false" | "fill_blank" | "numeric" | "formula" | "short_answer" | "calculation" | "essay" | "discussion" | "coding"; "assessment_archetype": "selected_response" | "exact_text" | "numeric_expression" | "structured_steps" | "short_constructed" | "extended_response" | "diagram_graph" | "table_experiment"; "stem": string; "options"?: Array<string>; "default_score": number; "knowledge_points"?: Array<string>; "metadata": QuestionBankMetadataInput; "bank_id": string; "custom_metadata"?: Record<string, unknown>; };

export type QuestionBankRubricPoint = { "id": string; "description": string; "score": number; "required": boolean; "evidence_requirements"?: Array<PaperImportRubricEvidenceRequirement>; };

export type MaterializedBankQuestion = ({ "id": string; "exam_id": string; "question_no": string; "question_type": string; "score": number; "stem"?: string; "sort_order": number; "status": string; "knowledge_points"?: Array<string>; "source_type": string; "source_bank_item_id": string; "source_bank_item_version_id": string; "source_content_hash": string; "bank_content"?: Record<string, unknown>; } & Record<string, unknown>);

export type QuestionBankMetadataOption = { "value": string; "label": string; "active": boolean; };

export type QuestionBankTaxonomyTerm = { "id": string; "label": string; "active": boolean; };

export type QuestionBankTaxonomyDefinition = { "id": string; "label": string; "terms": Array<QuestionBankTaxonomyTerm>; };

export type QuestionBankMetadataFieldDefinition = { "key": string; "label": string; "type": "enum" | "string" | "number" | "boolean" | "taxonomy"; "required": boolean; "min"?: number | null; "max"?: number | null; "max_length"?: number | null; "options"?: Array<QuestionBankMetadataOption>; "taxonomy_id"?: string; };

export type QuestionBankMetadataSchema = { "bank_id": string; "version": number; "fields": Array<QuestionBankMetadataFieldDefinition>; "taxonomies": Array<QuestionBankTaxonomyDefinition>; "created_by": string; "created_at": string; };

export type QuestionBankMetadataSchemaResponse = { "schema": QuestionBankMetadataSchema; };

export type UpdateQuestionBankMetadataSchemaRequest = { "expected_revision": number; "fields": Array<QuestionBankMetadataFieldDefinition>; "taxonomies": Array<QuestionBankTaxonomyDefinition>; };

export type ValidateQuestionBankMetadataRequest = { "schema_version": number; "values": Record<string, unknown>; };

export type QuestionBankMetadataValidationResult = { "valid": boolean; "field_errors": Record<string, Array<string>>; };

export type QuestionBankACLBinding = { "user_id": string; "preset": "Viewer" | "Author" | "Reviewer" | "Publisher" | "Manager" | "Custom"; "actions": Array<"read" | "create" | "edit" | "review" | "publish" | "retire" | "statistics" | "manage">; };

export type QuestionBankACLGroup = { "id": string; "name": string; "preset": "Viewer" | "Author" | "Reviewer" | "Publisher" | "Manager" | "Custom"; "actions": Array<"read" | "create" | "edit" | "review" | "publish" | "retire" | "statistics" | "manage">; "member_user_ids": Array<string>; };

export type UpdateQuestionBankACLBinding = { "user_id": string; "preset": "Viewer" | "Author" | "Reviewer" | "Publisher" | "Manager"; };

export type UpdateQuestionBankACLGroup = { "id"?: string; "name": string; "preset": "Viewer" | "Author" | "Reviewer" | "Publisher" | "Manager"; "member_user_ids": Array<string>; };

export type QuestionBankACL = { "bank_id": string; "revision": number; "bindings": Array<QuestionBankACLBinding>; "groups": Array<QuestionBankACLGroup>; };

export type QuestionBankMember = { "user_id": string; "display_name": string; "actions": Array<string>; "username"?: string; };

export type QuestionBankMembersResponse = { "members": Array<QuestionBankMember>; };

export type QuestionBankACLResponse = { "acl": QuestionBankACL; };

export type UpdateQuestionBankACLRequest = { "expected_revision": number; "bindings": Array<UpdateQuestionBankACLBinding>; "groups": Array<UpdateQuestionBankACLGroup>; };

export type RetireQuestionBankItemRequest = { "expected_revision": number; };

export type QuestionBankSearchItem = { "item": QuestionBankItem; "version": QuestionBankVersion; "statistics_available": boolean; };

export type QuestionBankSearchPage = { "items": Array<QuestionBankSearchItem>; "total": number; "limit": number; "offset": number; "next_cursor"?: string; };

export type QuestionBankImportMapping = { "item_code"?: string; "grade_scope"?: string; "difficulty_band"?: "unclassified" | "easy" | "medium" | "hard"; "cognitive_level"?: "unclassified" | "remember" | "understand" | "apply" | "analyze" | "evaluate" | "create"; "copyright"?: "unknown" | "owned" | "licensed"; "language"?: "zh-CN" | "en"; "intended_use"?: "practice" | "homework" | "quiz" | "exam" | "mock_exam"; "options"?: Array<string>; "knowledge_points"?: Array<string>; "custom_metadata"?: Record<string, unknown>; };

export type QuestionBankImportPreviewSelection = { "question_id": string; "target_bank_id": string; "source_snapshot_id": string; "mapping": QuestionBankImportMapping; };

export type QuestionBankImportPreviewRequest = { "selections": Array<QuestionBankImportPreviewSelection>; };

export type QuestionBankImportIssue = { "code": string; "field"?: string; "message": string; "blocking": boolean; };

export type QuestionBankImportDuplicateHint = { "kind": "exact_bundle" | "same_content_different_scoring" | "similar_content"; "item_id": string; "item_code": string; "version_id": string; "version_no": number; "stem_summary": string; "content_hash": string; "bundle_hash": string; };

export type QuestionBankImportSource = { "exam_id": string; "question_id": string; "question_no": string; "readiness_snapshot_id": string; "configuration_hash": string; "snapshot_hash": string; "assessment_snapshot_id": string; "assessment_snapshot_hash": string; "assessment_snapshot_version": number; "profile_snapshot": Record<string, unknown>; "archetype_snapshot": Record<string, unknown>; "scoring_policy_snapshot": Record<string, unknown>; "source_bank_item_id"?: string; "source_bank_item_version_id"?: string; "source_content_hash"?: string; };

export type QuestionBankImportContent = { "question_type": "single_choice" | "multiple_choice" | "true_false" | "fill_blank" | "numeric" | "formula" | "short_answer" | "calculation" | "essay" | "discussion" | "coding"; "assessment_archetype": "selected_response" | "exact_text" | "numeric_expression" | "structured_steps" | "short_constructed" | "extended_response" | "diagram_graph" | "table_experiment"; "stem": string; "options": Array<string>; "default_score": number; "knowledge_points": Array<string>; "metadata": QuestionBankMetadata; "custom_metadata"?: Record<string, unknown>; };

export type QuestionBankImportPreview = { "question_id": string; "available": boolean; "content": QuestionBankImportContent; "scoring": QuestionBankScoring; "content_hash": string; "bundle_hash": string; "source": QuestionBankImportSource; "issues": Array<QuestionBankImportIssue>; "duplicate_hints": Array<QuestionBankImportDuplicateHint>; "suggested_item_code": string; };

export type QuestionBankImportPreviewItem = { "question_id": string; "status": "ready" | "failed"; "preview"?: QuestionBankImportPreview; "error_code"?: string; "retryable": boolean; };

export type QuestionBankImportPreviewBatch = { "items": Array<QuestionBankImportPreviewItem>; };

export type QuestionBankImportRequest = { "target_bank_id": string; "source_snapshot_id": string; "assessment_snapshot_id": string; "scoring_source": "original_exam"; "dedup_decision": "new_item" | "new_version"; "existing_item_id"?: string; "expected_target_revision": number; "mapping": QuestionBankImportMapping; "command_id": string; "expected_target_schema_version": number; };

export type QuestionBankImportProvenance = { "id": string; "target_bank_id": string; "target_schema_version": number; "source": QuestionBankImportSource; "scoring_source": "original_exam"; "dedup_decision": "new_item" | "new_version"; "linked_item_id"?: string; "mapping": QuestionBankImportMapping; "command_id": string; "created_at": string; };

export type QuestionBankImportResult = { "item": QuestionBankItem; "version": QuestionBankVersion; "duplicate_hints": Array<QuestionBankImportDuplicateHint>; "issues": Array<QuestionBankImportIssue>; "provenance": QuestionBankImportProvenance; };

export type QuestionBankBatchImportItem = { "target_bank_id": string; "source_snapshot_id": string; "assessment_snapshot_id": string; "scoring_source": "original_exam"; "dedup_decision": "new_item" | "new_version"; "existing_item_id"?: string; "expected_target_revision": number; "mapping": QuestionBankImportMapping; "command_id": string; "expected_target_schema_version": number; "question_id": string; };

export type QuestionBankBatchImportRequest = { "items": Array<QuestionBankBatchImportItem>; };

export type QuestionBankBatchImportResultItem = { "question_id": string; "command_id": string; "status": "succeeded" | "failed"; "result"?: QuestionBankImportResult; "error_code"?: string; "retryable": boolean; };

export type QuestionBankBatchImportResult = { "items": Array<QuestionBankBatchImportResultItem>; };

export type ManagementProgress = { "status": "draft" | "configured" | "ready" | "collecting" | "grading" | "reviewing" | "finalized" | "published" | "partially_published" | "ongoing" | "unavailable" | "archived"; "label": string; "total_count": number; "ready_count": number; "published_count": number; "counts": Record<string, number>; "facts_available": boolean; "grading_complete_count"?: number; };

export type ManagementArchiveBlocker = { "code": string; "message": string; "exam_id"?: string; "subject"?: string; };

export type ManagementExam = { "id": string; "school_id": string; "grade_id": string; "name": string; "exam_type": string; "created_by": string; "kind": "session" | "standalone"; "revision": number; "created_at": string; "updated_at": string; "class_ids": Array<string>; "default_class_ids": Array<string>; "inherited_subject_ids": Array<string>; "archived_subject_ids": Array<string>; "exams": Array<ExamSessionChild>; "progress": ManagementProgress; "scope_complete": boolean; "can_manage": boolean; "can_edit": boolean; "can_archive": boolean; "can_restore": boolean; "legacy_archived": boolean; "archived_at"?: string; "archived_by"?: string; "archive_reason"?: string; "archive_blockers"?: Array<ManagementArchiveBlocker>; };

export type ManagementExamResponse = { "exam": ManagementExam; };

export type ManagementExamPage = { "exams": Array<ManagementExam>; "next_cursor": string; "has_more": boolean; };

export type ManagementUpdateRequest = { "name"?: string; "exam_type"?: string; "class_ids"?: Array<string>; "expected_revision": number; "expected_subject_revisions"?: Record<string, number>; };

export type ManagementArchiveRequest = { "expected_revision": number; "expected_subject_revisions"?: Record<string, number>; "command_id": string; "reason"?: string; };

export type ManagementArchiveCheck = { "allowed": boolean; "blockers": Array<ManagementArchiveBlocker>; };

export type ManagementArchiveCheckResponse = { "check": ManagementArchiveCheck; };

export type ManagementArchiveCommandResult = { "command_id": string; "status": "succeeded" | "not_accepted"; "exam"?: ManagementExam; };

export type ManagementArchiveCommandResponse = { "command": ManagementArchiveCommandResult; };

export type ManagedOrganizationUser = { "id": string; "username": string; "display_name": string; "status": string; "roles": Array<string>; "teaching_subjects"?: Array<SubjectCode>; "school_id"?: string; "phone_masked"?: string; "employee_no"?: string; "created_at"?: string; "activated_at"?: string; "last_login_at"?: string; "must_change_password"?: boolean; };

export type ManagedOrganizationUserResponse = { "user": ManagedOrganizationUser; };

export type ManagedOrganizationUserPage = { "users": Array<ManagedOrganizationUser>; "next_cursor": string; "has_more": boolean; };

export type CreateManagedOrganizationUserRequest = { "username"?: string; "phone"?: string; "employee_no"?: string; "display_name": string; "password"?: string; "role_code"?: string; "role_codes"?: Array<string>; "school_id"?: string; "teaching_subjects"?: Array<SubjectCode>; "password_confirm"?: string; };

export type CreateManagedOrganizationUserResponse = { "user": ManagedOrganizationUser; "activation"?: CreatedManagedUserActivation; };

export type UpdateManagedUserAccessRequest = { "role_codes": Array<string>; "expected_roles": Array<string>; "reason": string; };

export type ReviewFrozenAnswerKey = { "id": string; "question_id": string; "answer_version": string; "standard_answer": unknown; "equivalent_answers": Array<unknown>; "tolerance": unknown; "paper_import_id"?: string; "paper_import_candidate_id"?: string; "paper_import_source_refs"?: Array<PaperImportSourceRef>; };

export type ReviewFrozenSolution = { "id": string; "question_id": string; "solution_version": string; "raw_text": string; "steps": Array<{ "step_no": number; "content": string; }>; "source_refs": Array<PaperImportSourceRef>; "verification_status": string; "paper_import_id"?: string; };

export type StudentScorePreviewReference = { "scope": string; "sample_size": number; "statistics_available": boolean; "unavailable_reason"?: string; "mean_score"?: number; "median_score"?: number; "q1"?: number; "q3"?: number; "min_score"?: number; "max_score"?: number; "percentile"?: number; "rank"?: number; };

export type StudentScorePreviewQuestionReference = { "sample_size": number; "mean_score_rate": number; "full_score_rate": number; "zero_score_rate": number; "class_mean_score"?: number; "school_mean_score"?: number; "median_score"?: number; "class_unavailable_reason"?: string; };

export type StudentQuestionScoreComparison = { "class_max_score"?: number; "school_max_score"?: number; "class_mean_score"?: number; "school_mean_score"?: number; };

export type StudentScorePreviewResult = { "exam_id": string; "release_id": string; "release_version": number; "total_score": number; "max_score": number; "overall_total_score": number; "overall_max_score": number; "score_rate": number; "reference"?: StudentScorePreviewReference; "questions"?: Array<StudentPublishedQuestion>; "appeal_window": StudentScoreAppealWindow; };

export type StudentScorePreviewResponse = { "result": StudentScorePreviewResult; "publication_snapshot"?: string; };

export type CreatedManagedUserActivation = { "token": string; "path": string; "expires_at": string; };

export type ExamPaperFileMetadata = { "original_name": string; "content_type": string; "size_bytes": number; "hash_sha256": string; "storage_bucket": string; "storage_key": string; };

export type ExamPaperRecord = { "id": string; "tenant_id": string; "exam_id": string; "file_asset_id": string; "version_no": number; "status": string; "purpose": "question_paper" | "answer_sheet" | ""; "file": ExamPaperFileMetadata; };

export type ExamPaperListResponse = { "papers": Array<ExamPaperRecord>; };

export type RegisterExamPaperRequest = ({ "purpose"?: "question_paper" | "answer_sheet" | "" | null; "file_asset_id"?: string | null; "file"?: { "original_name"?: string | null; "content_type"?: string | null; "size_bytes"?: number | null; "hash_sha256"?: string | null; "storage_bucket"?: string | null; "storage_key"?: string | null; } | null; }) & ({ "file_asset_id": string; } | { "file": RegisterExamPaperSourceMetadata; });

export type RegisterExamPaperSourceMetadata = { "original_name": string; "content_type": string; "storage_key": string; "hash_sha256": string; "size_bytes": number; "storage_bucket"?: string | null; };

export type RegisterExamPaperResponse = { "paper": ExamPaperRecord; "note": string; "duplicate": boolean; };

export type ExamPaperValidationIssue = { "code": string; "message": string; };

export type ExamPaperValidationResponse = { "result": { "valid": boolean; "issues": Array<ExamPaperValidationIssue>; }; };

export type ExamConfigurationReadinessReadResult = (ExamConfigurationReadiness) & ({ "checks": Array<ExamConfigurationReadinessCheck>; "advisories": Array<ExamConfigurationReadinessAdvisory>; "scoring_preview": Array<ReadinessScoringPreview>; });

export type ExamConfigurationReadinessReadResponse = { "readiness": ExamConfigurationReadinessReadResult; };

export type StartExamCollectionResponse = { "readiness": ExamConfigurationReadinessReadResult; "status": "collecting"; };

export type StartExamCollectionConflictReadiness = { "ready": boolean; "confirmed": boolean; "configuration_hash": string; "snapshot_id"?: string; "import_snapshot_available": boolean; "checks": Array<ExamConfigurationReadinessCheck> | null; "advisories": Array<ExamConfigurationReadinessAdvisory> | null; "confirmed_at"?: string; "confirmed_by"?: string; "preparation_confirmed_at"?: string; "preparation_snapshot_id"?: string; "scoring_preview": Array<ReadinessScoringPreview> | null; };

export type StartExamCollectionConflict = (ErrorResponse) & ({ "readiness"?: StartExamCollectionConflictReadiness; });

export type ConfirmExamReadinessRequest = { "expected_configuration_hash"?: string; };

export type ExamConfigurationReadinessCheck = { "code": string; "label": string; "passed": boolean; "severity": "blocker" | "warning"; "message": string; "section": string; };

export type ExamConfigurationReadinessAdvisoryQuestion = { "question_id": string; "question_no": string; "question_type": string; "score": number; };

export type ExamConfigurationReadinessAdvisory = { "code": string; "label": string; "severity": "warning" | "info"; "message": string; "section": string; "score": number; "questions": Array<ExamConfigurationReadinessAdvisoryQuestion>; };

export type ExamConfigurationReadiness = { "ready": boolean; "confirmed": boolean; "configuration_hash": string; "snapshot_id"?: string; "import_snapshot_available": boolean; "checks": Array<ExamConfigurationReadinessCheck> | null; "advisories": Array<ExamConfigurationReadinessAdvisory> | null; "confirmed_at"?: string; "confirmed_by"?: string; "preparation_confirmed_at"?: string; "preparation_snapshot_id"?: string; "scoring_preview"?: Array<ReadinessScoringPreview>; };

export type ExamReadinessConfirmationResponse = { "readiness": ExamConfigurationReadiness; };

export type ExamReadinessConfirmationConflict = { "error": { "code": string; "message": string; }; "readiness"?: ExamConfigurationReadiness; };

export type QuestionAppealReviewOpinion = { "opinion": "support_adjustment" | "do_not_support" | "needs_evidence"; "suggested_score"?: number; "explanation": string; "submitted_at": string; };

export type QuestionAppealReviewOpinionRequest = { "opinion": "support_adjustment" | "do_not_support" | "needs_evidence"; "suggested_score"?: number; "explanation": string; "expected_revision": number; };

export type CaptureScanTemplateRegion = { "id": string; "label"?: string; "x": number; "y": number; "width": number; "height": number; };

export type CaptureScanTemplatePage = { "page_no": number; "width": number; "height": number; "registration_marks": Array<CaptureScanTemplateRegion>; "identity_regions": Array<CaptureScanTemplateRegion>; "question_regions": Array<CaptureScanTemplateRegion>; "grading_groups"?: Array<TemplateGradingGroup>; };

export type CaptureScanTemplate = { "id": string; "name": string; "version_no": number; "page_count": number; "content_hash": string; "binding_revision": number; "layout": { "pages": Array<CaptureScanTemplatePage>; }; };

export type CaptureScanContextResponse = { "batch": CaptureBatch; "exam": { "id": string; "name": string; "subject": string; }; "template_status": "ready" | "missing" | "invalid"; "template_issue"?: string; "template"?: CaptureScanTemplate; };

export type ExamTemplateBinding = { "id": string; "tenant_id": string; "exam_id": string; "template_id": string; "template_content_hash": string; "bound_by": string; "mode": "bound_auto" | "locked_with_guard"; "source": "automatic" | "manual"; "revision": number; "bound_at": string; "updated_at": string; };

export type ExamTemplateBindingState = { "binding": ExamTemplateBinding | null; "revision": number; };

export type ExamTemplateBindingMutationResponse = { "binding": ExamTemplateBinding; "revision": number; };

export type BindExamTemplateRequest = { "template_id": string; "mode"?: "locked_with_guard"; "expected_revision": number; };

export type UnbindExamTemplateRequest = { "expected_revision": number; "reason": string; };

export type QuestionMathRubricDraftAnswerKey = { "id": string; "question_id": string; "answer_version": string; "paper_import_id"?: string; "paper_import_candidate_id"?: string; "standard_answer": unknown; "equivalent_answers": Array<unknown> | null; "tolerance": unknown; "paper_import_source_refs"?: Array<PaperImportSourceRef> | null; };

export type QuestionMathRubricDraftSolution = { "id": string; "question_id": string; "paper_import_id"?: string; "solution_version": string; "raw_text": string; "verification_status": string; "steps": Array<{ "step_no": number; "content": string; }> | null; "source_refs": Array<PaperImportSourceRef> | null; };

export type QuestionMathRubricDraftRubric = { "id": string; "question_id": string; "version": string; "status": string; "paper_import_id"?: string; "paper_import_candidate_id"?: string; "max_score": number; "points": Array<QuestionRubricDraftPoint> | null; "deductions": Array<unknown> | null; "examples": Array<unknown> | null; "paper_import_source_refs"?: Array<PaperImportSourceRef> | null; };

export type QuestionMathRubricDraftExpectedQuestion = { "parent_question_no"?: string; "subquestion_no"?: string; "source_type"?: string; "source_bank_item_id"?: string; "source_bank_item_version_id"?: string; "source_content_hash"?: string; "id": string; "tenant_id": string; "exam_id": string; "exam_paper_id"?: string; "question_no": string; "question_type": string; "score_source"?: string; "stem"?: string; "status": string; "assessment_archetype"?: string; "paper_import_id"?: string; "paper_import_candidate_id"?: string; "options": Array<string> | null; "score": number; "knowledge_points": Array<string> | null; "sort_order": number; "bank_content"?: Record<string, unknown> | null; "answer_area"?: Record<string, unknown> | null; "paper_import_source_refs"?: Array<PaperImportSourceRef> | null; "answer_key"?: QuestionMathRubricDraftAnswerKey | null; "solution"?: QuestionMathRubricDraftSolution | null; "rubric"?: QuestionMathRubricDraftRubric | null; "reference_materials"?: ReferenceMaterialBinding; };

export type CreateQuestionRubricDraftJobRequest = { "expected_question": QuestionMathRubricDraftExpectedQuestion; "solution_segments"?: Array<QuestionRubricSolutionSegment> | null; "request_id": string; "regenerate"?: boolean; };

export type QuestionRubricDraftJobStatus = "queued" | "running" | "cancelling" | "cancelled" | "succeeded" | "failed" | "stale";

export type QuestionRubricDraftJob = { "id": string; "exam_id": string; "question_id": string; "question_no": string; "status": QuestionRubricDraftJobStatus; "request_id": string; "input": QuestionMathRubricDraftRequest; "result"?: MathRubricDraftResponse; "error"?: string; "model_name": string; "attempt": number; "created_at": string; "updated_at": string; };

export type QuestionRubricDraftJobResponse = { "job": QuestionRubricDraftJob; };

export type QuestionRubricDraftJobListResponse = { "jobs": Array<QuestionRubricDraftJob>; "concurrency": 5; };

export type TemplateAnalysisBBox = { "x": number; "y": number; "width": number; "height": number; };

export type AnswerSheetOptionRegion = { "id": string; "label": string; "x": number; "y": number; "width": number; "height": number; };

export type AnswerSheetLayoutRegion = { "id": string; "question_id"?: string; "label"?: string; "x": number; "y": number; "width": number; "height": number; "option_regions"?: Array<AnswerSheetOptionRegion>; "suggestion_confidence"?: number; "suggestion_source"?: string; "origin"?: "model" | "local_detector" | "library" | "human"; "review_state"?: "suggested" | "edited" | "confirmed" | "discarded"; "semantic_check"?: "supported" | "needs_review" | "not_evaluated"; "reason_codes"?: Array<string>; "analysis_run_id"?: string; "option_coordinate_space"?: "question_relative"; "grading_group_id"?: string; "grading_bbox"?: { "x": number; "y": number; "width": number; "height": number; }; };

export type AnswerSheetTemplatePage = { "page_no": number; "width": number; "height": number; "registration_marks": Array<AnswerSheetLayoutRegion>; "identity_regions": Array<AnswerSheetLayoutRegion>; "question_regions": Array<AnswerSheetLayoutRegion>; "grading_groups"?: Array<TemplateGradingGroup>; };

export type AnswerSheetTemplateLayout = { "pages": Array<AnswerSheetTemplatePage>; "omr_profile"?: Record<string, unknown>; "editor_state"?: AnswerSheetTemplateEditorState; };

export type AnswerSheetTemplateEditorCandidate = { "id": string; "page_no": number; "role": "answer" | "objective_group" | "identity" | "uncertain" | "instruction" | "other"; "region": AnswerSheetLayoutRegion; "question_no"?: string; };

export type AnswerSheetTemplateEditorState = { "version": 1; "source_sha256": string; "candidates": Array<AnswerSheetTemplateEditorCandidate>; };

export type AnswerSheetTemplate = { "id": string; "tenant_id": string; "exam_id": string; "exam_paper_id": string; "version_no": number; "revision": number; "name": string; "status": "draft" | "locked" | "retired"; "page_count": number; "layout": AnswerSheetTemplateLayout; "content_hash": string; "created_by": string; "locked_by"?: string; "locked_at"?: string; "created_at": string; "updated_at": string; };

export type AnswerSheetTemplateResponse = { "template": AnswerSheetTemplate; };

export type LockAnswerSheetTemplateRequest = { "expected_revision": number; };

export type AnswerSheetLibraryRegion = { "id": string; "label"?: string; "x": number; "y": number; "width": number; "height": number; "option_regions"?: Array<AnswerSheetOptionRegion>; "question_no": string; "question_type": string; "option_coordinate_space"?: "question_relative"; "grading_group_id"?: string; "grading_bbox"?: { "x": number; "y": number; "width": number; "height": number; }; };

export type AnswerSheetLibraryPage = { "page_no": number; "width": number; "height": number; "registration_marks": Array<AnswerSheetLayoutRegion>; "identity_regions": Array<AnswerSheetLayoutRegion>; "question_regions": Array<AnswerSheetLibraryRegion>; "grading_groups"?: Array<TemplateLibraryGradingGroup>; };

export type AnswerSheetTemplateLibraryVersion = { "id": string; "tenant_id": string; "school_id": string; "name": string; "version_no": 1; "page_count": number; "layout": { "pages": Array<AnswerSheetLibraryPage>; }; "source_sha256": string; "content_hash": string; "reviewed_by": string; "reviewed_at": string; };

export type PublishAnswerSheetTemplateRequest = { "name": string; "expected_revision": number; "confirmed_blank_reference": true; "confirmed_reusable_layout": true; };

export type AnswerSheetTemplateLibraryResponse = { "library": AnswerSheetTemplateLibraryVersion; };

export type AnswerSheetTemplateLibraryListResponse = { "libraries": Array<AnswerSheetTemplateLibraryVersion>; };

export type AnswerSheetReferencePaper = { "id": string; "tenant_id": string; "exam_id": string; "file_asset_id": string; "version_no": number; "status": string; "purpose": "answer_sheet"; "file": { "original_name": string; "content_type": string; "size_bytes": number; "hash_sha256": string; "storage_bucket": string; "storage_key": string; }; };

export type AnswerSheetTemplateLibraryInstance = { "template": AnswerSheetTemplate; "paper": AnswerSheetReferencePaper; "reused": boolean; };

export type ResolveAnswerSheetTemplateRequest = { "exam_paper_id": string; };

export type AnswerSheetTemplateLibraryResolution = { "status": "matched" | "unknown" | "ambiguous"; "candidates": Array<AnswerSheetTemplateLibraryVersion>; "instance"?: AnswerSheetTemplateLibraryInstance; };

export type TemplateAnalysisGeometry = { "candidate_id": string; "bbox": TemplateAnalysisBBox; "evidence_refs": Array<string>; };

export type AnalyzeAnswerSheetPageRequest = { "expected_revision": number; "expected_source_sha256": string; "page_no": number; "width": number; "height": number; "media_type": "image/png" | "image/jpeg"; "data_base64": string; "sha256": string; "candidates": Array<TemplateAnalysisGeometry>; "writing_state": "blank" | "written" | "unknown"; };

export type TemplateAnalyzedRegion = { "origin"?: "model" | "local_detector"; "semantic_check"?: "supported" | "needs_review" | "not_evaluated"; "page_no": number; "candidate_id": string; "printed_question_label": string | null; "identity_label"?: "姓名" | "学号" | "准考证号" | "考号" | "班级" | "学校" | "条码" | "二维码" | "身份信息" | null; "role": "answer" | "objective_group" | "identity" | "instruction" | "other" | "uncertain"; "source_bbox": TemplateAnalysisBBox; "proposed_bbox": TemplateAnalysisBBox; "objective_items"?: Array<TemplateAnalyzedObjectiveItem>; "association_status": "associated" | "unassociated" | "ambiguous"; "evidence_refs": Array<string>; "reason_codes": Array<string>; };

export type TemplateAnalyzedObjectiveItem = { "printed_question_label": string; "bbox": TemplateAnalysisBBox; "options": Array<TemplateAnalyzedObjectiveOption>; };

export type TemplateAnalyzedObjectiveOption = { "label": string; "bbox": TemplateAnalysisBBox; };

export type TemplatePageAnalysis = { "request_id": string; "schema_version": "answer-sheet-analysis-v1"; "page_no": number; "status": "review_required"; "semantic_status": "completed" | "not_configured" | "failed" | "not_applicable"; "semantic_error": Record<string, unknown> | null; "coordinate_space": "source_display_normalized"; "source_sha256": string; "candidates": Array<TemplateAnalyzedRegion>; "reason_codes": Array<string>; "model_identity": Record<string, string> | null; "versions": Record<string, string>; "model_usage": Record<string, unknown> | null; };

export type AnalyzeAnswerSheetPageResponse = { "template_id": string; "template_revision": number; "source_sha256": string; "analysis": TemplatePageAnalysis; };

export type AnswerSheetModelSelection = { "revision": string; "mode": "unconfigured" | "model"; "model_config_id"?: string; "updated_at"?: string; };

export type AnswerSheetModelSelectionInput = { "tenant_id": string; "expected_revision": string; "mode": "unconfigured" | "model"; "model_config_id"?: string; };

export type AnalyzeAnswerSheetObjectiveGridRequest = { "expected_revision": number; "expected_source_sha256": string; "page_no": number; "width": number; "height": number; "media_type": "image/png" | "image/jpeg"; "data_base64": string; "sha256": string; "block_bbox": TemplateAnalysisBBox; "option_count": number; "option_orientation": "horizontal" | "vertical"; };

export type ObjectiveGridOption = { "bbox": TemplateAnalysisBBox; };

export type ObjectiveGridGroup = { "group_id": string; "bbox": TemplateAnalysisBBox; "options": Array<ObjectiveGridOption>; "reason_codes": Array<string>; };

export type ObjectiveGridAnalysis = { "request_id": string; "schema_version": "answer-sheet-objective-grid-v1"; "status": "review_required"; "coordinate_space": "source_display_normalized"; "page_no": number; "source_sha256": string; "block_bbox": TemplateAnalysisBBox; "groups": Array<ObjectiveGridGroup>; "reason_codes": Array<string>; "versions": { "algorithm": string; }; };

export type AnalyzeAnswerSheetObjectiveGridResponse = { "template_id": string; "template_revision": number; "source_sha256": string; "analysis": ObjectiveGridAnalysis; };

export type AnswerSheetPageOrderPage = { "page_id": string; "width": number; "height": number; "media_type": "image/jpeg"; "data_base64": string; "sha256": string; };

export type AnalyzeAnswerSheetPageOrderRequest = { "pages": Array<AnswerSheetPageOrderPage>; };

export type AnalyzeAnswerSheetPageOrderResponse = { "status": "ordered" | "uncertain"; "page_order": Array<string>; "reason_codes": Array<string>; "model_identity": { "provider_key": string; "model_name": string; "model_version": string; }; };

export type DeleteAnswerSheetSourceResponse = { "deleted": true; "paper_id": string; "deleted_template_ids": Array<string>; };

export type ChatModelAccess = { "revision": string; "model_ids": Array<string>; };

export type ChatModelAccessInput = { "tenant_id": string; "expected_revision": string; "model_ids": Array<string>; };

export type OrganizationGrade = { "id": string; "tenant_id": string; "school_id": string; "name": string; "status": string; "academic_year"?: string; "education_stage"?: string; "academic_year_id"?: string; "grade_cohort_id"?: string; "level_no"?: number; "entry_year"?: number; };

export type OrganizationClass = { "id": string; "tenant_id": string; "school_id": string; "name": string; "status": string; "grade_id": string; "academic_year_id"?: string; "grade_cohort_id"?: string; "code": string; "class_no"?: number; };

export type OrganizationStudent = { "id": string; "tenant_id": string; "school_id": string; "name": string; "status": string; "class_id": string; "academic_year_id"?: string; "grade_cohort_id"?: string; "student_no": string; "gender"?: string; "admission_year"?: number; "must_change_password"?: boolean; "account_status"?: "not_provisioned" | "active" | "disabled"; "login_account"?: string; "login_school_code"?: string; };

export type UpdateOrganizationGradeRequest = { "name"?: string; "level_no"?: 7 | 8 | 9 | 10 | 11 | 12; };

export type UpdateOrganizationClassRequest = { "name"?: string; "code"?: string; };

export type UpdateOrganizationStudentRequest = { "name"?: string; "student_no"?: string; "gender"?: "" | "male" | "female" | "unknown"; "status"?: "active" | "inactive"; };

export type OrganizationGradeResponse = { "grade": OrganizationGrade; };

export type OrganizationClassResponse = { "class": OrganizationClass; };

export type OrganizationStudentResponse = { "student": OrganizationStudent; };

export type UpdateManagedUserProfileRequest = { "display_name": string; "employee_no": string; "phone"?: string; "expected_display_name": string; "expected_employee_no": string; "expected_phone_masked": string; "teaching_subjects"?: Array<SubjectCode>; "expected_teaching_subjects"?: Array<SubjectCode>; };

export type ManagedUserProfileResponse = { "user": ManagedOrganizationUser; "login_identity_changed": boolean; };

export type DeleteOrganizationStudentResponse = { "student_id": string; "deleted": true; };

export type PersonalReviewBookmark = { "id": string | null; "task_id": string; "marked": boolean; "reason": string; "revision": number; "marked_at"?: string; "can_edit_reason": boolean; };

export type PersonalReviewBookmarkStateResponse = { "bookmark": PersonalReviewBookmark; };

export type PersonalReviewBookmarkPut = { "expected_revision": number; "reason": string; };

export type PersonalReviewBookmarkDelete = { "expected_revision": number; };

export type PersonalReviewBookmarkAcknowledgement = { "bookmark_id": string; "revision": number; "marked": boolean; };

export type PersonalReviewBookmarkCleanupItem = { "bookmark_id": string; "revision": number; };

export type PersonalReviewBookmarkCleanupResponse = { "items": Array<PersonalReviewBookmarkCleanupItem>; };

export type PersonalReviewBookmarkListItem = { "id": string | null; "task_id": string; "marked": boolean; "reason": string; "revision": number; "marked_at"?: string; "can_edit_reason": boolean; "exam_id": string; "exam_name": string; "question_id": string; "question_no": string; "subject": string; "anonymous_code": string; "state": "processable" | "submitted"; };

export type PersonalReviewBookmarkListResponse = { "items": Array<PersonalReviewBookmarkListItem>; "total_count": number; "next_cursor"?: string; "exams": Array<{ "id": string; "name": string; }>; "questions": Array<{ "id": string; "question_no": string; }>; };

export type PersonalReviewBookmarkEvidenceTask = { "id": string; "exam_id": string; "exam_name": string; "question_id": string; "question_no": string; "subject": string; "anonymous_code": string; "state": "processable" | "submitted"; "max_score": number; };

export type PersonalReviewBookmarkEvidencePoint = { "id": string; "description": string; "score": number; };

export type PersonalReviewBookmarkEvidenceRubric = { "max_score": number; "points": Array<PersonalReviewBookmarkEvidencePoint>; };

export type PersonalReviewBookmarkEvidenceQuestion = { "stem": string; "options": Array<string>; "rubric": PersonalReviewBookmarkEvidenceRubric; };

export type PersonalReviewBookmarkOwnSubmission = { "score": number; "max_score": number; "rubric_selections": Array<{ "point_id": string; "score": number; }>; "submitted_at": string; };

export type PersonalReviewBookmarkEvidenceAnswer = { "text": string; "text_binding": "unverified" | "unavailable"; "image_url": string; "evidence_version": string; "image_available": boolean; "material_change": "changed" | "unchanged" | "unknown"; };

export type PersonalReviewBookmarkContext = { "bookmark": PersonalReviewBookmark; "task": PersonalReviewBookmarkEvidenceTask; "question": PersonalReviewBookmarkEvidenceQuestion; "own_submission"?: PersonalReviewBookmarkOwnSubmission; "answer": PersonalReviewBookmarkEvidenceAnswer; "readonly": true; };

export type TemplateRegionBBox = { "x": number; "y": number; "width": number; "height": number; };

export type TemplateGradingGroup = { "group_id": string; "question_ids": Array<string>; "bbox": TemplateRegionBBox; };

export type TemplateLibraryGradingGroup = { "group_id": string; "question_nos": Array<string>; "bbox": TemplateRegionBBox; };

export type ReviewGradingGroupTaskRef = { "id": string; "question_id": string; "question_no": string; "status": string; "revision": number; };

export type ReferencePixelBox = { "x": number; "y": number; "width": number; "height": number; };

export type ReferenceMaterialSource = { "page_ref": string; "name": string; "kind": "import_image" | "decoded_page" | "question_bank"; "page_no": number; "sha256": string; "source_sha256": string; "width": number; "height": number; "source_version": string; };

export type ReferenceMaterialItem = { "id": string; "crop_ref": string; "role": "" | "question_diagram" | "reference_solution"; "ordinal": number; "required": true; "sha256": string; "width": number; "height": number; "size_bytes": number; "pixel_bbox": ReferencePixelBox; "source": ReferenceMaterialSource; };

export type ReferenceMaterialBinding = { "manifest_id": string; "mode": "text_only" | "reference_images"; "revision": number; "content_hash": string; "image_count": number; };

export type QuestionReferenceMaterials = { "manifest_id"?: string; "mode": "legacy_unrecorded" | "text_only" | "reference_images"; "revision": number; "content_hash"?: string; "authorization_revision"?: number; "use_state"?: "active" | "withdrawn"; "frozen": boolean; "items": Array<ReferenceMaterialItem>; "created_by"?: string; "created_at"?: string; };

export type ReferenceMaterialCropRequest = { "command_id": string; "page_ref": string; "page_sha256": string; "page_width": number; "page_height": number; "pixel_bbox": ReferencePixelBox; };

export type SaveReferenceMaterialsRequest = { "command_id": string; "expected_revision": number; "mode": "text_only" | "reference_images"; "items": Array<{ "crop_ref": string; "role": "question_diagram" | "reference_solution"; "ordinal": number; }>; };

export type WithdrawReferenceMaterialsRequest = { "command_id": string; "expected_authorization_revision": number; "reason": string; };

export type ReferenceMaterialsResponse = { "materials": QuestionReferenceMaterials; };

export type ReferenceMaterialSourcesResponse = { "sources": Array<ReferenceMaterialSource>; };

export type ReferenceMaterialCropResponse = { "crop": ReferenceMaterialItem; };

export type ReferenceMaterialCommandResponse = { "command": { "command_id": string; "status": "not_accepted" | "processing" | "succeeded" | "rejected" | "unknown" | "takeover_ready"; "operation"?: string; "target_id"?: string; "result"?: ReferenceMaterialItem | QuestionReferenceMaterials; }; };

export type MaterialReceiptSummary = { "stage": "prepared" | "provider_request_attempted" | "provider_response_received" | "failed_before_send" | "unknown_after_attempt"; "manifest_hash": string; "image_count": number; "permit_consumed": boolean; "recorded_at": string; };

export type MaterialPermitRecordRequest = { "stage": "consume" | "provider_request_attempted" | "provider_response_received" | "unknown_after_attempt" | "failed_before_send"; "request_binding_hash": string; "wire_payload_hash": string; "usage"?: Record<string, number>; "usage_state"?: "reported" | "partial" | "unavailable"; };

export type MaterialPermitRecordResponse = { "accepted": true; };

export type ReadinessScoringProfile = { "id": string; "code": string; "education_stage": string; "subject_code": string; "version": number; };

export type ReadinessScoringPreview = { "question_id": string; "question_no": string; "scoring_policy": QuestionScoringPolicy; "source": "saved" | "default" | "snapshot"; "profile": ReadinessScoringProfile; "archetype_code": string; "risk_tier": string; "allowed_evidence_types": Array<string>; "reason": string; "blocking_reason"?: string; "blocking_section"?: "exam" | "questions"; "processing_mode"?: string; };

export type CaptureFileRegisterRequest = { "file_asset_id": string; "idempotency_key": string; "upload_group_id"?: string; "upload_group_file_count"?: number; "upload_group_file_index"?: number; "pages_per_student"?: number; };

export type CaptureFile = { "id": string; "tenant_id"?: string; "capture_batch_id": string; "file_asset_id": string; "original_name": string; "content_type": string; "sha256": string; "status": string; "idempotency_key"?: string; "uploaded_by"?: string; "created_at": string; "byte_size": number; "page_count": number; "upload_group_id"?: string; "upload_group_file_count"?: number; "upload_group_file_index"?: number; "pages_per_student"?: number; "error_code"?: string; };

export type CaptureFileResponse = { "file": CaptureFile; };

export type CaptureCollectionEntry = { "student_id": string; "student_no": string; "student_name": string; "class_name": string; "status": "missing" | "processing" | "needs_attention" | "ready" | "absent"; "code": string; "batch_id"?: string; "submission_id"?: string; "reason"?: string; "expected_pages": number; "actual_pages": number; };

export type CaptureCollectionIssue = { "id": string; "kind": "file" | "submission" | "batch" | "upload"; "code": string; "name": string; "batch_id": string; "submission_id"?: string; "file_id"?: string; };

export type CaptureCollectionSummary = { "exam_id": string; "exam_status": string; "completed_by"?: string; "completed_at"?: string; "revision": number; "pages_per_student": number; "roster_count": number; "required_count": number; "ready_count": number; "absent_count": number; "pending_count": number; "closed": boolean; "can_complete": boolean; "blockers": Array<string>; "entries": Array<CaptureCollectionEntry>; "issues": Array<CaptureCollectionIssue>; };

export type CaptureCollectionResponse = { "summary": CaptureCollectionSummary; };

export type CompleteCaptureCollectionRequest = { "revision": number; "idempotency_key": string; "reason"?: string; };

export type ExcludeCaptureFileRequest = { "reason": string; "replacement_file_id"?: string; };

export type QuestionBankReferenceMaterials = { "source_exam_id": string; "source_question_id": string; "manifest_id": string; "mode": "reference_images"; "revision": number; "content_hash": string; "image_count": number; "items": Array<QuestionBankReferenceMaterialItem>; };

export type QuestionBankReferenceMaterialItem = { "id": string; "crop_ref": string; "role": "question_diagram" | "reference_solution"; "ordinal": number; "required": true; "sha256": string; "width": number; "height": number; "size_bytes": number; "pixel_bbox": ReferencePixelBox; "source": ReferenceMaterialSource; };

export type ManagedModelAPIConfigUpdateInput = ({ "display_name"?: string; "adapter_type"?: string; "base_url"?: string; "model_name"?: string; "model_version"?: string; "region"?: string; "api_key"?: string; "status"?: string; "is_default"?: boolean; "expected_updated_at": string; "credential_only"?: boolean; "context_policy"?: ManagedModelContextPolicy; }) & ({ "credential_only"?: false; "display_name": string; "adapter_type": string; "base_url": string; "model_name": string; "model_version": string; "region": string; "status": string; "is_default": boolean; } | { "credential_only": true; "api_key": string; "expected_updated_at": string; });

export type ManagedModelAPIConfig = ({ "id": string; "tenant_id": string; "provider_key"?: string; "display_name": string; "adapter_type": string; "base_url": string; "model_name": string; "model_version": string; "region": string; "capability_profile"?: string; "health_state"?: string; "credential_hint"?: string; "status": string; "last_test_status"?: string; "last_text_status"?: string; "last_capability_status"?: string; "config_source"?: string; "provider_registry_version"?: string; "credential_configured": boolean; "is_default": boolean; "created_at"?: string; "updated_at": string; "modalities"?: Array<string> | null; "pricing_policy"?: Record<string, unknown> | null; "data_policy"?: Record<string, unknown> | null; "last_text_usage"?: Record<string, unknown> | null; "last_text_diagnostic"?: Record<string, unknown> | null; "last_capability_usage"?: Record<string, unknown> | null; "last_capability_diagnostic"?: Record<string, unknown> | null; "context_policy"?: ManagedModelContextPolicy; } & Record<string, unknown>);

export type ManagedModelAPIConfigResponse = { "config": ManagedModelAPIConfig; };

export type QuestionBankHandoff = { "revision": number; "reviewer_id"?: string; "publisher_id"?: string; "claimed_by"?: string; "claimed_at"?: string; "updated_at": string; };

export type QuestionBankHandoffRequest = { "expected_revision": number; "expected_handoff_revision": number; "reviewer_id": string; "publisher_id": string; };

export type QuestionBankClaimRequest = { "expected_revision": number; "expected_handoff_revision": number; };

export type QuestionBankHandoffEvent = { "id": string; "version_id": string; "handoff_revision": number; "content_revision": number; "kind": "assigned" | "reassigned" | "claimed" | "approved" | "published" | "returned"; "actor_id": string; "recipient_id"?: string; "created_at": string; };

export type QuestionBankHandoffEventsResponse = { "events": Array<QuestionBankHandoffEvent>; };

export type AIEligibilityDecisionSummary = { "id": string; "tenant_id": string; "run_item_id": string; "subject_code": string; "education_stage": string; "archetype_code": string; "risk_tier": string; "decision": ScoringMode; "external_ai_allowed": boolean; "created_at": string; };

export type AIEligibilityDecisionPage = { "decisions": Array<AIEligibilityDecisionSummary>; "next_cursor": string; "has_more": boolean; };

export type AuditLog = { "id": string; "tenant_id": string; "actor_id"?: string; "action": string; "target_type": string; "target_id"?: string; "reason"?: string; "ip_address"?: string; "user_agent"?: string; "request_id"?: string; "before_value"?: Record<string, unknown>; "after_value"?: Record<string, unknown>; "created_at": string; };

export type PrintPackageRequestReceipt = { "status": "inline"; "page_count": number; } | PrintPackageJobReceipt;

export type PrintPackageJobReceipt = { "export_id": string; "status": "queued" | "running" | "succeeded" | "failed" | "expired"; "file_id"?: string; "download_url"?: string; "sha256"?: string; "page_count"?: number; };

export type AuditExportReceipt = { "export_id": string; "status": "queued" | "running" | "succeeded" | "failed" | "expired"; "file_id"?: string; "download_url"?: string; "sha256"?: string; "row_count"?: number; };

export type AuditLogPage = { "audit_logs": Array<AuditLog>; "next_cursor": string; "has_more": boolean; };

export type PublicSchoolNameResponse = { "school": { "code": string; "name": string; }; };

export type SubjectiveGradingSource = { "answer_segment_id": string; "question_id": string; "question_no": string; "submission_label": string; "question_type": string; "unavailable_reason": string; "ready": boolean; };

export type SubjectiveGradingSourcePage = { "sources": Array<SubjectiveGradingSource>; "next_cursor": string; "has_more": boolean; };

export type PrivateOpinionDraft = { "source": string; "source_revision": number; "values": Record<string, unknown>; "updated_at": string; "expires_at": string; };

export type PrivateOpinionDraftResponse = { "revision": number; "source": string; "source_revision": number; "draft": PrivateOpinionDraft | null; };

export type PutPrivateOpinionDraftRequest = { "source": string; "source_revision": number; "expected_revision": number; "values": Record<string, unknown>; };

export type DeletePrivateOpinionDraftRequest = { "expected_revision": number; };

export type CalibrationSchoolTemplate = { "id": string; "school_id": string; "source_exam_id": string; "source_question_id": string; "approved_by": string; "withdrawn_by"?: string; "subject": string; "name": string; "source_policy_revision": number; "policy": CalibrationPolicy; "status": "approved" | "withdrawn"; "revision": number; "approved_at": string; "withdrawn_at"?: string; "withdraw_reason"?: string; };

export type CalibrationSchoolTemplateDirectory = { "templates": Array<CalibrationSchoolTemplate>; "capabilities": { "can_approve": boolean; "can_withdraw": boolean; }; "question": { "school_id": string; "subject": string; "archetype_code": string; "max_score": number; }; };

export type ApproveCalibrationSchoolTemplateRequest = { "name": string; "source_policy_revision": number; };

export type WithdrawCalibrationSchoolTemplateRequest = { "expected_revision": number; "reason": string; };

export type CalibrationSchoolTemplateResponse = { "template": CalibrationSchoolTemplate; };

export type ReviewQuestionStatistics = { "question_id": string; "question_no": string; "graded_count": number; "full_score_count": number; "correct_rate": number | null; "average_score_rate": number | null; "average_score"?: number | null; };

export type ReviewStatistics = { "exam_id": string; "scope": "personal" | "exam"; "graded_count": number; "full_score_count": number; "correct_rate": number | null; "average_score_rate": number | null; "questions": Array<ReviewQuestionStatistics>; "updated_at": string; };

export type CreateOrganizationGradeRequest = { "school_id": string; "name": string; "level_no"?: number; "education_stage"?: "junior" | "senior"; "academic_year"?: string; "entry_year"?: number; "status"?: string; };

export type OrganizationGradeListResponse = { "grades": Array<OrganizationGrade>; };

export type CreateOrganizationClassRequest = { "school_id": string; "grade_id": string; "name": string; "code": string; "status"?: string; };

export type OrganizationClassListResponse = { "classes": Array<OrganizationClass>; };

export type OrganizationStudentEnrollment = { "id": string; "student_id": string; "school_id": string; "academic_year_id": string; "academic_year_name": string; "grade_cohort_id": string; "grade_cohort_name": string; "class_id": string; "class_name": string; "status": string; "start_date": string; "end_date"?: string; };

export type TransferOrganizationStudentRequest = { "class_id": string; "start_date"?: string; };

export type TransferOrganizationStudentResponse = { "enrollment": OrganizationStudentEnrollment; };

export type SeedObservation = { "id": string; "exam_id": string; "question_id": string; "grader_id": string; "gold_paper_id": string; "gold_version": number; "submitted_score": number; "reference_score": number; "rubric_selections": Record<string, unknown> | null; "error": number; "rubric_agreement"?: number; "observation_kind": "trait" | "criterion"; "trait_observation"?: Record<string, unknown>; "criterion_observation"?: Record<string, unknown>; "observed_at": string; };

export type SeedObservationListResponse = { "observations": Array<SeedObservation>; "next_cursor": string; "has_more": boolean; };

export type CaptureBatchActionRequest = { "reason"?: string; };

export type CaptureImageQualityIssue = { "code": string; "severity": string; "action": string; "metric"?: string; "observed"?: unknown; "threshold"?: unknown; "rule_id"?: string; "parameters"?: Record<string, unknown>; };

export type CaptureImageQualityRun = { "id": string; "tenant_id": string; "submission_id": string; "submission_page_id": string; "page_no": number; "source_file_asset_id": string; "source_sha256": string; "processing_status": string; "profile_name": string; "profile_version": string; "profile_config_hash": string; "metric_schema_version": string; "report_schema_version": string; "quality_report": Record<string, unknown>; "quality_issues": Array<CaptureImageQualityIssue>; "normalization_transform": Record<string, unknown>; "attempt_no": number; "error_detail": Record<string, unknown>; "created_at": string; "download_url"?: string; "normalized_file_asset_id"?: string; "quality_status"?: string; "worker_service"?: string; "worker_instance_id"?: string; "result_version"?: string; "lease_expires_at"?: string; "started_at"?: string; "completed_at"?: string; "duration_ms"?: number; "error_code"?: string; };

export type CaptureImageQualityRunsResponse = { "runs": Array<CaptureImageQualityRun>; };

export type CaptureQualityOverrideRequest = { "reason": string; };

export type CaptureQualityOverrideResponse = { "page": SubmissionDetailPage; "registration_runs": Array<CaptureRegistrationRun>; };

export type CaptureRegistrationQueueResponse = { "runs": Array<CaptureRegistrationRun>; };

export type CaptureRegistrationConfirmRequest = { "reason": string; };

export type CaptureRegistrationRunResponse = { "run": CaptureRegistrationRun; };

export type CaptureNormalizedPoint = { "x": number; "y": number; };

export type CaptureRegistrationCorrectionCreateRequest = { "page_revision": number; "source_points": Array<CaptureNormalizedPoint>; "template_points": Array<CaptureNormalizedPoint>; "advanced_anchor_mode"?: boolean; };

export type CaptureRegistrationCorrectionPreviewRequest = { "revision": number; };

export type CaptureRegistrationCorrectionDecisionRequest = { "revision": number; "reason": string; };

export type CaptureRegistrationCorrectionContext = { "registration_run_id": string; "capture_page_id": string; "exam_id": string; "page_revision": number; "page_no": number; "source_file_asset_id": string; "template_file_asset_id": string; "template_content_type": string; "template_width": number; "template_height": number; };

export type CaptureRegistrationCorrectionContextResponse = { "context": CaptureRegistrationCorrectionContext; };

export type CaptureRegistrationPreviewSegment = { "question_id": string; "label": string; "normalized_bbox": Record<string, unknown> | null; "pixel_bbox": Record<string, unknown> | null; "file_asset_id": string; "sha256": string; "upload_intent_id"?: string; };

export type CaptureRegistrationCorrection = { "id": string; "capture_page_id": string; "base_registration_run_id": string; "source_page_revision": number; "template_id": string; "template_content_hash": string; "page_no": number; "source_points": Array<CaptureNormalizedPoint>; "template_points": Array<CaptureNormalizedPoint>; "advanced_anchor_mode": boolean; "status": "draft" | "queued" | "preview_ready" | "failed" | "expired" | "superseded" | "applied" | "undone"; "revision": number; "attempt_count": number; "preview_segments": Array<CaptureRegistrationPreviewSegment>; "source_to_template_matrix": Array<unknown>; "template_to_source_matrix": Array<unknown>; "validation_report": Record<string, unknown>; "expires_at": string; "created_at": string; "applied_registration_run_id"?: string; "preview_registered_file_asset_id"?: string; "coverage"?: number; "reprojection_error"?: number; "previous_registration_snapshot"?: Record<string, unknown>; "runtime_task_id"?: string; "error_code"?: string; "applied_at"?: string; "undone_at"?: string; };

export type CaptureRegistrationCorrectionResponse = { "correction": CaptureRegistrationCorrection; };

export type CaptureBatchActionResponse = { "batch": CaptureBatchDetailItem; };

export type CapturePageUpdateRequest = { "revision": number; "rotation_degrees"?: number | null; "sequence_no"?: number | null; };

export type CapturePageMatchRequest = { "revision": number; "page_no": number; "reason"?: string; };

export type CapturePageLifecycleRequest = { "revision": number; "reason": string; };

export type CapturePageActionResponse = { "page": CaptureBatchPage; };

export type CaptureBatchPage = { "id": string; "tenant_id": string; "capture_batch_id": string; "capture_file_id": string; "source_index": number; "submission_id"?: string; "submission_page_id"?: string; "assigned_page_no"?: number; "sequence_no": number; "rotation_degrees": number; "decoded_file_asset_id": string; "barcode_student_id"?: string; "barcode_template_id"?: string; "sheet_serial"?: string; "status": string; "duplicate_of_page_id"?: string; "revision": number; "page_identity": Record<string, unknown>; "match_candidates": Array<unknown>; "manual_override": Record<string, unknown>; "created_at": string; };

export type CaptureBatchDetailResponse = { "batch": CaptureBatchDetailItem; "has_pending_files"?: boolean; "has_processable_files"?: boolean; "quality_counts"?: CaptureBatchQualityCounts; "files"?: Array<CaptureFile>; "pages"?: Array<CaptureBatchPage>; "processing_summaries"?: Array<ProcessingSummary>; };

export type CaptureBatchDetailItem = (CaptureBatch) & ({ "purpose": string; "file_count": number; "page_count": number; "submission_count": number; "normal_count": number; "review_count": number; "failed_count": number; });

export type CaptureRegistrationRun = { "id": string; "capture_page_id": string; "submission_page_id": string; "source_file_asset_id": string; "template_id": string; "template_content_hash": string; "routing_mode": string; "guard_report": Record<string, unknown>; "page_no": number; "processing_status": string; "match_status"?: string; "confidence"?: number; "method"?: string; "profile_version": string; "source_to_template_matrix": Array<unknown>; "template_to_source_matrix": Array<unknown>; "feature_count": number; "match_count": number; "inlier_count": number; "inlier_ratio"?: number; "reprojection_error"?: number; "registered_file_asset_id"?: string; "runtime_task_id"?: string; "error_code"?: string; "created_at": string; };

export type CaptureRegistrationRunListResponse = { "runs": Array<CaptureRegistrationRun>; "has_more": boolean; "next_cursor": string; };

export type CaptureBatchFileListResponse = { "files": Array<CaptureFile>; "has_more": boolean; "next_cursor": string; };

export type CaptureBatchSubmissionListResponse = { "submissions": Array<{ "submission_id": string; "page_count": number; "ready_page_count"?: number; "grouping_blocked"?: boolean; }>; "has_more": boolean; "next_cursor": string; };

export type CaptureSubmissionProcessingSummary = { "submission_id": string; "total_pages": number; "ready_pages": number; "blocked_pages": number; "pending_pages": number; "can_complete": boolean; "blockers": Array<{ "page_id": string; "page_no": number; "registration_run_id"?: string; "stage": string; "code": string; "action": string; }>; };

export type CaptureBatchQualityCounts = { "all": number; "attention": number; "passed": number; "pending": number; };

export type CaptureBatchUploadGroup = { "upload_group_id": string; "expected_file_count": number; "registered_file_count": number; "pages_per_student": number; "decoded_page_count": number; "failed_file_count": number; "duplicate_file_count": number; "waiting_files": boolean; "incomplete_pages": boolean; "identity_conflict": boolean; };

export type CaptureBatchUploadGroupListResponse = { "groups": Array<CaptureBatchUploadGroup>; "has_more": boolean; "next_cursor": string; };

export type CaptureBatchPageListResponse = { "pages": Array<CaptureBatchPage>; "next_cursor": string; "has_more": boolean; };

export type SeedSamplingPolicy = { "id": string; "exam_id": string; "question_id": string; "rate": number; "min_interval": number; "max_interval": number; "active_gold_fingerprint": string; "status": "active" | "paused"; "revision": number; "created_by": string; "created_at": string; "updated_at": string; "needs_confirmation"?: boolean; "confirmation_reason"?: "gold_set_changed" | "gold_set_missing"; };

export type SeedSamplingPolicyResponse = { "policy": SeedSamplingPolicy; };

export type PutSeedSamplingPolicyRequest = { "rate": number; "min_interval": number; "max_interval": number; "status": "active" | "paused"; "expected_revision": number; };

export type AccountProfile = { "id": string; "username": string; "display_name": string; "phone_masked": string; "employee_no": string; "school_id": string; "teaching_subjects": Array<string>; "roles": Array<string>; };

export type AccountProfileResponse = { "profile": AccountProfile; };

export type UpdateAccountProfileRequest = { "display_name": string; "employee_no": string; "phone"?: string; "expected_display_name": string; "expected_employee_no": string; "expected_phone_masked": string; };

export type UpdateAccountProfileResponse = { "profile": AccountProfile; "login_identity_changed": boolean; };

export type RestartQuestionAppealReviewRequest = { "expected_revision": number; "reason": string; };

export type CreateOrganizationStudentRequest = { "school_id": string; "class_id": string; "student_no": string; "name": string; "gender"?: "" | "male" | "female" | "unknown"; "password": string; "password_confirm": string; };

export type OpenOrganizationStudentAccountRequest = { "password": string; "password_confirm": string; };

export type OrganizationStudentPage = { "students": Array<OrganizationStudent>; "next_cursor": string; "has_more": boolean; };

export type CaptureStudentPrintLayout = { "source_sha256": string; "pages": Array<CaptureStudentPrintQRPage>; };

export type CaptureIssuedStudentBarcodes = { "print_batch_id": string; "template_id": string; "template_content_hash": string; "kid": string; "students": Array<CaptureIssuedStudentBarcodeSet> | null; "issued_at": string; };

export type CaptureStudentSheet = { "sheet_serial": string; "print_batch_id": string; "exam_id": string; "template_id": string; "template_content_hash": string; "student_id": string; "status": string; "supersedes_sheet_id"?: string; "revoked_by"?: string; "revoked_at"?: string | null; "revoke_reason"?: string; "first_observed_at"?: string | null; "last_observed_at"?: string | null; };

export type CaptureStudentPrintContext = { "exam_id": string; "template_id": string; "template_content_hash": string; "candidates": Array<CaptureStudentPrintCandidate> | null; "batches": Array<CaptureStudentPrintBatchSummary> | null; "print_source": CaptureStudentPrintSource; "qr_layout_required": boolean; "qr_layout_page_nos": Array<number>; };

export type CaptureStudentPrintQRPage = { "page_no": number; "x": number; "y": number; "width": number; "height": number; };

export type CaptureIssuedStudentBarcodeSet = { "student_id": string; "sheet_serial": string; "pages": Array<CaptureIssuedPageBarcode> | null; };

export type CaptureStudentPrintCandidate = { "student_id": string; "student_no": string; "student_name": string; "class_id": string; "class_name": string; "attendance_status": string; "has_active_sheet": boolean; "active_sheet_serial"?: string; "active_sheet_status"?: string; "active_print_batch_id"?: string; };

export type CaptureStudentPrintBatchSummary = { "print_batch_id": string; "operation": string; "reason"?: string; "sheet_count": number; "page_count": number; "issued_count": number; "observed_count": number; "conflict_count": number; "revoked_count": number; "downloadable": boolean; "issued_at": string; "qr_layout_required": boolean; "qr_layout"?: CaptureStudentPrintLayout; };

export type CaptureStudentPrintSource = { "file_asset_id": string; "content_type": string; "sha256": string; };

export type CaptureIssuedPageBarcode = { "page_no": number; "value": string; };

export interface components {
  schemas: {
    "ModelPolicyMode": ModelPolicyMode;
    "TenantModelPolicy": TenantModelPolicy;
    "UpdateTenantModelPolicyInput": UpdateTenantModelPolicyInput;
    "TenantModelPolicyResponse": TenantModelPolicyResponse;
    "RuntimePromptComponent": RuntimePromptComponent;
    "RuntimePrompt": RuntimePrompt;
    "RuntimePromptResponse": RuntimePromptResponse;
    "ModelEvaluationEvidenceClass": ModelEvaluationEvidenceClass;
    "ModelEvaluationMetrics": ModelEvaluationMetrics;
    "ModelEvaluationCandidate": ModelEvaluationCandidate;
    "ModelEvaluationRun": ModelEvaluationRun;
    "CreateModelEvaluationRunInput": CreateModelEvaluationRunInput;
    "AddModelEvaluationCandidateInput": AddModelEvaluationCandidateInput;
    "ModelEvaluationTransitionInput": ModelEvaluationTransitionInput;
    "ModelEvaluationRunPage": ModelEvaluationRunPage;
    "ModelEvaluationRunResponse": ModelEvaluationRunResponse;
    "ModelEvaluationCandidateResponse": ModelEvaluationCandidateResponse;
    "ModelApproval": ModelApproval;
    "CreateModelApprovalInput": CreateModelApprovalInput;
    "RevokeModelApprovalInput": RevokeModelApprovalInput;
    "ModelApprovalList": ModelApprovalList;
    "ModelApprovalResponse": ModelApprovalResponse;
    "ReviewWorkspaceAISuggestion": ReviewWorkspaceAISuggestion;
    "ReviewWorkspaceContext": ReviewWorkspaceContext;
    "ReviewWorkspace": ReviewWorkspace;
    "ReviewWorkspaceResponse": ReviewWorkspaceResponse;
    "ReviewDraftResponse": ReviewDraftResponse;
    "SaveReviewDraftRequest": SaveReviewDraftRequest;
    "SaveReviewDraftResponse": SaveReviewDraftResponse;
    "ArbitrationTaskPage": ArbitrationTaskPage;
    "EvidenceIssue": EvidenceIssue;
    "EvidenceResult": EvidenceResult;
    "EvidenceJob": EvidenceJob;
    "EvidenceJobResponse": EvidenceJobResponse;
    "ExamAutomationResults": ExamAutomationResults;
    "ReprocessSegmentScoreRequest": ReprocessSegmentScoreRequest;
    "TemplateOMRReference": TemplateOMRReference;
    "TemplateOMRProfile": TemplateOMRProfile;
    "EditableAnswerSheetLayout": EditableAnswerSheetLayout;
    "EditableAnswerSheetTemplate": EditableAnswerSheetTemplate;
    "EditableAnswerSheetTemplateList": EditableAnswerSheetTemplateList;
    "EditableAnswerSheetTemplateResponse": EditableAnswerSheetTemplateResponse;
    "CreateAnswerSheetTemplateRequest": CreateAnswerSheetTemplateRequest;
    "UpdateAnswerSheetTemplateRequest": UpdateAnswerSheetTemplateRequest;
    "OMRCalibrationListResponse": OMRCalibrationListResponse;
    "LabelOMRCalibrationCaseRequest": LabelOMRCalibrationCaseRequest;
    "ApproveOMRCalibrationRequest": ApproveOMRCalibrationRequest;
    "EndOMRCalibrationRequest": EndOMRCalibrationRequest;
    "ManagedAPIProbeMode": ManagedAPIProbeMode;
    "ManagedAPIProbeStatus": ManagedAPIProbeStatus;
    "ManagedAPICheckResult": ManagedAPICheckResult;
    "ManagedAPIProbeUsage": ManagedAPIProbeUsage;
    "ManagedAPIProbeDiagnostic": ManagedAPIProbeDiagnostic;
    "ManagedAPIConnectionDiagnostic": ManagedAPIConnectionDiagnostic;
    "ManagedAPIProbeResult": ManagedAPIProbeResult;
    "ManagedAPIProviderDefinition": ManagedAPIProviderDefinition;
    "ManagedModelAPIConfigDetail": ManagedModelAPIConfigDetail;
    "ResolveManagedModelAPIProviderInput": ResolveManagedModelAPIProviderInput;
    "AutoManagedModelAPIConfigInput": AutoManagedModelAPIConfigInput;
    "ManagedModelAPIConfigList": ManagedModelAPIConfigList;
    "ManagedModelAPICreated": ManagedModelAPICreated;
    "ResolvedManagedModelAPIProvider": ResolvedManagedModelAPIProvider;
    "ManagedModelAPIValidation": ManagedModelAPIValidation;
    "ManagedModelDiscoveryResult": ManagedModelDiscoveryResult;
    "ManagedModelAPIProbeResponse": ManagedModelAPIProbeResponse;
    "ManagedModelAPIProviderUnknown": ManagedModelAPIProviderUnknown;
    "ManagedModelAPIValidationFailure": ManagedModelAPIValidationFailure;
    "ExamPaperAnswerKeyInput": ExamPaperAnswerKeyInput;
    "CreateExamQuestionRequest": CreateExamQuestionRequest;
    "UpdateExamQuestionRequest": UpdateExamQuestionRequest;
    "ExamPaperQuestion": ExamPaperQuestion;
    "ExamPaperQuestionListResponse": ExamPaperQuestionListResponse;
    "ExamPaperQuestionResponse": ExamPaperQuestionResponse;
    "DeleteExamQuestionResponse": DeleteExamQuestionResponse;
    "CreateExamQuestionRubricRequest": CreateExamQuestionRubricRequest;
    "ExamPaperRubricResponse": ExamPaperRubricResponse;
    "CreateSubmissionRequest": CreateSubmissionRequest;
    "AddSubmissionPageRequest": AddSubmissionPageRequest;
    "UpdateSubmissionStatusRequest": UpdateSubmissionStatusRequest;
    "CreateSubmissionOcrTaskRequest": CreateSubmissionOcrTaskRequest;
    "SubmissionOcrTaskResponse": SubmissionOcrTaskResponse;
    "CaptureStudentCandidate": CaptureStudentCandidate;
    "CaptureMatchingIdentity": CaptureMatchingIdentity;
    "CaptureMatchingSubmission": CaptureMatchingSubmission;
    "CaptureMatchingSubmissionSummary": CaptureMatchingSubmissionSummary;
    "CaptureMatchingQueue": CaptureMatchingQueue;
    "CaptureMatchingSubmissionPage": CaptureMatchingSubmissionPage;
    "CaptureMatchingCandidatePage": CaptureMatchingCandidatePage;
    "CaptureMatchingQueueResponse": CaptureMatchingQueueResponse;
    "CaptureStudentMatchRequest": CaptureStudentMatchRequest;
    "CaptureStudentUnknownRequest": CaptureStudentUnknownRequest;
    "CaptureStudentMatchResponse": CaptureStudentMatchResponse;
    "CaptureSubmissionSplitRequest": CaptureSubmissionSplitRequest;
    "CaptureSubmissionsMergeRequest": CaptureSubmissionsMergeRequest;
    "CaptureSubmissionSplitChanges": CaptureSubmissionSplitChanges;
    "CaptureSubmissionsMergeChanges": CaptureSubmissionsMergeChanges;
    "LegacyAppealCloseRequest": LegacyAppealCloseRequest;
    "ScoreGradeQualityReport": ScoreGradeQualityReport;
    "ScoreFinalizeResult": ScoreFinalizeResult;
    "ScoreGradePage": ScoreGradePage;
    "ScoreGradeQualityCheckResult": ScoreGradeQualityCheckResult;
    "CreateOrganizationTenantRequest": CreateOrganizationTenantRequest;
    "OrganizationTenantResponse": OrganizationTenantResponse;
    "UpdateOrganizationTenantStatusRequest": UpdateOrganizationTenantStatusRequest;
    "CreateOrganizationSchoolRequest": CreateOrganizationSchoolRequest;
    "OrganizationSchoolResponse": OrganizationSchoolResponse;
    "OrganizationStudentImportError": OrganizationStudentImportError;
    "OrganizationStudentImportResult": OrganizationStudentImportResult;
    "OrganizationStudentImportResponse": OrganizationStudentImportResponse;
    "DeviceSession": DeviceSession;
    "DeviceSessionListResponse": DeviceSessionListResponse;
    "RevokeSessionResponse": RevokeSessionResponse;
    "LogoutAllResponse": LogoutAllResponse;
    "AssignableRole": AssignableRole;
    "AssignableRoleListResponse": AssignableRoleListResponse;
    "OrganizationTenant": OrganizationTenant;
    "OrganizationTenantPage": OrganizationTenantPage;
    "OrganizationSchool": OrganizationSchool;
    "OrganizationSchoolListResponse": OrganizationSchoolListResponse;
    "OrganizationAcademicYear": OrganizationAcademicYear;
    "OrganizationAcademicYearListResponse": OrganizationAcademicYearListResponse;
    "OrganizationGradeCohort": OrganizationGradeCohort;
    "OrganizationGradeCohortListResponse": OrganizationGradeCohortListResponse;
    "OrganizationStudentEnrollmentListResponse": OrganizationStudentEnrollmentListResponse;
    "OcrAvailability": OcrAvailability;
    "AIGradingStatusResponse": AIGradingStatusResponse;
    "AIGradingRuntimeStatus": AIGradingRuntimeStatus;
    "SingleExamStatusRequest": SingleExamStatusRequest;
    "ManagedModelContextPolicy": ManagedModelContextPolicy;
    "SchoolConversationContextBudget": SchoolConversationContextBudget;
    "SchoolConversationGenerationMetrics": SchoolConversationGenerationMetrics;
    "SchoolConversationMemory": SchoolConversationMemory;
    "SchoolConversationMemoryEntry": SchoolConversationMemoryEntry;
    "CreateManagedModelAPIInput": CreateManagedModelAPIInput;
    "AutoManagedModelAPIInput": AutoManagedModelAPIInput;
    "ScoreRosterEntry": ScoreRosterEntry;
    "ScoreRosterSummary": ScoreRosterSummary;
    "ReportEmptyState": ReportEmptyState;
    "ReportMetric": ReportMetric;
    "ScoreDistributionBucket": ScoreDistributionBucket;
    "ScoreStats": ScoreStats;
    "ClassComparison": ClassComparison;
    "OptionCount": OptionCount;
    "ErrorClue": ErrorClue;
    "KnowledgeMastery": KnowledgeMastery;
    "QuestionWeakness": QuestionWeakness;
    "QuestionAnalysis": QuestionAnalysis;
    "OverviewReport": OverviewReport;
    "ClassReport": ClassReport;
    "GradingQualityReport": GradingQualityReport;
    "ReportOverviewResponse": ReportOverviewResponse;
    "ReportClassListResponse": ReportClassListResponse;
    "ReportQuestionListResponse": ReportQuestionListResponse;
    "ReportGradingQualityResponse": ReportGradingQualityResponse;
    "ScoreRosterReport": ScoreRosterReport;
    "ScoreRosterResponse": ScoreRosterResponse;
    "DashboardScope": DashboardScope;
    "DashboardStatistics": DashboardStatistics;
    "DashboardOrganizationStatistics": DashboardOrganizationStatistics;
    "DashboardBlockingIssue": DashboardBlockingIssue;
    "DashboardActiveExam": DashboardActiveExam;
    "DashboardRecentActivity": DashboardRecentActivity;
    "DashboardReviewTeacher": DashboardReviewTeacher;
    "DashboardReviewTeacherSummary": DashboardReviewTeacherSummary;
    "DashboardSummary": DashboardSummary;
    "DashboardGradingProgress": DashboardGradingProgress;
    "DashboardGradingQuestionProgress": DashboardGradingQuestionProgress;
    "DashboardAppealStatistics": DashboardAppealStatistics;
    "GradingAIRoleSelectionInput": GradingAIRoleSelectionInput;
    "GradingAIRoleSelection": GradingAIRoleSelection;
    "GradingAIDecisionConfigInput": GradingAIDecisionConfigInput;
    "GradingAIDecisionConfig": GradingAIDecisionConfig;
    "GradingAIPlanInput": GradingAIPlanInput;
    "GradingAIModel": GradingAIModel;
    "GradingAIPlan": GradingAIPlan;
    "GradingAIPlanDetail": GradingAIPlanDetail;
    "ProbeGradingAIModelRequest": ProbeGradingAIModelRequest;
    "GradingVisionProbe": GradingVisionProbe;
    "QuestionMathRubricDraftRequest": QuestionMathRubricDraftRequest;
    "QuestionRubricSolutionSegment": QuestionRubricSolutionSegment;
    "QuestionRubricSolutionSpan": QuestionRubricSolutionSpan;
    "QuestionRubricDraftEvidenceRequirement": QuestionRubricDraftEvidenceRequirement;
    "QuestionRubricDraftPoint": QuestionRubricDraftPoint;
    "TaskMaterialQuestion": TaskMaterialQuestion;
    "RegradeReviewContext": RegradeReviewContext;
    "RegradeReviewContextResponse": RegradeReviewContextResponse;
    "AnswerGroupMemberContext": AnswerGroupMemberContext;
    "AnswerGroupMemberContextResponse": AnswerGroupMemberContextResponse;
    "WorkflowActor": WorkflowActor;
    "WorkflowActorsResponse": WorkflowActorsResponse;
    "ProcessingExceptionContext": ProcessingExceptionContext;
    "ProcessingExceptionContextResponse": ProcessingExceptionContextResponse;
    "CaptureObjectTarget": CaptureObjectTarget;
    "CaptureObjectTargetsResponse": CaptureObjectTargetsResponse;
    "SchoolAssistantIntent": SchoolAssistantIntent;
    "SchoolAssistantResultStatus": SchoolAssistantResultStatus;
    "SchoolAssistantContextHint": SchoolAssistantContextHint;
    "SchoolAssistantQueryRequest": SchoolAssistantQueryRequest;
    "SchoolAssistantCapability": SchoolAssistantCapability;
    "SchoolAssistantCapabilities": SchoolAssistantCapabilities;
    "SchoolConversationContext": SchoolConversationContext;
    "SchoolConversationRequest": SchoolConversationRequest;
    "SchoolConversationEvent": SchoolConversationEvent;
    "SchoolAssistantScope": SchoolAssistantScope;
    "SchoolAssistantSource": SchoolAssistantSource;
    "SchoolAssistantFact": SchoolAssistantFact;
    "SchoolAssistantIssue": SchoolAssistantIssue;
    "SchoolAssistantBlock": SchoolAssistantBlock;
    "SchoolAssistantNavigationTarget": SchoolAssistantNavigationTarget;
    "SchoolAssistantAction": SchoolAssistantAction;
    "SchoolAssistantResult": SchoolAssistantResult;
    "SchoolAssistantEvent": SchoolAssistantEvent;
    "PaperStructureChange": PaperStructureChange;
    "PaperStructurePreview": PaperStructurePreview;
    "AdoptPaperStructureRequest": AdoptPaperStructureRequest;
    "FillPaperImportContentRequest": FillPaperImportContentRequest;
    "PaperImportContentResult": PaperImportContentResult;
    "RecordSegmentAnswerInput": RecordSegmentAnswerInput;
    "SegmentAnswer": SegmentAnswer;
    "ObjectiveGrade": ObjectiveGrade;
    "ObjectiveGradePoint": ObjectiveGradePoint;
    "ObjectiveGradeEvidence": ObjectiveGradeEvidence;
    "ScoringRule": ScoringRule;
    "PlatformSchoolAdministrator": PlatformSchoolAdministrator;
    "PlatformSchoolMemberCounts": PlatformSchoolMemberCounts;
    "PlatformSchoolUsageSummary": PlatformSchoolUsageSummary;
    "PlatformSchoolModelHealth": PlatformSchoolModelHealth;
    "PlatformSchoolSummary": PlatformSchoolSummary;
    "PlatformSchoolListResponse": PlatformSchoolListResponse;
    "PlatformSchoolResponse": PlatformSchoolResponse;
    "PlatformSchoolMember": PlatformSchoolMember;
    "PlatformSchoolMembersResponse": PlatformSchoolMembersResponse;
    "PlatformSchoolUsageResponse": PlatformSchoolUsageResponse;
    "PlatformSchoolUsageBreakdown": PlatformSchoolUsageBreakdown;
    "PlatformSchoolModelHealthResponse": PlatformSchoolModelHealthResponse;
    "PlatformSchoolActivityResponse": PlatformSchoolActivityResponse;
    "DocumentModelSelection": DocumentModelSelection;
    "DocumentModelSelectionInput": DocumentModelSelectionInput;
    "ModelApplications": ModelApplications;
    "PanelModelRoleBindingInput": PanelModelRoleBindingInput;
    "PanelModelRoleBinding": PanelModelRoleBinding;
    "PanelModelRoleBindingList": PanelModelRoleBindingList;
    "PanelModelRoleBindingResponse": PanelModelRoleBindingResponse;
    "ManagedChatAttachment": ManagedChatAttachment;
    "ManagedChatMessage": ManagedChatMessage;
    "ManagedChatRequest": ManagedChatRequest;
    "ManagedChatModelStatus": ManagedChatModelStatus;
    "ManagedChatModelResponse": ManagedChatModelResponse;
    "ManagedChatUsage": ManagedChatUsage;
    "ManagedChatCompletion": ManagedChatCompletion;
    "ManagedChatCompletionResponse": ManagedChatCompletionResponse;
    "OnboardingNextAction": OnboardingNextAction;
    "OnboardingCheck": OnboardingCheck;
    "OnboardingReadiness": OnboardingReadiness;
    "OrganizationScope": OrganizationScope;
    "AuthUser": AuthUser;
    "AuthLoginRequest": AuthLoginRequest;
    "AuthLoginResponse": AuthLoginResponse;
    "WechatLoginStartRequest": WechatLoginStartRequest;
    "WechatLoginChallenge": WechatLoginChallenge;
    "WechatLoginPollRequest": WechatLoginPollRequest;
    "WechatLoginStatus": WechatLoginStatus;
    "AuthTokenResponse": AuthTokenResponse;
    "ReauthenticateRequest": ReauthenticateRequest;
    "SessionLockResponse": SessionLockResponse;
    "ReauthenticateResponse": ReauthenticateResponse;
    "OneTimeTokenRequest": OneTimeTokenRequest;
    "CompleteOneTimePasswordRequest": CompleteOneTimePasswordRequest;
    "ActivationPreview": ActivationPreview;
    "RecoveryPreview": RecoveryPreview;
    "ActivationPreviewResponse": ActivationPreviewResponse;
    "RecoveryPreviewResponse": RecoveryPreviewResponse;
    "ActivationCompleteResponse": ActivationCompleteResponse;
    "RecoveryCompleteResponse": RecoveryCompleteResponse;
    "ManagedUserRecovery": ManagedUserRecovery;
    "ManagedUserRecoveryResponse": ManagedUserRecoveryResponse;
    "ManagedUserActivationDelivery": ManagedUserActivationDelivery;
    "ManagedUserActivationDeliveryResponse": ManagedUserActivationDeliveryResponse;
    "SecurityEvent": SecurityEvent;
    "SecurityEventListResponse": SecurityEventListResponse;
    "CaptureUploadRecoveryResponse": CaptureUploadRecoveryResponse;
    "CaptureBatchCommandResponse": CaptureBatchCommandResponse;
    "CaptureBatchListResponse": CaptureBatchListResponse;
    "CaptureBatchResponse": CaptureBatchResponse;
    "CaptureBatchCreateRequest": CaptureBatchCreateRequest;
    "CaptureBatch": CaptureBatch;
    "FormulaCandidate": FormulaCandidate;
    "MathRubricEvidence": MathRubricEvidence;
    "MathCriterionDecision": MathCriterionDecision;
    "MathCriterionCandidate": MathCriterionCandidate;
    "MathRubricLegacyPoint": MathRubricLegacyPoint;
    "MathRubricScoreResponse": MathRubricScoreResponse;
    "MathVerification": MathVerification;
    "WorkerTaskFailureRequest": WorkerTaskFailureRequest;
    "CaptureDecodeUploadRequest": CaptureDecodeUploadRequest;
    "CaptureDecodeUploadCommitRequest": CaptureDecodeUploadCommitRequest;
    "CaptureDecodeUploadTicket": CaptureDecodeUploadTicket;
    "CaptureDecodeUploadVerified": CaptureDecodeUploadVerified;
    "CaptureDecodeUploadPrepared": CaptureDecodeUploadPrepared;
    "CaptureDecodeUploadUnavailable": CaptureDecodeUploadUnavailable;
    "CaptureDecodeBarcodeObservation": CaptureDecodeBarcodeObservation;
    "CaptureDecodedPageInput": CaptureDecodedPageInput;
    "CaptureFileDecodeResultRequest": CaptureFileDecodeResultRequest;
    "RegistrationUploadRequest": RegistrationUploadRequest;
    "RegistrationUploadUnavailable": RegistrationUploadUnavailable;
    "CaptureRegistrationSharedCrop": CaptureRegistrationSharedCrop;
    "CaptureRegistrationNormalizedBBox": CaptureRegistrationNormalizedBBox;
    "CaptureRegistrationSegmentCrop": CaptureRegistrationSegmentCrop;
    "CaptureRegistrationResultRequest": CaptureRegistrationResultRequest;
    "CaptureRegistrationCompletionResponse": CaptureRegistrationCompletionResponse;
    "WorkerSourceFailureRequest": WorkerSourceFailureRequest;
    "WorkerTaskFailureResponse": WorkerTaskFailureResponse;
    "CaptureFileFailureResponse": CaptureFileFailureResponse;
    "PageRegistrationFailureResponse": PageRegistrationFailureResponse;
    "PageTemplateMatchFailureResponse": PageTemplateMatchFailureResponse;
    "OcrTaskFailureRequest": OcrTaskFailureRequest;
    "OcrTaskFailureResponse": OcrTaskFailureResponse;
    "FailMathVerificationRuntimeRequest": FailMathVerificationRuntimeRequest;
    "MathVerificationFailureResponse": MathVerificationFailureResponse;
    "MathVerificationRuntimeInputResponse": MathVerificationRuntimeInputResponse;
    "CompleteMathVerificationRuntimeRequest": CompleteMathVerificationRuntimeRequest;
    "MathVerificationRuntimeResponse": MathVerificationRuntimeResponse;
    "MathUnderstandingRuntimeInputResponse": MathUnderstandingRuntimeInputResponse;
    "CompleteMathUnderstandingRuntimeRequest": CompleteMathUnderstandingRuntimeRequest;
    "MathUnderstandingRuntimeResponse": MathUnderstandingRuntimeResponse;
    "MathFormulaArtifact": MathFormulaArtifact;
    "MathSolutionStep": MathSolutionStep;
    "MathSolutionEdge": MathSolutionEdge;
    "MathSolutionGraph": MathSolutionGraph;
    "MathUnderstandingArtifact": MathUnderstandingArtifact;
    "MathUnderstandingContract": MathUnderstandingContract;
    "MathCorrectionOperation": MathCorrectionOperation;
    "CreateMathCorrectionRequest": CreateMathCorrectionRequest;
    "MathCorrection": MathCorrection;
    "MathUnderstandingResponse": MathUnderstandingResponse;
    "MathCorrectionListResponse": MathCorrectionListResponse;
    "MathCorrectionResponse": MathCorrectionResponse;
    "MathTrainingExportResponse": MathTrainingExportResponse;
    "MathPilotMetrics": MathPilotMetrics;
    "MathPilotPolicy": MathPilotPolicy;
    "MathPilotGateDecision": MathPilotGateDecision;
    "MathPilotGateEvaluation": MathPilotGateEvaluation;
    "EvaluateMathPilotGateRequest": EvaluateMathPilotGateRequest;
    "MathPilotGateResponse": MathPilotGateResponse;
    "MathPilotGateListResponse": MathPilotGateListResponse;
    "ErrorResponse": ErrorResponse;
    "CursorPageMeta": CursorPageMeta;
    "ExamWorkspaceStage": ExamWorkspaceStage;
    "ExamWorkspaceStageProgress": ExamWorkspaceStageProgress;
    "ExamWorkspaceNotice": ExamWorkspaceNotice;
    "ExamWorkspaceCounts": ExamWorkspaceCounts;
    "ExamWorkspaceNextAction": ExamWorkspaceNextAction;
    "ExamWorkspaceSubjectSummary": ExamWorkspaceSubjectSummary;
    "ExamWorkspaceSubjectExam": ExamWorkspaceSubjectExam;
    "ExamWorkspaceProjection": ExamWorkspaceProjection;
    "ExamWorkspaceResponse": ExamWorkspaceResponse;
    "CandidateRefreshResult": CandidateRefreshResult;
    "CandidateRefreshResponse": CandidateRefreshResponse;
    "ExamPage": ExamPage;
    "SubmissionDetailResponse": SubmissionDetailResponse;
    "SubmissionDetail": SubmissionDetail;
    "SubmissionPagesResponse": SubmissionPagesResponse;
    "ReplaceSubmissionPageRequest": ReplaceSubmissionPageRequest;
    "ReplaceSubmissionPageResponse": ReplaceSubmissionPageResponse;
    "SubmissionOcrResult": SubmissionOcrResult;
    "SubmissionOcrTask": SubmissionOcrTask;
    "SubmissionOcrTaskListResponse": SubmissionOcrTaskListResponse;
    "SubmissionAnswerSegment": SubmissionAnswerSegment;
    "SubmissionAnswerSegmentListResponse": SubmissionAnswerSegmentListResponse;
    "SubmissionDetailPage": SubmissionDetailPage;
    "SubmissionQualityIssue": SubmissionQualityIssue;
    "SubmissionQualityResult": SubmissionQualityResult;
    "SubmissionQualityCheckResponse": SubmissionQualityCheckResponse;
    "SubmissionPage": SubmissionPage;
    "ExamSubmissionRow": ExamSubmissionRow;
    "ReviewQueueAssignRequest": ReviewQueueAssignRequest;
    "ReviewQueueBatchAssignRequest": ReviewQueueBatchAssignRequest;
    "ReviewQueueBatchAssignResponse": ReviewQueueBatchAssignResponse;
    "ReviewQueueClaimRequest": ReviewQueueClaimRequest;
    "ReviewQueueRenewResponse": ReviewQueueRenewResponse;
    "ReviewQueueReturnRequest": ReviewQueueReturnRequest;
    "ReviewTaskDetailResponse": ReviewTaskDetailResponse;
    "GatewayHealthResponse": GatewayHealthResponse;
    "SystemStatusResponse": SystemStatusResponse;
    "SystemDependencyStatus": SystemDependencyStatus;
    "SystemWorkerServiceStatus": SystemWorkerServiceStatus;
    "SystemAIGradingStatus": SystemAIGradingStatus;
    "SystemObservabilityStatus": SystemObservabilityStatus;
    "ReviewTask": ReviewTask;
    "ReviewTaskAggregate": ReviewTaskAggregate;
    "ReviewerTaskAggregate": ReviewerTaskAggregate;
    "ReviewTaskPage": ReviewTaskPage;
    "ReviewQuestion": ReviewQuestion;
    "FrozenReviewRubric": FrozenReviewRubric;
    "ReviewAnswerArtifact": ReviewAnswerArtifact;
    "ReviewAnswerCandidate": ReviewAnswerCandidate;
    "ScoringEvidence": ScoringEvidence;
    "ReviewAISecondOpinion": ReviewAISecondOpinion;
    "ReviewAISuggestionHistoryItem": ReviewAISuggestionHistoryItem;
    "ReviewTaskClaim": ReviewTaskClaim;
    "ReviewDraft": ReviewDraft;
    "ReviewSubjectToolHints": ReviewSubjectToolHints;
    "ReviewAutomationResult": ReviewAutomationResult;
    "ReviewTaskContext": ReviewTaskContext;
    "ReviewTaskContextResponse": ReviewTaskContextResponse;
    "ReviewAIFailure": ReviewAIFailure;
    "ReviewAnnotationVisibility": ReviewAnnotationVisibility;
    "ReviewAnnotationType": ReviewAnnotationType;
    "CanonicalImageGeometry": CanonicalImageGeometry;
    "ReviewAnnotation": ReviewAnnotation;
    "StudentReviewAnnotation": StudentReviewAnnotation;
    "StudentQuestionReviewAnnotationListResponse": StudentQuestionReviewAnnotationListResponse;
    "CreateReviewAnnotationRequest": CreateReviewAnnotationRequest;
    "UpdateReviewAnnotationRequest": UpdateReviewAnnotationRequest;
    "DeleteRevisionRequest": DeleteRevisionRequest;
    "ReviewAnnotationResponse": ReviewAnnotationResponse;
    "ReviewAnnotationListResponse": ReviewAnnotationListResponse;
    "LegacyAppealEvidence": LegacyAppealEvidence;
    "LegacyAppealScoreAdjustment": LegacyAppealScoreAdjustment;
    "LegacyAppealRecord": LegacyAppealRecord;
    "LegacyAppealResponse": LegacyAppealResponse;
    "LegacyAppealAssignRequest": LegacyAppealAssignRequest;
    "LegacyAppealRecommendationRequest": LegacyAppealRecommendationRequest;
    "LegacyAppealReviewRequest": LegacyAppealReviewRequest;
    "LegacyAppealReviewResponse": LegacyAppealReviewResponse;
    "LegacyAppealStatistics": LegacyAppealStatistics;
    "LegacyAppealStatisticsResponse": LegacyAppealStatisticsResponse;
    "AppealPage": AppealPage;
    "BatchEnqueueResponse": BatchEnqueueResponse;
    "EducationStage": EducationStage;
    "SubjectCode": SubjectCode;
    "SubjectProfileStatus": SubjectProfileStatus;
    "QuestionArchetypeCode": QuestionArchetypeCode;
    "EvidenceType": EvidenceType;
    "ScoringMode": ScoringMode;
    "ExamRiskTier": ExamRiskTier;
    "SubjectProfile": SubjectProfile;
    "SubjectProfileListResponse": SubjectProfileListResponse;
    "QuestionArchetype": QuestionArchetype;
    "QuestionArchetypeListResponse": QuestionArchetypeListResponse;
    "PutQuestionAssessmentProfileRequest": PutQuestionAssessmentProfileRequest;
    "QuestionAssessmentProfile": QuestionAssessmentProfile;
    "QuestionAssessmentProfileResponse": QuestionAssessmentProfileResponse;
    "ExamQuestionAssessmentSnapshot": ExamQuestionAssessmentSnapshot;
    "ExamQuestionAssessmentSnapshotResponse": ExamQuestionAssessmentSnapshotResponse;
    "GoldPaperStatus": GoldPaperStatus;
    "GoldPaperVersion": GoldPaperVersion;
    "GoldPaper": GoldPaper;
    "GoldPaperResponse": GoldPaperResponse;
    "GoldPaperListResponse": GoldPaperListResponse;
    "CreateGoldPaperVersionRequest": CreateGoldPaperVersionRequest;
    "NominateGoldPaperRequest": NominateGoldPaperRequest;
    "RetireGoldPaperRequest": RetireGoldPaperRequest;
    "GoldScoreBandCoverage": GoldScoreBandCoverage;
    "GoldCoverage": GoldCoverage;
    "GoldCoverageResponse": GoldCoverageResponse;
    "CalibrationPolicy": CalibrationPolicy;
    "PutCalibrationPolicyRequest": PutCalibrationPolicyRequest;
    "CalibrationPolicyResponse": CalibrationPolicyResponse;
    "CalibrationGoldSample": CalibrationGoldSample;
    "CalibrationMetrics": CalibrationMetrics;
    "CalibrationSession": CalibrationSession;
    "CreateCalibrationSessionRequest": CreateCalibrationSessionRequest;
    "CalibrationSessionResponse": CalibrationSessionResponse;
    "SubmitCalibrationAttemptRequest": SubmitCalibrationAttemptRequest;
    "CalibrationCriterionDifference": CalibrationCriterionDifference;
    "CalibrationAttempt": CalibrationAttempt;
    "GraderQualification": GraderQualification;
    "GraderQualificationResponse": GraderQualificationResponse;
    "SubmitCalibrationAttemptResponse": SubmitCalibrationAttemptResponse;
    "AnswerGroupStatus": AnswerGroupStatus;
    "AnswerGroupSampleOutcome": AnswerGroupSampleOutcome;
    "AnswerGroupMember": AnswerGroupMember;
    "AnswerGroupDecision": AnswerGroupDecision;
    "AnswerGroup": AnswerGroup;
    "TeacherReferenceCase": TeacherReferenceCase;
    "AnswerAutomationCandidate": AnswerAutomationCandidate;
    "AnswerGroupMetrics": AnswerGroupMetrics;
    "BuildAnswerGroupsRequest": BuildAnswerGroupsRequest;
    "ReviewAnswerGroupSampleRequest": ReviewAnswerGroupSampleRequest;
    "PutAnswerGroupDecisionRequest": PutAnswerGroupDecisionRequest;
    "ConfirmAnswerGroupRequest": ConfirmAnswerGroupRequest;
    "RollbackAnswerGroupRequest": RollbackAnswerGroupRequest;
    "BuildAnswerGroupsResponse": BuildAnswerGroupsResponse;
    "AnswerGroupSummary": AnswerGroupSummary;
    "AnswerGroupSummaryListResponse": AnswerGroupSummaryListResponse;
    "AnswerGroupListResponse": AnswerGroupListResponse;
    "AnswerGroupResponse": AnswerGroupResponse;
    "AnswerGroupMutationResponse": AnswerGroupMutationResponse;
    "AnswerGroupMetricsResponse": AnswerGroupMetricsResponse;
    "ConfirmAnswerGroupResponse": ConfirmAnswerGroupResponse;
    "RollbackAnswerGroupResponse": RollbackAnswerGroupResponse;
    "QuestionScoringPolicy": QuestionScoringPolicy;
    "QualityRatio": QualityRatio;
    "QualityFinding": QualityFinding;
    "QualityQuestion": QualityQuestion;
    "QualityQuestionDashboard": QualityQuestionDashboard;
    "QualityDashboard": QualityDashboard;
    "QualityDashboardResponse": QualityDashboardResponse;
    "AIEligibilityPolicyStatus": AIEligibilityPolicyStatus;
    "AIEligibilityReason": AIEligibilityReason;
    "AIEligibilityEvaluationEvidence": AIEligibilityEvaluationEvidence;
    "AIEligibilityCalibrationEvidence": AIEligibilityCalibrationEvidence;
    "AIEligibilityOutputConstraint": AIEligibilityOutputConstraint;
    "AIEligibilityPolicy": AIEligibilityPolicy;
    "PutAIEligibilityPolicyRequest": PutAIEligibilityPolicyRequest;
    "AIEligibilityDecision": AIEligibilityDecision;
    "AIEligibilityPolicyResponse": AIEligibilityPolicyResponse;
    "AIEligibilityDecisionResponse": AIEligibilityDecisionResponse;
    "GradingEvaluationRunStatus": GradingEvaluationRunStatus;
    "GradingEvaluationReferenceKind": GradingEvaluationReferenceKind;
    "GradingEvaluationRun": GradingEvaluationRun;
    "CreateGradingEvaluationRequest": CreateGradingEvaluationRequest;
    "GradingEvaluationErrorSource": GradingEvaluationErrorSource;
    "AddGradingEvaluationObservationRequest": AddGradingEvaluationObservationRequest;
    "GradingEvaluationObservation": GradingEvaluationObservation;
    "GradingEvaluationMetrics": GradingEvaluationMetrics;
    "GradingEvaluationSliceMetric": GradingEvaluationSliceMetric;
    "GradingEvaluationResponseDifficulty": GradingEvaluationResponseDifficulty;
    "GradingEvaluationRunResponse": GradingEvaluationRunResponse;
    "GradingEvaluationRunListResponse": GradingEvaluationRunListResponse;
    "GradingEvaluationObservationResponse": GradingEvaluationObservationResponse;
    "GradingEvaluationSliceMetricsResponse": GradingEvaluationSliceMetricsResponse;
    "GradingEvaluationResponseDifficultyResponse": GradingEvaluationResponseDifficultyResponse;
    "GradingEvaluationCoveredRate": GradingEvaluationCoveredRate;
    "GradingEvaluationCoveredMean": GradingEvaluationCoveredMean;
    "GradingEvaluationErrorAttribution": GradingEvaluationErrorAttribution;
    "GradingEvaluationQualitySummary": GradingEvaluationQualitySummary;
    "GradingEvaluationQualitySummaryResponse": GradingEvaluationQualitySummaryResponse;
    "InvalidationReasonRequest": InvalidationReasonRequest;
    "ModelCalibrationMethod": ModelCalibrationMethod;
    "ModelCalibrationStatus": ModelCalibrationStatus;
    "ModelCalibrationAxis": ModelCalibrationAxis;
    "ModelCalibrationBin": ModelCalibrationBin;
    "ModelCalibrationRiskCoveragePoint": ModelCalibrationRiskCoveragePoint;
    "ModelCalibrationMetrics": ModelCalibrationMetrics;
    "ModelCalibrationArtifact": ModelCalibrationArtifact;
    "ModelCalibration": ModelCalibration;
    "CreateModelCalibrationRequest": CreateModelCalibrationRequest;
    "AddModelCalibrationEvidenceRequest": AddModelCalibrationEvidenceRequest;
    "ModelCalibrationEvidence": ModelCalibrationEvidence;
    "RecordModelScoreCandidateRequest": RecordModelScoreCandidateRequest;
    "ModelScoreCandidate": ModelScoreCandidate;
    "ModelCalibrationResponse": ModelCalibrationResponse;
    "ModelCalibrationListResponse": ModelCalibrationListResponse;
    "ModelCalibrationEvidenceResponse": ModelCalibrationEvidenceResponse;
    "ModelCalibrationEvidenceListResponse": ModelCalibrationEvidenceListResponse;
    "ModelScoreCandidateResponse": ModelScoreCandidateResponse;
    "AIHumanDisagreementSeverity": AIHumanDisagreementSeverity;
    "AIHumanDisagreementStatus": AIHumanDisagreementStatus;
    "AIHumanDisagreementTaxonomy": AIHumanDisagreementTaxonomy;
    "AIHumanDisagreementDifferenceType": AIHumanDisagreementDifferenceType;
    "AIHumanEvidenceSummary": AIHumanEvidenceSummary;
    "AIHumanDisagreement": AIHumanDisagreement;
    "ClassifyAIHumanDisagreementRequest": ClassifyAIHumanDisagreementRequest;
    "RouteAIHumanDisagreementRequest": RouteAIHumanDisagreementRequest;
    "AIHumanDisagreementResponse": AIHumanDisagreementResponse;
    "AIHumanDisagreementListResponse": AIHumanDisagreementListResponse;
    "AIHumanDisagreementDatasetEntry": AIHumanDisagreementDatasetEntry;
    "AIHumanDisagreementDatasetResponse": AIHumanDisagreementDatasetResponse;
    "ScoreReleaseSource": ScoreReleaseSource;
    "ScoreReleaseStatus": ScoreReleaseStatus;
    "ScoreReleaseAppealWindow": ScoreReleaseAppealWindow;
    "ScoreReleaseVisibilityPolicy": ScoreReleaseVisibilityPolicy;
    "ScoreReleaseGateIssue": ScoreReleaseGateIssue;
    "ScoreReleaseGate": ScoreReleaseGate;
    "ScoreReleaseStudentExplanation": ScoreReleaseStudentExplanation;
    "ScoreReleaseQuestionFact": ScoreReleaseQuestionFact;
    "ScoreRelease": ScoreRelease;
    "ScoreReleaseItem": ScoreReleaseItem;
    "ScoreReleaseQuestion": ScoreReleaseQuestion;
    "ConfirmScorePublicationRequest": ConfirmScorePublicationRequest;
    "ScoreReleaseDetail": ScoreReleaseDetail;
    "ScoreReleaseDiffItem": ScoreReleaseDiffItem;
    "ScoreReleaseDiffQuestion": ScoreReleaseDiffQuestion;
    "ScoreReleaseDiff": ScoreReleaseDiff;
    "CreateScoreReleaseRequest": CreateScoreReleaseRequest;
    "CreateScoreReleaseRollbackRequest": CreateScoreReleaseRollbackRequest;
    "ScoreReleaseResponse": ScoreReleaseResponse;
    "ScoreReleaseListResponse": ScoreReleaseListResponse;
    "ScoreReleaseGateResponse": ScoreReleaseGateResponse;
    "ScoreReleaseDiffResponse": ScoreReleaseDiffResponse;
    "StudentSessionSummary": StudentSessionSummary;
    "StudentSessionSubject": StudentSessionSubject;
    "StudentPaperPage": StudentPaperPage;
    "StudentPaperScoreMark": StudentPaperScoreMark;
    "StudentHighScorePaper": StudentHighScorePaper;
    "StudentPublishedResult": StudentPublishedResult;
    "StudentPublishedQuestion": StudentPublishedQuestion;
    "StudentScoreAppealWindow": StudentScoreAppealWindow;
    "StudentPublishedResultResponse": StudentPublishedResultResponse;
    "StudentPublishedQuestionResponse": StudentPublishedQuestionResponse;
    "RegradeScoreBand": RegradeScoreBand;
    "RegradeSelector": RegradeSelector;
    "RegradeScoreBandCount": RegradeScoreBandCount;
    "RegradePotentialDelta": RegradePotentialDelta;
    "RegradePreview": RegradePreview;
    "RegradeJob": RegradeJob;
    "RegradeItem": RegradeItem;
    "RegradeWorkItem": RegradeWorkItem;
    "RegradeGraderQuestion": RegradeGraderQuestion;
    "RegradeGraderAnswer": RegradeGraderAnswer;
    "RegradeGraderContext": RegradeGraderContext;
    "RegradeGraderContextResponse": RegradeGraderContextResponse;
    "RegradeEvent": RegradeEvent;
    "RegradeHistogram": RegradeHistogram;
    "RegradeSevereChange": RegradeSevereChange;
    "RegradeReleaseChange": RegradeReleaseChange;
    "RegradeReleasePlan": RegradeReleasePlan;
    "RegradeSummary": RegradeSummary;
    "CreateRegradePreviewRequest": CreateRegradePreviewRequest;
    "CreateRegradeJobRequest": CreateRegradeJobRequest;
    "RecordRegradeCandidateRequest": RecordRegradeCandidateRequest;
    "RegradeRubricSelection": RegradeRubricSelection;
    "ReviewRegradeItemRequest": ReviewRegradeItemRequest;
    "CreateRegradeScoreReleaseRequest": CreateRegradeScoreReleaseRequest;
    "RegradePreviewResponse": RegradePreviewResponse;
    "RegradeSummaryResponse": RegradeSummaryResponse;
    "RegradeJobResponse": RegradeJobResponse;
    "RegradeJobListResponse": RegradeJobListResponse;
    "RegradeItemResponse": RegradeItemResponse;
    "RegradeWorkItemResponse": RegradeWorkItemResponse;
    "RegradeWorkItemListResponse": RegradeWorkItemListResponse;
    "ReleaseGatePolicy": ReleaseGatePolicy;
    "ReleaseGateEvaluation": ReleaseGateEvaluation;
    "ReleaseGateEvidence": ReleaseGateEvidence;
    "ReleaseGateWaiver": ReleaseGateWaiver;
    "CreateReleaseGatePolicyRequest": CreateReleaseGatePolicyRequest;
    "PreviewReleaseGateRequest": PreviewReleaseGateRequest;
    "RequestReleaseGateWaiverRequest": RequestReleaseGateWaiverRequest;
    "DecideReleaseGateWaiverRequest": DecideReleaseGateWaiverRequest;
    "ReleaseGatePolicyResponse": ReleaseGatePolicyResponse;
    "ReleaseGateEvidenceResponse": ReleaseGateEvidenceResponse;
    "ReleaseGateWaiverResponse": ReleaseGateWaiverResponse;
    "StudentPublishedExam": StudentPublishedExam;
    "StudentPublishedExamListResponse": StudentPublishedExamListResponse;
    "PublishedQuestionAppeal": PublishedQuestionAppeal;
    "StudentPublishedQuestionAppeal": StudentPublishedQuestionAppeal;
    "PublishedQuestionAppealEvent": PublishedQuestionAppealEvent;
    "CreatePublishedQuestionAppealRequest": CreatePublishedQuestionAppealRequest;
    "StartQuestionAppealReviewRequest": StartQuestionAppealReviewRequest;
    "DecideQuestionAppealRequest": DecideQuestionAppealRequest;
    "ResolveQuestionAppealRequest": ResolveQuestionAppealRequest;
    "PublishedQuestionAppealResponse": PublishedQuestionAppealResponse;
    "StudentPublishedQuestionAppealResponse": StudentPublishedQuestionAppealResponse;
    "PublishedQuestionAppealListResponse": PublishedQuestionAppealListResponse;
    "StudentPublishedQuestionAppealListResponse": StudentPublishedQuestionAppealListResponse;
    "PublishedQuestionAppealEventsResponse": PublishedQuestionAppealEventsResponse;
    "QuestionAppealReleaseVersion": QuestionAppealReleaseVersion;
    "PublishedQuestionAppealContext": PublishedQuestionAppealContext;
    "PublishedQuestionAppealContextResponse": PublishedQuestionAppealContextResponse;
    "CaptureUploadInitRequest": CaptureUploadInitRequest;
    "CaptureUploadCompleteRequest": CaptureUploadCompleteRequest;
    "CaptureUploadSession": CaptureUploadSession;
    "CaptureUploadInitResponse": CaptureUploadInitResponse;
    "CaptureUploadChunkResponse": CaptureUploadChunkResponse;
    "BackmarkTimeRange": BackmarkTimeRange;
    "GraderQualityWindow": GraderQualityWindow;
    "GraderQualityWindowListResponse": GraderQualityWindowListResponse;
    "RecomputeGraderDriftRequest": RecomputeGraderDriftRequest;
    "GradingQualityIncident": GradingQualityIncident;
    "RecomputeGraderDriftResponse": RecomputeGraderDriftResponse;
    "GradingQualityIncidentListResponse": GradingQualityIncidentListResponse;
    "GradingQualityIncidentResponse": GradingQualityIncidentResponse;
    "BackmarkScoreBand": BackmarkScoreBand;
    "BackmarkSchoolDateRange": BackmarkSchoolDateRange;
    "BackmarkSelector": BackmarkSelector;
    "BackmarkPolicy": BackmarkPolicy;
    "BackmarkPreviewRequest": BackmarkPreviewRequest;
    "CreateBackmarkBatchRequest": CreateBackmarkBatchRequest;
    "BackmarkBand": BackmarkBand;
    "BackmarkPreview": BackmarkPreview;
    "BackmarkPreviewResponse": BackmarkPreviewResponse;
    "BackmarkBatch": BackmarkBatch;
    "BackmarkItem": BackmarkItem;
    "BackmarkHistogram": BackmarkHistogram;
    "BackmarkSummary": BackmarkSummary;
    "BackmarkSummaryResponse": BackmarkSummaryResponse;
    "BackmarkRegradeInput": BackmarkRegradeInput;
    "BackmarkBatchListResponse": BackmarkBatchListResponse;
    "BackmarkGraderItem": BackmarkGraderItem;
    "BackmarkGraderItemResponse": BackmarkGraderItemResponse;
    "BackmarkGraderItemListResponse": BackmarkGraderItemListResponse;
    "BackmarkQuestion": BackmarkQuestion;
    "BackmarkAnswer": BackmarkAnswer;
    "BackmarkGraderContext": BackmarkGraderContext;
    "BackmarkGraderContextResponse": BackmarkGraderContextResponse;
    "BackmarkRubricSelection": BackmarkRubricSelection;
    "SubmitBackmarkItemRequest": SubmitBackmarkItemRequest;
    "BackmarkGrade": BackmarkGrade;
    "SubmitBackmarkItemResponse": SubmitBackmarkItemResponse;
    "ProcessingStage": ProcessingStage;
    "ProcessingIssueCode": ProcessingIssueCode;
    "ProcessingExceptionSeverity": ProcessingExceptionSeverity;
    "ProcessingExceptionStatus": ProcessingExceptionStatus;
    "ProcessingStageCount": ProcessingStageCount;
    "ProcessingIssueCount": ProcessingIssueCount;
    "ProcessingSummary": ProcessingSummary;
    "ProcessingSummaryResponse": ProcessingSummaryResponse;
    "ProcessingException": ProcessingException;
    "ProcessingExceptionListResponse": ProcessingExceptionListResponse;
    "AssignProcessingExceptionRequest": AssignProcessingExceptionRequest;
    "ResolveProcessingExceptionRequest": ResolveProcessingExceptionRequest;
    "ProcessingExceptionResponse": ProcessingExceptionResponse;
    "ProcessingWorkerAttempt": ProcessingWorkerAttempt;
    "ProcessingWorkerTask": ProcessingWorkerTask;
    "ExamSessionBlueprintSectionRequest": ExamSessionBlueprintSectionRequest;
    "ExamSessionSubjectRequest": ExamSessionSubjectRequest;
    "CreateExamSessionRequest": CreateExamSessionRequest;
    "ExamDetailResponse": ExamDetailResponse;
    "SingleExamCreateRequest": SingleExamCreateRequest;
    "SingleExamUpdateRequest": SingleExamUpdateRequest;
    "ExamTemplateSection": ExamTemplateSection;
    "ExamTemplateSubject": ExamTemplateSubject;
    "ExamTemplateRecord": ExamTemplateRecord;
    "ExamTemplateListResponse": ExamTemplateListResponse;
    "ExamSessionChild": ExamSessionChild;
    "ExamSession": ExamSession;
    "ExamSessionResponse": ExamSessionResponse;
    "ExamSessionCommand": ExamSessionCommand;
    "ExamSessionCommandResponse": ExamSessionCommandResponse;
    "PaperImportRole": PaperImportRole;
    "CreatePaperImportSource": CreatePaperImportSource;
    "ReplacePaperImportSource": ReplacePaperImportSource;
    "CreatePaperImportRequest": CreatePaperImportRequest;
    "AddPaperImportSourcesRequest": AddPaperImportSourcesRequest;
    "ReplacePaperImportSourcesRequest": ReplacePaperImportSourcesRequest;
    "PaperImportSourceRef": PaperImportSourceRef;
    "PaperImportSource": PaperImportSource;
    "PaperImportQuestionCandidate": PaperImportQuestionCandidate;
    "PaperImportAnswerCandidate": PaperImportAnswerCandidate;
    "PaperImportSolutionStep": PaperImportSolutionStep;
    "PaperImportSolutionCandidate": PaperImportSolutionCandidate;
    "PaperImportRubricEvidenceRequirement": PaperImportRubricEvidenceRequirement;
    "PaperImportRubricCandidatePoint": PaperImportRubricCandidatePoint;
    "PaperImportRubricCandidate": PaperImportRubricCandidate;
    "PaperImportIssue": PaperImportIssue;
    "PaperImportAnswerKeyInput": PaperImportAnswerKeyInput;
    "PaperImportRubricPoint": PaperImportRubricPoint;
    "PaperImportRubricInput": PaperImportRubricInput;
    "PaperImportSolutionInput": PaperImportSolutionInput;
    "MathRubricDraftRequest": MathRubricDraftRequest;
    "MathRubricDraftPoint": MathRubricDraftPoint;
    "MathRubricDraftSuggestion": MathRubricDraftSuggestion;
    "MathRubricDraftResponse": MathRubricDraftResponse;
    "PaperImportDraftQuestion": PaperImportDraftQuestion;
    "ReviewPaperImportRequest": ReviewPaperImportRequest;
    "PaperImportRuntimeProgress": PaperImportRuntimeProgress;
    "PaperImportJob": PaperImportJob;
    "PaperImportResponse": PaperImportResponse;
    "PaperImportListResponse": PaperImportListResponse;
    "ProcessingRetryResponse": ProcessingRetryResponse;
    "ScoringQuestionSummary": ScoringQuestionSummary;
    "ScoringSummary": ScoringSummary;
    "ScoringSummaryResponse": ScoringSummaryResponse;
    "ScoringReadinessCheck": ScoringReadinessCheck;
    "ScoringReadiness": ScoringReadiness;
    "ScoringReadinessResponse": ScoringReadinessResponse;
    "ScoringRun": ScoringRun;
    "StartScoringRunRequest": StartScoringRunRequest;
    "ScoringRunResponse": ScoringRunResponse;
    "ScoringRunItem": ScoringRunItem;
    "OMRCalibrationSummary": OMRCalibrationSummary;
    "OMRCalibrationSession": OMRCalibrationSession;
    "OMRCalibrationCase": OMRCalibrationCase;
    "OMRCalibrationDetail": OMRCalibrationDetail;
    "CreateOMRCalibrationRequest": CreateOMRCalibrationRequest;
    "OMRCalibrationResponse": OMRCalibrationResponse;
    "ScoringRunDetailResponse": ScoringRunDetailResponse;
    "ScoringRunRetryResponse": ScoringRunRetryResponse;
    "ScoringCommandRecovery": ScoringCommandRecovery;
    "SubjectiveAIModelPolicy": SubjectiveAIModelPolicy;
    "SubjectiveAIGradeRequest": SubjectiveAIGradeRequest;
    "SubjectiveGradePointResult": SubjectiveGradePointResult;
    "ScoringTrialSampleRole": ScoringTrialSampleRole;
    "ScoringTrialSampleInput": ScoringTrialSampleInput;
    "CreateScoringTrialRequest": CreateScoringTrialRequest;
    "DecideScoringTrialRequest": DecideScoringTrialRequest;
    "ScoringTrialResult": ScoringTrialResult;
    "ScoringTrialSample": ScoringTrialSample;
    "ScoringTrial": ScoringTrial;
    "ScoringTrialResponse": ScoringTrialResponse;
    "ScoringTrialListResponse": ScoringTrialListResponse;
    "SubjectiveGradeEvidence": SubjectiveGradeEvidence;
    "SubjectiveAIGrade": SubjectiveAIGrade;
    "SubjectiveAIGradeResponse": SubjectiveAIGradeResponse;
    "MathEvidenceQuality": MathEvidenceQuality;
    "MathSemanticCandidate": MathSemanticCandidate;
    "MathGradingReviewResponse": MathGradingReviewResponse;
    "SubjectiveAIExecutionFailure": SubjectiveAIExecutionFailure;
    "ExecutionDiagnostics": ExecutionDiagnostics;
    "DiagnosticTokenUsage": DiagnosticTokenUsage;
    "BatchFailureSummary": BatchFailureSummary;
    "SubjectiveGradingRun": SubjectiveGradingRun;
    "SubjectiveGradingBatch": SubjectiveGradingBatch;
    "SubjectiveBatchResponse": SubjectiveBatchResponse;
    "SubjectiveBatchCreateRequest": SubjectiveBatchCreateRequest;
    "SubjectiveBatchCommandRecovery": SubjectiveBatchCommandRecovery;
    "SubjectiveEnqueueCommandRecovery": SubjectiveEnqueueCommandRecovery;
    "ReviewCommandSubmitResult": ReviewCommandSubmitResult;
    "ReviewCommandReviewTask": ReviewCommandReviewTask;
    "ReviewCommandHumanGrade": ReviewCommandHumanGrade;
    "ReviewCommandRubricSelection": ReviewCommandRubricSelection;
    "ReviewCommandDoubleMarkSession": ReviewCommandDoubleMarkSession;
    "ReviewCommandFinalGrade": ReviewCommandFinalGrade;
    "ReviewCommandArbitrationTask": ReviewCommandArbitrationTask;
    "ReviewCommandReviewContext": ReviewCommandReviewContext;
    "ReviewCommandSubmitGradeInput": ReviewCommandSubmitGradeInput;
    "ReviewCommandArbitrationSubmitResult": ReviewCommandArbitrationSubmitResult;
    "ReviewCommandCreateArbitrationTaskInput": ReviewCommandCreateArbitrationTaskInput;
    "ReviewCommandAssignArbitrationInput": ReviewCommandAssignArbitrationInput;
    "ArbitrationTaskResponse": ArbitrationTaskResponse;
    "ReviewCommandSubmitArbitrationInput": ReviewCommandSubmitArbitrationInput;
    "ScoreCommandSubmissionGrade": ScoreCommandSubmissionGrade;
    "ScoreCommandFinalGrade": ScoreCommandFinalGrade;
    "ScoreCommandConfirmInput": ScoreCommandConfirmInput;
    "ScoreCommandPublishResult": ScoreCommandPublishResult;
    "ScoreCommandQualityReport": ScoreCommandQualityReport;
    "ScoreCommandQualityIssue": ScoreCommandQualityIssue;
    "ScoreCommandPublishInput": ScoreCommandPublishInput;
    "BusinessCommandReceipt": BusinessCommandReceipt;
    "QuestionBankMetadata": QuestionBankMetadata;
    "QuestionBankMetadataInput": QuestionBankMetadataInput;
    "QuestionBank": QuestionBank;
    "QuestionBankItem": QuestionBankItem;
    "QuestionBankVersion": QuestionBankVersion;
    "CreateQuestionBankRequest": CreateQuestionBankRequest;
    "UpdateQuestionBankRequest": UpdateQuestionBankRequest;
    "CreateQuestionBankItemRequest": CreateQuestionBankItemRequest;
    "CreateQuestionBankVersionRequest": CreateQuestionBankVersionRequest;
    "UpdateQuestionBankVersionRequest": UpdateQuestionBankVersionRequest;
    "QuestionBankResponse": QuestionBankResponse;
    "QuestionBankItemResponse": QuestionBankItemResponse;
    "QuestionBankItemCreateResponse": QuestionBankItemCreateResponse;
    "QuestionBankVersionResponse": QuestionBankVersionResponse;
    "QuestionBankPage": QuestionBankPage;
    "QuestionBankItemPage": QuestionBankItemPage;
    "QuestionBankVersionPage": QuestionBankVersionPage;
    "QuestionBankAsset": QuestionBankAsset;
    "QuestionBankScoring": QuestionBankScoring;
    "AnswerKeyInput": AnswerKeyInput;
    "QuestionBankSolution": QuestionBankSolution;
    "RubricInput": RubricInput;
    "QuestionBankReviewRequest": QuestionBankReviewRequest;
    "UpdateQuestionBankScoringRequest": UpdateQuestionBankScoringRequest;
    "QuestionBankReviewerBindingRequest": QuestionBankReviewerBindingRequest;
    "QuestionBankReview": QuestionBankReview;
    "QuestionBankReviewsResponse": QuestionBankReviewsResponse;
    "MaterializeQuestionBankRequest": MaterializeQuestionBankRequest;
    "MaterializeQuestionBankResponse": MaterializeQuestionBankResponse;
    "CreateQuestionBankRubricTemplateRequest": CreateQuestionBankRubricTemplateRequest;
    "QuestionBankRubricPoint": QuestionBankRubricPoint;
    "MaterializedBankQuestion": MaterializedBankQuestion;
    "QuestionBankMetadataOption": QuestionBankMetadataOption;
    "QuestionBankTaxonomyTerm": QuestionBankTaxonomyTerm;
    "QuestionBankTaxonomyDefinition": QuestionBankTaxonomyDefinition;
    "QuestionBankMetadataFieldDefinition": QuestionBankMetadataFieldDefinition;
    "QuestionBankMetadataSchema": QuestionBankMetadataSchema;
    "QuestionBankMetadataSchemaResponse": QuestionBankMetadataSchemaResponse;
    "UpdateQuestionBankMetadataSchemaRequest": UpdateQuestionBankMetadataSchemaRequest;
    "ValidateQuestionBankMetadataRequest": ValidateQuestionBankMetadataRequest;
    "QuestionBankMetadataValidationResult": QuestionBankMetadataValidationResult;
    "QuestionBankACLBinding": QuestionBankACLBinding;
    "QuestionBankACLGroup": QuestionBankACLGroup;
    "UpdateQuestionBankACLBinding": UpdateQuestionBankACLBinding;
    "UpdateQuestionBankACLGroup": UpdateQuestionBankACLGroup;
    "QuestionBankACL": QuestionBankACL;
    "QuestionBankMember": QuestionBankMember;
    "QuestionBankMembersResponse": QuestionBankMembersResponse;
    "QuestionBankACLResponse": QuestionBankACLResponse;
    "UpdateQuestionBankACLRequest": UpdateQuestionBankACLRequest;
    "RetireQuestionBankItemRequest": RetireQuestionBankItemRequest;
    "QuestionBankSearchItem": QuestionBankSearchItem;
    "QuestionBankSearchPage": QuestionBankSearchPage;
    "QuestionBankImportMapping": QuestionBankImportMapping;
    "QuestionBankImportPreviewSelection": QuestionBankImportPreviewSelection;
    "QuestionBankImportPreviewRequest": QuestionBankImportPreviewRequest;
    "QuestionBankImportIssue": QuestionBankImportIssue;
    "QuestionBankImportDuplicateHint": QuestionBankImportDuplicateHint;
    "QuestionBankImportSource": QuestionBankImportSource;
    "QuestionBankImportContent": QuestionBankImportContent;
    "QuestionBankImportPreview": QuestionBankImportPreview;
    "QuestionBankImportPreviewItem": QuestionBankImportPreviewItem;
    "QuestionBankImportPreviewBatch": QuestionBankImportPreviewBatch;
    "QuestionBankImportRequest": QuestionBankImportRequest;
    "QuestionBankImportProvenance": QuestionBankImportProvenance;
    "QuestionBankImportResult": QuestionBankImportResult;
    "QuestionBankBatchImportItem": QuestionBankBatchImportItem;
    "QuestionBankBatchImportRequest": QuestionBankBatchImportRequest;
    "QuestionBankBatchImportResultItem": QuestionBankBatchImportResultItem;
    "QuestionBankBatchImportResult": QuestionBankBatchImportResult;
    "ManagementProgress": ManagementProgress;
    "ManagementArchiveBlocker": ManagementArchiveBlocker;
    "ManagementExam": ManagementExam;
    "ManagementExamResponse": ManagementExamResponse;
    "ManagementExamPage": ManagementExamPage;
    "ManagementUpdateRequest": ManagementUpdateRequest;
    "ManagementArchiveRequest": ManagementArchiveRequest;
    "ManagementArchiveCheck": ManagementArchiveCheck;
    "ManagementArchiveCheckResponse": ManagementArchiveCheckResponse;
    "ManagementArchiveCommandResult": ManagementArchiveCommandResult;
    "ManagementArchiveCommandResponse": ManagementArchiveCommandResponse;
    "ManagedOrganizationUser": ManagedOrganizationUser;
    "ManagedOrganizationUserResponse": ManagedOrganizationUserResponse;
    "ManagedOrganizationUserPage": ManagedOrganizationUserPage;
    "CreateManagedOrganizationUserRequest": CreateManagedOrganizationUserRequest;
    "CreateManagedOrganizationUserResponse": CreateManagedOrganizationUserResponse;
    "UpdateManagedUserAccessRequest": UpdateManagedUserAccessRequest;
    "ReviewFrozenAnswerKey": ReviewFrozenAnswerKey;
    "ReviewFrozenSolution": ReviewFrozenSolution;
    "StudentScorePreviewReference": StudentScorePreviewReference;
    "StudentScorePreviewQuestionReference": StudentScorePreviewQuestionReference;
    "StudentQuestionScoreComparison": StudentQuestionScoreComparison;
    "StudentScorePreviewResult": StudentScorePreviewResult;
    "StudentScorePreviewResponse": StudentScorePreviewResponse;
    "CreatedManagedUserActivation": CreatedManagedUserActivation;
    "ExamPaperFileMetadata": ExamPaperFileMetadata;
    "ExamPaperRecord": ExamPaperRecord;
    "ExamPaperListResponse": ExamPaperListResponse;
    "RegisterExamPaperRequest": RegisterExamPaperRequest;
    "RegisterExamPaperSourceMetadata": RegisterExamPaperSourceMetadata;
    "RegisterExamPaperResponse": RegisterExamPaperResponse;
    "ExamPaperValidationIssue": ExamPaperValidationIssue;
    "ExamPaperValidationResponse": ExamPaperValidationResponse;
    "ExamConfigurationReadinessReadResult": ExamConfigurationReadinessReadResult;
    "ExamConfigurationReadinessReadResponse": ExamConfigurationReadinessReadResponse;
    "StartExamCollectionResponse": StartExamCollectionResponse;
    "StartExamCollectionConflictReadiness": StartExamCollectionConflictReadiness;
    "StartExamCollectionConflict": StartExamCollectionConflict;
    "ConfirmExamReadinessRequest": ConfirmExamReadinessRequest;
    "ExamConfigurationReadinessCheck": ExamConfigurationReadinessCheck;
    "ExamConfigurationReadinessAdvisoryQuestion": ExamConfigurationReadinessAdvisoryQuestion;
    "ExamConfigurationReadinessAdvisory": ExamConfigurationReadinessAdvisory;
    "ExamConfigurationReadiness": ExamConfigurationReadiness;
    "ExamReadinessConfirmationResponse": ExamReadinessConfirmationResponse;
    "ExamReadinessConfirmationConflict": ExamReadinessConfirmationConflict;
    "QuestionAppealReviewOpinion": QuestionAppealReviewOpinion;
    "QuestionAppealReviewOpinionRequest": QuestionAppealReviewOpinionRequest;
    "CaptureScanTemplateRegion": CaptureScanTemplateRegion;
    "CaptureScanTemplatePage": CaptureScanTemplatePage;
    "CaptureScanTemplate": CaptureScanTemplate;
    "CaptureScanContextResponse": CaptureScanContextResponse;
    "ExamTemplateBinding": ExamTemplateBinding;
    "ExamTemplateBindingState": ExamTemplateBindingState;
    "ExamTemplateBindingMutationResponse": ExamTemplateBindingMutationResponse;
    "BindExamTemplateRequest": BindExamTemplateRequest;
    "UnbindExamTemplateRequest": UnbindExamTemplateRequest;
    "QuestionMathRubricDraftAnswerKey": QuestionMathRubricDraftAnswerKey;
    "QuestionMathRubricDraftSolution": QuestionMathRubricDraftSolution;
    "QuestionMathRubricDraftRubric": QuestionMathRubricDraftRubric;
    "QuestionMathRubricDraftExpectedQuestion": QuestionMathRubricDraftExpectedQuestion;
    "CreateQuestionRubricDraftJobRequest": CreateQuestionRubricDraftJobRequest;
    "QuestionRubricDraftJobStatus": QuestionRubricDraftJobStatus;
    "QuestionRubricDraftJob": QuestionRubricDraftJob;
    "QuestionRubricDraftJobResponse": QuestionRubricDraftJobResponse;
    "QuestionRubricDraftJobListResponse": QuestionRubricDraftJobListResponse;
    "TemplateAnalysisBBox": TemplateAnalysisBBox;
    "AnswerSheetOptionRegion": AnswerSheetOptionRegion;
    "AnswerSheetLayoutRegion": AnswerSheetLayoutRegion;
    "AnswerSheetTemplatePage": AnswerSheetTemplatePage;
    "AnswerSheetTemplateLayout": AnswerSheetTemplateLayout;
    "AnswerSheetTemplateEditorCandidate": AnswerSheetTemplateEditorCandidate;
    "AnswerSheetTemplateEditorState": AnswerSheetTemplateEditorState;
    "AnswerSheetTemplate": AnswerSheetTemplate;
    "AnswerSheetTemplateResponse": AnswerSheetTemplateResponse;
    "LockAnswerSheetTemplateRequest": LockAnswerSheetTemplateRequest;
    "AnswerSheetLibraryRegion": AnswerSheetLibraryRegion;
    "AnswerSheetLibraryPage": AnswerSheetLibraryPage;
    "AnswerSheetTemplateLibraryVersion": AnswerSheetTemplateLibraryVersion;
    "PublishAnswerSheetTemplateRequest": PublishAnswerSheetTemplateRequest;
    "AnswerSheetTemplateLibraryResponse": AnswerSheetTemplateLibraryResponse;
    "AnswerSheetTemplateLibraryListResponse": AnswerSheetTemplateLibraryListResponse;
    "AnswerSheetReferencePaper": AnswerSheetReferencePaper;
    "AnswerSheetTemplateLibraryInstance": AnswerSheetTemplateLibraryInstance;
    "ResolveAnswerSheetTemplateRequest": ResolveAnswerSheetTemplateRequest;
    "AnswerSheetTemplateLibraryResolution": AnswerSheetTemplateLibraryResolution;
    "TemplateAnalysisGeometry": TemplateAnalysisGeometry;
    "AnalyzeAnswerSheetPageRequest": AnalyzeAnswerSheetPageRequest;
    "TemplateAnalyzedRegion": TemplateAnalyzedRegion;
    "TemplateAnalyzedObjectiveItem": TemplateAnalyzedObjectiveItem;
    "TemplateAnalyzedObjectiveOption": TemplateAnalyzedObjectiveOption;
    "TemplatePageAnalysis": TemplatePageAnalysis;
    "AnalyzeAnswerSheetPageResponse": AnalyzeAnswerSheetPageResponse;
    "AnswerSheetModelSelection": AnswerSheetModelSelection;
    "AnswerSheetModelSelectionInput": AnswerSheetModelSelectionInput;
    "AnalyzeAnswerSheetObjectiveGridRequest": AnalyzeAnswerSheetObjectiveGridRequest;
    "ObjectiveGridOption": ObjectiveGridOption;
    "ObjectiveGridGroup": ObjectiveGridGroup;
    "ObjectiveGridAnalysis": ObjectiveGridAnalysis;
    "AnalyzeAnswerSheetObjectiveGridResponse": AnalyzeAnswerSheetObjectiveGridResponse;
    "AnswerSheetPageOrderPage": AnswerSheetPageOrderPage;
    "AnalyzeAnswerSheetPageOrderRequest": AnalyzeAnswerSheetPageOrderRequest;
    "AnalyzeAnswerSheetPageOrderResponse": AnalyzeAnswerSheetPageOrderResponse;
    "DeleteAnswerSheetSourceResponse": DeleteAnswerSheetSourceResponse;
    "ChatModelAccess": ChatModelAccess;
    "ChatModelAccessInput": ChatModelAccessInput;
    "OrganizationGrade": OrganizationGrade;
    "OrganizationClass": OrganizationClass;
    "OrganizationStudent": OrganizationStudent;
    "UpdateOrganizationGradeRequest": UpdateOrganizationGradeRequest;
    "UpdateOrganizationClassRequest": UpdateOrganizationClassRequest;
    "UpdateOrganizationStudentRequest": UpdateOrganizationStudentRequest;
    "OrganizationGradeResponse": OrganizationGradeResponse;
    "OrganizationClassResponse": OrganizationClassResponse;
    "OrganizationStudentResponse": OrganizationStudentResponse;
    "UpdateManagedUserProfileRequest": UpdateManagedUserProfileRequest;
    "ManagedUserProfileResponse": ManagedUserProfileResponse;
    "DeleteOrganizationStudentResponse": DeleteOrganizationStudentResponse;
    "PersonalReviewBookmark": PersonalReviewBookmark;
    "PersonalReviewBookmarkStateResponse": PersonalReviewBookmarkStateResponse;
    "PersonalReviewBookmarkPut": PersonalReviewBookmarkPut;
    "PersonalReviewBookmarkDelete": PersonalReviewBookmarkDelete;
    "PersonalReviewBookmarkAcknowledgement": PersonalReviewBookmarkAcknowledgement;
    "PersonalReviewBookmarkCleanupItem": PersonalReviewBookmarkCleanupItem;
    "PersonalReviewBookmarkCleanupResponse": PersonalReviewBookmarkCleanupResponse;
    "PersonalReviewBookmarkListItem": PersonalReviewBookmarkListItem;
    "PersonalReviewBookmarkListResponse": PersonalReviewBookmarkListResponse;
    "PersonalReviewBookmarkEvidenceTask": PersonalReviewBookmarkEvidenceTask;
    "PersonalReviewBookmarkEvidencePoint": PersonalReviewBookmarkEvidencePoint;
    "PersonalReviewBookmarkEvidenceRubric": PersonalReviewBookmarkEvidenceRubric;
    "PersonalReviewBookmarkEvidenceQuestion": PersonalReviewBookmarkEvidenceQuestion;
    "PersonalReviewBookmarkOwnSubmission": PersonalReviewBookmarkOwnSubmission;
    "PersonalReviewBookmarkEvidenceAnswer": PersonalReviewBookmarkEvidenceAnswer;
    "PersonalReviewBookmarkContext": PersonalReviewBookmarkContext;
    "TemplateRegionBBox": TemplateRegionBBox;
    "TemplateGradingGroup": TemplateGradingGroup;
    "TemplateLibraryGradingGroup": TemplateLibraryGradingGroup;
    "ReviewGradingGroupTaskRef": ReviewGradingGroupTaskRef;
    "ReferencePixelBox": ReferencePixelBox;
    "ReferenceMaterialSource": ReferenceMaterialSource;
    "ReferenceMaterialItem": ReferenceMaterialItem;
    "ReferenceMaterialBinding": ReferenceMaterialBinding;
    "QuestionReferenceMaterials": QuestionReferenceMaterials;
    "ReferenceMaterialCropRequest": ReferenceMaterialCropRequest;
    "SaveReferenceMaterialsRequest": SaveReferenceMaterialsRequest;
    "WithdrawReferenceMaterialsRequest": WithdrawReferenceMaterialsRequest;
    "ReferenceMaterialsResponse": ReferenceMaterialsResponse;
    "ReferenceMaterialSourcesResponse": ReferenceMaterialSourcesResponse;
    "ReferenceMaterialCropResponse": ReferenceMaterialCropResponse;
    "ReferenceMaterialCommandResponse": ReferenceMaterialCommandResponse;
    "MaterialReceiptSummary": MaterialReceiptSummary;
    "MaterialPermitRecordRequest": MaterialPermitRecordRequest;
    "MaterialPermitRecordResponse": MaterialPermitRecordResponse;
    "ReadinessScoringProfile": ReadinessScoringProfile;
    "ReadinessScoringPreview": ReadinessScoringPreview;
    "CaptureFileRegisterRequest": CaptureFileRegisterRequest;
    "CaptureFile": CaptureFile;
    "CaptureFileResponse": CaptureFileResponse;
    "CaptureCollectionEntry": CaptureCollectionEntry;
    "CaptureCollectionIssue": CaptureCollectionIssue;
    "CaptureCollectionSummary": CaptureCollectionSummary;
    "CaptureCollectionResponse": CaptureCollectionResponse;
    "CompleteCaptureCollectionRequest": CompleteCaptureCollectionRequest;
    "ExcludeCaptureFileRequest": ExcludeCaptureFileRequest;
    "QuestionBankReferenceMaterials": QuestionBankReferenceMaterials;
    "QuestionBankReferenceMaterialItem": QuestionBankReferenceMaterialItem;
    "ManagedModelAPIConfigUpdateInput": ManagedModelAPIConfigUpdateInput;
    "ManagedModelAPIConfig": ManagedModelAPIConfig;
    "ManagedModelAPIConfigResponse": ManagedModelAPIConfigResponse;
    "QuestionBankHandoff": QuestionBankHandoff;
    "QuestionBankHandoffRequest": QuestionBankHandoffRequest;
    "QuestionBankClaimRequest": QuestionBankClaimRequest;
    "QuestionBankHandoffEvent": QuestionBankHandoffEvent;
    "QuestionBankHandoffEventsResponse": QuestionBankHandoffEventsResponse;
    "AIEligibilityDecisionSummary": AIEligibilityDecisionSummary;
    "AIEligibilityDecisionPage": AIEligibilityDecisionPage;
    "AuditLog": AuditLog;
    "PrintPackageRequestReceipt": PrintPackageRequestReceipt;
    "PrintPackageJobReceipt": PrintPackageJobReceipt;
    "AuditExportReceipt": AuditExportReceipt;
    "AuditLogPage": AuditLogPage;
    "PublicSchoolNameResponse": PublicSchoolNameResponse;
    "SubjectiveGradingSource": SubjectiveGradingSource;
    "SubjectiveGradingSourcePage": SubjectiveGradingSourcePage;
    "PrivateOpinionDraft": PrivateOpinionDraft;
    "PrivateOpinionDraftResponse": PrivateOpinionDraftResponse;
    "PutPrivateOpinionDraftRequest": PutPrivateOpinionDraftRequest;
    "DeletePrivateOpinionDraftRequest": DeletePrivateOpinionDraftRequest;
    "CalibrationSchoolTemplate": CalibrationSchoolTemplate;
    "CalibrationSchoolTemplateDirectory": CalibrationSchoolTemplateDirectory;
    "ApproveCalibrationSchoolTemplateRequest": ApproveCalibrationSchoolTemplateRequest;
    "WithdrawCalibrationSchoolTemplateRequest": WithdrawCalibrationSchoolTemplateRequest;
    "CalibrationSchoolTemplateResponse": CalibrationSchoolTemplateResponse;
    "ReviewQuestionStatistics": ReviewQuestionStatistics;
    "ReviewStatistics": ReviewStatistics;
    "CreateOrganizationGradeRequest": CreateOrganizationGradeRequest;
    "OrganizationGradeListResponse": OrganizationGradeListResponse;
    "CreateOrganizationClassRequest": CreateOrganizationClassRequest;
    "OrganizationClassListResponse": OrganizationClassListResponse;
    "OrganizationStudentEnrollment": OrganizationStudentEnrollment;
    "TransferOrganizationStudentRequest": TransferOrganizationStudentRequest;
    "TransferOrganizationStudentResponse": TransferOrganizationStudentResponse;
    "SeedObservation": SeedObservation;
    "SeedObservationListResponse": SeedObservationListResponse;
    "CaptureBatchActionRequest": CaptureBatchActionRequest;
    "CaptureImageQualityIssue": CaptureImageQualityIssue;
    "CaptureImageQualityRun": CaptureImageQualityRun;
    "CaptureImageQualityRunsResponse": CaptureImageQualityRunsResponse;
    "CaptureQualityOverrideRequest": CaptureQualityOverrideRequest;
    "CaptureQualityOverrideResponse": CaptureQualityOverrideResponse;
    "CaptureRegistrationQueueResponse": CaptureRegistrationQueueResponse;
    "CaptureRegistrationConfirmRequest": CaptureRegistrationConfirmRequest;
    "CaptureRegistrationRunResponse": CaptureRegistrationRunResponse;
    "CaptureNormalizedPoint": CaptureNormalizedPoint;
    "CaptureRegistrationCorrectionCreateRequest": CaptureRegistrationCorrectionCreateRequest;
    "CaptureRegistrationCorrectionPreviewRequest": CaptureRegistrationCorrectionPreviewRequest;
    "CaptureRegistrationCorrectionDecisionRequest": CaptureRegistrationCorrectionDecisionRequest;
    "CaptureRegistrationCorrectionContext": CaptureRegistrationCorrectionContext;
    "CaptureRegistrationCorrectionContextResponse": CaptureRegistrationCorrectionContextResponse;
    "CaptureRegistrationPreviewSegment": CaptureRegistrationPreviewSegment;
    "CaptureRegistrationCorrection": CaptureRegistrationCorrection;
    "CaptureRegistrationCorrectionResponse": CaptureRegistrationCorrectionResponse;
    "CaptureBatchActionResponse": CaptureBatchActionResponse;
    "CapturePageUpdateRequest": CapturePageUpdateRequest;
    "CapturePageMatchRequest": CapturePageMatchRequest;
    "CapturePageLifecycleRequest": CapturePageLifecycleRequest;
    "CapturePageActionResponse": CapturePageActionResponse;
    "CaptureBatchPage": CaptureBatchPage;
    "CaptureBatchDetailResponse": CaptureBatchDetailResponse;
    "CaptureBatchDetailItem": CaptureBatchDetailItem;
    "CaptureRegistrationRun": CaptureRegistrationRun;
    "CaptureRegistrationRunListResponse": CaptureRegistrationRunListResponse;
    "CaptureBatchFileListResponse": CaptureBatchFileListResponse;
    "CaptureBatchSubmissionListResponse": CaptureBatchSubmissionListResponse;
    "CaptureSubmissionProcessingSummary": CaptureSubmissionProcessingSummary;
    "CaptureBatchQualityCounts": CaptureBatchQualityCounts;
    "CaptureBatchUploadGroup": CaptureBatchUploadGroup;
    "CaptureBatchUploadGroupListResponse": CaptureBatchUploadGroupListResponse;
    "CaptureBatchPageListResponse": CaptureBatchPageListResponse;
    "SeedSamplingPolicy": SeedSamplingPolicy;
    "SeedSamplingPolicyResponse": SeedSamplingPolicyResponse;
    "PutSeedSamplingPolicyRequest": PutSeedSamplingPolicyRequest;
    "AccountProfile": AccountProfile;
    "AccountProfileResponse": AccountProfileResponse;
    "UpdateAccountProfileRequest": UpdateAccountProfileRequest;
    "UpdateAccountProfileResponse": UpdateAccountProfileResponse;
    "RestartQuestionAppealReviewRequest": RestartQuestionAppealReviewRequest;
    "CreateOrganizationStudentRequest": CreateOrganizationStudentRequest;
    "OpenOrganizationStudentAccountRequest": OpenOrganizationStudentAccountRequest;
    "OrganizationStudentPage": OrganizationStudentPage;
    "CaptureStudentPrintLayout": CaptureStudentPrintLayout;
    "CaptureIssuedStudentBarcodes": CaptureIssuedStudentBarcodes;
    "CaptureStudentSheet": CaptureStudentSheet;
    "CaptureStudentPrintContext": CaptureStudentPrintContext;
    "CaptureStudentPrintQRPage": CaptureStudentPrintQRPage;
    "CaptureIssuedStudentBarcodeSet": CaptureIssuedStudentBarcodeSet;
    "CaptureStudentPrintCandidate": CaptureStudentPrintCandidate;
    "CaptureStudentPrintBatchSummary": CaptureStudentPrintBatchSummary;
    "CaptureStudentPrintSource": CaptureStudentPrintSource;
    "CaptureIssuedPageBarcode": CaptureIssuedPageBarcode;
  };
}
