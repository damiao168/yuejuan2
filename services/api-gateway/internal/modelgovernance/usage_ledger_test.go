package modelgovernance

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/auth"
	"edugrade-enterprise/services/api-gateway/internal/db"
	"edugrade-enterprise/services/api-gateway/internal/logger"
	"github.com/jackc/pgx/v5/pgconn"
)

type recordingUsageStore struct {
	*MemoryStore
	mu                 sync.Mutex
	events             []ModelUsageEvent
	keys               map[string]struct{}
	requireTenantScope bool
}

func newRecordingUsageStore() *recordingUsageStore {
	return &recordingUsageStore{MemoryStore: NewMemoryStore(), keys: map[string]struct{}{}}
}

func (s *recordingUsageStore) RecordModelUsage(ctx context.Context, event ModelUsageEvent) error {
	if tenantID, _ := db.TenantFromContext(ctx); s.requireTenantScope && tenantID != event.TenantID {
		return &pgconn.PgError{Code: "42501"}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	key := event.TenantID + "\x00" + event.RequestID + "\x00" + event.Feature
	if _, exists := s.keys[key]; exists {
		return nil
	}
	s.keys[key] = struct{}{}
	s.events = append(s.events, event)
	return nil
}

func (s *recordingUsageStore) recorded() []ModelUsageEvent {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]ModelUsageEvent(nil), s.events...)
}

func TestManagedChatRecordsProviderUsageForEachActualGeneration(t *testing.T) {
	store := newRecordingUsageStore()
	verified := successfulManagedProbe()
	verified.ProbeMode, verified.GeneratedRequest = "capability", true
	_, err := store.CreateManagedAPIConfig(context.Background(), "school-a", "platform-admin", ManagedAPIConfigInput{
		ProviderKey: "deepseek", DisplayName: "DeepSeek", AdapterType: "openai_compatible",
		BaseURL: "https://api.deepseek.com", APIKey: "sk-secret-value-at-least-16",
		ModelName: "deepseek-chat", ModelVersion: "deepseek-chat", Region: "global",
		Status: "active", IsDefault: true, InitialProbe: &verified,
	})
	if err != nil {
		t.Fatal(err)
	}
	handler := NewHandler(store, nil, nil).WithManagedAPIChatter(&recordingManagedChatter{})
	user := auth.User{ID: "school-admin", TenantID: "school-a", Roles: []string{"school_admin"}}

	for range 2 {
		request := httptest.NewRequest(http.MethodPost, "/api/v1/ai-chat/completions", strings.NewReader(`{"messages":[{"role":"user","content":"制定复习计划"}]}`))
		request = request.WithContext(auth.WithUser(logger.WithRequestID(request.Context(), "chat-usage-1"), user))
		response := httptest.NewRecorder()
		handler.CreateManagedChatCompletion(response, request)
		if response.Code != http.StatusOK {
			t.Fatalf("chat returned %d: %s", response.Code, response.Body.String())
		}
	}

	events := store.recorded()
	if len(events) != 2 {
		t.Fatalf("two actual chat generations produced %d usage events: %#v", len(events), events)
	}
	event := events[0]
	if event.Feature != "school_ai_chat" || event.ProviderKey != "deepseek" || event.ModelName != "deepseek-chat" ||
		event.RequestCount != 1 || event.InputTokens != 12 || event.OutputTokens != 8 || event.TotalTokens != 20 || event.Status != "succeeded" {
		t.Fatalf("unexpected chat usage event: %#v", event)
	}
}

func TestCapabilityProbeRecordsGeneratedUsage(t *testing.T) {
	store := newRecordingUsageStore()
	store.requireTenantScope = true
	const tenantID = "00000000-0000-0000-0000-000000000020"
	item, err := store.CreateManagedAPIConfig(context.Background(), tenantID, "actor", ManagedAPIConfigInput{
		ProviderKey: "deepseek", DisplayName: "DeepSeek", AdapterType: "openai_compatible",
		BaseURL: "https://api.deepseek.com", APIKey: "secret-value-at-least-16", ModelName: "deepseek-chat",
		ModelVersion: "deepseek-chat", Region: "global", Status: "active",
	})
	if err != nil {
		t.Fatal(err)
	}
	capabilityCalls := 0
	quickCalls := 0
	handler := NewHandler(store, nil, nil).WithManagedAPIProber(splitManagedProber{quickCalls: &quickCalls, capabilityCalls: &capabilityCalls})
	user := auth.User{ID: "actor", TenantID: auth.PlatformTenantID, Permissions: []string{"model:provider:manage"}}
	request := httptest.NewRequest(http.MethodPost, "/api/v1/platform/model-api-configs/"+item.ID+"/probe?tenant_id="+tenantID+"&mode=capability&force=true", nil)
	request.SetPathValue("id", item.ID)
	request = request.WithContext(auth.WithUser(logger.WithRequestID(request.Context(), "probe-usage-1"), user))
	response := httptest.NewRecorder()

	handler.ProbeManagedAPIConfig(response, request)

	if response.Code != http.StatusOK || capabilityCalls != 1 {
		t.Fatalf("capability probe returned %d calls=%d: %s", response.Code, capabilityCalls, response.Body.String())
	}
	events := store.recorded()
	if len(events) != 1 {
		t.Fatalf("expected one probe usage event, got %#v", events)
	}
	event := events[0]
	if event.Feature != "model_probe" || event.RequestCount != 1 || event.InputTokens != 8 || event.OutputTokens != 5 || event.TotalTokens != 13 || event.Status != "succeeded" || event.Metadata["operation"] != "manual" {
		t.Fatalf("unexpected probe usage event: %#v", event)
	}
}

type usageLedgerFunc func(context.Context, ModelUsageEvent) error

func (f usageLedgerFunc) RecordModelUsage(ctx context.Context, event ModelUsageEvent) error {
	return f(ctx, event)
}

func TestRecordUsageRetriesSameEventAfterClientCancellation(t *testing.T) {
	const tenantID = "00000000-0000-0000-0000-000000000020"
	ctx, cancel := context.WithCancel(db.WithTenant(t.Context(), tenantID))
	cancel()
	var attempts []ModelUsageEvent
	ledger := usageLedgerFunc(func(writeCtx context.Context, event ModelUsageEvent) error {
		if tenant, _ := db.TenantFromContext(writeCtx); tenant != tenantID || writeCtx.Err() != nil {
			t.Fatalf("write lost the authorized tenant or inherited cancellation: tenant=%q, err=%v", tenant, writeCtx.Err())
		}
		if deadline, ok := writeCtx.Deadline(); !ok || time.Until(deadline) > modelUsageWriteTimeout {
			t.Fatalf("write lacks a bounded deadline: %v", deadline)
		}
		attempts = append(attempts, event)
		if len(attempts) == 1 {
			return &pgconn.PgError{Code: "40001"}
		}
		return nil
	})
	RecordUsage(ctx, ledger, ModelUsageEvent{TenantID: tenantID, RequestID: "usage-1", Feature: "school_ai_chat", InputTokens: 3, OutputTokens: 2})
	if len(attempts) != 2 || !reflect.DeepEqual(attempts[0], attempts[1]) || attempts[0].TotalTokens != 5 || attempts[0].RequestCount != 1 || attempts[0].OccurredAt.IsZero() {
		t.Fatalf("expected two identical, complete ledger write attempts: %+v", attempts)
	}
}

func TestRecordUsageLogsSafeTerminalFailureWithoutRetryingConstraintError(t *testing.T) {
	var logs bytes.Buffer
	original := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(original) })
	const sensitive = "https://private.example sk-synthetic-private synthetic-student-data"
	event := ModelUsageEvent{
		TenantID: "00000000-0000-0000-0000-000000000020", RequestID: "00000000-0000-0000-0000-000000000021",
		Feature: "school_ai_assistant", ProviderKey: sensitive, ModelName: sensitive,
		Metadata: map[string]any{"turn_request_id": sensitive},
	}
	ledger := usageLedgerFunc(func(context.Context, ModelUsageEvent) error {
		return &pgconn.PgError{Code: "23514", Message: sensitive, Detail: sensitive}
	})
	RecordUsage(logger.WithRequestID(t.Context(), sensitive), ledger, event)
	var logRecord map[string]any
	if err := json.Unmarshal(logs.Bytes(), &logRecord); err != nil {
		t.Fatalf("expected one structured warning: %v, raw=%s", err, logs.String())
	}
	if logRecord["event"] != "model_usage_recording_failed" || logRecord["level"] != "WARN" || logRecord["error_code"] != "postgres_23514" ||
		logRecord["feature"] != event.Feature || logRecord["tenant_id"] != event.TenantID || logRecord["usage_request_id"] != event.RequestID || logRecord["attempts"] != float64(1) {
		t.Fatalf("unexpected warning fields: %v", logRecord)
	}
	for _, value := range strings.Fields(sensitive) {
		if strings.Contains(logs.String(), value) {
			t.Fatalf("warning contained confidential data: %s", logs.String())
		}
	}
}

func TestPostgresModelUsageRejectsUnencodableMetadataBeforeInsert(t *testing.T) {
	store, script := openGovernanceSQL(t, nil)
	err := store.RecordModelUsage(t.Context(), ModelUsageEvent{Metadata: map[string]any{"unsupported": make(chan bool)}})
	if !errors.Is(err, errModelUsageMetadata) {
		t.Fatalf("expected metadata encoding error, got %v", err)
	}
	script.requireDone(t)
}
