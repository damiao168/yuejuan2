package exportjob

import (
	"context"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/auth"
	"edugrade-enterprise/services/api-gateway/internal/safego"
	"edugrade-enterprise/services/api-gateway/internal/workerruntime"
)

func TestProcessorRendererPanicClosesAttemptWithoutPublishing(t *testing.T) {
	tasks, storage := &processorStore{}, &processorStorage{}
	processor, err := NewProcessor(tasks, storage, "private", t.TempDir(), func(_ context.Context, _ Job, output io.Writer) (int64, error) {
		if _, err := io.WriteString(output, "partial report"); err != nil {
			return 0, err
		}
		panic("synthetic private incident")
	})
	if err != nil {
		t.Fatal(err)
	}
	var reported int
	processor.WithPanicReporter(func(_ context.Context, name, stack string) {
		reported++
		if name != "export_render" || stack == "" || strings.Contains(stack, "synthetic private incident") {
			t.Errorf("unexpected panic report for %s", name)
		}
	})
	ran, err := processor.RunOnce(t.Context(), "worker")
	if !ran || !errors.Is(err, safego.ErrPanic) || reported != 1 || !tasks.failed || !tasks.retry || tasks.completed || storage.key != "" {
		t.Fatalf("panicked export ran=%v error=%v reports=%d store=%+v object=%q", ran, err, reported, tasks, storage.key)
	}
	checkEmptySpool(t, processor.tempDir)
}

type panicRenewStore struct{ executionStore }

func (panicRenewStore) Renew(context.Context, Lease, int) error {
	panic("synthetic lease failure")
}

func TestProcessorHeartbeatRecoversPanicAndReturnsToAttempt(t *testing.T) {
	var reported int
	processor := (&Processor{store: panicRenewStore{}}).WithPanicReporter(func(_ context.Context, name, stack string) {
		reported++
		if name != "export_heartbeat" || stack == "" || strings.Contains(stack, "synthetic lease failure") {
			t.Errorf("unexpected panic report for %s", name)
		}
	})
	ticks := make(chan time.Time, 1)
	ticks <- time.Time{}
	if err := processor.renewWhileStaging(t.Context(), Lease{}, ticks); !errors.Is(err, safego.ErrPanic) || reported != 1 {
		t.Fatalf("heartbeat err=%v reports=%d", err, reported)
	}
}

func TestProcessorPublishesCompleteLargeArtifact(t *testing.T) {
	const rows = 20_000
	cutoff := time.Date(2026, 11, 24, 4, 0, 0, 0, time.UTC)
	audits := syntheticAuditPages{dataRows: rows, cutoff: cutoff, text: strings.Repeat("a", 400)}
	storage := &processorStorage{}
	tasks := &processorStore{
		complete: func(artifact Artifact) {
			digest := sha256.Sum256([]byte(storage.content))
			if artifact.SizeBytes != int64(len(storage.content)) || artifact.SizeBytes <= 10<<20 || artifact.RowCount != rows ||
				artifact.SHA256 != hex.EncodeToString(digest[:]) || (Job{ID: "job", Owner: Owner{TenantID: "tenant"}, Kind: KindAudit}).ArtifactObjectKey(artifact.FileID) != storage.key {
				t.Fatal("metadata committed before the complete, correctly hashed object was uploaded")
			}
		},
	}
	processor, err := NewProcessor(tasks, storage, "private", t.TempDir(), func(ctx context.Context, job Job, output io.Writer) (int64, error) {
		if job.Kind != KindAudit || job.Owner.TenantID != "tenant" {
			t.Fatalf("wrong source selection: %#v", job)
		}
		return auth.WriteAuditCSV(ctx, audits, output, job.Owner.TenantID,
			auth.AuditFilter{ScopeMode: "school", SchoolIDs: []string{"school"}, CreatedTo: cutoff}, "marked", auth.MaxAsyncAuditRows)
	})
	if err != nil {
		t.Fatal(err)
	}
	if ran, err := processor.RunOnce(t.Context(), "worker"); err != nil || !ran {
		t.Fatalf("export ran=%v error=%v", ran, err)
	}
	if !tasks.renewed || !tasks.completed || tasks.failed || storage.removed ||
		storage.contentType != "text/csv; charset=utf-8" || storage.bucket != "private" {
		t.Fatalf("unexpected publication state: completion=%v failure=%v removed=%v", tasks.completed, tasks.failed, storage.removed)
	}
	reader := csv.NewReader(strings.NewReader(storage.content))
	if header, err := reader.Read(); err != nil || len(header) != 14 || header[13] != "watermark" {
		t.Fatalf("unexpected audit CSV header: %v %v", header, err)
	}
	for i := 1; i <= rows; i++ {
		row, err := reader.Read()
		if err != nil || row[0] != strconv.Itoa(i) || !strings.Contains(row[6], `"private_key":"[REDACTED]"`) ||
			row[8] != "'=1+1" || row[13] != "marked" {
			t.Fatalf("audit row %d lost order, scope, redaction or formula protection: %v", i, err)
		}
	}
	if _, err := reader.Read(); !errors.Is(err, io.EOF) {
		t.Fatalf("unexpected extra audit data: %v", err)
	}
	t.Logf("processed %d synthetic audit records and uploaded %d CSV bytes", rows, len(storage.content))
	checkEmptySpool(t, processor.tempDir)
}

func TestProcessorPublishesPrintArtifactWithPageCount(t *testing.T) {
	job := Job{ID: "print-job", Owner: Owner{TenantID: "tenant"}, Kind: KindPrintPackage, Status: workerruntime.StatusSucceeded}
	const payload = "%PDF-1.7\nsynthetic article\n%%EOF"
	storage := &processorStorage{}
	tasks := &processorStore{job: &job, complete: func(artifact Artifact) {
		job.Artifact = &artifact
	}}
	processor, err := NewProcessor(tasks, storage, "private", t.TempDir(), func(_ context.Context, input Job, output io.Writer) (int64, error) {
		if input.ID != job.ID || input.Kind != KindPrintPackage {
			t.Fatalf("wrong job supplied to PDF renderer: %#v", input)
		}
		_, err := io.WriteString(output, payload)
		return 5, err
	})
	if err != nil {
		t.Fatal(err)
	}
	if ran, err := processor.RunOnce(t.Context(), "worker"); !ran || err != nil || !tasks.completed || job.Artifact == nil {
		t.Fatalf("print export ran=%v, completed=%v, error=%v", ran, tasks.completed, err)
	}
	digest := sha256.Sum256([]byte(payload))
	if storage.key != job.ArtifactObjectKey(job.Artifact.FileID) || !strings.HasSuffix(storage.key, ".pdf") ||
		storage.contentType != "application/pdf" || storage.content != payload || job.Artifact.SHA256 != hex.EncodeToString(digest[:]) {
		t.Fatalf("unexpected stored PDF metadata: %#v, %#v", storage, job.Artifact)
	}
	receipt := job.Receipt("/authorized/download")
	if receipt.PageCount == nil || *receipt.PageCount != 5 || receipt.RowCount != nil || receipt.DownloadURL != "/authorized/download" {
		t.Fatalf("unexpected print receipt: %#v", receipt)
	}
	checkEmptySpool(t, processor.tempDir)
}

type syntheticAuditPages struct {
	dataRows int
	cutoff   time.Time
	text     string
}

func (s syntheticAuditPages) ListAudits(_ context.Context, tenant string, filter auth.AuditFilter) ([]auth.AuditRecord, error) {
	if tenant != "tenant" || filter.ScopeMode != "school" || len(filter.SchoolIDs) != 1 || filter.SchoolIDs[0] != "school" ||
		!filter.CreatedTo.Equal(s.cutoff) || filter.Limit != 200 || !filter.IncludeNext {
		return nil, errors.New("record selection lost its frozen scope or page size")
	}
	start := 0
	if filter.CursorID != "" {
		var err error
		start, err = strconv.Atoi(filter.CursorID)
		if err != nil || !filter.CursorCreatedAt.Equal(s.cutoff.Add(-time.Duration(start)*time.Second)) {
			return nil, errors.New("audit cursor did not match previous page")
		}
	}
	var result []auth.AuditRecord
	for i := start + 1; i <= s.dataRows && len(result) <= filter.Limit; i++ {
		result = append(result, auth.AuditRecord{ID: strconv.Itoa(i), TenantID: tenant, Reason: "=1+1",
			BeforeValue: map[string]any{"snapshot": s.text, "private_key": "synthetic-secret"},
			AfterValue:  map[string]any{"snapshot": s.text}, CreatedAt: s.cutoff.Add(-time.Duration(i) * time.Second)})
	}
	return result, nil
}

func TestProcessorKeepsPossibleCommittedArtifactAndCleansAbandonedAttempts(t *testing.T) {
	commitUnknown := errors.New("connection lost while committing")
	objectFailure := errors.New("storage connection lost")
	cases := []struct {
		name                                            string
		putErr, commitErr                               error
		limit                                           int64
		wantErr                                         error
		wantRemoved, wantFail, retry, cancelAfterUpload bool
	}{
		{name: "unknown commit preserves object", commitErr: commitUnknown, wantErr: commitUnknown},
		{name: "stale lease cleans object", commitErr: workerruntime.ErrLeaseExpired, wantErr: workerruntime.ErrLeaseExpired, wantRemoved: true},
		{name: "failed upload cleans attempt before retry", putErr: objectFailure, wantErr: objectFailure, wantRemoved: true, wantFail: true, retry: true},
		{name: "over limit fails without uploading or retry", limit: 3, wantErr: ErrArtifactTooLarge, wantFail: true},
		{name: "cancel before commit clears only this attempt", cancelAfterUpload: true, wantRemoved: true, wantErr: context.Canceled},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tasks := &processorStore{completeErr: tc.commitErr}
			storage := &processorStorage{putErr: tc.putErr}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if tc.cancelAfterUpload {
				storage.afterPut = cancel
			}
			p, err := NewProcessor(tasks, storage, "private", t.TempDir(), func(_ context.Context, _ Job, w io.Writer) (int64, error) {
				_, err := fmt.Fprintln(w, "title")
				return 1, err
			})
			if err != nil {
				t.Fatal(err)
			}
			if tc.limit > 0 {
				p.limit = tc.limit
			}
			if ran, err := p.RunOnce(ctx, "worker"); !ran || !errors.Is(err, tc.wantErr) {
				t.Fatalf("export ran=%v, got %v want %v", ran, err, tc.wantErr)
			}
			if storage.removed != tc.wantRemoved || tasks.failed != tc.wantFail || tasks.retry != tc.retry ||
				(tc.limit > 0 && storage.key != "") || (tc.cancelAfterUpload && tasks.completed) {
				t.Fatalf("unexpected cleanup or retry: removed=%v failed=%v retry=%v", storage.removed, tasks.failed, tasks.retry)
			}
			checkEmptySpool(t, p.tempDir)
		})
	}
}

type processorStore struct {
	renewed, completed, failed, retry bool
	complete                          func(Artifact)
	completeErr                       error
	job                               *Job
}

func (s *processorStore) Claim(context.Context, string, int) (*Lease, error) {
	if s.job != nil {
		return &Lease{Job: *s.job}, nil
	}
	return &Lease{Job: Job{ID: "job", Kind: KindAudit, Owner: Owner{TenantID: "tenant"}}}, nil
}

func (s *processorStore) Renew(context.Context, Lease, int) error {
	s.renewed = true
	return nil
}

func (s *processorStore) Complete(_ context.Context, _ Lease, artifact Artifact) error {
	s.completed = true
	if s.complete != nil {
		s.complete(artifact)
	}
	return s.completeErr
}

func (s *processorStore) Fail(_ context.Context, _ Lease, retry bool) error {
	s.failed, s.retry = true, retry
	return nil
}

type processorStorage struct {
	bucket, key, content, contentType string
	removed                           bool
	putErr                            error
	afterPut                          func()
}

func (s *processorStorage) Put(_ context.Context, bucket, key string, body io.Reader, size int64, contentType string) error {
	content, err := io.ReadAll(body)
	if err != nil || int64(len(content)) != size {
		return errors.New("object body size mismatch")
	}
	s.bucket, s.key, s.content, s.contentType = bucket, key, string(content), contentType
	if s.afterPut != nil {
		s.afterPut()
	}
	return s.putErr
}

func (s *processorStorage) Remove(_ context.Context, bucket, key string) error {
	s.removed = s.bucket == bucket && s.key == key
	return nil
}

func checkEmptySpool(t *testing.T, path string) {
	t.Helper()
	entries, err := os.ReadDir(path)
	if err != nil || len(entries) != 0 {
		t.Fatalf("export spool was not cleaned: %v %v", entries, err)
	}
}
