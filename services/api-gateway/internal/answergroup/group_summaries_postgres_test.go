package answergroup

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"edugrade-enterprise/services/api-gateway/internal/auth"
	"edugrade-enterprise/services/api-gateway/internal/pagination"
	"github.com/google/uuid"
)

func TestPostgresGroupSummaryRoutePreservesOrderAndReadiness(t *testing.T) {
	f := newGroupSourceFixture(t)
	for i := range 30 {
		seedDistinctGroupAnswer(t, f, i)
	}
	if _, err := f.store.Build(f.ctx, f.tenant, f.exam, f.question, f.actor, BuildInput{}); err != nil {
		t.Fatal(err)
	}
	// 旧组保存过就绪状态；存在尚未抽检的离群成员时，列表和详情都需按当前样本事实降回抽检中。
	f.exec(t, `UPDATE answer_group_member SET is_outlier=true WHERE tenant_id=$1 AND group_id=$2 AND segment_id=$3`,
		f.tenant, f.group.ID, f.unsampled)
	legacy, err := f.store.List(f.ctx, f.tenant, f.exam, f.question)
	if err != nil || len(legacy) != 32 {
		t.Fatalf("expected 32 groups, got %d: %v", len(legacy), err)
	}
	guard := func(next http.HandlerFunc) http.Handler { return next }
	mux := http.NewServeMux()
	RegisterRoutes(mux, NewHandler(f.store, nil), guard, guard)
	path := fmt.Sprintf("/api/v1/exams/%s/questions/%s/answer-groups/summary", f.exam, f.question)
	request := func(suffix, tenant string) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(http.MethodGet, path+suffix, nil)
		if tenant != "" {
			r = r.WithContext(auth.WithUser(r.Context(), auth.User{ID: f.actor, TenantID: tenant}))
		}
		response := httptest.NewRecorder()
		mux.ServeHTTP(response, r)
		return response
	}
	type page struct {
		Items   []GroupSummary `json:"answer_group_summaries"`
		Cursor  string         `json:"next_cursor"`
		HasMore bool           `json:"has_more"`
	}
	read := func(suffix, tenant string, expected int) page {
		t.Helper()
		response := request(suffix, tenant)
		if response.Code != http.StatusOK || strings.Contains(response.Body.String(), `"members"`) || strings.Contains(response.Body.String(), `"decision"`) {
			t.Fatalf("unexpected summary response: %d %s", response.Code, response.Body.String())
		}
		var result page
		if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil || len(result.Items) != expected {
			t.Fatalf("expected %d summaries, got %d: %v", expected, len(result.Items), err)
		}
		return result
	}
	first := read("", f.tenant, 25)
	if first.Cursor == "" || !first.HasMore {
		t.Fatal("default page did not return a continuation")
	}
	second := read("?cursor="+first.Cursor, f.tenant, 7)
	if second.Cursor != "" || second.HasMore {
		t.Fatal("last page returned a continuation")
	}
	for i, item := range append(first.Items, second.Items...) {
		group := legacy[i]
		if item.ID != group.ID || item.Status != group.Status || item.ReviewedSampleCount != group.ReviewedSampleCount ||
			item.MinimumSample != group.MinimumSample || item.MemberCount != group.MemberCount || item.Homogeneity != group.Homogeneity {
			t.Fatalf("summary at position %d differs from complete group: %+v vs %+v", i, item, group)
		}
	}
	// 游标记录的是排序位置。该组离开考试范围后，下一页仍从同一位置继续。
	f.exec(t, `UPDATE answer_group SET exam_id=$3 WHERE tenant_id=$1 AND id=$2`, f.tenant, first.Items[24].ID, uuid.NewString())
	if after := read("?cursor="+first.Cursor, f.tenant, 7); after.Items[0].ID != second.Items[0].ID {
		t.Fatalf("removed cursor anchor changed the next group: %+v", after.Items[0])
	}
	read("?cursor="+first.Cursor, uuid.NewString(), 0)
	if response := request("", ""); response.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated request returned %d", response.Code)
	}
	for _, invalid := range []string{"?limit=101", "?cursor=invalid!", "?cursor=" + pagination.EncodeParts("1", "wrong-id")} {
		if response := request(invalid, f.tenant); response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), "invalid_pagination") {
			t.Fatalf("invalid page input %q returned %d %s", invalid, response.Code, response.Body.String())
		}
	}
}
