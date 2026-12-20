package grading

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/safego"
	"edugrade-enterprise/services/api-gateway/internal/workerruntime"
)

func TestScoringCoordinatorCancellationErrorCallbackPanicKeepsPolling(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		database, err := sql.Open("pgx", "postgres://localhost/postgres")
		if err != nil {
			t.Fatal(err)
		}
		if err := database.Close(); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		reports := make(chan string, 2)
		coordinator := (&ScoringCoordinator{store: NewPostgresStore(database)}).
			WithPanicReporter(func(_ context.Context, name, _ string) {
				select {
				case reports <- name:
				default:
				}
			})
		done := make(chan struct{})
		go func() {
			defer close(done)
			coordinator.Run(ctx, func(err error) {
				// 主循环缺少模型执行器而返回无效输入。仅注入取消轮询的报错故障。
				if !errors.Is(err, ErrInvalidInput) {
					panic("synthetic scoring cancellation report")
				}
			})
		}()
		for range 2 {
			select {
			case name := <-reports:
				if name != "scoring_coordinator" {
					t.Fatalf("panic reported under %q", name)
				}
			case <-done:
				t.Fatal("scoring loop exited before retrying cancellation polling")
			case <-time.After(3 * time.Second):
				t.Fatal("cancellation polling did not report the panic and retry")
			}
		}
		cancel()
		<-done
	})
}

func TestScoringObservationKeepsUnresolvedSharedMemberIndependent(t *testing.T) {
	input := ScoringObservationInput{InputVersionID: "input", Members: []ObservationMember{{SegmentID: "s12", QuestionID: "q12"}, {SegmentID: "s13", QuestionID: "q13"}}}
	raw := json.RawMessage(`{"input_version_id":"input","observations":[{"id":"o12","question_id":"q12"}],"members":[{"answer_segment_id":"s12","question_id":"q12","presence":"present","answer":{"type":"latex","value":"-1/2"},"association":"matched","confidence":0.98,"evidence_ids":["o12"]}]}`)
	members, err := validateScoringObservation(raw, input)
	if err != nil {
		t.Fatal(err)
	}
	if members["s12"].Answer.Value != "-1/2" || members["s13"].Presence != "uncertain" || members["s13"].Answer != nil {
		t.Fatalf("shared members leaked: %#v", members)
	}
}

func TestScoringObservationRejectsDifferentInputAndFabricatedBlank(t *testing.T) {
	input := ScoringObservationInput{InputVersionID: "input", Members: []ObservationMember{{SegmentID: "s", QuestionID: "q"}}}
	cases := []struct {
		raw  string
		want error
	}{
		{`{"input_version_id":"old","members":[]}`, ErrRevisionConflict},
		{`{"input_version_id":"input","members":[{"answer_segment_id":"s","question_id":"other","presence":"uncertain","association":"unresolved"}]}`, ErrInvalidInput},
		{`{"input_version_id":"input","members":[{"answer_segment_id":"s","question_id":"q","presence":"blank","association":"matched","confidence":0.98,"evidence_ids":[]}]}`, ErrInvalidInput},
		{`{"input_version_id":"input","members":[{"answer_segment_id":"s","question_id":"q","presence":"blank","answer":{"type":"text","value":"answer key"},"association":"matched","confidence":0.98,"evidence_ids":["o"]}]}`, ErrInvalidInput},
	}
	for _, item := range cases {
		if _, err := validateScoringObservation(json.RawMessage(item.raw), input); !errors.Is(err, item.want) {
			t.Fatalf("raw=%s got=%v want=%v", item.raw, err, item.want)
		}
	}
}

func TestScoringObservationKeepsUnansweredSubpartWithoutRejectingWholeQuestion(t *testing.T) {
	input := ScoringObservationInput{InputVersionID: "input", Members: []ObservationMember{{SegmentID: "s", QuestionID: "q"}}}
	for _, test := range []struct {
		parts string
		valid bool
	}{{`["first step","","third step"]`, true}, {`[""," ",""]`, false}} {
		raw := json.RawMessage(`{"input_version_id":"input","observations":[{"id":"o","question_id":"q"}],"members":[{"answer_segment_id":"s","question_id":"q","presence":"present","answer":{"type":"parts","value":"","parts":` + test.parts + `},"association":"matched","confidence":0.98,"evidence_ids":["o"]}]}`)
		members, err := validateScoringObservation(raw, input)
		if !test.valid {
			if !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("all empty subparts accepted: %v", err)
			}
			continue
		}
		if err != nil || len(members["s"].Answer.Parts) != 3 || members["s"].Answer.Parts[1] != "" {
			t.Fatalf("unanswered subpart lost: %#v err=%v", members, err)
		}
	}
}

func TestScoringObservationPanicRequiresHumanReview(t *testing.T) {
	code, retryable := scoringExecutionFailure(safego.ErrPanic)
	if code != "observation_execution_failed" || retryable {
		t.Fatalf("panic must block automatic repeat of observation: code=%q retryable=%v", code, retryable)
	}
}

type scoringHeartbeatFailureStore struct {
	workerruntime.Store
	failure error
}

func (s scoringHeartbeatFailureStore) Heartbeat(context.Context, string, string, workerruntime.HeartbeatInput) (workerruntime.Task, error) {
	if s.failure != nil {
		return workerruntime.Task{}, s.failure
	}
	panic("injected scoring heartbeat failure")
}

type heartbeatCancelledScoringImages struct{ resultErr error }

func (s heartbeatCancelledScoringImages) Observe(ctx context.Context, _ string, _ ScoringObservationInput) (json.RawMessage, error) {
	<-ctx.Done()
	return nil, s.resultErr
}

func (heartbeatCancelledScoringImages) Schedule(context.Context, string, string, ScoringAIInput) (string, string, error) {
	panic("unexpected scheduling")
}

type retryableScoringCancellation struct{ error }

func (retryableScoringCancellation) ScoringFailure() (string, bool) {
	return "observation_temporarily_unavailable", true
}

// 用虚拟时钟触发续租；模型把取消包装成可重试错误时，也必须保留续租 panic 的人工处理边界。
func TestScoringObservationHeartbeatPanicDoesNotRetryCancellation(t *testing.T) {
	for _, test := range []struct {
		name string
		err  error
	}{
		{"cancelled", context.Canceled},
		{"retryable_wrapper", retryableScoringCancellation{context.Canceled}},
		{"late_success", nil},
	} {
		t.Run(test.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var reports int
				coordinator := &ScoringCoordinator{
					runtime: scoringHeartbeatFailureStore{}, images: heartbeatCancelledScoringImages{resultErr: test.err},
					timeout:     time.Minute,
					reportPanic: func(context.Context, string, string) { reports++ },
				}
				_, err := coordinator.observeImage(t.Context(), workerruntime.Task{}, ScoringObservationInput{})
				code, retryable := scoringExecutionFailure(err)
				if !errors.Is(err, safego.ErrPanic) || reports != 1 || code != "observation_execution_failed" || retryable {
					t.Fatalf("heartbeat panic lost its failure boundary: error=%v reports=%d code=%q retryable=%v", err, reports, code, retryable)
				}
			})
		})
	}
}

func TestScoringObservationOrdinaryHeartbeatFailureKeepsCancellationSemantics(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		coordinator := &ScoringCoordinator{
			runtime: scoringHeartbeatFailureStore{failure: errors.New("heartbeat unavailable")},
			images:  heartbeatCancelledScoringImages{resultErr: context.Canceled}, timeout: time.Minute,
		}
		_, err := coordinator.observeImage(t.Context(), workerruntime.Task{}, ScoringObservationInput{})
		_, retryable := scoringExecutionFailure(err)
		if !errors.Is(err, context.Canceled) || errors.Is(err, safego.ErrPanic) || !retryable {
			t.Fatalf("ordinary heartbeat failure changed semantics: error=%v retryable=%v", err, retryable)
		}
	})
}
