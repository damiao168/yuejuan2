package server

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/binaryresourcehttp"
	"edugrade-enterprise/services/api-gateway/internal/files"
	"edugrade-enterprise/services/api-gateway/internal/goldpaper"
	"edugrade-enterprise/services/api-gateway/internal/logger"
)

func TestReviewImageAuditUnderSustainedReadLoadWithPostgresTestDatabase(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("EDUGRADE_E2E_DATABASE_URL"))
	if dsn == "" {
		t.Skip("EDUGRADE_E2E_DATABASE_URL is not set")
	}
	const samples = 20
	db := e2eOpenStory056Database(t, dsn)
	e2eActivatePostgresDemoUsers(t, db, []string{"tenant_admin", "grader"})
	objects := files.NewMemoryObjectStorage()
	router := e2ePostgresRouterWithObjects(db, objects)
	admin := e2eLoginWithTenant(t, router, "demo", "tenant_admin", "ChangeMe123!")
	suffix := time.Now().UTC().Format("20060102150405.000000000")
	f := e2eCreateStory056AcceptanceFixture(t, db, router, admin, suffix, 1+2*samples)
	graderID := e2eLookupUserID(t, db, "demo", "grader")
	e2eBindStory056ReviewActor(t, db, f, graderID)
	grader := e2eLoginWithTenant(t, router, "demo", "grader", "ChangeMe123!")
	e2eSeedStory056AcceptanceAnswersWithQuestionTypes(t, db, f, suffix, len(f.StudentIDs), []string{"single_choice"})

	// 固定一个任务供看图，其余同题任务只提交一次，避免同一任务行的竞争混入审计锁测量。
	ctx := t.Context()
	tasks := make([]string, 0, len(f.StudentIDs))
	var imageSegment string
	var crop []byte
	for _, student := range f.StudentIDs {
		var segment string
		var answer repairAnswer
		err := db.QueryRowContext(ctx, `
SELECT a.id::text, s.id::text, a.submission_page_id::text
FROM answer_segment a JOIN submission s ON s.tenant_id=a.tenant_id AND s.id=a.submission_id
WHERE a.tenant_id=$1 AND s.exam_id=$2 AND s.student_id=$3`, f.TenantID, f.ExamID, student).
			Scan(&segment, &answer.submission, &answer.page)
		if err != nil {
			t.Fatal(err)
		}
		if len(tasks) == 0 {
			imageSegment = segment
			if _, err := db.ExecContext(ctx, `UPDATE submission_page SET file_asset_id=$1 WHERE tenant_id=$2 AND id=$3`, f.PaperFileAssetID, f.TenantID, answer.page); err != nil {
				t.Fatal(err)
			}
			crop = e2eMaterializeSeedReferenceImage(t, ctx, reviewRepairRecoveryFixture{
				DB: db, Acceptance: f, Objects: objects,
			}, answer, f.QuestionIDs["single_choice"], goldpaper.PoolCalibration)
		}
		result := e2ePostJSON(t, router, http.MethodPost, "/api/v1/review-tasks", admin, story056JSON(t, map[string]any{
			"answer_segment_id": segment, "source": "manual_sample", "assigned_to": graderID,
		}), http.StatusCreated)
		tasks = append(tasks, e2eString(t, result["task"].(map[string]any), "id"))
	}

	logs := &concurrentBinaryReadLog{}
	server := httptest.NewServer(binaryresourcehttp.WithRoutineAccessLog(router, logger.New(logs, "error")))
	defer server.Close()
	client := server.Client()
	client.Timeout = 30 * time.Second
	loadCtx, stopLoad := context.WithTimeout(ctx, 90*time.Second)
	defer stopLoad()
	imagePath := server.URL + "/api/v1/review-tasks/" + tasks[0]
	common := server.URL + "/api/v1/review-tasks/"
	idle := submitReviewAuditLoadBatch(t, loadCtx, client, common, grader, tasks[1:1+samples])
	var loaded []time.Duration
	readIDs, readsDuringSubmit := runReviewAuditReaders(t, loadCtx, client, imagePath+"/segment-image", grader, crop, func() {
		loaded = submitReviewAuditLoadBatch(t, loadCtx, client, common, grader, tasks[1+samples:])
	})
	const originals = 5
	for attempt := range originals + 1 {
		token, want := admin, http.StatusOK
		if attempt == 0 {
			token, want = grader, http.StatusForbidden
		}
		status, _, _, err := reviewAuditLoadRequest(loadCtx, client, http.MethodGet, imagePath+"/original-image", token, "")
		if err != nil || status != want {
			t.Fatalf("original image status=%d, want %d, error=%v", status, want, err)
		}
	}
	// 客户端收到最后一个字节后，服务端仍可能在写传输审计。先排空服务，再核查日志和数据库。
	server.Close()
	for _, check := range []struct {
		action, actor string
		want          int
	}{
		{"segment.image_viewed", graderID, 0},
		{"review.human_grade_submitted", graderID, 2 * samples},
		{"file.downloaded", f.AdminID, originals},
	} {
		var total, sealed int
		err := db.QueryRowContext(ctx, `
SELECT count(*), count(*) FILTER (WHERE append_sequence IS NOT NULL AND record_hash IS NOT NULL)
FROM audit_log WHERE tenant_id=$1 AND action=$2 AND actor_id=$3`, f.TenantID, check.action, check.actor).Scan(&total, &sealed)
		if err != nil || total != check.want || sealed != check.want {
			t.Fatalf("action=%s rows=%d sealed=%d want=%d error=%v", check.action, total, sealed, check.want, err)
		}
	}
	assertReviewAuditReadEvents(t, &logs.data, readIDs, f.TenantID, graderID, imageSegment, len(crop))
	// 报告实际 P95 和请求量。空闲与带载都会经过同一连接池，环境抖动不适合作为 CI 的延迟断言。
	t.Logf("idle submissions=%d p95=%s; loaded submissions=%d p95=%s; readers=100 reads=%d during submissions=%d strong crops=0 strong originals=%d",
		len(idle), reviewAuditLoadP95(idle), len(loaded), reviewAuditLoadP95(loaded), len(readIDs), readsDuringSubmit, originals)
}

func submitReviewAuditLoadBatch(t *testing.T, ctx context.Context, client *http.Client, taskPath, token string, tasks []string) []time.Duration {
	t.Helper()
	const writers = 4
	durations := make([]time.Duration, len(tasks))
	var workers sync.WaitGroup
	for worker := range writers {
		workers.Go(func() {
			for index := worker; index < len(tasks); index += writers {
				started := time.Now()
				status, _, data, err := reviewAuditLoadRequest(ctx, client, http.MethodPost, taskPath+tasks[index]+"/submit", token,
					`{"score":0,"expected_revision":1,"rubric_selections":[]}`)
				durations[index] = time.Since(started)
				var response struct {
					QuestionGradeID string `json:"question_grade_id"`
				}
				if err != nil || status != http.StatusCreated || json.Unmarshal(data, &response) != nil || response.QuestionGradeID == "" {
					t.Errorf("submit %s status=%d error=%v body=%s", tasks[index], status, err, data)
					return
				}
			}
		})
	}
	workers.Wait()
	return durations
}

func runReviewAuditReaders(t *testing.T, ctx context.Context, client *http.Client, path, token string, crop []byte, submit func()) ([]string, int64) {
	t.Helper()
	const readers = 100
	ctx, cancel := context.WithCancel(ctx)
	var completed atomic.Int64
	first := make(chan struct{}, readers)
	stop := make(chan struct{})
	readIDs := make([][]string, readers)
	var workers sync.WaitGroup
	defer func() {
		cancel()
		workers.Wait()
	}()
	for index := range readers {
		workers.Go(func() {
			for initial := true; ; initial = false {
				select {
				case <-stop:
					return
				default:
				}
				status, id, data, err := reviewAuditLoadRequest(ctx, client, http.MethodGet, path, token, "")
				complete := err == nil && status == http.StatusOK && id != "" && bytes.Equal(data, crop)
				if complete {
					readIDs[index] = append(readIDs[index], id)
					completed.Add(1)
				} else if ctx.Err() == nil {
					t.Errorf("crop reader=%d status=%d request_id=%q size=%d error=%v", index, status, id, len(data), err)
				}
				if initial {
					first <- struct{}{}
				}
				if !complete {
					return
				}
			}
		})
	}
	// 读者完成第一轮后继续拉图，覆盖整组提交。结束时让已开始的传输正常返回。
	for range readers {
		select {
		case <-first:
		case <-ctx.Done():
			t.Fatalf("start concurrent crop readers: %v", ctx.Err())
		}
	}
	if t.Failed() {
		t.FailNow()
	}
	before := completed.Load()
	submit()
	during := completed.Load() - before
	close(stop)
	workers.Wait()
	if err := ctx.Err(); err != nil {
		t.Fatalf("complete concurrent crop reads: %v", err)
	}
	if during == 0 {
		t.Fatal("no completed crop requests during review submissions")
	}
	var ids []string
	for _, fromReader := range readIDs {
		ids = append(ids, fromReader...)
	}
	return ids, during
}

func reviewAuditLoadRequest(ctx context.Context, client *http.Client, method, path, token, body string) (int, string, []byte, error) {
	req, err := http.NewRequestWithContext(ctx, method, path, strings.NewReader(body))
	if err != nil {
		return 0, "", nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	response, err := client.Do(req)
	if err != nil {
		return 0, "", nil, err
	}
	defer response.Body.Close()
	data, err := io.ReadAll(response.Body)
	return response.StatusCode, response.Header.Get("X-Request-ID"), data, err
}

func assertReviewAuditReadEvents(t *testing.T, logs io.Reader, reads []string, tenant, actor, segment string, size int) {
	t.Helper()
	pending := make(map[string]struct{}, len(reads))
	for _, id := range reads {
		pending[id] = struct{}{}
	}
	if len(pending) != len(reads) {
		t.Fatal("crop responses did not have distinct request IDs")
	}
	scanner := bufio.NewScanner(logs)
	for scanner.Scan() {
		var event struct {
			Event      string `json:"event"`
			Tenant     string `json:"tenant_id"`
			Actor      string `json:"actor_id"`
			Action     string `json:"action"`
			TargetType string `json:"target_type"`
			Target     string `json:"target_id"`
			Request    string `json:"request_id"`
			Bytes      int    `json:"bytes_sent"`
		}
		if err := json.Unmarshal(scanner.Bytes(), &event); err != nil {
			t.Fatal(err)
		}
		if _, ok := pending[event.Request]; event.Event != "binary_resource_access" || !ok || event.Tenant != tenant ||
			event.Actor != actor || event.Action != "segment.image_viewed" || event.TargetType != "answer_segment" || event.Target != segment || event.Bytes != size {
			t.Fatalf("unexpected or duplicate read event: %+v", event)
		}
		delete(pending, event.Request)
	}
	if err := scanner.Err(); err != nil || len(pending) != 0 {
		t.Fatalf("missing %d read events, scanner error %v", len(pending), err)
	}
}

func reviewAuditLoadP95(samples []time.Duration) time.Duration {
	slices.Sort(samples)
	return samples[(95*len(samples)+99)/100-1]
}
