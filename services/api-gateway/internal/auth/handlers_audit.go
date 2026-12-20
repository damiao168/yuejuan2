package auth

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"edugrade-enterprise/services/api-gateway/internal/csvsafe"
	"edugrade-enterprise/services/api-gateway/internal/httpx"
	"edugrade-enterprise/services/api-gateway/internal/logger"
	"edugrade-enterprise/services/api-gateway/internal/pagination"
)

func (h *Handler) ListAudits(w http.ResponseWriter, r *http.Request) {
	user, ok := UserFromContext(r.Context())
	if !ok {
		httpx.Error(w, r, http.StatusUnauthorized, "unauthenticated", "authentication required")
		return
	}
	limit, err := pagination.Limit(r.URL.Query().Get("limit"), 50, 200)
	if err != nil {
		httpx.Error(w, r, http.StatusBadRequest, "invalid_pagination", "limit must be between 1 and 200")
		return
	}
	filter, ok := h.auditFilterFromRequest(w, r, limit)
	if !ok {
		return
	}
	cursor, err := pagination.Decode(r.URL.Query().Get("cursor"))
	if err != nil {
		httpx.Error(w, r, http.StatusBadRequest, "invalid_pagination", "cursor is invalid")
		return
	}
	filter.Limit = limit
	filter.IncludeNext = true
	filter.CursorCreatedAt = cursor.CreatedAt
	filter.CursorID = cursor.ID
	if scope, ok := AccessScopeFromContext(r.Context()); ok {
		filter.ScopeMode = scope.QueryMode()
		filter.SchoolIDs = scope.ManagedSchoolIDs()
	}
	records, err := h.store.ListAudits(r.Context(), user.TenantID, filter)
	if errors.Is(err, pagination.ErrInvalidCursor) {
		httpx.Error(w, r, http.StatusBadRequest, "invalid_pagination", "cursor is invalid")
		return
	}
	if err != nil {
		httpx.Error(w, r, http.StatusInternalServerError, "audit_lookup_failed", "failed to list audit logs")
		return
	}
	hasMore := len(records) > limit
	if hasMore {
		records = records[:limit]
	}
	nextCursor := ""
	if hasMore && len(records) > 0 {
		last := records[len(records)-1]
		nextCursor = pagination.Encode(last.CreatedAt, last.ID)
	}
	records = RedactAuditRecords(records)
	httpx.JSON(w, http.StatusOK, map[string]any{"audit_logs": records, "next_cursor": nextCursor, "has_more": hasMore})
}

func (h *Handler) ExportAudits(w http.ResponseWriter, r *http.Request) {
	user, ok := UserFromContext(r.Context())
	if !ok {
		httpx.Error(w, r, http.StatusUnauthorized, "unauthenticated", "authentication required")
		return
	}
	filter, ok := h.auditFilterFromRequest(w, r, 200)
	if !ok {
		return
	}
	if scope, ok := AccessScopeFromContext(r.Context()); ok {
		filter.ScopeMode = scope.QueryMode()
		filter.SchoolIDs = scope.ManagedSchoolIDs()
	}
	exportedAt := time.Now().UTC()
	if filter.CreatedTo.IsZero() || filter.CreatedTo.After(exportedAt) {
		filter.CreatedTo = exportedAt
	}
	watermark := AuditExportWatermark(user.TenantID, user.ID, exportedAt)
	var buffer bytes.Buffer
	if _, err := WriteAuditCSV(r.Context(), h.store, &buffer, user.TenantID, filter, watermark, maxAuditExportRecords); err != nil {
		if errors.Is(err, ErrAuditExportTooLarge) {
			httpx.Error(w, r, http.StatusRequestEntityTooLarge, "audit_export_too_large", "审计记录超过 10000 条，请缩小时间范围后导出")
			return
		}
		httpx.Error(w, r, http.StatusInternalServerError, "audit_export_failed", "failed to export audit logs")
		return
	}
	RecordAudit(r.Context(), h.store, AuditEvent{
		TenantID:   user.TenantID,
		ActorID:    user.ID,
		Action:     "audit.exported",
		TargetType: "audit_log",
		Reason:     "export audit logs",
		IPAddress:  h.remoteIP(r),
		UserAgent:  r.UserAgent(),
		RequestID:  logger.RequestID(r.Context()),
	})
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="audit-logs.csv"`)
	w.Header().Set("X-EduGrade-Watermark", watermark)
	w.WriteHeader(http.StatusOK)
	written, err := w.Write(buffer.Bytes())
	if err == nil && written != buffer.Len() {
		err = io.ErrShortWrite
	}
	if err != nil {
		// CSV 响应头已提交，不能再返回 JSON 错误；记录下载写入故障，保留原有审计事件。
		auditFailureLogger.Error(r.Context(), "audit_export_response_write_failed", map[string]any{
			"tenant_id": user.TenantID, "actor_id": user.ID, "bytes_written": written, "error": err.Error(),
		})
	}
}

// ParseAuditExportFilter 复用同步与异步入口的查询参数校验；数据权限由调用方另行绑定。
func (h *Handler) ParseAuditExportFilter(w http.ResponseWriter, r *http.Request) (AuditFilter, bool) {
	filter, ok := h.auditFilterFromRequest(w, r, 200)
	// 所有导出固定分页大小，客户端的列表 limit 不影响命令与结果。
	filter.Limit = 0
	return filter, ok
}

// AuditExportWatermark 标记导出的来源和时间；异步任务使用第一次提交时的时间。
func AuditExportWatermark(tenantID, actorID string, at time.Time) string {
	return fmt.Sprintf("EduGrade audit export tenant=%s actor=%s at=%s", tenantID, actorID, at.UTC().Format(time.RFC3339))
}

const maxAuditExportRecords = 10_000

// MaxAsyncAuditRows 限制后台扫描单个导出的记录数。异步执行器还单独限制文件大小。
const MaxAsyncAuditRows = 100_000

// ErrAuditExportTooLarge 表示审计记录超出此次导出允许的行数。
var ErrAuditExportTooLarge = errors.New("audit export exceeds record limit")

type auditExportReader interface {
	ListAudits(context.Context, string, AuditFilter) ([]AuditRecord, error)
}

// WriteAuditCSV 按授权范围生成已脱敏 CSV，返回不含表头的数据行数。
// 调用方固定截止时间，并在全部页面写完后发布文件。失败时须丢弃部分写入的内容。
func WriteAuditCSV(ctx context.Context, reader auditExportReader, out io.Writer, tenantID string, filter AuditFilter, watermark string, maxRows int) (int64, error) {
	writer := csv.NewWriter(out)
	if err := writer.Write([]string{"id", "tenant_id", "actor_id", "action", "target_type", "target_id", "before_value", "after_value", "reason", "ip_address", "user_agent", "request_id", "created_at", "watermark"}); err != nil {
		return 0, err
	}
	// 导出逐页取数并立即编码，避免同时保留所有审计快照和完整 CSV。
	filter.Limit, filter.IncludeNext = 200, true
	rows := 0
	for {
		page, err := reader.ListAudits(ctx, tenantID, filter)
		if err != nil {
			return 0, err
		}
		hasMore := len(page) > filter.Limit
		if hasMore {
			page = page[:filter.Limit]
		}
		rows += len(page)
		if rows > maxRows || hasMore && rows == maxRows {
			return 0, ErrAuditExportTooLarge
		}
		for _, record := range page {
			record = RedactAuditRecord(record)
			// 审计内容含用户输入；导出前逐单元格处理，避免被表格软件解释成公式。
			if err := writer.Write(csvsafe.Row([]string{
				record.ID,
				record.TenantID,
				record.ActorID,
				record.Action,
				record.TargetType,
				record.TargetID,
				jsonString(record.BeforeValue),
				jsonString(record.AfterValue),
				record.Reason,
				record.IPAddress,
				record.UserAgent,
				record.RequestID,
				record.CreatedAt.Format(time.RFC3339),
				watermark,
			})); err != nil {
				return 0, err
			}
		}
		if !hasMore {
			writer.Flush()
			if err := writer.Error(); err != nil {
				return 0, err
			}
			return int64(rows), nil
		}
		last := page[len(page)-1]
		if last.ID == "" || last.ID == filter.CursorID {
			return 0, errors.New("audit export cursor did not advance")
		}
		filter.CursorCreatedAt, filter.CursorID = last.CreatedAt, last.ID
	}
}

func (h *Handler) auditFilterFromRequest(w http.ResponseWriter, r *http.Request, defaultLimit int) (AuditFilter, bool) {
	query := strings.TrimSpace(r.URL.Query().Get("q"))
	if utf8.RuneCountInString(query) > 128 || strings.ContainsRune(query, '\x00') {
		httpx.Error(w, r, http.StatusBadRequest, "invalid_audit_query", "audit keyword must be at most 128 characters")
		return AuditFilter{}, false
	}
	limit := defaultLimit
	if raw := r.URL.Query().Get("limit"); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed <= 0 {
			httpx.Error(w, r, http.StatusBadRequest, "invalid_audit_limit", "audit limit is invalid")
			return AuditFilter{}, false
		}
		limit = parsed
	}
	createdFrom, ok := parseAuditTime(w, r, "created_from")
	if !ok {
		return AuditFilter{}, false
	}
	createdTo, ok := parseAuditTime(w, r, "created_to")
	if !ok {
		return AuditFilter{}, false
	}
	return AuditFilter{
		Query:       query,
		Action:      r.URL.Query().Get("action"),
		ActorID:     r.URL.Query().Get("actor_id"),
		TargetType:  r.URL.Query().Get("target_type"),
		TargetID:    r.URL.Query().Get("target_id"),
		ExamID:      r.URL.Query().Get("exam_id"),
		IPAddress:   r.URL.Query().Get("ip_address"),
		CreatedFrom: createdFrom,
		CreatedTo:   createdTo,
		Limit:       limit,
	}, true
}

func parseAuditTime(w http.ResponseWriter, r *http.Request, key string) (time.Time, bool) {
	raw := r.URL.Query().Get(key)
	if raw == "" && key == "created_from" {
		raw = r.URL.Query().Get("from")
	}
	if raw == "" && key == "created_to" {
		raw = r.URL.Query().Get("to")
	}
	if raw == "" {
		return time.Time{}, true
	}
	parsed, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		if dateOnly, dateErr := time.Parse("2006-01-02", raw); dateErr == nil {
			// 无时区的日期按 UTC 解析；截止日期包含该日最后一个纳秒。
			if key == "created_to" {
				return dateOnly.Add(24*time.Hour - time.Nanosecond), true
			}
			return dateOnly, true
		}
		httpx.Error(w, r, http.StatusBadRequest, "invalid_audit_time", "audit time filter is invalid")
		return time.Time{}, false
	}
	return parsed, true
}

func jsonString(value map[string]any) string {
	if len(value) == 0 {
		return ""
	}
	data, err := json.Marshal(value)
	if err != nil {
		return ""
	}
	return string(data)
}
