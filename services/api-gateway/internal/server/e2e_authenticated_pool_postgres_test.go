package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"
	"time"
)

func TestGatewayPoolWithFiftyAuthenticatedReadsWithPostgresTestDatabase(t *testing.T) {
	db, router, _, fixture, answers, _ := repairFixture(t)
	e2eActivatePostgresDemoUsers(t, db, []string{"school_admin"})
	e2eBindPostgresSchoolAdmin(t, db, "school_admin", fixture.SchoolID)
	token := e2eLoginWithTenant(t, router, "demo", "school_admin", "ChangeMe123!")
	path := "/api/v1/exams/" + fixture.ExamID + "/grades"
	e2eGetJSON(t, router, path, token, http.StatusOK)
	gateway := httptest.NewServer(router)
	defer gateway.Close()

	const readers = 50
	for round, limits := range []struct{ open, idle int }{{10, 5}, {20, 8}, {40, 15}, {40, 15}, {20, 8}, {10, 5}} {
		// 每轮清掉空闲连接，重新建立首条连接。改变顺序复测，避免只拿新旧各一次受缓存影响的样本。
		db.SetMaxIdleConns(0)
		db.SetMaxOpenConns(limits.open)
		db.SetMaxIdleConns(limits.idle)
		if err := db.PingContext(t.Context()); err != nil {
			t.Fatal(err)
		}
		// 第一波建立实际业务连接，第二波复用池中保留的连接，分别记录。
		for _, condition := range []string{"cold", "warm"} {
			sample := measureAuthenticatedGradeReads(t, gateway.Client(), gateway.URL+path, token, len(answers), readers, db.Stats)
			t.Logf("round=%d condition=%s max_open=%d max_idle=%d readers=%d p95=%s db_waits=%d db_wait_duration=%s",
				round+1, condition, limits.open, limits.idle, readers, sample.p95, sample.waits, sample.waitDuration)
		}
	}
}

type authenticatedPoolSample struct {
	p95, waitDuration time.Duration
	waits             int64
}

func measureAuthenticatedGradeReads(t *testing.T, client *http.Client, url, token string, wantGrades, readers int,
	stats func() sql.DBStats) authenticatedPoolSample {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	start := make(chan struct{})
	times := make([]time.Duration, readers)
	var clients sync.WaitGroup
	for i := range readers {
		clients.Go(func() {
			<-start
			started := time.Now()
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
			if err != nil {
				t.Error(err)
				return
			}
			req.Header.Set("Authorization", "Bearer "+token)
			resp, err := client.Do(req)
			if err != nil {
				t.Errorf("authenticated read %d: %v", i+1, err)
				return
			}
			defer resp.Body.Close()
			var result struct {
				Grades []json.RawMessage `json:"grades"`
			}
			decodeErr := json.NewDecoder(resp.Body).Decode(&result)
			times[i] = time.Since(started)
			if resp.StatusCode != http.StatusOK || decodeErr != nil || len(result.Grades) != wantGrades {
				t.Errorf("authenticated read %d: status=%d count=%d want=%d err=%v", i+1, resp.StatusCode, len(result.Grades), wantGrades, decodeErr)
			}
		})
	}
	before := stats()
	close(start)
	clients.Wait()
	after := stats()
	if t.Failed() {
		t.FailNow()
	}
	slices.Sort(times)
	return authenticatedPoolSample{p95: times[(len(times)*95+99)/100-1],
		waits: after.WaitCount - before.WaitCount, waitDuration: after.WaitDuration - before.WaitDuration}
}
