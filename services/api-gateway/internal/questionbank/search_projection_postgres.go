package questionbank

import "strings"

// 只加速未选题库的基础列表。新增筛选项默认走原查询，控制字符也逐列匹配，避免跨过编码和题干的分隔符。
func useQuestionSearchIndex(f SearchFilter) bool {
	if strings.ContainsRune(f.Query, 1) {
		return false
	}
	f.Query, f.Mode, f.Sort, f.Cursor = "", "", "", ""
	f.Limit, f.Offset = 0, 0
	return f == (SearchFilter{})
}

// 精确总数与明细使用同一可重复读事务。索引不缓存权限，每次读取当前账号的学校范围、直接授权和组授权。
func indexedSearchPageSQL(timeColumn, order, after, offset string, hasQuery bool) string {
	candidates := actorBankActionsCTE + `, readable_banks AS MATERIALIZED (
 SELECT b.id FROM question_bank b WHERE b.tenant_id=$1::uuid AND ` + searchBankFilters() + `
), eligible AS NOT MATERIALIZED (
 SELECT v.bank_id,v.id,` + timeColumn + ` AS sort_time,v.item_code,v.item_id,v.version_no
 FROM question_bank_search_entry v
 WHERE v.tenant_id=$1::uuid AND ($5='all' OR ($5 IN ('default','published') AND v.published)
   OR ($5 IN ('default','my_drafts') AND v.draft_author=$4::uuid))
 AND ($6::text='' OR strpos(v.body,(SELECT lower($6::text)))>0)
 AND $8::text='' AND $9::text='' AND $10::text='' AND $11::text='' AND $12::text=''
 AND $13::text='' AND $14::text='' AND $15::text='' AND $16::text='' AND $17::text=''
 AND $18::text='' AND $19::text='' AND $20::integer=-1
)`
	const visible = ` CASE WHEN v.bank_id IN (SELECT b.id FROM readable_banks b) THEN true ELSE false END`
	count := `(SELECT count(*) FROM eligible v WHERE ` + visible + `)`
	// 每库只需返回可能进入本页的前若干个键。旧偏移请求必须连同跳过的行一起合并。
	bankLimit := "$22"
	if offset != "" {
		bankLimit = "($22::bigint+$23::bigint)"
	}
	seek := strings.Replace(after, " WHERE ", " AND ", 1)
	page := `to_jsonb(ARRAY(SELECT p.id::text FROM readable_banks b CROSS JOIN LATERAL (
 SELECT p.* FROM eligible p WHERE p.bank_id=b.id` + seek + `
 ORDER BY ` + order + ` LIMIT ` + bankLimit + `
 ) p ORDER BY ` + order + ` LIMIT $22` + offset + `))`
	if !hasQuery {
		return candidates + " SELECT " + count + "," + page
	}
	// 最多保留 1024 个命中键和一个溢出标记。少量命中只扫一遍；溢出后另算全量总数，不能把样本量当总数。
	return candidates + `, sample AS MATERIALIZED (
 SELECT v.id,v.sort_time,v.item_id,v.version_no,v.item_code FROM eligible v
 WHERE ` + visible + ` LIMIT 1025
)
SELECT CASE WHEN n=1025 THEN ` + count + ` ELSE n END,
 CASE WHEN n=1025 THEN ` + page + ` ELSE
 to_jsonb(ARRAY(SELECT p.id::text FROM sample p ` + after + `
 ORDER BY ` + order + ` LIMIT $22` + offset + `)) END
 FROM (SELECT count(*) AS n FROM sample) sampled`
}
