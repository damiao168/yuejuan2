package server

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/config"
	"edugrade-enterprise/services/api-gateway/internal/logger"
	"edugrade-enterprise/services/api-gateway/internal/paper"
	"edugrade-enterprise/services/api-gateway/internal/subjective"
	"edugrade-enterprise/services/api-gateway/internal/workerruntime"
)

const documentAIServiceTestToken = "synthetic-document-agent-token-at-least-32-characters"

func TestDocumentAIServiceRoutesPaperParseAndWorkerOCR(t *testing.T) {
	for _, deployment := range []struct {
		name      string
		separate  bool
		disableAI bool
		wantGrade int32
		wantDoc   int32
	}{
		{name: "combined", wantGrade: 2},
		{name: "separate", separate: true, wantDoc: 2},
		{name: "document only", separate: true, disableAI: true, wantDoc: 2},
	} {
		t.Run(deployment.name, func(t *testing.T) {
			var gradeCalls, documentCalls atomic.Int32
			documents := func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodPost || r.Header.Get("Authorization") != "Bearer "+documentAIServiceTestToken {
					t.Error("document request arrived without the expected method and service authorization")
				}
				switch r.URL.Path {
				case "/paper/parse":
					if r.Header.Get("X-Request-ID") != "document-parse-request" {
						t.Error("missing paper parse request ID")
					}
					_, _ = io.WriteString(w, `{}`)
				case "/internal/ocr-vision":
					if r.Header.Get("X-Request-ID") != "worker-ocr-request" {
						t.Error("missing OCR vision request ID")
					}
					_, _ = io.WriteString(w, `{"result":{"blocks":[]}}`)
				default:
					t.Errorf("unexpected document route %s", r.URL.Path)
					http.NotFound(w, r)
				}
			}
			grading := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				gradeCalls.Add(1)
				documents(w, r)
			}))
			t.Cleanup(grading.Close)
			document := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				documentCalls.Add(1)
				documents(w, r)
			}))
			t.Cleanup(document.Close)
			cfg := config.AIServiceConfig{Enabled: !deployment.disableAI, Token: documentAIServiceTestToken, Timeout: time.Second}
			if !deployment.disableAI {
				cfg.URL = grading.URL
			}
			if deployment.separate {
				cfg.DocumentURL = document.URL
			}

			if err := parseThroughExamModule(t, cfg); err != nil {
				t.Fatalf("paper parse request failed: %v", err)
			}
			if got := recognizeThroughWorkerOCR(t, cfg); got != http.StatusOK {
				t.Fatalf("worker OCR status = %d", got)
			}
			if gradeCalls.Load() != deployment.wantGrade || documentCalls.Load() != deployment.wantDoc {
				t.Fatalf("received %d grading and %d document calls", gradeCalls.Load(), documentCalls.Load())
			}
		})
	}
}

func TestDocumentAndGradingServicesRejectCrossServiceRedirects(t *testing.T) {
	var docRedirectTarget, gradingRedirectTarget string
	var gradeCalls, documentCalls, redirectsFollowed atomic.Int32

	// 307 会重发原 POST 请求。两个进程都不能把请求体和内部令牌转给另一个进程。
	grading := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/grading/grade" {
			redirectsFollowed.Add(1)
			http.NotFound(w, r)
			return
		}
		gradeCalls.Add(1)
		http.Redirect(w, r, gradingRedirectTarget, http.StatusTemporaryRedirect)
	}))
	t.Cleanup(grading.Close)
	document := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/paper/parse" && r.URL.Path != "/internal/ocr-vision" {
			redirectsFollowed.Add(1)
			http.NotFound(w, r)
			return
		}
		documentCalls.Add(1)
		http.Redirect(w, r, docRedirectTarget, http.StatusTemporaryRedirect)
	}))
	t.Cleanup(document.Close)
	docRedirectTarget = "http://" + grading.Listener.Addr().String() + "/paper/parse"
	gradingRedirectTarget = "http://" + document.Listener.Addr().String() + "/grading/grade"
	grading.Start()
	document.Start()
	cfg := config.AIServiceConfig{
		URL: grading.URL, DocumentURL: document.URL, Enabled: true,
		Token: documentAIServiceTestToken, Timeout: time.Second, ModelVersion: "test-model", PromptVersion: "test-prompt",
	}

	if err := parseThroughExamModule(t, cfg); err == nil || !strings.Contains(err.Error(), "returned 307") {
		t.Fatalf("paper parse redirect error = %v", err)
	}
	if got := recognizeThroughWorkerOCR(t, cfg); got != http.StatusBadGateway {
		t.Fatalf("OCR redirect status = %d, want 502", got)
	}
	adapter := newSubjectiveAdapter(config.Config{AIService: cfg}, nil)
	if _, err := adapter.Grade(t.Context(), subjective.AdapterInput{
		SegmentID: "segment", Subject: "chinese", GradeLevel: "junior", AnswerText: "answer",
		Question: paper.Question{ID: "question", QuestionType: "short_answer", Stem: "stem", Score: 1},
		Rubric:   paper.Rubric{ID: "rubric", Version: "v1", Points: []paper.RubricPoint{{ID: "point", Score: 1}}},
	}); err == nil {
		t.Fatal("grading redirect did not fail")
	}
	if gradeCalls.Load() != 1 || documentCalls.Load() != 2 || redirectsFollowed.Load() != 0 {
		t.Fatalf("received %d grading, %d document, and %d cross-service calls", gradeCalls.Load(), documentCalls.Load(), redirectsFollowed.Load())
	}
}

func parseThroughExamModule(t *testing.T, cfg config.AIServiceConfig) error {
	t.Helper()
	store := paper.NewMemoryStore()
	module := NewExamPreparationModule(config.Config{AIService: cfg}, ExamPreparationStores{Paper: store}, ExamPreparationDependencies{})
	job, err := store.CreatePaperImport(t.Context(), "school-1", "exam-1", "teacher-1", paper.CreatePaperImportInput{
		Subject: "chinese", PaperFileAssetID: "paper-1",
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx := logger.WithRequestID(t.Context(), "document-parse-request")
	_, err = module.PaperImportService.ExecuteParse(ctx, job.TenantID, job.ID, paper.PaperImportParseRequest{
		Documents: []paper.PaperImportParseDocument{{SourceID: job.Sources[0].ID, Content: "sample paper"}},
	})
	return err
}

func recognizeThroughWorkerOCR(t *testing.T, cfg config.AIServiceConfig) int {
	t.Helper()
	handler := newWorkerOCRVision(cfg, visionTestModelStore{})
	task := workerruntime.Task{ID: "task", TenantID: "school-1", SourceID: "source", SourceType: "ocr_task", TaskType: "ocr", QueueName: "ocr"}
	ctx := workerruntime.WithTaskCapability(logger.WithRequestID(t.Context(), "worker-ocr-request"), task)
	request := httptest.NewRequestWithContext(ctx, http.MethodPost, "/api/v1/internal/worker/tasks/task/ocr-vision", strings.NewReader(`{"operation":"text","image_base64":"YQ=="}`))
	response := httptest.NewRecorder()
	handler.serve(response, request)
	return response.Code
}
