package paper

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/config"
	"edugrade-enterprise/services/api-gateway/internal/files"
)

func TestPaperDocumentRoutesKeepExplicitEndpointOnFailure(t *testing.T) {
	const token = "synthetic-document-service-test-token"
	grading := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("document operation reached the scoring service: %s", r.URL.Path)
		w.WriteHeader(http.StatusNotFound)
	}))
	defer grading.Close()

	// 文档服务返回 503 时，六种文档请求都应失败，不能将原始材料改发到评分服务。
	paths := make(chan string, 12)
	documents := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.Header.Get("Authorization") != "Bearer "+token {
			t.Error("document operation arrived without the expected method and authentication")
		}
		paths <- r.URL.Path
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer documents.Close()

	cfg := config.AIServiceConfig{URL: grading.URL, DocumentURL: documents.URL + "/", Token: token, Timeout: time.Second}
	objects := files.NewMemoryObjectStorage()
	service := NewDocumentImportService(NewMemoryStore(), nil, objects, cfg.DocumentServiceURL(), cfg.Token, cfg.Timeout)
	model := &DocumentModelConfig{ModelName: "synthetic-vision"}
	service.WithTemplateVisionResolver(func(context.Context, string) (*DocumentModelConfig, error) { return model, nil })

	data := []byte("synthetic object bytes")
	if err := objects.Put(t.Context(), "templates", "reference", bytes.NewReader(data), int64(len(data)), "image/png"); err != nil {
		t.Fatal(err)
	}
	digest := fmt.Sprintf("%x", sha256.Sum256(data))
	reference := TemplateLibraryMatchDocument{
		SourceSHA256: digest,
		File: FileAssetInput{
			ContentType: "image/png", SizeBytes: int64(len(data)), HashSHA256: digest,
			StorageBucket: "templates", StorageKey: "reference",
		},
	}
	candidate := reference
	candidate.LibraryID, candidate.PageCount = "library", 1
	matcher := NewTemplateLibraryVisualMatcher(service, objects)
	if matcher == nil {
		t.Fatal("document matcher is unavailable")
	}

	operations := []struct {
		path string
		call func() error
	}{
		{"/paper/parse", func() error {
			_, err := service.parser.Parse(t.Context(), DocumentParseRequest{Subject: "chinese"}, nil)
			return err
		}},
		{"/paper/rubric-draft", func() error {
			parser := service.parser.(*HTTPDocumentParser)
			_, err := parser.SuggestMathRubricDraft(t.Context(), QuestionCandidate{}, nil, SolutionCandidate{}, model)
			return err
		}},
		{"/answer-sheet/analyze", func() error {
			_, err := service.requestTemplatePageAnalysis(t.Context(), TemplatePageAnalysisInput{}, nil, model)
			return err
		}},
		{"/answer-sheet/match", func() error {
			_, err := matcher.MatchTemplateLibrary(t.Context(), TemplateLibraryMatchSources{
				Source: reference, Candidates: []TemplateLibraryMatchDocument{candidate}, Complete: true,
			})
			return err
		}},
		{"/answer-sheet/objective-grid", func() error {
			_, err := service.analyzeObjectiveGrid(t.Context(), ObjectiveGridInput{})
			return err
		}},
		{"/answer-sheet/page-order", func() error {
			_, err := service.analyzeAnswerSheetPageOrder(t.Context(), "school-1", AnswerSheetPageOrderInput{})
			return err
		}},
	}
	for _, operation := range operations {
		t.Run(operation.path, func(t *testing.T) {
			if err := operation.call(); err == nil {
				t.Error("document operation succeeded during upstream outage")
			}
			select {
			case path := <-paths:
				if path != operation.path {
					t.Errorf("document request reached %q, want %q", path, operation.path)
				}
			default:
				t.Fatal("document service received no request")
			}
			if len(paths) != 0 {
				t.Fatal("document service received more than one request")
			}
		})
	}
}
