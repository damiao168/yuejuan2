package review

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"edugrade-enterprise/services/api-gateway/internal/assessment"
	"edugrade-enterprise/services/api-gateway/internal/auth"
	"edugrade-enterprise/services/api-gateway/internal/binaryresource"
	"edugrade-enterprise/services/api-gateway/internal/binaryresourcehttp"
	"edugrade-enterprise/services/api-gateway/internal/logger"
)

type submittedHistoryBoundaryStore struct {
	*auth.MemoryStore
	reviews *MemoryStore
}

func (s submittedHistoryBoundaryStore) CanReadSubmittedReviewTask(ctx context.Context, tenant, task, reviewer string) (bool, error) {
	_, err := s.reviews.GetSubmittedGrade(ctx, tenant, task, reviewer)
	if errors.Is(err, ErrNotFound) {
		return false, nil
	}
	return err == nil, err
}

type submittedHistoryImageReader struct{}

func (submittedHistoryImageReader) ReadCropImage(_ context.Context, _, segmentID string) (binaryresource.Resource, error) {
	return binaryresource.Resource{
		ContentType: "image/png", Size: 13,
		AuditAction: "answer_segment.image_viewed", AuditTargetType: "answer_segment", AuditTargetID: segmentID,
		Open: func(context.Context) (io.ReadCloser, error) {
			return io.NopCloser(bytes.NewBufferString("history-image")), nil
		},
	}, nil
}

func TestSubmittedReviewTaskRoutesKeepOwnHistoryReadOnly(t *testing.T) {
	reviews, task := submissionQualificationFixture(t, assessment.RiskR2)
	submitted, err := reviews.SubmitGrade(t.Context(), tenantID, task.ID, "reviewer-1", SubmitGradeInput{AutoSubmit: true, Score: 0, ExpectedRevision: task.Revision})
	if err != nil {
		t.Fatal(err)
	}
	identity := submittedHistoryBoundaryStore{MemoryStore: auth.NewMemoryStore(), reviews: reviews}
	identity.AddResourceBoundary("review_task", task.ID, auth.ResourceBoundary{TenantID: tenantID, AssignedTo: "reviewer-1"})
	handler := NewHandler(reviews, identity, submittedHistoryImageReader{}, nil)
	mux := http.NewServeMux()
	for _, route := range []struct {
		pattern string
		handler http.HandlerFunc
	}{
		{"GET /api/v1/review-tasks/{id}/context", handler.GetTaskContext},
		{"GET /api/v1/review-tasks/{id}/workspace", handler.GetWorkspace},
		{"GET /api/v1/review-tasks/{id}/segment-image", handler.GetWorkspaceSegmentImage},
		{"POST /api/v1/review-tasks/{id}/renew", handler.RenewTaskClaim},
		{"PUT /api/v1/review-tasks/{id}/draft", handler.SaveDraft},
		{"POST /api/v1/review-tasks/{id}/submit", handler.SubmitGrade},
	} {
		mux.Handle(route.pattern, auth.RequireRequestResourceBoundary(identity)(auth.RequirePermission("review:work")(route.handler)))
	}
	var logs bytes.Buffer
	router := binaryresourcehttp.WithRoutineAccessLog(mux, logger.New(&logs, "error"))
	// 模拟提交后活动分派集合已为空，真实对象边界中间件仍应允许本人回看而拒绝写入。
	for _, tc := range []struct {
		actor, method, action string
		want                  int
	}{
		{"reviewer-1", "GET", "context", 200},
		{"reviewer-1", "GET", "workspace", 200},
		{"reviewer-1", "GET", "segment-image", 200},
		{"reviewer-2", "GET", "context", 403},
		{"reviewer-2", "GET", "workspace", 403},
		{"reviewer-2", "GET", "segment-image", 403},
		{"reviewer-1", "POST", "renew", 403},
		{"reviewer-1", "PUT", "draft", 403},
		{"reviewer-1", "POST", "submit", 403},
	} {
		t.Run(tc.actor+" "+tc.method+" "+tc.action, func(t *testing.T) {
			user := auth.User{ID: tc.actor, TenantID: tenantID, Roles: []string{"grader"}, Permissions: []string{"review:work"}}
			scope := auth.AccessScope{TenantID: tenantID, ActorID: user.ID, AssignedOnly: true}
			request := httptest.NewRequest(tc.method, "/api/v1/review-tasks/"+task.ID+"/"+tc.action, strings.NewReader(`{}`))
			ctx := logger.WithRequestID(request.Context(), "req-history")
			request = request.WithContext(auth.WithAccessScope(auth.WithUser(ctx, user), scope))
			response := httptest.NewRecorder()
			logs.Reset()
			router.ServeHTTP(response, request)
			if response.Code != tc.want {
				t.Fatalf("status=%d want=%d: %s", response.Code, tc.want, response.Body.String())
			}
			if tc.want == 200 && tc.action == "segment-image" && response.Body.String() != "history-image" {
				t.Fatal("submitted answer image was lost")
			}
			if tc.action == "segment-image" {
				wantLog := tc.want == http.StatusOK
				if log := strings.Contains(logs.String(), `"event":"binary_resource_access"`); log != wantLog || len(identity.Audits()) != 0 {
					t.Fatalf("status=%d, strong audits=%v, access log=%q", response.Code, identity.Audits(), logs.String())
				}
			}
			if tc.want == 200 && tc.action == "context" {
				var payload struct {
					Context TaskContext `json:"context"`
				}
				if err := json.Unmarshal(response.Body.Bytes(), &payload); err != nil {
					t.Fatal(err)
				}
				if payload.Context.Claim.CanRenew || payload.Context.HumanGrade == nil || payload.Context.HumanGrade.ID != submitted.Grade.ID {
					t.Fatal("submitted context lost its formal score or became renewable")
				}
			}
		})
	}
	current, err := reviews.GetTask(t.Context(), tenantID, task.ID)
	if err != nil || current.Revision != submitted.Task.Revision || current.Status != submitted.Task.Status {
		t.Fatalf("read-only history mutated task: task=%#v err=%v", current, err)
	}
}

func TestAssignedCropWithElevatedReviewPermissionsUsesStrongAudit(t *testing.T) {
	reviews, task := submissionQualificationFixture(t, assessment.RiskR2)
	audit := auth.NewMemoryStore()
	handler := NewHandler(reviews, audit, submittedHistoryImageReader{}, nil)
	var logs bytes.Buffer
	serveImage := binaryresourcehttp.WithRoutineAccessLog(http.HandlerFunc(handler.GetWorkspaceSegmentImage), logger.New(&logs, "error"))
	for _, permission := range []string{"review:manage", "evidence:manage"} {
		t.Run(permission, func(t *testing.T) {
			user := auth.User{
				ID: task.AssignedTo, TenantID: tenantID,
				Roles: []string{"grader", "school_admin"}, Permissions: []string{"review:work", permission},
			}
			request := httptest.NewRequest(http.MethodGet, "/api/v1/review-tasks/"+task.ID+"/segment-image", nil)
			request.SetPathValue("id", task.ID)
			ctx := logger.WithRequestID(auth.WithUser(request.Context(), user), "req-elevated-crop")
			response := httptest.NewRecorder()
			before := len(audit.Audits())
			serveImage.ServeHTTP(response, request.WithContext(ctx))
			if response.Code != http.StatusOK || response.Body.String() != "history-image" {
				t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
			}
			events := audit.Audits()[before:]
			if len(events) != 1 || events[0].TargetID != task.AnswerSegmentID || logs.Len() != 0 {
				t.Fatalf("strong audit=%+v, access log=%q", events, logs.String())
			}
		})
	}
}
