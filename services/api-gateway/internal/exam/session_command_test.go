package exam

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"edugrade-enterprise/services/api-gateway/internal/auth"
)

func TestExamSessionCommandRequestHashUsesClientCreationRules(t *testing.T) {
	const key = "synthetic-session-command"
	input := CreateSessionInput{
		SchoolID: "school", GradeID: "grade", Name: "Synthetic session", ExamType: "quiz",
		GradingMode: "human_review_required", PublishPolicy: "manual_after_confirmation", ClassIDs: []string{"class"},
		Subjects: []SessionSubjectInput{{Subject: "physics", TotalScore: 10, DurationMinutes: 30}},
	}
	for _, mode := range []string{"quick", "materials", "template"} {
		t.Run(mode, func(t *testing.T) {
			wire := input
			wire.Subjects = append([]SessionSubjectInput(nil), input.Subjects...)
			wire.CreationMode, wire.TemplateID = mode, "synthetic-template"
			wire.Subjects[0].Sections = []BlueprintSectionInput{{Title: "Synthetic section", QuestionType: "short_answer", QuestionCount: 1, ScorePerQuestion: 10}}
			body, err := json.Marshal(wire)
			if err != nil {
				t.Fatal(err)
			}
			if mode != "template" {
				wire.TemplateID = ""
				wire.Subjects[0].Sections = nil
			}
			want, err := examSessionCommandHash(wire)
			if err != nil {
				t.Fatal(err)
			}
			if got, err := ExamSessionCommandRequestHash(key, body); err != nil || got != want {
				t.Fatalf("business hash=%s want=%s err=%v", got, want, err)
			}
			wire.CommandID = "different-command-key"
			invalid, err := json.Marshal(wire)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := ExamSessionCommandRequestHash(key, invalid); err == nil {
				t.Fatal("another body command key was accepted")
			}
		})
	}
}

func TestExamSessionCommandReplayAndRecovery(t *testing.T) {
	store := NewMemoryStore()
	scope := auth.AccessScope{TenantID: "tenant", TenantWide: true}
	input := CreateSessionInput{SchoolID: "school", GradeID: "grade", Name: "期中", ExamType: "formal_exam", GradingMode: "ai_assisted", PublishPolicy: "after_admin_approval", CommandID: "command-1234", Subjects: []SessionSubjectInput{{Subject: "math", TotalScore: 100}}}
	first, err := store.CreateExamSession(context.Background(), scope, "user", input)
	if err != nil {
		t.Fatal(err)
	}
	second, err := store.CreateExamSession(context.Background(), scope, "user", input)
	if err != nil {
		t.Fatal(err)
	}
	if first.ID != second.ID || len(first.Exams) != len(second.Exams) || first.Exams[0].ID != second.Exams[0].ID {
		t.Fatalf("command replay created different resources: %#v %#v", first, second)
	}
	recovered, err := store.RecoverExamSessionCommand(context.Background(), scope, "user", input.CommandID)
	if err != nil || recovered.Status != "succeeded" || recovered.Session == nil || recovered.Session.ID != first.ID {
		t.Fatalf("recovery = %#v, %v", recovered, err)
	}
}

func TestExamSessionCommandRejectsChangedRequest(t *testing.T) {
	store := NewMemoryStore()
	scope := auth.AccessScope{TenantID: "tenant", TenantWide: true}
	input := CreateSessionInput{SchoolID: "school", GradeID: "grade", Name: "期中", ExamType: "formal_exam", GradingMode: "ai_assisted", PublishPolicy: "after_admin_approval", CommandID: "command-1234", Subjects: []SessionSubjectInput{{Subject: "math", TotalScore: 100}}}
	if _, err := store.CreateExamSession(context.Background(), scope, "user", input); err != nil {
		t.Fatal(err)
	}
	input.Name = "changed"
	if _, err := store.CreateExamSession(context.Background(), scope, "user", input); !errors.Is(err, ErrCommandConflict) {
		t.Fatalf("changed command error = %v", err)
	}
}

func TestExamSessionCommandReportsNotAccepted(t *testing.T) {
	store := NewMemoryStore()
	scope := auth.AccessScope{TenantID: "tenant", TenantWide: true}
	result, err := store.RecoverExamSessionCommand(context.Background(), scope, "user", "command-missing")
	if err != nil || result.Status != "not_accepted" || result.CommandID != "command-missing" {
		t.Fatalf("missing command recovery = %#v, %v", result, err)
	}
}
