package subjective

import (
	"errors"
	"testing"

	"edugrade-enterprise/services/api-gateway/internal/workerruntime"
)

func TestWorkerDomainGenerationAndSettlementShareReceipt(t *testing.T) {
	fixture := newWorkerServiceFixture(t, CreateRunInput{}, "")
	handler := NewHandler(fixture.store, NewMockLLMAdapter(), nil).WithWorkerRuntimeStore(fixture.runtime)
	execution := handler.workerExecutionService()
	settlement := handler.workerResultService()
	ctx := workerruntime.WithTaskCapability(t.Context(), fixture.task)

	stale := fixture.input
	stale.LeaseToken = "obsolete"
	if _, err := execution.Generate(ctx, stale); !errors.Is(err, ErrWorkerLeaseMismatch) {
		t.Fatalf("stale worker generation error = %v, want lease mismatch", err)
	}
	generated, err := execution.Generate(ctx, fixture.input)
	if err != nil {
		t.Fatal(err)
	}
	if generated.Result.TaskID != fixture.task.ID || generated.Result.LeaseToken != fixture.task.LeaseToken ||
		generated.Result.ResultSchemaVersion != "subjective-grade-v1" || generated.Result.Output.RequestID != fixture.run.RequestID {
		t.Fatalf("unexpected generated result identity: %#v", generated.Result)
	}
	if _, err := fixture.store.GetGradeByAdapterRequestID(ctx, workerServiceTenant, fixture.run.RequestID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("generation alone stored a grade: %v", err)
	}

	fingerprint, err := workerResultHash(generated.Result)
	if err != nil {
		t.Fatal(err)
	}
	completed, err := settlement.Apply(ctx, workerServiceTenant, "", fixture.run.ID, generated.Result)
	if err != nil || !completed.Applied || completed.Task.Status != workerruntime.StatusSucceeded ||
		completed.Run.Status != RunSucceeded || completed.Grade.ID == "" || completed.Grade.ID != completed.Run.GradeID {
		t.Fatalf("expected atomic settlement: %#v, %v", completed, err)
	}
	if actual, err := workerResultHash(generated.Result); err != nil || actual != fingerprint {
		t.Fatalf("settlement altered the original result fingerprint: %s; %v", actual, err)
	}
	replayed, err := settlement.Apply(ctx, workerServiceTenant, "", fixture.run.ID, generated.Result)
	if err != nil || replayed.Applied || replayed.Grade.ID != completed.Grade.ID || replayed.Task.ID != completed.Task.ID {
		t.Fatalf("expected original completion receipt: %#v, %v", replayed, err)
	}
}
