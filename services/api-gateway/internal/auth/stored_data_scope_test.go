package auth

import (
	"bytes"
	"database/sql/driver"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/logger"
)

// 用数据库驱动替身返回损坏或类型错误的权限投影；不能保留已扫描的身份，也不能刷新会话活动时间。
func TestPostgresAuthenticationRejectsInvalidStoredDataScope(t *testing.T) {
	for _, entry := range []string{"login", "session", "reauthentication"} {
		for _, raw := range []string{`{"teacher":{"scope":"tenant"},"private-marker":`, `[]`, `null`} {
			t.Run(entry+"/"+raw, func(t *testing.T) {
				var output bytes.Buffer
				previous := authStoreFailureLogger
				authStoreFailureLogger = logger.New(&output, "error")
				t.Cleanup(func() { authStoreFailureLogger = previous })
				store, script := openAuthBatch49Store(t, storedDataScopeSteps(entry, raw, false))
				if entry == "login" {
					got, err := store.FindUserByLogin(t.Context(), "S001", "teacher")
					if err == nil || !reflect.DeepEqual(got, UserWithPassword{}) {
						t.Fatalf("invalid scope returned login identity: %+v, error=%v", got, err)
					}
				} else {
					load := store.FindUserBySession
					if entry == "reauthentication" {
						load = store.FindUserBySessionForReauthentication
					}
					got, err := load(t.Context(), "session-hash", storedDataScopeTime())
					if err == nil || !reflect.DeepEqual(got, User{}) {
						t.Fatalf("invalid scope returned session identity: %+v, error=%v", got, err)
					}
				}
				var event map[string]any
				if err := json.Unmarshal(output.Bytes(), &event); err != nil || event["message"] != "auth_data_scope_invalid" ||
					event["tenant_id"] != "tenant" || event["actor_id"] != "actor" || strings.Contains(output.String(), "private-marker") {
					t.Fatalf("missing safe scope failure event: %s, error=%v", output.String(), err)
				}
				assertAuthBatch49Script(t, script, "")
			})
		}
	}
}

func TestPostgresAuthenticationKeepsValidStoredDataScope(t *testing.T) {
	for _, entry := range []string{"login", "session", "reauthentication"} {
		for _, raw := range []string{`{}`, `{"teacher":{"scope":"exam_task"}}`} {
			t.Run(entry+"/"+raw, func(t *testing.T) {
				store, script := openAuthBatch49Store(t, storedDataScopeSteps(entry, raw, true))
				var got User
				var err error
				if entry == "login" {
					var account UserWithPassword
					account, err = store.FindUserByLogin(t.Context(), "S001", "teacher")
					got = account.User
				} else {
					load := store.FindUserBySession
					if entry == "reauthentication" {
						load = store.FindUserBySessionForReauthentication
					}
					got, err = load(t.Context(), "session-hash", storedDataScopeTime())
				}
				var want map[string]any
				if decodeErr := json.Unmarshal([]byte(raw), &want); decodeErr != nil {
					t.Fatal(decodeErr)
				}
				if err != nil || got.ID != "actor" || !reflect.DeepEqual(got.DataScope, want) {
					t.Fatalf("valid scope lost identity: %+v, error=%v", got, err)
				}
				assertAuthBatch49Script(t, script, "")
			})
		}
	}
}

func storedDataScopeTime() time.Time {
	return time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC)
}

func storedDataScopeSteps(entry, raw string, valid bool) []authBatch49Step {
	if entry == "login" {
		return []authBatch49Step{
			{kind: "query", fragment: "FROM public.auth_login_tenant($1)", args: []any{"S001"}, columns: 1, rows: [][]driver.Value{{"tenant"}}},
			{kind: "query", fragment: "WITH candidates", args: []any{"S001", "teacher", "", nil, "tenant"}, columns: 16,
				rows: [][]driver.Value{{"actor", "tenant", "S001", "teacher", "王老师", "active", "stored-hash", false, "", "", int64(1), nil, nil, "{teacher}", "{review:work}", []byte(raw)}}},
		}
	}
	now := storedDataScopeTime()
	steps := []authBatch49Step{{kind: "query", fragment: "FROM public.auth_session_identity($1, $2, $3)", args: []any{"session-hash", now, entry == "reauthentication"}, columns: 17,
		rows: [][]driver.Value{{"actor", "tenant", "S001", "teacher", "王老师", "active", false, "standard", int64(1), now.Add(-time.Minute), "low", "allow", "policy-v1", "{teacher}", "{review:work}", []byte(raw), now.Add(-6 * time.Minute)}}}}
	if valid {
		steps = append(steps, authBatch49Step{kind: "exec", fragment: "AND last_seen_at < $3", args: []any{"session-hash", now, now.Add(-5 * time.Minute), "tenant", "actor"}})
	}
	return steps
}
