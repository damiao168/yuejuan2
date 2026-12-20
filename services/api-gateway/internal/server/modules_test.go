package server

import (
	"database/sql"
	"reflect"
	"strings"
	"testing"

	"edugrade-enterprise/services/api-gateway/internal/auth"
	"edugrade-enterprise/services/api-gateway/internal/config"
	"edugrade-enterprise/services/api-gateway/internal/files"
	"edugrade-enterprise/services/api-gateway/internal/opiniondraft"
	"edugrade-enterprise/services/api-gateway/internal/processing"
)

func TestTransactionalApplicationCompositionRejectsMissingCoordinatorCapability(t *testing.T) {
	stores := NewMemoryApplicationStores()
	_, err := NewTransactionalCaptureProcessingModule(config.Config{}, stores.Capture, captureProcessingTestDependencies(stores))
	if err == nil || !strings.Contains(err.Error(), "transactional command coordination") {
		t.Fatalf("production composition accepted a store without required capability: %v", err)
	}
}

func TestTransactionalCaptureCompositionRejectsTypedNilCapability(t *testing.T) {
	stores := NewMemoryApplicationStores()
	dependencies := captureProcessingTestDependencies(stores)
	var missing *auth.MemoryStore
	dependencies.Auth = missing
	_, err := NewTransactionalCaptureProcessingModule(config.Config{}, stores.Capture, dependencies)
	if err == nil || !strings.Contains(err.Error(), "capture dependency Auth is not configured") {
		t.Fatalf("production composition accepted a typed nil dependency: %v", err)
	}
}

func TestTransactionalApplicationRejectsTypedNilBeforeConstruction(t *testing.T) {
	stores := NewMemoryApplicationStores()
	var missing *auth.MemoryStore
	stores.Identity.Auth = missing
	_, err := NewTransactionalApplicationModules(ApplicationDependencies{}, stores)
	if err == nil || !strings.Contains(err.Error(), "stores.Identity.Auth is not configured") {
		t.Fatalf("production composition accepted a typed nil store: %v", err)
	}
}

func TestProductionStoreGraphRejectsMissingStores(t *testing.T) {
	stores := NewMemoryApplicationStores()
	stores.Identity.Auth = nil
	err := validatePostgresStoreGraph(stores)
	if err == nil || !strings.Contains(err.Error(), "stores.Identity.Auth is not configured") {
		t.Fatalf("production graph accepted a missing store: %v", err)
	}
}

func TestProductionStoreGraphRequiresPersonalReviewBookmarkStore(t *testing.T) {
	stores := NewMemoryApplicationStores()
	// 聚焦新增持久化槽位，避免内存工厂的其他可选读模型先触发全图检查。
	stores.Grading.ReviewBookmark = nil
	if err := validatePostgresStoreValue(reflect.ValueOf(stores.Grading), "stores.Grading"); err == nil || !strings.Contains(err.Error(), "stores.Grading.ReviewBookmark is not configured") {
		t.Fatalf("production graph accepted missing personal bookmark persistence: %v", err)
	}
}

func TestTransactionalApplicationRequiresPostgresPrivateOpinionDrafts(t *testing.T) {
	// 这里只验证装配边界，存储构造不需要连接数据库。
	stores, err := NewPostgresApplicationStores(&Infrastructure{
		Config: config.Config{ModelSecrets: config.ModelSecretConfig{MasterKey: strings.Repeat("x", 32)}},
		DB:     &sql.DB{},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name  string
		store opiniondraft.Store
		want  string
	}{
		{name: "missing", want: "is not configured"},
		{name: "typed nil", store: (*opiniondraft.PostgresStore)(nil), want: "is not configured"},
		{name: "in memory", store: opiniondraft.NewMemoryStore(), want: "must use PostgreSQL"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			graph := stores
			graph.PrivateOpinionDrafts = tc.store
			_, err := NewTransactionalApplicationModules(ApplicationDependencies{}, graph)
			if err == nil || !strings.Contains(err.Error(), "stores.PrivateOpinionDrafts "+tc.want) {
				t.Fatalf("expected the private opinion draft store to be rejected before assembling routes, got %v", err)
			}
		})
	}
}

func captureProcessingTestDependencies(stores ApplicationStores) CaptureProcessingDependencies {
	return CaptureProcessingDependencies{
		Auth: stores.Identity.Auth, Exams: stores.Exam.Exam, Files: stores.Exam.Files,
		Objects: files.NewMemoryObjectStorage(), Submissions: stores.Exam.Submissions,
		Processing: processing.NewService(stores.Capture.Processing, stores.Capture.WorkerRuntime),
	}
}
