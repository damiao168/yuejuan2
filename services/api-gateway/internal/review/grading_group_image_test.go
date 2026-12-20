package review

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"edugrade-enterprise/services/api-gateway/internal/auth"
	"edugrade-enterprise/services/api-gateway/internal/binaryresource"
	"edugrade-enterprise/services/api-gateway/internal/binaryresourcehttp"
	"edugrade-enterprise/services/api-gateway/internal/logger"
	"edugrade-enterprise/services/api-gateway/internal/segment"
)

type reviewGradingGroupReader struct{ groupCalls, childCalls, contextCalls int }

func (r *reviewGradingGroupReader) GetGradingGroup(context.Context, string, string) (*segment.GradingGroupCrop, error) {
	r.contextCalls++
	return &segment.GradingGroupCrop{ID: "fill-12-14", QuestionIDs: []string{"q12", "q13", "q14"}}, nil
}
func (r *reviewGradingGroupReader) ReadGradingGroupImage(context.Context, string, string) (binaryresource.Resource, error) {
	r.groupCalls++
	return binaryresource.Resource{
		ContentType: "image/png", Size: 6,
		AuditAction: "answer_segment.grading_group_image_viewed", AuditTargetType: "answer_segment", AuditTargetID: "segment-1",
		Open: func(context.Context) (io.ReadCloser, error) {
			return io.NopCloser(bytes.NewBufferString("shared")), nil
		},
	}, nil
}
func (r *reviewGradingGroupReader) ReadCropImage(context.Context, string, string) (binaryresource.Resource, error) {
	r.childCalls++
	return binaryresource.Resource{}, segment.ErrEvidenceUnavailable
}

func TestReviewConfiguredGradingGroupHasAuthorizedImageAndIndependentQuestion(t *testing.T) {
	store := NewMemoryStore()
	store.AddContext(tenantID, "segment-1", reviewContext())
	task, err := store.CreateTask(t.Context(), tenantID, "manager", CreateTaskInput{AnswerSegmentID: "segment-1", Source: "manual_sample", AssignedTo: "reviewer-1"})
	if err != nil {
		t.Fatal(err)
	}
	reader := &reviewGradingGroupReader{}
	audit := auth.NewMemoryStore()
	handler := NewHandler(store, audit, reader, nil)
	user := auth.User{ID: "reviewer-1", TenantID: tenantID, Roles: []string{"grader"}}
	request := httptest.NewRequest(http.MethodGet, "/api/v1/review-tasks/"+task.ID+"/context", nil)
	request.SetPathValue("id", task.ID)
	request = request.WithContext(auth.WithUser(request.Context(), user))
	response := httptest.NewRecorder()
	handler.GetTaskContext(response, request)
	var body struct {
		Context TaskContext `json:"context"`
	}
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &body) != nil {
		t.Fatalf("context unavailable: %d %s", response.Code, response.Body)
	}
	artifact := body.Context.AnswerArtifact
	if artifact.GradingGroupID != "fill-12-14" || !strings.Contains(artifact.GradingGroupImageURL, "scope=grading_group") || len(artifact.GradingGroupQuestionIDs) != 3 || body.Context.Task.QuestionID != task.QuestionID {
		t.Fatalf("shared context replaced question: %+v", body.Context)
	}
	image := httptest.NewRequest(http.MethodGet, artifact.GradingGroupImageURL, nil)
	image.SetPathValue("id", task.ID)
	ctx := logger.WithRequestID(auth.WithUser(image.Context(), user), "req-group-image")
	image = image.WithContext(ctx)
	response = httptest.NewRecorder()
	var logs bytes.Buffer
	serveImage := binaryresourcehttp.WithRoutineAccessLog(http.HandlerFunc(handler.GetWorkspaceSegmentImage), logger.New(&logs, "error"))
	serveImage.ServeHTTP(response, image)
	if response.Code != http.StatusOK || response.Body.String() != "shared" || reader.groupCalls != 1 || reader.childCalls != 0 {
		t.Fatalf("wrong crop selected: status=%d group=%d child=%d", response.Code, reader.groupCalls, reader.childCalls)
	}
	denied := image.Clone(auth.WithUser(context.Background(), auth.User{ID: "another-teacher", TenantID: tenantID, Roles: []string{"grader"}}))
	response = httptest.NewRecorder()
	serveImage.ServeHTTP(response, denied)
	if response.Code != http.StatusForbidden || reader.groupCalls != 1 {
		t.Fatal("unassigned teacher could read shared image")
	}
	events := audit.Audits()
	if len(events) != 1 || events[0].TargetID != "segment-1" || events[0].RequestID != "req-group-image" || logs.Len() != 0 {
		t.Fatalf("shared crop strong audit=%+v, access log=%q", events, logs.String())
	}
}
