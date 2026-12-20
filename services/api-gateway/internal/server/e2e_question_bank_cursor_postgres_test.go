package server

import (
	"net/http"
	"net/url"
	"os"
	"slices"
	"testing"

	"edugrade-enterprise/services/api-gateway/internal/questionbank"
)

func TestE2EPostgresQuestionBankSearchCursor(t *testing.T) {
	dsn := os.Getenv("EDUGRADE_E2E_DATABASE_URL")
	if dsn == "" {
		t.Skip("isolated PostgreSQL test DSN required")
	}
	db := e2eOpenMigratedPostgresTestDB(t, dsn)
	e2eActivatePostgresDemoUsers(t, db, []string{"tenant_admin"})
	router := e2ePostgresRouter(db)
	token := e2eLoginWithTenant(t, router, "demo", "tenant_admin", "ChangeMe123!")
	school := e2ePostJSON(t, router, http.MethodPost, "/api/v1/schools", token, `{"name":"Question search cursor school","code":"qb-cursor"}`, http.StatusCreated)["school"].(map[string]any)
	post := func(path, key string, body any) map[string]any {
		t.Helper()
		return qbRequest(t, router, questionBankRequest{Method: http.MethodPost, Path: path, Token: token, Key: key, Body: qbJSON(t, body), Want: http.StatusCreated})
	}
	bank := post("/api/v1/question-banks", "cursor-bank", questionbank.CreateBankInput{SchoolID: e2eString(t, school, "id"), Name: "Synthetic cursor bank"})["bank"].(map[string]any)
	bankID := e2eString(t, bank, "id")
	content := questionbank.Content{QuestionType: "single_choice", AssessmentArchetype: "selected_response", Stem: "Synthetic cursor ___ stem", Options: []string{"First", "Second"}, DefaultScore: 2, Metadata: questionbank.Metadata{SubjectCode: "mathematics", EducationStage: "junior", GradeScope: "grade_8"}}
	itemPath := "/api/v1/question-banks/" + bankID + "/items"
	first := post(itemPath, "cursor-item-a", questionbank.CreateItemInput{ItemCode: "A", Content: content})
	second := post(itemPath, "cursor-item-b", questionbank.CreateItemInput{ItemCode: "B", Content: content})
	firstVersionID := e2eString(t, first["version"].(map[string]any), "id")
	secondItemID := e2eString(t, second["item"].(map[string]any), "id")

	// 三个新增版本与首个版本共享创建和更新时间。同题的三个版本也正好分在不同页面。
	if _, err := db.ExecContext(t.Context(), `INSERT INTO question_bank_item_version
(tenant_id,item_id,version_no,schema_version,author_id,content,content_hash,created_at,updated_at,scoring)
SELECT v.tenant_id,seed.item_id,seed.version_no,v.schema_version,v.author_id,v.content,v.content_hash,v.created_at,v.updated_at,v.scoring
FROM question_bank_item_version v CROSS JOIN LATERAL
  (VALUES (v.item_id,2),(v.item_id,3),($2::uuid,2)) seed(item_id,version_no)
WHERE v.id=$1::uuid`, firstVersionID, secondItemID); err != nil {
		t.Fatal(err)
	}
	search := func(t *testing.T, query url.Values, status int) map[string]any {
		t.Helper()
		query.Set("bank_id", bankID)
		query.Set("q", "___")
		return qbRequest(t, router, questionBankRequest{Method: http.MethodGet, Path: "/api/v1/question-bank/items?" + query.Encode(), Token: token, Want: status})
	}
	versionIDs := func(t *testing.T, page map[string]any) []string {
		t.Helper()
		var result []string
		for _, row := range page["items"].([]any) {
			result = append(result, e2eString(t, row.(map[string]any)["version"].(map[string]any), "id"))
		}
		return result
	}
	var continuation string
	for _, order := range []string{"updated_desc", "created_desc", "item_code_asc"} {
		t.Run(order, func(t *testing.T) {
			legacy := search(t, url.Values{"sort": {order}}, http.StatusOK)
			want := versionIDs(t, legacy)
			if len(want) != 5 || legacy["total"] != float64(5) || legacy["next_cursor"] != nil {
				t.Fatalf("unexpected legacy page: %d results, total=%v, next=%v", len(want), legacy["total"], legacy["next_cursor"])
			}
			legacyTail := search(t, url.Values{"sort": {order}, "offset": {"2"}, "limit": {"1"}}, http.StatusOK)
			if got := versionIDs(t, legacyTail); !slices.Equal(got, want[2:3]) || legacyTail["offset"] != float64(2) || legacyTail["total"] != float64(5) || legacyTail["next_cursor"] != nil {
				t.Fatalf("legacy offset changed: %v", legacyTail)
			}
			cursor := "start"
			for i, expected := range want {
				page := search(t, url.Values{"sort": {order}, "cursor": {cursor}, "limit": {"1"}}, http.StatusOK)
				if got := versionIDs(t, page); !slices.Equal(got, []string{expected}) || page["total"] != float64(5) || page["offset"] != float64(0) {
					t.Fatalf("page %d: got %v, want %s, total=%v, offset=%v", i, got, expected, page["total"], page["offset"])
				}
				if i == len(want)-1 {
					if page["next_cursor"] != nil {
						t.Fatalf("last page has a cursor: %v", page["next_cursor"])
					}
					return
				}
				cursor = e2eString(t, page, "next_cursor")
				if i == 0 && order == "updated_desc" {
					continuation = cursor
				}
			}
		})
	}
	if continuation == "" {
		t.Fatal("missing updated_desc continuation")
	}
	search(t, url.Values{"cursor": {"%%%"}}, http.StatusBadRequest)
	search(t, url.Values{"sort": {"created_desc"}, "cursor": {continuation}}, http.StatusBadRequest)
	search(t, url.Values{"cursor": {"start"}, "offset": {"1"}}, http.StatusBadRequest)

	// 翻页时权限已撤销的库，其余记录和总数都不能出现在响应中。
	if _, err := db.ExecContext(t.Context(), `DELETE FROM question_bank_acl WHERE bank_id=$1::uuid AND action='read'`, bankID); err != nil {
		t.Fatal(err)
	}
	page := search(t, url.Values{"cursor": {continuation}}, http.StatusOK)
	if len(versionIDs(t, page)) != 0 || page["total"] != float64(0) || page["next_cursor"] != nil {
		t.Fatalf("cursor survived ACL revocation: %v", page)
	}
}
