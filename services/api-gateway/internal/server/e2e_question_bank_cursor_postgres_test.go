package server

import (
	"net/http"
	"net/url"
	"os"
	"slices"
	"testing"

	dbpool "edugrade-enterprise/services/api-gateway/internal/db"
	"edugrade-enterprise/services/api-gateway/internal/questionbank"
	"github.com/google/uuid"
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
	// 运行角色只能读本租户的搜索表。改题走源表触发器，不能单独伪造搜索结果。
	t.Run("tenant search index and rollback", func(t *testing.T) {
		var tenant string
		if err := db.QueryRowContext(t.Context(), "SELECT tenant_id::text FROM question_bank WHERE id=$1", bankID).Scan(&tenant); err != nil {
			t.Fatal(err)
		}
		runtime := panelRoleRLSPostgresDB(t, db, dsn)
		own := dbpool.WithTenant(t.Context(), tenant)
		var canChange, canReadSource bool
		if err := runtime.QueryRowContext(own, `SELECT
 has_table_privilege('public.question_bank_search_entry','INSERT,UPDATE,DELETE,TRUNCATE'),
 has_table_privilege('public.question_bank_search_source','SELECT')`).Scan(&canChange, &canReadSource); err != nil || canChange || canReadSource {
			t.Fatalf("unexpected search permissions: change=%t source=%t err=%v", canChange, canReadSource, err)
		}
		for _, school := range []string{tenant, uuid.NewString(), "", tenant} {
			want := 0
			if school == tenant {
				want = 5
			}
			var rows int
			if err := runtime.QueryRowContext(dbpool.WithTenant(t.Context(), school), "SELECT count(*) FROM question_bank_search_entry WHERE bank_id=$1", bankID).Scan(&rows); err != nil || rows != want {
				t.Fatalf("visible search entries=%d want=%d err=%v", rows, want, err)
			}
		}
		tx, err := runtime.BeginTx(own, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		if _, err = tx.ExecContext(own, "UPDATE question_bank_item SET status='retired' WHERE tenant_id=$1 AND id=$2", tenant, secondItemID); err != nil {
			t.Fatal(err)
		}
		var left int
		if err = tx.QueryRowContext(own, "SELECT count(*) FROM question_bank_search_entry WHERE bank_id=$1", bankID).Scan(&left); err != nil || left != 3 {
			t.Fatalf("retirement must remove both versions within the transaction: rows=%d err=%v", left, err)
		}
		if err = tx.Rollback(); err != nil {
			t.Fatal(err)
		}
		if err = runtime.QueryRowContext(own, "SELECT count(*) FROM question_bank_search_entry WHERE bank_id=$1", bankID).Scan(&left); err != nil || left != 5 {
			t.Fatalf("rollback did not restore search entries: rows=%d err=%v", left, err)
		}
	})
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
	global := qbRequest(t, router, questionBankRequest{Method: http.MethodGet, Path: "/api/v1/question-bank/items?q=___&cursor=" + url.QueryEscape(continuation), Token: token, Want: http.StatusOK})
	if len(versionIDs(t, global)) != 0 || global["total"] != float64(0) || global["next_cursor"] != nil {
		t.Fatalf("unscoped search survived ACL revocation: %v", global)
	}
}
