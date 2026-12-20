package report

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"edugrade-enterprise/services/api-gateway/internal/auth"
	"edugrade-enterprise/services/api-gateway/internal/logger"
)

// tenantOnlyScope 复现 CreateManagedUser 为每个通过 POST /api/v1/users 创建的账户写入的 data_scope：
// 这是按角色分键的对象，任何嵌套层级都没有 student_id，因此 ScopedStudentID 无法解析出学生。
func tenantOnlyScope() map[string]any {
	return map[string]any{"student": map[string]any{"scope": "tenant"}}
}

func scopedUser(id string, scope map[string]any, permissions ...string) auth.User {
	if permissions == nil {
		permissions = []string{}
	}
	return auth.User{
		ID:          id,
		TenantID:    "tenant-1",
		Roles:       []string{"student"},
		Permissions: permissions,
		DataScope:   scope,
	}
}

func TestStudentReportDeniesUnresolvableStudentScope(t *testing.T) {
	handler := NewHandler(seededReportStore(), auth.NewMemoryStore())

	cases := []struct {
		name       string
		user       auth.User
		studentID  string
		wantStatus int
	}{
		{
			name:       "tenant only scope cannot read another student report",
			user:       scopedUser("student-user-1", tenantOnlyScope(), "student:report:read"),
			studentID:  "student-2",
			wantStatus: http.StatusForbidden,
		},
		{
			name:       "tenant only scope cannot read any report",
			user:       scopedUser("student-user-1", tenantOnlyScope(), "student:report:read"),
			studentID:  "student-1",
			wantStatus: http.StatusForbidden,
		},
		{
			name:       "empty data scope cannot read any report",
			user:       scopedUser("student-user-1", nil, "student:report:read"),
			studentID:  "student-1",
			wantStatus: http.StatusForbidden,
		},
		{
			name:       "nested scope without student_id cannot read any report",
			user:       scopedUser("student-user-1", map[string]any{"student": map[string]any{"scope": "class", "class_id": "class-a"}}, "student:report:read"),
			studentID:  "student-1",
			wantStatus: http.StatusForbidden,
		},
		{
			name:       "resolved scope cannot read another student report",
			user:       scopedUser("student-user-1", map[string]any{"student_id": "student-1"}, "student:report:read"),
			studentID:  "student-2",
			wantStatus: http.StatusForbidden,
		},
		{
			name:       "resolved scope without report permission is denied",
			user:       scopedUser("student-user-1", map[string]any{"student_id": "student-1"}),
			studentID:  "student-1",
			wantStatus: http.StatusForbidden,
		},
		{
			name:       "resolved scope reads own report",
			user:       scopedUser("student-user-1", map[string]any{"student": map[string]any{"scope": "self", "student_id": "student-1"}}, "student:report:read"),
			studentID:  "student-1",
			wantStatus: http.StatusOK,
		},
		{
			name:       "report permission reads any report",
			user:       scopedUser("teacher-user-1", tenantOnlyScope(), "report:read"),
			studentID:  "student-2",
			wantStatus: http.StatusOK,
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			request := httptest.NewRequest(http.MethodGet, "/api/v1/exams/exam-1/reports/students/"+testCase.studentID, nil)
			request.SetPathValue("examId", "exam-1")
			request.SetPathValue("studentId", testCase.studentID)
			request = request.WithContext(auth.WithUser(request.Context(), testCase.user))
			recorder := httptest.NewRecorder()
			handler.StudentReport(recorder, request)
			if recorder.Code != testCase.wantStatus {
				t.Fatalf("status = %d, want %d (body %s)", recorder.Code, testCase.wantStatus, recorder.Body.String())
			}
		})
	}
}

func TestExportLogsResponseWriteFailureAfterCSVHeaders(t *testing.T) {
	for _, test := range []struct {
		name     string
		writeErr error
		wantErr  error
	}{
		{name: "closed response", writeErr: io.ErrClosedPipe, wantErr: io.ErrClosedPipe},
		{name: "short response", wantErr: io.ErrShortWrite},
	} {
		t.Run(test.name, func(t *testing.T) {
			var output bytes.Buffer
			previous := slog.Default()
			slog.SetDefault(slog.New(slog.NewJSONHandler(&output, nil)))
			t.Cleanup(func() { slog.SetDefault(previous) })

			store := seededReportStore()
			audit := auth.NewMemoryStore()
			user := scopedUser("actor", tenantOnlyScope(), "report:read")
			ctx := auth.WithUser(logger.WithRequestID(t.Context(), "request"), user)
			request := httptest.NewRequestWithContext(ctx, http.MethodPost, "/api/v1/exams/exam-1/reports/export", nil)
			request.SetPathValue("examId", "exam-1")
			response := &partialReportExportResponse{ResponseRecorder: httptest.NewRecorder(), err: test.writeErr}
			NewHandler(store, audit).Export(response, request)

			if response.Code != http.StatusOK || response.Header().Get("Content-Type") != "text/csv; charset=utf-8" || response.writes != 1 {
				t.Fatalf("started CSV response changed: status=%d headers=%v writes=%d", response.Code, response.Header(), response.writes)
			}
			if audits := audit.Audits(); store.ExportCount() != 1 || len(audits) != 1 || audits[0].Action != "report.exported" {
				t.Fatalf("response write failure lost the generated export: count=%d audits=%v", store.ExportCount(), audits)
			}
			headerID := response.Header().Get("X-EduGrade-Report-ID")
			var event map[string]any
			if err := json.Unmarshal(output.Bytes(), &event); err != nil || headerID == "" ||
				event["msg"] != "report_export_response_write_failed" || event["report_id"] != headerID ||
				event["request_id"] != "request" || event["error"] != test.wantErr.Error() {
				t.Fatalf("missing export write failure diagnostic: %s, error=%v", output.String(), err)
			}
		})
	}
}

type partialReportExportResponse struct {
	*httptest.ResponseRecorder
	err    error
	writes int
}

func (w *partialReportExportResponse) Write(data []byte) (int, error) {
	w.writes++
	return len(data) / 2, w.err
}
