package server

import (
	"context"
	"database/sql"
	"edugrade-enterprise/services/api-gateway/internal/auth"
	"edugrade-enterprise/services/api-gateway/internal/capture"
	"edugrade-enterprise/services/api-gateway/internal/config"
	"edugrade-enterprise/services/api-gateway/internal/deps"
	"edugrade-enterprise/services/api-gateway/internal/exportjob"
	"edugrade-enterprise/services/api-gateway/internal/files"
	"edugrade-enterprise/services/api-gateway/internal/idempotency"
	"edugrade-enterprise/services/api-gateway/internal/modelgovernance"
	"edugrade-enterprise/services/api-gateway/internal/modelquota"
	"edugrade-enterprise/services/api-gateway/internal/observability"
	"edugrade-enterprise/services/api-gateway/internal/opiniondraft"
	"edugrade-enterprise/services/api-gateway/internal/paper"
	"edugrade-enterprise/services/api-gateway/internal/platformschools"
	"edugrade-enterprise/services/api-gateway/internal/processing"
	"edugrade-enterprise/services/api-gateway/internal/report"
	"edugrade-enterprise/services/api-gateway/internal/safego"
	"edugrade-enterprise/services/api-gateway/internal/schoolassistant"
	"edugrade-enterprise/services/api-gateway/internal/scorerelease"
	"fmt"
)

type ApplicationModules struct {
	Identity            *IdentityModule
	Exam                *ExamPreparationModule
	Capture             *CaptureProcessingModule
	Grading             *GradingQualityModule
	Release             *ReleaseModule
	AIGovernance        *AIGovernanceModule
	Assistant           *SchoolAssistantModule
	PlatformSchools     *platformschools.Handler
	PublicSchoolLimiter platformschools.PublicSchoolReadLimiter
	Idempotency         idempotency.Store
	AuditExports        *auditExportHandler
	ReportExports       *reportExportHandler
	FormalScoreExports  *formalScoreExportHandler
	PrintPackages       *printPackageJobHandler
}

type ApplicationDependencies struct {
	Config                      config.Config
	ObjectStore                 files.ObjectStorage
	Reconciliation              files.ReconciliationReader
	LoginGuard                  auth.LoginAttemptGuard
	WechatLimiter               auth.WechatEntryLimiter
	PublicSchoolLimiter         platformschools.PublicSchoolReadLimiter
	SchoolAssistantLimiter      schoolassistant.ConversationLimiter
	SchoolAssistantRequestQuota schoolassistant.ConversationRequestQuota
	ManagedChatLimiter          deps.ScopedRequestLimiter
	ManagedChatRequestQuota     modelquota.RequestLimiter
	DB                          *sql.DB
	Metrics                     *observability.Registry
	ReportPanic                 safego.Reporter
}

func NewApplicationModules(dependencies ApplicationDependencies, stores ApplicationStores) ApplicationModules {
	modules, _ := newApplicationModules(dependencies, stores, false)
	return modules
}

func NewTransactionalApplicationModules(dependencies ApplicationDependencies, stores ApplicationStores) (ApplicationModules, error) {
	if err := validatePostgresStoreGraph(stores); err != nil {
		return ApplicationModules{}, err
	}
	// 私人意见的修订必须在网关实例间共享；生产装配不能把进程内草稿视为持久化成功。
	if _, ok := stores.PrivateOpinionDrafts.(*opiniondraft.PostgresStore); !ok {
		return ApplicationModules{}, fmt.Errorf("production application store stores.PrivateOpinionDrafts must use PostgreSQL")
	}
	return newApplicationModules(dependencies, stores, true)
}

// transactional 只控制需要数据库事务一致性的模块构造；内存路由仍使用同一组模块接口，便于端到端测试覆盖相同路由。
func newApplicationModules(dependencies ApplicationDependencies, stores ApplicationStores, transactional bool) (ApplicationModules, error) {
	identity := NewIdentityModule(dependencies.Config, stores.Identity, dependencies.LoginGuard, dependencies.WechatLimiter)
	processingService := processing.NewService(stores.Capture.Processing, stores.Capture.WorkerRuntime)
	examModule := NewExamPreparationModule(dependencies.Config, stores.Exam, ExamPreparationDependencies{
		DB:        dependencies.DB,
		AuthStore: identity.AuthStore, ObjectStore: dependencies.ObjectStore, Reconciliation: dependencies.Reconciliation,
		Reviews: stores.Grading.Review, Processing: processingService,
		DocumentModelResolver:  newDocumentModelResolver(stores.AIGovernance.ModelGovernance),
		TemplateVisionResolver: newTemplateVisionResolver(stores.AIGovernance.ModelGovernance),
		ReportPanic:            dependencies.ReportPanic,
	})
	captureDependencies := CaptureProcessingDependencies{
		Auth: identity.AuthStore, Exams: stores.Exam.Exam, Files: stores.Exam.Files,
		Objects: dependencies.ObjectStore, Submissions: stores.Exam.Submissions, Processing: processingService, Paper: examModule.PaperStore, ReportPanic: dependencies.ReportPanic,
		LegacyMatchingObserver: dependencies.Metrics.ObserveLegacyMatching,
	}
	var captureModule *CaptureProcessingModule
	var err error
	if transactional {
		captureModule, err = NewTransactionalCaptureProcessingModule(dependencies.Config, stores.Capture, captureDependencies)
	} else {
		captureModule = NewCaptureProcessingModule(dependencies.Config, stores.Capture, captureDependencies)
	}
	if err != nil {
		return ApplicationModules{}, err
	}
	captureModule.WorkerOCRVision = newWorkerOCRVision(dependencies.Config.AIService, stores.AIGovernance.ModelGovernance)
	boundaryResolver, _ := identity.AuthStore.(auth.ResourceBoundaryResolver)
	aiFoundation := NewAIFoundation(stores.AIFoundation, boundaryResolver)
	gradingQuality := NewGradingQualityModule(dependencies.Config, stores.Grading, GradingQualityDependencies{
		PrivateDrafts:          stores.PrivateOpinionDrafts,
		ImageModelResolver:     newImageGradingModelResolver(stores.AIGovernance.ModelGovernance),
		ImageModelByIDResolver: newImageGradingModelByIDResolver(stores.AIGovernance.ModelGovernance),
		ModelGovernance:        stores.AIGovernance.ModelGovernance,
		DB:                     dependencies.DB, Auth: identity.AuthStore, Files: stores.Exam.Files, Objects: dependencies.ObjectStore,
		Exams: stores.Exam.Exam, Schools: stores.Identity.Org,
		Segments: stores.Exam.Segments, Assessments: stores.Exam.Assessments,
		WorkerRuntime: captureModule.WorkerRuntimeStore, Processing: captureModule.ProcessingService,
		Eligibility: aiFoundation.EligibilityService, EvaluationEvidence: aiFoundation.GradingEvaluationService,
		CalibrationEvidence: aiFoundation.ModelCalibrationService, DisagreementObserver: aiFoundation.DisagreementService,
		SegmentImage: examModule.SegmentImages, FileDownload: examModule.FileDownloads,
		MathUnderstanding: stores.AIGovernance.MathUnderstanding, MathCorrections: stores.AIGovernance.MathCorrections,
		AIRequestObserver: dependencies.Metrics, ReportPanic: dependencies.ReportPanic,
	})
	releaseModule := NewReleaseModule(stores.Release, ReleaseDependencies{
		PrivateDrafts: stores.PrivateOpinionDrafts,
		Auth:          identity.AuthStore, Regrade: gradingQuality.RegradeService,
		Exams:                stores.Exam.Exam,
		StudentQuestionImage: examModule.SegmentImages, StudentPaperPageImage: examModule.SegmentImages,
		DB: dependencies.DB, FileStore: stores.Exam.Files, ObjectStore: dependencies.ObjectStore,
		FileBucket: dependencies.Config.Files.Bucket,
	})
	aiGovernance := NewAIGovernanceModule(dependencies.Config, stores.AIGovernance, AIGovernanceDependencies{
		Auth: identity.AuthStore, WorkerRuntime: captureModule.WorkerRuntimeStore, Reviews: gradingQuality.ReviewStore,
		EligibilityHandler: aiFoundation.EligibilityHandler, GradingEvaluationHandler: aiFoundation.GradingEvaluationHandler,
		ModelCalibrationHandler: aiFoundation.ModelCalibrationHandler, DisagreementHandler: aiFoundation.DisagreementHandler,
	})
	aiGovernance.ModelGovernanceHandler.WithGradingModelProbe(gradingQuality.SubjectiveHandler.ProbeImageModel).
		WithManagedChatLimiter(dependencies.ManagedChatLimiter).
		WithManagedChatRequestQuota(dependencies.ManagedChatRequestQuota, dependencies.Config.ManagedChatRequestsPerMinute).
		WithPanicReporter(dependencies.ReportPanic)
	resourceResolver, _ := identity.AuthStore.(auth.ResourceBoundaryResolver)
	managedModels, _ := stores.AIGovernance.ModelGovernance.(modelgovernance.ManagedAPIConfigStore)
	modelUsage, _ := stores.AIGovernance.ModelGovernance.(modelgovernance.UsageLedger)
	tenantClock, _ := stores.Identity.Org.(schoolassistant.TenantClockReader)
	var publicSearch schoolassistant.SearchProvider
	if dependencies.Config.SchoolAssistantSearchURL != "" {
		publicSearch, err = schoolassistant.NewSearXNGSearch(dependencies.Config.SchoolAssistantSearchURL)
		if err != nil {
			return ApplicationModules{}, err
		}
	}
	assistant := NewSchoolAssistantModule(schoolassistant.Dependencies{
		Exams: examModule.ExamStore, Workspaces: examModule.WorkspaceService,
		Gates: releaseModule.ReleaseGateService, CurrentReleases: releaseModule.ScoreReleaseService,
		Resources: resourceResolver, Audit: identity.AuthStore,
		Conversation: schoolassistant.ConversationDependencies{Models: managedModels, Usage: modelUsage, Search: publicSearch,
			TenantClock:            tenantClock,
			Limiter:                dependencies.SchoolAssistantLimiter,
			RequestQuota:           dependencies.SchoolAssistantRequestQuota,
			RequestsPerMinute:      dependencies.Config.SchoolAssistant.RequestsPerMinute,
			ReportPanic:            dependencies.ReportPanic,
			DirectAnswerEnabled:    dependencies.Config.SchoolAssistant.DirectAnswerEnabled,
			DisableMemory:          dependencies.Config.SchoolAssistant.DisableMemory,
			DisableCacheCoalescing: dependencies.Config.SchoolAssistant.DisableCacheCoalescing},
	})
	var auditExports *auditExportHandler
	var reportExports *reportExportHandler
	var formalScoreExports *formalScoreExportHandler
	var printPackages *printPackageJobHandler
	if transactional && dependencies.DB != nil && dependencies.ObjectStore != nil && dependencies.Config.Files.Bucket != "" {
		exportStore := exportjob.NewPostgresStore(dependencies.DB)
		auditExports = &auditExportHandler{jobs: exportStore,
			auth: identity.AuthHandler, audits: identity.AuthStore, objects: dependencies.ObjectStore}
		reportExports = &reportExportHandler{jobs: exportStore, reports: report.NewPostgresStore(dependencies.DB),
			audits: identity.AuthStore, objects: dependencies.ObjectStore}
		formalScoreExports = &formalScoreExportHandler{jobs: exportStore, scores: scorerelease.NewPostgresStore(dependencies.DB, nil),
			audits: identity.AuthStore, objects: dependencies.ObjectStore}
		if printStore, ok := stores.Capture.Capture.(*capture.PostgresStore); ok {
			printPackages = &printPackageJobHandler{jobs: exportjob.NewPrintPackageStore(dependencies.DB), capture: printStore,
				audits: identity.AuthStore, objects: dependencies.ObjectStore}
		}
	}
	return ApplicationModules{
		Identity: identity, Exam: examModule, Capture: captureModule, Grading: gradingQuality,
		Release: releaseModule, AIGovernance: aiGovernance, Assistant: assistant,
		PlatformSchools: platformschools.NewHandler(stores.PlatformSchools), PublicSchoolLimiter: dependencies.PublicSchoolLimiter,
		Idempotency:  stores.Idempotency,
		AuditExports: auditExports, ReportExports: reportExports, FormalScoreExports: formalScoreExports, PrintPackages: printPackages,
	}, nil
}

func NewPostgresApplicationModules(infra *Infrastructure) (ApplicationModules, error) {
	stores, err := NewPostgresApplicationStores(infra)
	if err != nil {
		return ApplicationModules{}, err
	}
	return NewTransactionalApplicationModules(ApplicationDependencies{
		Config: infra.Config, ObjectStore: infra.ObjectStore, Reconciliation: files.NewMaintenanceReconciliationReader(infra.MaintenanceDB),
		LoginGuard: infra.LoginGuard, WechatLimiter: infra.WechatLimiter, PublicSchoolLimiter: infra.PublicSchoolLimiter, DB: infra.DB,
		SchoolAssistantLimiter:      infra.SchoolAssistantLimiter,
		SchoolAssistantRequestQuota: infra.SchoolAssistantRequestQuota,
		ManagedChatLimiter:          infra.ManagedChatLimiter,
		ManagedChatRequestQuota:     infra.ManagedChatRequestQuota,
		Metrics:                     infra.Metrics, ReportPanic: infra.reportBackgroundPanic,
	}, stores)
}

// 存储不支持托管配置时返回 nil，由解析方决定是否接受纯文本输入。
func newDocumentModelResolver(store modelgovernance.Store) func(context.Context, string) (*paper.DocumentModelConfig, error) {
	managed, ok := store.(modelgovernance.ManagedAPIConfigStore)
	if !ok {
		return nil
	}
	return func(ctx context.Context, tenantID string) (*paper.DocumentModelConfig, error) {
		connection, err := modelgovernance.ResolveDocumentManagedAPI(ctx, managed, tenantID)
		if err != nil || connection == nil {
			return nil, err
		}
		return &paper.DocumentModelConfig{
			AdapterType: connection.Config.AdapterType, ProviderKey: connection.Config.ProviderKey, BaseURL: connection.Config.BaseURL,
			APIKey: connection.APIKey, ModelName: connection.Config.ModelName, ModelVersion: connection.Config.ModelVersion,
		}, nil
	}
}

// 视觉模型按学校独立分配，不因学校更换聊天默认项而自动改变答题卡识别所用供应商。
func newTemplateVisionResolver(store modelgovernance.Store) func(context.Context, string) (*paper.DocumentModelConfig, error) {
	managed, ok := store.(modelgovernance.ManagedAPIConfigStore)
	if !ok {
		return nil
	}
	return func(ctx context.Context, tenantID string) (*paper.DocumentModelConfig, error) {
		connection, err := modelgovernance.ResolveAnswerSheetManagedAPI(ctx, managed, tenantID)
		if err != nil || connection == nil {
			return nil, err
		}
		return &paper.DocumentModelConfig{
			AdapterType: connection.Config.AdapterType, ProviderKey: connection.Config.ProviderKey, BaseURL: connection.Config.BaseURL,
			APIKey: connection.APIKey, ModelName: connection.Config.ModelName, ModelVersion: connection.Config.ModelVersion,
		}, nil
	}
}
