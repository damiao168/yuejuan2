package auth

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"edugrade-enterprise/services/api-gateway/internal/apicontract"
)

func TestRequestResourceBoundaryRejectsKnownCrossSchoolIDs(t *testing.T) {
	store := NewMemoryStore()
	store.AddResourceBoundary("exam", "exam-a", ResourceBoundary{TenantID: "tenant-1", SchoolID: "school-a", ExamID: "exam-a"})
	store.AddResourceBoundary("exam", "exam-b", ResourceBoundary{TenantID: "tenant-1", SchoolID: "school-b", ExamID: "exam-b"})
	mux := http.NewServeMux()
	mux.Handle("GET /exams/{id}", RequireRequestResourceBoundary(store)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })))
	scope := AccessScope{TenantID: "tenant-1", ActorID: "admin-a", SchoolIDs: []string{"school-a"}, schoolWide: true, schoolManagementIDs: []string{"school-a"}}

	for path, want := range map[string]int{"/exams/exam-a": http.StatusOK, "/exams/exam-b": http.StatusForbidden} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req = req.WithContext(WithAccessScope(req.Context(), scope))
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != want {
			t.Fatalf("%s expected %d, got %d: %s", path, want, rec.Code, rec.Body.String())
		}
	}
}

func TestAssignedTaskBoundaryRequiresConcreteAssignment(t *testing.T) {
	store := NewMemoryStore()
	store.AddResourceBoundary("review_task", "task-other", ResourceBoundary{TenantID: "tenant-1", ExamID: "exam-1", AssignedTo: "other"})
	mux := http.NewServeMux()
	mux.Handle("GET /review-tasks/{id}", RequireRequestResourceBoundary(store)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })))
	req := httptest.NewRequest(http.MethodGet, "/review-tasks/task-other", nil)
	req = req.WithContext(WithAccessScope(req.Context(), AccessScope{TenantID: "tenant-1", ActorID: "grader-1", AssignedOnly: true}))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("unassigned task expected 403, got %d", rec.Code)
	}
}

func TestClassScopedTeacherCannotReadUnassignedTaskInRelatedExam(t *testing.T) {
	scope := AccessScope{TenantID: "tenant-1", ActorID: "teacher-1", ClassIDs: []string{"class-1"}, ExamIDs: []string{"exam-1"}}
	boundary := ResourceBoundary{ResourceType: "review_task", ResourceID: "task-other", TenantID: "tenant-1", ExamID: "exam-1", ClassIDs: []string{"class-1"}, AssignedTo: "other"}
	if AllowsResourceBoundary(scope, boundary) {
		t.Fatal("class/exam relationship must not replace concrete review-task assignment")
	}
}

func TestClassScopedTeacherCannotReadSameSchoolDifferentClassResource(t *testing.T) {
	scope := AccessScope{
		TenantID: "tenant-1", ActorID: "teacher-1",
		SchoolIDs: []string{"school-1"}, GradeIDs: []string{"grade-1"}, ClassIDs: []string{"class-1"},
	}
	otherClassStudent := ResourceBoundary{
		ResourceType: "student", ResourceID: "student-2", TenantID: "tenant-1",
		SchoolID: "school-1", GradeID: "grade-1", ClassIDs: []string{"class-2"},
	}
	if AllowsResourceBoundary(scope, otherClassStudent) {
		t.Fatal("navigation school/grade ids must not grant access to another class")
	}
	ownClassStudent := otherClassStudent
	ownClassStudent.ResourceID = "student-1"
	ownClassStudent.ClassIDs = []string{"class-1"}
	if !AllowsResourceBoundary(scope, ownClassStudent) {
		t.Fatal("assigned class should still grant access to its students")
	}
}

func TestSchoolWideManagerCanReadTaskOwnedByTheirSchool(t *testing.T) {
	scope := AccessScope{TenantID: "tenant-1", ActorID: "admin-1", SchoolIDs: []string{"school-1"}, schoolWide: true, schoolManagementIDs: []string{"school-1"}}
	boundary := ResourceBoundary{ResourceType: "review_task", ResourceID: "task-1", TenantID: "tenant-1", SchoolID: "school-1", AssignedTo: "grader-1"}
	if !AllowsResourceBoundary(scope, boundary) {
		t.Fatal("trusted school-wide manager should manage tasks in their school")
	}
}

func TestAssignedScopeCannotUseExamExpansionForSiblingSubmission(t *testing.T) {
	scope := AccessScope{
		TenantID:      "tenant-1",
		ActorID:       "grader-1",
		AssignedOnly:  true,
		ExamIDs:       []string{"exam-1"},
		SubmissionIDs: []string{"submission-assigned"},
	}
	assigned := ResourceBoundary{ResourceType: "answer_segment", TenantID: "tenant-1", ExamID: "exam-1", SubmissionID: "submission-assigned"}
	sibling := ResourceBoundary{ResourceType: "answer_segment", TenantID: "tenant-1", ExamID: "exam-1", SubmissionID: "submission-other"}
	if !AllowsResourceBoundary(scope, assigned) {
		t.Fatal("assigned submission descendant should be accessible")
	}
	if AllowsResourceBoundary(scope, sibling) {
		t.Fatal("exam expansion must not expose an unassigned sibling submission")
	}
}

func TestDomainDirectIDSegmentsHaveBoundaryResolvers(t *testing.T) {
	want := map[string]string{
		"exams": "exam", "questions": "question", "paper-imports": "paper_import",
		"answer-sheet-templates": "answer_sheet_template", "files": "file_asset",
		"submissions": "submission", "submission-pages": "submission_page",
		"capture-batches": "capture_batch", "capture-files": "capture_file", "capture-pages": "capture_page",
		"page-registration-runs": "page_registration_run", "page-registration-corrections": "page_registration_correction",
		"review-tasks": "review_task", "arbitration-tasks": "arbitration_task",
		"ocr-tasks": "ocr_task", "omr-calibrations": "omr_calibration", "ai-grades": "ai_grade",
		"subjective-grading-batches": "subjective_grading_batch", "annotations": "review_annotation",
		"orchestrations": "orchestration_run", "agent-tasks": "agent_task",
		"answer-groups": "answer_group", "backmark-batches": "backmark_batch", "backmark-items": "backmark_item",
		"calibration-sessions": "grader_calibration_session", "gold-papers": "gold_paper",
		"grading-quality-incidents": "grading_quality_incident", "exceptions": "processing_exception",
		"regrade-jobs": "regrade_job", "regrade-items": "regrade_item",
		"release-gate-evidence": "release_gate_evidence", "release-gate-waivers": "release_gate_waiver",
		"uploads": "capture_upload", "math-understanding": "math_understanding",
		"ai-human-disagreements": "ai_human_disagreement",
	}
	for segment, resourceType := range want {
		if got := resourceSegmentTypes[segment]; got != resourceType {
			t.Fatalf("direct-ID segment %q must resolve as %q, got %q", segment, resourceType, got)
		}
		if query := resourceBoundaryQuery(resourceType); query == "" {
			t.Fatalf("resource type %q has no PostgreSQL boundary query", resourceType)
		}
	}
}

func TestResourceBoundaryQueryFamiliesKeepTenantAndOwnerPredicates(t *testing.T) {
	cases := []struct {
		resourceType, ownerPredicate string
	}{
		{"paper_import", "p.tenant_id=$1::uuid AND p.id=$2::uuid"},
		{"capture_file", "f.tenant_id=$1::uuid AND f.id=$2::uuid"},
		{"answer_segment", "seg.tenant_id=s.tenant_id AND seg.submission_id=s.id AND seg.id=$2::uuid"},
		{"review_task", "t.tenant_id=$1::uuid AND t.id=$2::uuid"},
		{"school_class", "c.tenant_id=$1::uuid AND c.id=$2::uuid"},
		{"regrade_item", "i.tenant_id=$1::uuid AND i.id=$2::uuid"},
	}
	for _, test := range cases {
		if query := resourceBoundaryQuery(test.resourceType); !strings.Contains(query, test.ownerPredicate) {
			t.Fatalf("%s lost its tenant or owning-resource predicate: %s", test.resourceType, query)
		}
	}
	// 学生按原生 UUID 绑定。班级与历史答卷两条关系都必须限定到当前租户和考试。
	exam := resourceBoundaryQuery("exam")
	for _, predicate := range []string{
		"e.tenant_id=$1::uuid AND e.id=$2::uuid",
		"st.tenant_id=e.tenant_id AND st.id=$3::uuid AND st.deleted_at IS NULL",
		"x.tenant_id=st.tenant_id AND x.class_id=st.class_id AND x.exam_id=e.id AND x.deleted_at IS NULL",
		"sx.tenant_id=e.tenant_id AND sx.exam_id=e.id AND sx.student_id=st.id AND sx.deleted_at IS NULL",
	} {
		if !strings.Contains(exam, predicate) {
			t.Fatalf("exam access lost %q: %s", predicate, exam)
		}
	}
	if query := resourceBoundaryQuery("unknown"); query != "" {
		t.Fatalf("unknown resource must not fall back to an existing query: %s", query)
	}
}

func TestSchoolScopeRejectsKnownForeignDirectIDsAcrossCoreResources(t *testing.T) {
	store := NewMemoryStore()
	mux := http.NewServeMux()
	resources := []struct {
		segment, resourceType string
	}{
		{"exams", "exam"}, {"questions", "question"}, {"paper-imports", "paper_import"},
		{"files", "file_asset"}, {"submissions", "submission"}, {"capture-batches", "capture_batch"}, {"capture-files", "capture_file"},
	}
	for _, resource := range resources {
		store.AddResourceBoundary(resource.resourceType, "resource-a", ResourceBoundary{TenantID: "tenant-1", SchoolID: "school-a", ExamID: "exam-a"})
		store.AddResourceBoundary(resource.resourceType, "resource-b", ResourceBoundary{TenantID: "tenant-1", SchoolID: "school-b", ExamID: "exam-b"})
		pattern := "GET /" + resource.segment + "/{id}"
		mux.Handle(pattern, RequireRequestResourceBoundary(store)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
		})))
	}
	scope := AccessScope{TenantID: "tenant-1", ActorID: "admin-a", SchoolIDs: []string{"school-a"}, schoolWide: true, schoolManagementIDs: []string{"school-a"}}
	for _, resource := range resources {
		for suffix, want := range map[string]int{"resource-a": http.StatusOK, "resource-b": http.StatusForbidden} {
			path := "/" + resource.segment + "/" + suffix
			req := httptest.NewRequest(http.MethodGet, path, nil)
			req = req.WithContext(WithAccessScope(req.Context(), scope))
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)
			if rec.Code != want {
				t.Fatalf("%s expected %d, got %d: %s", path, want, rec.Code, rec.Body.String())
			}
		}
	}
}

func TestRegisteredRoutesDeclareEveryPathParameter(t *testing.T) {
	// 与 OpenAPI 生成共用生产路由语法树，路由新增或改成 HandleFunc 后仍进入覆盖检查。
	root, err := filepath.Abs("../../../..")
	if err != nil {
		t.Fatal(err)
	}
	var inventory bytes.Buffer
	if err := apicontract.WriteRouteInventory(&inventory, root, filepath.Join(root, "services", "api-gateway", "internal")); err != nil {
		t.Fatal(err)
	}
	var routes []struct{ Method, Path, Source string }
	if err := json.Unmarshal(inventory.Bytes(), &routes); err != nil {
		t.Fatal(err)
	}
	registered := make(map[string][]string, len(routes))
	parameterCount := 0
	for _, route := range routes {
		pattern := route.Method + " " + route.Path
		parameters := requestPatternParameters(route.Path)
		registered[pattern] = parameters
		parameterCount += len(parameters)
		if !RouteParametersDeclared(pattern) {
			t.Errorf("%s: route contains an undeclared path parameter: %s", route.Source, pattern)
		}
	}
	t.Logf("checked %d registered routes and %d path parameters", len(registered), parameterCount)
	for pattern, policies := range additionalRouteParameterPolicies {
		for parameter, reason := range policies {
			if reason == "" || !slices.Contains(registered[pattern], parameter) {
				t.Errorf("%s: path parameter %q has an incomplete or stale declaration", pattern, parameter)
			}
		}
	}
}
