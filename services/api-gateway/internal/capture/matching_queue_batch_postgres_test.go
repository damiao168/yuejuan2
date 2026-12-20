package capture

import "testing"

func TestPostgresCaptureMatchingQueueReadsAllSelectedPagesInOneQuery(t *testing.T) {
	f := newCaptureIdentityFixture(t)
	batch, file := f.batchAndFile(t)
	otherBatch, otherFile := f.batchAndFile(t)
	expected := make(map[string][]string)
	for index := range 32 {
		submission := f.submission(t, "", 2)
		firstNumber := index*3 + 1
		last := f.page(t, batch, file, submission, firstNumber+1)
		first := f.page(t, batch, file, submission, firstNumber)
		expected[submission] = []string{first, last}
		// 同一答卷在另一批次的页不能混入当前批次。
		f.page(t, otherBatch, otherFile, submission, firstNumber+2)
	}
	store, trace := traceCaptureMoveStatements(t, f)
	store.db.SetMaxOpenConns(1)
	queue, err := store.GetMatchingQueue(f.ctx, f.tenant, batch)
	if err != nil || len(queue.Submissions) != len(expected) {
		t.Fatalf("unexpected queue for selected batch: items=%d error=%v", len(queue.Submissions), err)
	}
	for _, submission := range queue.Submissions {
		want := expected[submission.ID]
		if len(want) != 2 || len(submission.Pages) != 2 || submission.Pages[0].ID != want[0] || submission.Pages[1].ID != want[1] {
			t.Fatalf("submission %s contains unexpected or unordered pages: %+v", submission.ID, submission.Pages)
		}
	}
	if trace.statements != 4 {
		t.Fatalf("matching queue used %d client SQL statements, want 4", trace.statements)
	}
	t.Logf("matching queue for %d submissions used %d SQL statements", len(expected), trace.statements)
}
