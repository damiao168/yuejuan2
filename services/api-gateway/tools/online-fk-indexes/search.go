package main

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"
)

type searchIndex struct {
	trigram   bool
	keys      []string
	predicate string
}

// 留存批次沿完成时间和 ID 续扫。成功、运行中以及没有完成时间的尝试不进入索引。
var retentionIndexes = []indexSpec{{
	name: "idx_agent_worker_attempt_retention_cursor", table: "agent_worker_task_attempt",
	columns: []string{"completed_at", "id"},
	search: &searchIndex{
		keys:      []string{"completed_at", "id"},
		predicate: "((status = ANY (ARRAY['failed'::text, 'lease_expired'::text])) AND (completed_at IS NOT NULL))",
	},
}}

// 每个键与查询中的列或表达式一致。相同表上的多个 ILIKE 分支可以共享多列 GIN。
// 目录核对使用 PostgreSQL 输出的表达式形式，保留显式类型和括号。
var searchIndexes = []indexSpec{
	{
		name: "idx_student_active_search_trgm", table: "student", columns: []string{"name", "student_no"},
		search: &searchIndex{trigram: true, keys: []string{"name", "student_no"}, predicate: "(deleted_at IS NULL)"},
	},
	{
		name: "idx_app_user_active_search_trgm", table: "app_user",
		columns: []string{"username", "display_name", "phone_normalized", "employee_no"},
		search: &searchIndex{trigram: true, keys: []string{
			"username", "display_name", "COALESCE(phone_normalized, ''::text)", "COALESCE(employee_no, ''::text)",
		}, predicate: "(deleted_at IS NULL)"},
	},
	{
		name: "idx_question_bank_search_trgm", table: "question_bank", columns: []string{"name", "description"},
		search: &searchIndex{trigram: true, keys: []string{"name", "description"}},
	},
	{
		name: "idx_question_bank_item_code_trgm", table: "question_bank_item", columns: []string{"item_code"},
		search: &searchIndex{trigram: true, keys: []string{"item_code"}},
	},
	{
		name: "idx_question_bank_version_stem_trgm", table: "question_bank_item_version", columns: []string{"content"},
		search: &searchIndex{trigram: true, keys: []string{"((content ->> 'stem'::text))"}},
	},
	{
		name: "idx_ai_grade_image_evidence", table: "ai_grade",
		columns: []string{"tenant_id", "raw_output", "raw_output"},
		search: &searchIndex{
			keys:      []string{"tenant_id", "((raw_output ->> 'input_version_id'::text))", "((raw_output ->> 'assessment_snapshot_id'::text))"},
			predicate: "((deleted_at IS NULL) AND (status = 'succeeded'::text) AND ((raw_output ->> 'schema_version'::text) = 'grading-image-v3'::text))",
		},
	},
	{
		name: "idx_capture_page_live_grouping_status", table: "capture_page",
		columns: []string{"tenant_id", "submission_id", "page_identity"},
		search: &searchIndex{
			keys:      []string{"tenant_id", "submission_id", "((page_identity ->> 'grouping_status'::text))"},
			predicate: "((deleted_at IS NULL) AND (status <> 'deleted'::text))",
		},
	},
	{
		name: "idx_seed_observation_tenant_cursor", table: "seed_observation",
		columns: []string{"tenant_id", "observed_at", "id"},
		// 固定租户后逆向扫描同时满足时间与 ID 降序，不需要为每个翻页重新排序。
		search: &searchIndex{keys: []string{"tenant_id", "observed_at", "id"}},
	},
	{
		name: "idx_capture_page_live_batch_cursor", table: "capture_page",
		columns: []string{"tenant_id", "capture_batch_id", "created_at", "id"},
		search: &searchIndex{
			keys:      []string{"tenant_id", "capture_batch_id", "created_at", "id"},
			predicate: "(deleted_at IS NULL)",
		},
	},
	{
		name: "idx_capture_file_live_batch_cursor", table: "capture_file",
		columns: []string{"tenant_id", "capture_batch_id", "created_at", "id"},
		search: &searchIndex{
			keys:      []string{"tenant_id", "capture_batch_id", "created_at", "id"},
			predicate: "(deleted_at IS NULL)",
		},
	},
	{
		name: "idx_capture_page_live_batch_submission", table: "capture_page",
		columns: []string{"tenant_id", "capture_batch_id", "submission_id"},
		search: &searchIndex{
			keys:      []string{"tenant_id", "capture_batch_id", "submission_id"},
			predicate: "((deleted_at IS NULL) AND (status <> 'deleted'::text) AND (submission_id IS NOT NULL))",
		},
	},
	{
		name: "idx_capture_file_batch_pending", table: "capture_file",
		columns: []string{"tenant_id", "capture_batch_id"},
		search: &searchIndex{
			keys:      []string{"tenant_id", "capture_batch_id"},
			predicate: "((deleted_at IS NULL) AND (status = ANY (ARRAY['uploaded'::text, 'queued'::text, 'processing'::text])))",
		},
	},
	{
		name: "idx_capture_page_live_batch_sequence_cursor", table: "capture_page",
		columns: []string{"tenant_id", "capture_batch_id", "sequence_no", "id"},
		search: &searchIndex{
			keys:      []string{"tenant_id", "capture_batch_id", "sequence_no", "id"},
			predicate: "(deleted_at IS NULL)",
		},
	},
	{
		name: "idx_capture_file_live_batch_failed_cursor", table: "capture_file",
		columns: []string{"tenant_id", "capture_batch_id", "created_at", "id"},
		search: &searchIndex{
			keys:      []string{"tenant_id", "capture_batch_id", "created_at", "id"},
			predicate: "((deleted_at IS NULL) AND (status = 'failed'::text))",
		},
	},
	{
		name: "idx_page_registration_submission_cursor", table: "page_registration_run",
		columns: []string{"tenant_id", "submission_page_id", "created_at", "id"},
		search: &searchIndex{
			keys:      []string{"tenant_id", "submission_page_id", "created_at", "id"},
			predicate: "(deleted_at IS NULL)",
		},
	},
	{
		name: "idx_ai_grade_live_segment_cursor", table: "ai_grade",
		columns: []string{"tenant_id", "answer_segment_id", "created_at", "id"},
		search: &searchIndex{
			keys:      []string{"tenant_id", "answer_segment_id", "created_at", "id"},
			predicate: "(deleted_at IS NULL)",
		},
	},
	{
		name: "idx_answer_group_question_summary_cursor", table: "answer_group",
		columns: []string{"tenant_id", "exam_id", "question_id", "member_count", "id"},
		// 负组大小与 ID 同向排序，跨过游标时可用一个复合范围条件。
		search: &searchIndex{keys: []string{"tenant_id", "exam_id", "question_id", "((- member_count))", "id"}},
	},
	{
		name: "idx_answer_group_member_outlier", table: "answer_group_member",
		columns: []string{"tenant_id", "group_id", "segment_id"},
		search:  &searchIndex{keys: []string{"tenant_id", "group_id", "segment_id"}, predicate: "is_outlier"},
	},
}

type trigramOperator struct {
	required bool
	oid      uint32
	schema   string
}

func resolveTrigram(ctx context.Context, conn *pgx.Conn, specs []indexSpec) (trigramOperator, error) {
	if !slices.ContainsFunc(specs, func(spec indexSpec) bool { return spec.search != nil && spec.search.trigram }) {
		return trigramOperator{}, nil
	}
	op := trigramOperator{required: true}
	// 扩展可能已在其他 schema 安装。以扩展依赖识别真实操作符类，不依赖 search_path。
	err := conn.QueryRow(ctx, `SELECT COALESCE(c.oid,0), COALESCE(n.nspname::text,'')
FROM (SELECT 1) root
LEFT JOIN pg_extension e ON e.extname='pg_trgm'
LEFT JOIN pg_opclass c ON c.opcname='gin_trgm_ops' AND c.opcnamespace=e.extnamespace
  AND c.opcmethod=(SELECT oid FROM pg_am WHERE amname='gin')
  AND EXISTS (SELECT 1 FROM pg_depend d
    WHERE d.classid='pg_opclass'::regclass AND d.objid=c.oid AND d.refclassid='pg_extension'::regclass
      AND d.refobjid=e.oid AND d.deptype='e')
LEFT JOIN pg_namespace n ON n.oid=e.extnamespace`).Scan(&op.oid, &op.schema)
	if err != nil {
		return op, fmt.Errorf("read pg_trgm operator class: %w", err)
	}
	if op.schema != "" && op.oid == 0 {
		return op, fmt.Errorf("pg_trgm in %s is missing gin_trgm_ops", op.schema)
	}
	return op, nil
}

func (spec searchIndex) accessMethod() string {
	if spec.trigram {
		return "gin"
	}
	return "btree"
}

func (spec searchIndex) whereSQL() string {
	if spec.predicate == "" {
		return ""
	}
	return " WHERE " + spec.predicate
}

func (spec searchIndex) createSQL(name, table string, trigram trigramOperator) string {
	keys := slices.Clone(spec.keys)
	if spec.trigram {
		opclass := pgx.Identifier{trigram.schema, "gin_trgm_ops"}.Sanitize()
		for i, key := range keys {
			keys[i] = key + " " + opclass
		}
	}
	return fmt.Sprintf("CREATE INDEX CONCURRENTLY %s ON %s USING %s (%s)%s",
		name, table, spec.accessMethod(), strings.Join(keys, ", "), spec.whereSQL())
}

func checkSearchTarget(ctx context.Context, conn *pgx.Conn, schema string, spec indexSpec) error {
	var tableExists bool
	if err := conn.QueryRow(ctx, `SELECT EXISTS (
  SELECT 1 FROM pg_class t JOIN pg_namespace n ON n.oid=t.relnamespace
  WHERE n.nspname=$1 AND t.relname=$2 AND t.relkind='r'
)`, schema, spec.table).Scan(&tableExists); err != nil {
		return err
	}
	if !tableExists {
		return fmt.Errorf("expected table %s.%s is absent", schema, spec.table)
	}
	// 先解析所有键和条件，缺少列或表达式类型不兼容时在任何 DDL 前退出。
	table := pgx.Identifier{schema, spec.table}.Sanitize()
	_, err := conn.Exec(ctx, "EXPLAIN SELECT "+strings.Join(spec.search.keys, ", ")+" FROM "+table+spec.search.whereSQL())
	return err
}

func inspectSearchIndex(ctx context.Context, conn *pgx.Conn, schema string, spec indexSpec, trigram trigramOperator) (indexState, error) {
	var matches, usable bool
	err := conn.QueryRow(ctx, `SELECT COALESCE(CASE WHEN idx.relkind='i' THEN
  table_ns.nspname=$1 AND t.relname=$2 AND am.amname=$4 AND NOT i.indisunique
  AND i.indnkeyatts=i.indnatts AND i.indnatts=cardinality($5::text[])
  AND COALESCE(pg_get_expr(i.indpred,i.indrelid,false),'')=$6
  AND ARRAY(SELECT pg_get_indexdef(i.indexrelid,k,false)
            FROM generate_series(1,i.indnkeyatts) k)=$5::text[]
  AND NOT EXISTS (
    SELECT 1 FROM unnest(i.indclass,i.indcollation,i.indoption,$8::text[]) AS k(opclass,collation_oid,options,column_name)
    JOIN pg_opclass c ON c.oid=k.opclass
    JOIN pg_attribute a ON a.attrelid=t.oid AND a.attname=k.column_name AND NOT a.attisdropped
    WHERE (CASE WHEN $4='gin' THEN k.opclass<>$7 ELSE NOT c.opcdefault END)
      OR k.options<>0
      OR k.collation_oid<>CASE WHEN a.atttypid='jsonb'::regtype
          THEN (SELECT typcollation FROM pg_type WHERE oid='text'::regtype) ELSE a.attcollation END
  ) ELSE false END,false),
  COALESCE(i.indisvalid AND i.indisready AND i.indislive,false)
FROM pg_class idx
JOIN pg_namespace idx_ns ON idx_ns.oid=idx.relnamespace
LEFT JOIN pg_index i ON i.indexrelid=idx.oid
LEFT JOIN pg_class t ON t.oid=i.indrelid
LEFT JOIN pg_namespace table_ns ON table_ns.oid=t.relnamespace
LEFT JOIN pg_am am ON am.oid=idx.relam
WHERE idx_ns.nspname=$1 AND idx.relname=$3`, schema, spec.table, spec.name, spec.search.accessMethod(),
		spec.search.keys, spec.search.predicate, trigram.oid, spec.columns).Scan(&matches, &usable)
	return indexCatalogState(matches, usable, err)
}
