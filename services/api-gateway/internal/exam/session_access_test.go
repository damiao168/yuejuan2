package exam

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"edugrade-enterprise/services/api-gateway/internal/auth"
)

func TestExamSessionRecoveryRequiresEverySubjectClass(t *testing.T) {
	store := NewMemoryStore()
	ctx := t.Context()
	scope := auth.AccessScope{TenantID: "tenant", SchoolIDs: []string{"school"}, GradeIDs: []string{"grade"}, ClassIDs: []string{"a", "b"}}
	input := CreateSessionInput{SchoolID: "school", GradeID: "grade", ClassIDs: []string{"a"}, CommandID: "session-command",
		Name: "Synthetic", Subjects: []SessionSubjectInput{{Subject: "math"}, {Subject: "english", ClassIDs: []string{"b"}}}}
	session, err := store.CreateExamSession(ctx, scope, "manager", input)
	if err != nil || len(session.Exams) != 2 {
		t.Fatalf("create: session=%+v err=%v", session, err)
	}
	for _, limited := range []auth.AccessScope{
		{TenantID: "tenant", ClassIDs: []string{"other"}},
		{TenantID: "tenant", SchoolIDs: []string{"school"}, ClassIDs: []string{"a"}},
		{TenantID: "tenant", ClassIDs: []string{"a", "b"}, AssignedOnly: true},
		{TenantID: "tenant", ClassIDs: []string{"a", "b"}, GradeIDs: []string{"other"}},
	} {
		if _, err := store.CreateExamSession(ctx, limited, "manager", input); !errors.Is(err, ErrScopeForbidden) {
			t.Fatalf("same-key retry allowed for %+v, err=%v", limited, err)
		}
		if _, err := store.RecoverExamSessionCommand(ctx, limited, "manager", input.CommandID); !errors.Is(err, ErrScopeForbidden) {
			t.Fatalf("recovery allowed for %+v, err=%v", limited, err)
		}
	}
	if result, err := store.RecoverExamSessionCommand(ctx, scope, "manager", input.CommandID); err != nil ||
		result.Session == nil || result.Session.ID != session.ID || len(result.Session.Exams) != 2 {
		t.Fatalf("authorized recovery failed: %+v err=%v", result, err)
	}
}

func TestExamSessionReplayValidatesCachedClassesSeparately(t *testing.T) {
	store := NewMemoryStore()
	handler := NewHandler(store, nil)
	actor := auth.User{TenantID: "tenant", ID: "manager"}
	scope := auth.AccessScope{TenantID: actor.TenantID, ClassIDs: []string{"allowed"}}
	ctx := auth.WithAccessScope(auth.WithUser(t.Context(), actor), scope)
	input := CreateSessionInput{SchoolID: "school", GradeID: "grade", ClassIDs: []string{"allowed"},
		CommandID: "replay-session", Subjects: []SessionSubjectInput{{Subject: "math"}}}
	current, err := store.CreateExamSession(ctx, scope, actor.ID, input)
	if err != nil {
		t.Fatal(err)
	}
	check := func(snapshot ExamSession, status, want int) {
		t.Helper()
		body, err := json.Marshal(input)
		if err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequestWithContext(ctx, http.MethodPost, "/api/v1/exam-sessions", bytes.NewReader(body))
		r.Pattern = ExamSessionCommandRoute
		r.Header.Set("Idempotency-Key", input.CommandID)
		rec := httptest.NewRecorder()
		payload, err := json.Marshal(map[string]any{"exam_session": snapshot})
		if err != nil {
			t.Fatal(err)
		}
		ok := handler.AuthorizeSessionReplay(rec, r, status, payload)
		if ok != (want == 0) || (!ok && rec.Code != want) || bytes.Contains(rec.Body.Bytes(), []byte("former-class")) {
			t.Fatalf("status=%d allowed=%t error=%d expected=%d", status, ok, rec.Code, want)
		}
	}
	check(current, http.StatusCreated, 0)
	stale := cloneExamSession(current)
	stale.Exams[0].ClassIDs = []string{"former-class"}
	check(stale, http.StatusCreated, http.StatusForbidden)
	check(stale, http.StatusBadRequest, 0)
	current.ID = "different-session"
	check(current, http.StatusCreated, http.StatusConflict)
}
