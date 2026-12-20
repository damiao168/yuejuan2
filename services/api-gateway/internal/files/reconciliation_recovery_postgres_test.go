package files_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/files"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
)

func TestReconciliationRestoresVerifiedUploadsToOrdinaryReadAndRetry(t *testing.T) {
	dsn := os.Getenv("YUEJUAN_BINDING_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("isolated PostgreSQL test DSN required")
	}
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	admin := stdlib.OpenDB(*cfg)
	defer admin.Close()
	schema := "file_recovery_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	if _, err = admin.Exec("CREATE SCHEMA " + schema); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if _, err := admin.Exec("DROP SCHEMA " + schema + " CASCADE"); err != nil {
			t.Error(err)
		}
	}()
	cfg.RuntimeParams["search_path"] = schema + ",public"
	db := stdlib.OpenDB(*cfg)
	defer db.Close()
	db.SetMaxOpenConns(1)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	for _, table := range []string{"file_asset", "file_reconciliation_run", "file_reconciliation_finding", "submission", "question_bank_item_asset", "question_bank_item_version", "question_bank_item"} {
		if _, err = db.ExecContext(ctx, "CREATE TABLE "+table+" (LIKE public."+table+" INCLUDING ALL)"); err != nil {
			t.Fatal(err)
		}
	}
	t.Run("scheduled report blocks concurrent repair until cancellation completes", func(t *testing.T) {
		competitor := stdlib.OpenDB(*cfg)
		defer competitor.Close()
		assertReconciliationLock(t, ctx, db, competitor)
	})
	t.Run("terminated repair leaves partial findings for its successor", func(t *testing.T) {
		competitor := stdlib.OpenDB(*cfg)
		defer competitor.Close()
		assertReconciliationTakeover(t, ctx, db, competitor)
	})
	store, objects := files.NewPostgresStore(db), files.NewMemoryObjectStorage()
	authStore := authStoreWithPermissions(t, []string{"file:manage"})
	router := testRouter(authStore, store, objects)
	token := login(t, router)
	tenant, actor := "00000000-0000-0000-0000-000000000002", "00000000-0000-0000-0000-000000000201"
	for _, lifecycle := range []string{files.LifecyclePendingUpload, files.LifecycleUploadFailed, files.LifecycleOrphanRecovered, "wrong_hash", "wrong_size"} {
		t.Run(lifecycle, func(t *testing.T) {
			body := []byte("%PDF-1.4\nsynthetic " + lifecycle + "\n")
			digest := sha256.Sum256(body)
			asset, err := store.CreatePending(ctx, files.CreateAssetInput{TenantID: tenant, UploadedBy: actor,
				OwnerType: "import", OriginalName: lifecycle + ".pdf", ContentType: "application/pdf",
				SizeBytes: int64(len(body)), HashSHA256: hex.EncodeToString(digest[:]), StorageBucket: "test-files",
				StorageKey: "tenant/" + tenant + "/" + lifecycle + ".pdf", Visibility: "private"})
			if err != nil {
				t.Fatal(err)
			}
			storedBody := body
			if lifecycle == "wrong_hash" {
				storedBody = bytes.Repeat([]byte{'x'}, len(body))
			} else if lifecycle == "wrong_size" {
				storedBody = append(append([]byte{}, body...), 'x')
			}
			if err = objects.Put(ctx, asset.StorageBucket, asset.StorageKey, bytes.NewReader(storedBody), int64(len(storedBody)), asset.ContentType); err != nil {
				t.Fatal(err)
			}
			if lifecycle == files.LifecycleUploadFailed {
				asset, err = store.MarkUploadFailed(ctx, tenant, asset.ID, asset.Revision, "synthetic_activation_failure")
			} else if lifecycle == files.LifecycleOrphanRecovered {
				_, err = db.ExecContext(ctx, `UPDATE file_asset SET lifecycle_status='orphan_recovered',revision=revision+1 WHERE id=$1`, asset.ID)
			} else if lifecycle == files.LifecyclePendingUpload {
				// 模拟上传对象已落盘但激活 CAS 失败，元数据继续处于 pending。
				if _, activationErr := store.Activate(ctx, tenant, asset.ID, asset.Revision+1); !errors.Is(activationErr, files.ErrConflict) {
					t.Fatalf("activation failure control: %v", activationErr)
				}
			}
			if err != nil {
				t.Fatal(err)
			}
			if _, err = store.Get(ctx, tenant, asset.ID); !errors.Is(err, files.ErrNotFound) {
				t.Fatalf("unverified asset became readable: %v", err)
			}
			reconciler := files.NewReconciler(db, objects)
			if _, err = reconciler.Run(ctx, files.ReconciliationOptions{Bucket: "test-files"}); err != nil {
				t.Fatal(err)
			}
			if _, err = store.Get(ctx, tenant, asset.ID); !errors.Is(err, files.ErrNotFound) {
				t.Fatalf("report mode changed availability: %v", err)
			}
			if _, err = reconciler.Run(ctx, files.ReconciliationOptions{Bucket: "test-files", Repair: true}); err != nil {
				t.Fatal(err)
			}
			if strings.HasPrefix(lifecycle, "wrong_") {
				if _, err = store.Get(ctx, tenant, asset.ID); !errors.Is(err, files.ErrNotFound) {
					t.Fatalf("mismatch became readable: %v", err)
				}
				return
			}
			restored, err := store.Get(ctx, tenant, asset.ID)
			if err != nil || restored.Lifecycle != files.LifecycleActive || restored.ID != asset.ID || restored.StorageKey != asset.StorageKey {
				t.Fatalf("recovered identity=%+v err=%v", restored, err)
			}
			for _, suffix := range []string{"", "/download"} {
				recorder := httptest.NewRecorder()
				router.ServeHTTP(recorder, authedRequest(http.MethodGet, "/api/v1/files/"+asset.ID+suffix, nil, token))
				if recorder.Code != http.StatusOK || (suffix != "" && !bytes.Equal(recorder.Body.Bytes(), body)) {
					t.Fatalf("read%s: status=%d body=%s", suffix, recorder.Code, recorder.Body.String())
				}
			}
			// 正常重传已恢复的导入材料会复用原资产，不能再次走无法续接的 CreatePending。
			multipartBody, contentType := multipartUploadBody(t, asset.OriginalName, asset.ContentType, body, map[string]string{"owner_type": "import"})
			req := authedRequest(http.MethodPost, "/api/v1/files", multipartBody, token)
			req.Header.Set("Content-Type", contentType)
			recorder := httptest.NewRecorder()
			router.ServeHTTP(recorder, req)
			var response struct {
				File files.FileResponse `json:"file"`
			}
			if err = json.Unmarshal(recorder.Body.Bytes(), &response); err != nil || recorder.Code != http.StatusOK || response.File.ID != asset.ID {
				t.Fatalf("retry: status=%d body=%s err=%v", recorder.Code, recorder.Body.String(), err)
			}
		})
	}
}

type blockedReconciliationList struct {
	files.ReconciliationObjectStorage
	started chan struct{}
}

func (b blockedReconciliationList) List(ctx context.Context, _ string, _ string, _ int) ([]files.ObjectInfo, error) {
	close(b.started)
	<-ctx.Done()
	return nil, ctx.Err()
}

func assertReconciliationLock(t *testing.T, ctx context.Context, primary, secondary *sql.DB) {
	t.Helper()
	objects := files.NewMemoryObjectStorage()
	blocked := blockedReconciliationList{ReconciliationObjectStorage: objects, started: make(chan struct{})}
	first := files.NewReconciler(primary, blocked)
	second := files.NewReconciler(secondary, objects)
	reportCtx, stopReport := context.WithCancel(ctx)
	defer stopReport()
	type result struct {
		run files.ReconciliationRun
		err error
	}
	done := make(chan result, 1)
	// 在对象列表阶段暂停，确保报告记录已提交且巡检仍占有数据库会话锁。
	go func() {
		run, err := first.Run(reportCtx, files.ReconciliationOptions{Bucket: "test-files"})
		done <- result{run, err}
	}()
	select {
	case <-blocked.started:
	case early := <-done:
		t.Fatalf("report did not reach storage with a one-connection pool: %+v", early)
	case <-ctx.Done():
		t.Fatalf("waiting for report to reach storage: %v", ctx.Err())
	}
	repairOptions := files.ReconciliationOptions{Bucket: "test-files", Repair: true}
	if run, err := second.Run(ctx, repairOptions); !errors.Is(err, files.ErrReconciliationBusy) || run.ID != "" {
		t.Fatalf("concurrent repair should not create a run: run=%+v err=%v", run, err)
	}
	pending, _, err := second.LatestReconciliation(ctx)
	if err != nil || pending.Mode != "report" || pending.Status != "running" {
		t.Fatalf("current report: run=%+v err=%v", pending, err)
	}
	stopReport()
	select {
	case finished := <-done:
		if !errors.Is(finished.err, context.Canceled) || finished.run.ID != pending.ID || finished.run.Status != "failed" {
			t.Fatalf("canceled report: %+v", finished)
		}
	case <-ctx.Done():
		t.Fatalf("waiting for cancellation cleanup: %v", ctx.Err())
	}
	failed, _, err := second.LatestReconciliation(ctx)
	if err != nil || failed.ID != pending.ID || failed.Status != "failed" || failed.CompletedAt == nil {
		t.Fatalf("persisted canceled report: run=%+v err=%v", failed, err)
	}
	retry, err := second.Run(ctx, repairOptions)
	if err != nil || retry.ID == "" || retry.ID == pending.ID || retry.Mode != "repair" || retry.Status != "completed" {
		t.Fatalf("repair after cancellation: run=%+v err=%v", retry, err)
	}
}

func assertReconciliationTakeover(t *testing.T, ctx context.Context, primary, secondary *sql.DB) {
	t.Helper()
	const tenant, actor = "00000000-0000-0000-0000-000000000002", "00000000-0000-0000-0000-000000000201"
	store := files.NewPostgresStore(primary)
	body := []byte("synthetic missing object")
	digest := sha256.Sum256(body)
	asset, err := store.CreatePending(ctx, files.CreateAssetInput{
		TenantID: tenant, UploadedBy: actor, OwnerType: "generic", OriginalName: "abandoned.pdf",
		ContentType: "application/pdf", SizeBytes: int64(len(body)), HashSHA256: hex.EncodeToString(digest[:]),
		StorageBucket: "test-files", StorageKey: "tenant/" + tenant + "/abandoned.pdf", Visibility: "private",
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if _, err := secondary.ExecContext(ctx, `DELETE FROM file_asset WHERE id=$1::uuid`, asset.ID); err != nil {
			t.Error(err)
		}
	}()
	if _, err := store.Activate(ctx, tenant, asset.ID, asset.Revision); err != nil {
		t.Fatal(err)
	}

	// 池只有一个连接。暂停在对象列表时，修复及对应发现已经提交，结束该会话会释放锁但无法执行收尾。
	var ownerPID int32
	if err := primary.QueryRowContext(ctx, `SELECT pg_backend_pid()`).Scan(&ownerPID); err != nil {
		t.Fatal(err)
	}
	objects := files.NewMemoryObjectStorage()
	blocked := blockedReconciliationList{ReconciliationObjectStorage: objects, started: make(chan struct{})}
	first, second := files.NewReconciler(primary, blocked), files.NewReconciler(secondary, objects)
	repairCtx, stopRepair := context.WithCancel(ctx)
	defer stopRepair()
	done := make(chan error, 1)
	go func() {
		_, err := first.Run(repairCtx, files.ReconciliationOptions{Bucket: "test-files", Repair: true})
		done <- err
	}()
	select {
	case <-blocked.started:
	case err := <-done:
		t.Fatalf("repair ended before termination: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	running, findings, err := second.LatestReconciliation(ctx)
	if err != nil || running.Mode != "repair" || running.Status != "running" ||
		len(findings) != 1 || !findings[0].Repaired || findings[0].Code != "object_missing" {
		t.Fatalf("running repair: run=%+v findings=%+v err=%v", running, findings, err)
	}
	var terminated bool
	if err := secondary.QueryRowContext(ctx, `SELECT pg_terminate_backend($1,5000)`, ownerPID).Scan(&terminated); err != nil || !terminated {
		t.Fatalf("terminate reconciliation backend: terminated=%v err=%v", terminated, err)
	}
	// 旧进程尚未退出列表请求。另一副本已能接管数据库，并按独立的报告模式完成。
	report, err := second.Run(ctx, files.ReconciliationOptions{Bucket: "test-files"})
	if err != nil || report.ID == "" || report.ID == running.ID || report.Mode != "report" || report.Status != "completed" || report.RepairedCount != 0 {
		t.Fatalf("report takeover: run=%+v err=%v", report, err)
	}
	stopRepair()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("terminated repair should exit: %v", err)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}

	var status, mode, detail string
	var completed, preserved bool
	var findingCount, repairedCount int
	err = secondary.QueryRowContext(ctx, `
SELECT prior.status,prior.mode,prior.completed_at IS NOT NULL,prior.error_detail,prior.finding_count,prior.repaired_count,
       EXISTS(SELECT 1 FROM file_reconciliation_finding WHERE id=$2::uuid AND run_id=prior.id AND repaired)
FROM file_reconciliation_run AS prior WHERE prior.id=$1::uuid`, running.ID, findings[0].ID).
		Scan(&status, &mode, &completed, &detail, &findingCount, &repairedCount, &preserved)
	if err != nil || status != "failed" || mode != "repair" || !completed || detail != "reconciliation session ended before completion" ||
		findingCount != 1 || repairedCount != 1 || !preserved {
		t.Fatalf("interrupted repair: status=%s mode=%s completed=%v detail=%q findings=%d repaired=%d preserved=%v err=%v",
			status, mode, completed, detail, findingCount, repairedCount, preserved, err)
	}
	latest, _, err := second.LatestReconciliation(ctx)
	if err != nil || latest.ID != report.ID || latest.Mode != "report" || latest.Status != "completed" ||
		latest.CompletedAt == nil || latest.RepairedCount != 0 {
		t.Fatalf("persisted successor report: run=%+v err=%v", latest, err)
	}
}
