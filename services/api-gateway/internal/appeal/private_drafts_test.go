package appeal

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"edugrade-enterprise/services/api-gateway/internal/auth"
	"edugrade-enterprise/services/api-gateway/internal/logger"
	"edugrade-enterprise/services/api-gateway/internal/opiniondraft"
)

type failingPrivateDraftCommit struct {
	opiniondraft.Store
	committed bool
	identity  []string
	revision  int64
}

func (s *failingPrivateDraftCommit) Commit(_ context.Context, tenant, actor, kind, id string, revision int64) error {
	s.committed = true
	s.identity = []string{tenant, actor, kind, id}
	s.revision = revision
	return errors.New("draft storage unavailable")
}

// 正式建议先成功保存，再注入草稿清理失败；HTTP 仍确认已提交的建议，诊断日志单独报告清理故障。
func TestPrivateDraftCleanupFailureKeepsCommittedRecommendation(t *testing.T) {
	store := seededAppealStore()
	item, err := store.CreateAppeal(t.Context(), tenantID, "student-user", CreateAppealInput{ExamID: "exam-1", StudentID: "student-1", TargetType: "exam", Reason: "synthetic appeal"})
	if err != nil {
		t.Fatal(err)
	}
	item, err = store.AssignAppeal(t.Context(), tenantID, item.ID, "manager", AssignAppealInput{AssignedTo: "teacher", ExpectedRevision: item.Revision})
	if err != nil {
		t.Fatal(err)
	}
	drafts := &failingPrivateDraftCommit{Store: opiniondraft.NewMemoryStore()}
	handler := NewHandler(store, auth.NewMemoryStore()).WithPrivateDrafts(drafts)
	var output bytes.Buffer
	previous := privateDraftFailureLogger
	privateDraftFailureLogger = logger.New(&output, "error")
	t.Cleanup(func() { privateDraftFailureLogger = previous })

	request := httptest.NewRequest(http.MethodPost, "/api/v1/appeals/"+item.ID+"/recommendation", strings.NewReader(fmt.Sprintf(`{"recommendation":"accept","reason":"private-opinion-marker","expected_revision":%d}`, item.Revision)))
	request.SetPathValue("id", item.ID)
	request = request.WithContext(auth.WithUser(request.Context(), auth.User{TenantID: tenantID, ID: "teacher", Permissions: []string{appealWorkPermission}}))
	response := httptest.NewRecorder()
	handler.SubmitRecommendation(response, request)
	if response.Code != http.StatusOK || !drafts.committed || drafts.revision != item.Revision || strings.Join(drafts.identity, ":") != strings.Join([]string{tenantID, "teacher", "legacy-appeal", item.ID}, ":") {
		t.Fatalf("submitted recommendation lost acknowledgement: status=%d draft=%+v body=%s", response.Code, drafts, response.Body)
	}
	stored, err := store.GetAppeal(t.Context(), tenantID, item.ID)
	if err != nil || stored.Revision != item.Revision+1 || stored.Recommendation != "accept" {
		t.Fatalf("recommendation was not retained: %+v, error=%v", stored, err)
	}
	var event map[string]any
	if err := json.Unmarshal(output.Bytes(), &event); err != nil || event["message"] != "appeal_private_draft_commit_failed" || event["record_id"] != item.ID || strings.Contains(output.String(), "private-opinion-marker") {
		t.Fatalf("missing safe cleanup diagnostic: %s, error=%v", output.String(), err)
	}
}
