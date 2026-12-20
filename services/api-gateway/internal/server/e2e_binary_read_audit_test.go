package server

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/binaryresourcehttp"
	"edugrade-enterprise/services/api-gateway/internal/goldpaper"
	"edugrade-enterprise/services/api-gateway/internal/logger"
)

func TestRoutineReviewImagesDoNotAppendStrongAuditsWithPostgresTestDatabase(t *testing.T) {
	db, router, adminToken, fixture, answers, objects := repairFixture(t)
	graderID := e2eLookupUserID(t, db, "demo", "grader")
	e2eBindStory056ReviewActor(t, db, fixture, graderID)
	graderToken := e2eLoginWithTenant(t, router, "demo", "grader", "ChangeMe123!")
	question := fixture.QuestionIDs["single_choice"]
	crop := e2eMaterializeSeedReferenceImage(t, t.Context(), reviewRepairRecoveryFixture{
		DB: db, Acceptance: fixture, Objects: objects,
	}, answers[0], question, goldpaper.PoolCalibration)
	taskIDs := make([]string, 0, len(answers))
	for _, answer := range answers {
		var segmentID string
		err := db.QueryRow(`SELECT id::text FROM answer_segment WHERE tenant_id=$1 AND submission_id=$2 AND question_id=$3`,
			fixture.TenantID, answer.submission, question).Scan(&segmentID)
		if err != nil {
			t.Fatal(err)
		}
		response := e2ePostJSON(t, router, http.MethodPost, "/api/v1/review-tasks", adminToken, story056JSON(t, map[string]any{
			"answer_segment_id": segmentID, "source": "manual_sample", "assigned_to": graderID,
		}), http.StatusCreated)
		taskIDs = append(taskIDs, e2eString(t, response["task"].(map[string]any), "id"))
	}

	imagePath := "/api/v1/review-tasks/" + taskIDs[0] + "/segment-image"
	countSealed := func(action, actor string) int {
		t.Helper()
		var n, sealed int
		err := db.QueryRow(`
SELECT count(*), count(*) FILTER (WHERE append_sequence IS NOT NULL AND record_hash IS NOT NULL)
FROM audit_log WHERE tenant_id=$1 AND action=$2 AND actor_id=$3
`, fixture.TenantID, action, actor).Scan(&n, &sealed)
		if err != nil {
			t.Fatal(err)
		}
		if n != sealed {
			t.Fatalf("%s has %d rows but %d seal records", action, n, sealed)
		}
		return n
	}
	e2eAssertSeedReferenceImageResponse(t, router, imagePath, graderToken, http.StatusOK, crop)
	if count := countSealed("segment.image_viewed", graderID); count != 1 {
		t.Fatalf("default grader image seals=%d, want 1", count)
	}

	// 同时访问已分派的切图和提交另一任务，避免两个操作争抢同一任务行。
	// 真实 PostgreSQL 留下的封链事件可区分业务写入和只读访问。
	logs := &concurrentBinaryReadLog{}
	routine := binaryresourcehttp.WithRoutineAccessLog(router, logger.New(logs, "error"))
	var reads sync.WaitGroup
	start := make(chan struct{})
	const readers = 100
	for range readers {
		reads.Go(func() {
			<-start
			request := httptest.NewRequestWithContext(t.Context(), http.MethodGet, imagePath, nil)
			request.Header.Set("Authorization", "Bearer "+graderToken)
			response := httptest.NewRecorder()
			routine.ServeHTTP(response, request)
			if response.Code != http.StatusOK || !bytes.Equal(response.Body.Bytes(), crop) {
				t.Errorf("concurrent crop status=%d, bytes=%d", response.Code, response.Body.Len())
			}
		})
	}
	close(start)
	defer reads.Wait()
	began := time.Now()
	result := e2ePostJSON(t, routine, http.MethodPost, "/api/v1/review-tasks/"+taskIDs[1]+"/submit", graderToken,
		`{"score":0,"expected_revision":1,"rubric_selections":[]}`, http.StatusCreated)
	submitDuration := time.Since(began)
	reads.Wait()
	if result["question_grade_id"] == nil || countSealed("segment.image_viewed", graderID) != 1 {
		t.Fatalf("concurrent submission or crop audit route changed: %v", result)
	}
	if n := countSealed("review.human_grade_submitted", graderID); n != 1 {
		t.Fatalf("submitted grade seals=%d, want 1", n)
	}

	e2eAssertSeedReferenceImageResponse(t, routine, imagePath, adminToken, http.StatusOK, crop)
	if n := countSealed("segment.image_viewed", fixture.AdminID); n != 1 {
		t.Fatalf("administrator crop seals=%d, want 1", n)
	}
	const originalRequests = 5
	originalPath := "/api/v1/review-tasks/" + taskIDs[0] + "/original-image"
	e2eExpectStatus(t, routine, http.MethodGet, originalPath, graderToken, "", http.StatusForbidden)
	for range originalRequests {
		e2eExpectStatus(t, routine, http.MethodGet, originalPath, adminToken, "", http.StatusOK)
	}
	if n := countSealed("file.downloaded", fixture.AdminID); n != originalRequests {
		t.Fatalf("administrator original seals=%d, want %d", n, originalRequests)
	}
	accessEvents := bytes.Count(logs.data.Bytes(), []byte(`"event":"binary_resource_access"`))
	if accessEvents != readers {
		t.Fatalf("access events=%d, want %d complete routine reads", accessEvents, readers)
	}
	t.Logf("routine crops=%d, strong crop writes=0, access events=%d, concurrent submit=%s, strong administrator originals=%d",
		readers, accessEvents, submitDuration, originalRequests)
}

type concurrentBinaryReadLog struct {
	mu   sync.Mutex
	data bytes.Buffer
}

func (l *concurrentBinaryReadLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.data.Write(p)
}
