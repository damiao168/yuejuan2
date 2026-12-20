package idempotency

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"edugrade-enterprise/services/api-gateway/internal/auth"
)

type arbitrationReceiptBoundaryStore struct {
	*auth.MemoryStore
	gradeID  string
	archived bool
}

func (s *arbitrationReceiptBoundaryStore) IsExamArchived(context.Context, string, string) (bool, error) {
	return s.archived, nil
}

func (s *arbitrationReceiptBoundaryStore) SubmittedArbitrationGradeID(_ context.Context, tenant, task, actor string) (string, error) {
	if tenant == "tenant" && task == "task" && actor == "owner" {
		return s.gradeID, nil
	}
	return "", nil
}

const arbitrationReceipt = `{
  "arbitration_task": {
    "id":"task","tenant_id":"tenant","assigned_to":"owner","status":"submitted",
    "exam_id":"exam","submission_id":"submission","double_mark_session_id":"session","answer_segment_id":"segment"
  },
  "final_grade": {
    "id":"grade","tenant_id":"tenant","created_by":"owner","source":"arbitration","arbitration_task_id":"task",
    "exam_id":"exam","submission_id":"submission","double_mark_session_id":"session","answer_segment_id":"segment"
  }
}`

func TestArbitrationSubmitReplaysOnlyOwnFinalReceiptAcrossRollout(t *testing.T) {
	const route = "POST /api/v1/arbitration-tasks/{id}/submit"
	const path = "/api/v1/arbitration-tasks/task/submit"
	const body = `{"final_score":4,"reason":"rubric","expected_revision":1}`
	for _, version := range []string{"v1", "v2"} {
		t.Run(version, func(t *testing.T) {
			store := NewMemoryStore()
			resolver := &arbitrationReceiptBoundaryStore{MemoryStore: auth.NewMemoryStore()}
			user := auth.User{ID: "owner", TenantID: "tenant", Roles: []string{"arbitrator"}, Permissions: []string{"arbitration:work"}}
			target := auth.ResourceBoundary{TenantID: user.TenantID, AssignedTo: user.ID, ExamID: "exam", SubmissionID: "submission", DoubleMarkSessionID: "session", AnswerSegmentID: "segment", TaskStatus: "assigned"}
			resolver.AddResourceBoundary("arbitration_task", "task", target)
			scope := auth.AccessScope{TenantID: user.TenantID, ActorID: user.ID, AssignedOnly: true, ArbitrationTaskIDs: []string{"task"}, ExamIDs: []string{"exam"}, SubmissionIDs: []string{"submission"}}
			calls := 0
			router := func(v2 bool) http.Handler {
				mux := http.NewServeMux()
				command := Middleware(store, Options{ResourceHashV2: v2})(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					calls++
					w.WriteHeader(http.StatusCreated)
					_, _ = w.Write([]byte(arbitrationReceipt))
				}))
				mux.Handle(route, auth.RequireAnyRole("arbitrator")(auth.RequireArbitrationSubmissionBoundary(resolver)(auth.RequirePermission("arbitration:work")(command))))
				return mux
			}
			check := func(entry http.Handler, key, raw string, status int, replay bool) {
				t.Helper()
				r := httptest.NewRequest(http.MethodPost, path, strings.NewReader(raw))
				r = r.WithContext(auth.WithAccessScope(auth.WithUser(r.Context(), user), scope))
				r.Header.Set(Header, key)
				rec := httptest.NewRecorder()
				entry.ServeHTTP(rec, r)
				if rec.Code != status || (rec.Header().Get("Idempotency-Replayed") == "true") != replay ||
					(rec.Body.String() == arbitrationReceipt) != (status == http.StatusCreated) {
					t.Fatalf("key=%q status=%d replay=%q body=%s", key, rec.Code, rec.Header().Get("Idempotency-Replayed"), rec.Body.String())
				}
			}
			first, switched := router(version == "v2"), router(version != "v2")
			check(first, "original", body, http.StatusCreated, false)
			recordKey := memoryKey(BeginInput{TenantID: user.TenantID, ActorID: user.ID, Method: http.MethodPost, Route: route, Key: "original"})
			original := store.records[recordKey]
			if strings.HasPrefix(original.record.RequestHash, "v2:") != (version == "v2") {
				t.Fatalf("unexpected persisted hash %s", original.record.RequestHash)
			}
			// 并发请求可能已看到活动分派，取到成功收据时仍须重新读取终分。
			check(switched, "original", body, http.StatusForbidden, false)
			// 分派消失后，只能补回原任务及其考试、答卷来核对 v1。v2 可在关闭开关后读取。
			scope.ArbitrationTaskIDs, scope.ExamIDs, scope.SubmissionIDs = nil, nil, nil
			target.TaskStatus = "submitted"
			resolver.AddResourceBoundary("arbitration_task", "task", target)
			resolver.gradeID = "grade"
			check(switched, "original", body, http.StatusCreated, true)
			resolver.archived = true
			check(switched, "original", body, http.StatusConflict, false)
			resolver.archived = false
			check(switched, "original", body+" ", http.StatusConflict, false)
			check(switched, "other", body, http.StatusForbidden, false)
			check(switched, "", body, http.StatusForbidden, false)
			scope.ReviewTaskIDs = []string{"unrelated"}
			if version == "v1" {
				check(switched, "original", body, http.StatusConflict, false)
			} else {
				check(switched, "original", body, http.StatusCreated, true)
			}
			scope.ReviewTaskIDs = nil
			user.Roles = []string{"arbitrator", "new-role"}
			check(switched, "original", body, http.StatusConflict, false)
			user.Roles = []string{"manager"}
			check(switched, "original", body, http.StatusForbidden, false)
			user.Roles, user.Permissions = []string{"arbitrator"}, nil
			check(switched, "original", body, http.StatusForbidden, false)
			user.Permissions = []string{"arbitration:work"}
			resolver.gradeID = "replacement"
			check(switched, "original", body, http.StatusForbidden, false)
			resolver.gradeID = ""
			check(switched, "original", body, http.StatusForbidden, false)
			resolver.gradeID = "grade"
			target.AssignedTo = "other-owner"
			resolver.AddResourceBoundary("arbitration_task", "task", target)
			check(switched, "original", body, http.StatusForbidden, false)
			if calls != 1 || len(store.records) != 1 || !reflect.DeepEqual(original, store.records[recordKey]) {
				t.Fatal("replay-only requests executed the handler or changed its reservation")
			}
		})
	}
}

func TestArbitrationReceiptRequiresMatchingTaskAndGradeOwnership(t *testing.T) {
	target := auth.ResourceBoundary{ResourceType: "arbitration_task", ResourceID: "task", TenantID: "tenant", AssignedTo: "owner", ExamID: "exam", SubmissionID: "submission", DoubleMarkSessionID: "session", AnswerSegmentID: "segment"}
	var receipt map[string]map[string]string
	if err := json.Unmarshal([]byte(arbitrationReceipt), &receipt); err != nil {
		t.Fatal(err)
	}
	// 分别替换任务和终分中的同名字段，避免只核对其中一份归属。
	for part, fields := range receipt {
		for field, original := range fields {
			fields[field] = "other"
			body, err := json.Marshal(receipt)
			if err != nil {
				t.Fatal(err)
			}
			record := Record{State: "completed", ResponseStatus: http.StatusCreated, ResponseBody: body}
			if matchesTaskSubmissionReceipt(record, target, "grade") {
				t.Fatalf("accepted changed %s.%s", part, field)
			}
			fields[field] = original
		}
	}
}
