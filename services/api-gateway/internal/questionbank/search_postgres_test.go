package questionbank

import (
	"slices"
	"testing"

	"edugrade-enterprise/services/api-gateway/internal/auth"
	"github.com/google/uuid"
)

func TestPostgresQuestionSearchMatchesLiteralText(t *testing.T) {
	f := newReferenceImportFixture(t)
	content := publishableFixture().Content
	content.Stem = `Choose 100%%% ___ or \ here`
	literal, err := f.store.CreateItem(t.Context(), f.scope, f.bank, CreateItemInput{ItemCode: "STEM___A", Content: content})
	if err != nil {
		t.Fatal(err)
	}
	content.Stem = "Choose 100XYZ ABC or x here"
	if _, err := f.store.CreateItem(t.Context(), f.scope, f.bank, CreateItemInput{ItemCode: "STEMXYZA", Content: content}); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		query string
		want  int
	}{
		{query: "%%%", want: 1},
		{query: "___", want: 1},
		{query: "\\", want: 1},
		{query: "stem___a", want: 1},
		{query: "cHoOsE", want: 2},
		{query: "", want: 2},
	} {
		t.Run(tc.query, func(t *testing.T) {
			page, err := f.store.SearchItems(t.Context(), f.scope, SearchFilter{BankID: f.bank, Query: tc.query})
			if err != nil {
				t.Fatal(err)
			}
			if page.Total != tc.want || len(page.Items) != tc.want ||
				(tc.want == 1 && page.Items[0].Item.ID != literal.Item.ID) {
				t.Fatalf("search %q returned %d of %d items, want %d matching items", tc.query, len(page.Items), page.Total, tc.want)
			}
		})
	}

	page, err := f.store.ListItems(t.Context(), f.scope, f.bank, Filter{Query: "___"})
	if err != nil {
		t.Fatal(err)
	}
	if page.Total != 1 || len(page.Items) != 1 || page.Items[0].ID != literal.Item.ID {
		t.Fatalf("item code search returned %d of %d items, want only %s", len(page.Items), page.Total, literal.Item.ID)
	}

	// 同一条读授权可同时来自用户与组。撤销所有读权限后，仅保留 manage 的用户仍能列出题库。
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := f.db.ExecContext(t.Context(), query, args...); err != nil {
			t.Fatal(err)
		}
	}
	tenantID, groupID := f.scope.TenantID, uuid.NewString()
	exec("DELETE FROM question_bank_acl WHERE tenant_id=$1 AND bank_id=$2 AND user_id=$3 AND action='read'", tenantID, f.bank, f.viewer)
	exec("INSERT INTO question_bank_acl(tenant_id,bank_id,user_id,action) VALUES($1,$2,$3,'manage')", tenantID, f.bank, f.viewer)
	exec("INSERT INTO question_bank_group(id,tenant_id,bank_id,name,created_by) VALUES($1,$2,$3,'literal-search view',$4)", groupID, tenantID, f.bank, f.scope.ActorID)
	exec("INSERT INTO question_bank_group_acl(tenant_id,bank_id,group_id,action) VALUES($1,$2,$3,'read')", tenantID, f.bank, groupID)
	exec("INSERT INTO question_bank_group_member(tenant_id,group_id,user_id) VALUES($1,$2,$3)", tenantID, groupID, f.viewer)
	viewerScope := f.scope
	viewerScope.ActorID = f.viewer
	assertVisible := func(want int) {
		t.Helper()
		page, err := f.store.SearchItems(t.Context(), viewerScope, SearchFilter{BankID: f.bank, Mode: "all", Query: "___"})
		if err != nil || page.Total != want || len(page.Items) != want {
			t.Fatalf("expected %d visible items, got total=%d items=%d err=%v", want, page.Total, len(page.Items), err)
		}
	}
	assertVisible(1)
	exec("INSERT INTO question_bank_acl(tenant_id,bank_id,user_id,action) VALUES($1,$2,$3,'read')", tenantID, f.bank, f.viewer)
	assertVisible(1)
	exec("DELETE FROM question_bank_acl WHERE tenant_id=$1 AND bank_id=$2 AND user_id=$3 AND action='read'", tenantID, f.bank, f.viewer)
	exec("DELETE FROM question_bank_group_member WHERE tenant_id=$1 AND group_id=$2 AND user_id=$3", tenantID, groupID, f.viewer)
	assertVisible(0)
	banks, err := f.store.ListBanks(t.Context(), viewerScope, Filter{})
	if err != nil || banks.Total != 1 || len(banks.Banks) != 1 || banks.Banks[0].ID != f.bank {
		t.Fatalf("bank listing must retain manage-only access, got %+v err=%v", banks, err)
	}
}

func TestPostgresQuestionSearchCountsVisibleMatchesBeforePagination(t *testing.T) {
	f := newReferenceImportFixture(t)
	ctx := t.Context()
	tenant, actor := f.scope.TenantID, f.scope.ActorID
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := f.db.ExecContext(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	createBank := func(school, name string) string {
		t.Helper()
		id := uuid.NewString()
		exec(`INSERT INTO question_bank(id,tenant_id,school_id,name,created_by) VALUES($1,$2,$3,$4,$5)`, id, tenant, school, name, actor)
		exec(`INSERT INTO question_bank_metadata_schema(tenant_id,bank_id,version,created_by) VALUES($1,$2,1,$3)`, tenant, id, actor)
		exec(`INSERT INTO question_bank_acl(tenant_id,bank_id,user_id,action) VALUES($1,$2,$3,'read'),($1,$2,$3,'create')`, tenant, id, actor)
		return id
	}
	createItem := func(scope auth.AccessScope, bank, code, stem string) ItemResult {
		t.Helper()
		content := publishableFixture().Content
		content.Stem = stem
		item, err := f.store.CreateItem(ctx, scope, bank, CreateItemInput{ItemCode: code, Content: content})
		if err != nil {
			t.Fatal(err)
		}
		return item
	}

	stem := createItem(f.scope, f.bank, "A-STEM", "Find the needle")
	code := createItem(f.scope, f.bank, "B-NEEDLE", "Find the answer")
	both := createItem(f.scope, f.bank, "C-NEEDLE", "Find another needle")
	// 约束只在隔离夹具内放宽。题干为 NULL 时，匹配编码的版本仍须出现在结果中。
	exec(`ALTER TABLE question_bank_item_version DROP CONSTRAINT question_bank_item_version_content_check8`)
	exec(`UPDATE question_bank_item_version SET content=jsonb_set(content,'{stem}','null'::jsonb),revision=revision+1 WHERE id=$1`, code.Version.ID)

	group := uuid.NewString()
	exec(`INSERT INTO question_bank_group(id,tenant_id,bank_id,name,created_by) VALUES($1,$2,$3,'search readers',$4)`, group, tenant, f.bank, actor)
	exec(`INSERT INTO question_bank_group_acl(tenant_id,bank_id,group_id,action) VALUES($1,$2,$3,'read')`, tenant, f.bank, group)
	exec(`INSERT INTO question_bank_group_member(tenant_id,group_id,user_id) VALUES($1,$2,$3)`, tenant, group, actor)
	otherSchool := createBank(uuid.NewString(), "Other school")
	wideScope := f.scope
	wideScope.TenantWide = true
	createItem(wideScope, otherSchool, "D-NEEDLE", "Out of school")
	denied := createBank(f.scope.SchoolIDs[0], "Denied")
	createItem(f.scope, denied, "E-NEEDLE", "Read access revoked")
	exec(`DELETE FROM question_bank_acl WHERE tenant_id=$1 AND bank_id=$2 AND user_id=$3 AND action='read'`, tenant, denied, actor)
	retired := createItem(f.scope, f.bank, "F-NEEDLE", "Retired")
	exec(`UPDATE question_bank_item SET status='retired' WHERE id=$1`, retired.Item.ID)
	exec(`INSERT INTO question_bank_acl(tenant_id,bank_id,user_id,action) VALUES($1,$2,$3,'create')`, tenant, f.bank, f.viewer)
	viewerScope := f.scope
	viewerScope.ActorID = f.viewer
	viewerDraft := createItem(viewerScope, f.bank, "G-NEEDLE", "Another author's draft")
	archived := createBank(f.scope.SchoolIDs[0], "Archived")
	createItem(f.scope, archived, "H-NEEDLE", "Archived bank")
	exec(`UPDATE question_bank SET status='archived' WHERE id=$1`, archived)

	assertPage := func(filter SearchFilter, total int, want ...string) SearchPage {
		t.Helper()
		page, err := f.store.SearchItems(ctx, f.scope, filter)
		if err != nil {
			t.Fatal(err)
		}
		ids := make([]string, 0, len(page.Items))
		for _, item := range page.Items {
			ids = append(ids, item.Version.ID)
		}
		if page.Total != total || !slices.Equal(ids, want) {
			t.Fatalf("filter %+v, total=%d matches %v, want total=%d matches %v", filter, page.Total, ids, total, want)
		}
		return page
	}

	filter := SearchFilter{Query: "nEeDlE", Sort: "item_code_asc", Limit: 2}
	if page := assertPage(filter, 3, stem.Version.ID, code.Version.ID); page.NextCursor != "" {
		t.Fatalf("offset pagination returned cursor %q", page.NextCursor)
	}
	filter.Offset = 2
	assertPage(filter, 3, both.Version.ID)

	// 撤销直接授权后，组授权仍可继续读取。游标只缩小明细范围，精确总数保持一致。
	exec(`DELETE FROM question_bank_acl WHERE tenant_id=$1 AND bank_id=$2 AND user_id=$3 AND action='read'`, tenant, f.bank, actor)
	filter.Offset = 0
	filter.Cursor = firstSearchCursor
	first := assertPage(filter, 3, stem.Version.ID, code.Version.ID)
	if first.NextCursor == "" {
		t.Fatal("first page did not return a cursor")
	}
	filter.Cursor = first.NextCursor
	if last := assertPage(filter, 3, both.Version.ID); last.NextCursor != "" {
		t.Fatalf("last page returned cursor %q", last.NextCursor)
	}
	filter.Mode, filter.Limit, filter.Cursor = "all", 10, firstSearchCursor
	assertPage(filter, 4, stem.Version.ID, code.Version.ID, both.Version.ID, viewerDraft.Version.ID)

	// 指定题库后，仍须在同一组可读版本上计数。旧偏移和游标抵达同一页时应返回相同结果。
	filter.BankID, filter.Mode, filter.Limit = f.bank, "default", 2
	first = assertPage(filter, 3, stem.Version.ID, code.Version.ID)
	filter.Cursor = first.NextCursor
	assertPage(filter, 3, both.Version.ID)
	filter.Cursor, filter.Offset = "", 2
	assertPage(filter, 3, both.Version.ID)
	filter.Offset, filter.BankID = 0, otherSchool
	assertPage(filter, 0)
}

// 同一题的多份草稿拥有相同时间和编码。候选集溢出后仍应按版本号排序，游标不能改变总数。
func TestPostgresQuestionSearchIndexRefreshAndCutoff(t *testing.T) {
	f := newReferenceImportFixture(t)
	ctx := t.Context()
	tenant := f.scope.TenantID
	content := publishableFixture().Content
	content.Stem = "literal___100% 中文"
	first, err := f.store.CreateItem(ctx, f.scope, f.bank, CreateItemInput{ItemCode: "STAMP", Content: content})
	if err != nil {
		t.Fatal(err)
	}
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := f.db.ExecContext(ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	search := func(filter SearchFilter, want int) SearchPage {
		t.Helper()
		page, err := f.store.SearchItems(ctx, f.scope, filter)
		if err != nil || page.Total != want {
			t.Fatalf("search %+v: total=%d want=%d err=%v", filter, page.Total, want, err)
		}
		return page
	}
	for _, term := range []string{"STAMP", "LITERAL___", "100%", "中文"} {
		search(SearchFilter{Query: term}, 1)
	}
	for _, term := range []string{"STAMP\x01literal", "STAMPliteral", "___%"} {
		search(SearchFilter{Query: term}, 0)
	}
	// 只在回滚的事务内退休，确认索引与主表同步消失和恢复。
	tx, err := f.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, "UPDATE question_bank_item SET status='retired' WHERE tenant_id=$1 AND id=$2", tenant, first.Item.ID); err != nil {
		t.Fatal(err)
	}
	var count int
	if err = tx.QueryRowContext(ctx, "SELECT count(*) FROM question_bank_search_entry WHERE tenant_id=$1 AND id=$2", tenant, first.Version.ID).Scan(&count); err != nil || count != 0 {
		t.Fatalf("retired index count=%d error=%v", count, err)
	}
	if err = tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	search(SearchFilter{Query: "中文"}, 1)
	exec(`UPDATE question_bank_item_version SET content=jsonb_set(content,'{stem}','"needle"'::jsonb),revision=revision+1 WHERE tenant_id=$1 AND id=$2`, tenant, first.Version.ID)
	search(SearchFilter{Query: "中文"}, 0)
	exec("UPDATE question_bank_item SET item_code='RECODE' WHERE tenant_id=$1 AND id=$2", tenant, first.Item.ID)
	search(SearchFilter{Query: "stamp"}, 0)
	search(SearchFilter{Query: "recode"}, 1)
	add := func(from, to int) {
		t.Helper()
		exec(`INSERT INTO question_bank_item_version(tenant_id,item_id,version_no,schema_version,author_id,content,content_hash,created_at,updated_at,scoring)
       SELECT v.tenant_id,v.item_id,n,v.schema_version,v.author_id,v.content,v.content_hash,v.created_at,v.updated_at,v.scoring
       FROM question_bank_item_version v CROSS JOIN generate_series($3::integer,$4::integer) AS n
       WHERE v.tenant_id=$1 AND v.id=$2`, tenant, first.Version.ID, from, to)
	}
	add(2, 1024)
	filter := SearchFilter{Query: "Needle", Sort: "item_code_asc", Limit: 2, Cursor: firstSearchCursor}
	head := search(filter, 1024)
	if len(head.Items) != 2 || head.NextCursor == "" || head.Items[0].Version.VersionNo != 1024 || head.Items[1].Version.VersionNo != 1023 {
		t.Fatalf("bad cutoff page: length=%d cursor=%q", len(head.Items), head.NextCursor)
	}
	add(1025, 1026)
	filter.Cursor = head.NextCursor
	next := search(filter, 1026)
	if len(next.Items) != 2 || next.Items[0].Version.VersionNo != 1022 || next.Items[1].Version.VersionNo != 1021 {
		t.Fatalf("page diverged after overflow: %v", batch23SearchIDs(next))
	}
	filter.Cursor, filter.Offset = "", 4
	if other := search(filter, 1026); other.NextCursor != "" || !slices.Equal(batch23SearchIDs(other), batch23SearchIDs(next)) {
		t.Fatalf("offset and cursor disagree: %v", batch23SearchIDs(other))
	}
	exec("DELETE FROM question_bank_acl WHERE tenant_id=$1 AND bank_id=$2 AND user_id=$3 AND action='read'", tenant, f.bank, f.scope.ActorID)
	if page := search(filter, 0); len(page.Items) != 0 {
		t.Fatal("revoked bank returned content")
	}
}
