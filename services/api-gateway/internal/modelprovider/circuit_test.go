package modelprovider

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"
)

func TestCircuitClassifiesOnlyProviderLoadFailures(t *testing.T) {
	now := time.Unix(0, 0)
	c := newCircuit(func() time.Time { return now }, 4)
	key := NewKey("Provider", "https://MODELS.example.test:443/v1/", "model")
	for _, status := range []int{429, 503, 200, 503, 401, 400, 0, 503} {
		finishCircuitRequest(t, c, key, status)
	}
	if c.Snapshot().Opened != 0 {
		t.Fatal("healthy response did not reset the sequence or neutral status opened the circuit")
	}
	finishCircuitRequest(t, c, key, 599)
	if got := c.Snapshot(); got.Open != 1 || got.Opened != 1 {
		t.Fatalf("circuit did not open: %+v", got)
	}
	same := NewKey("provider", "https://models.example.test/v1", "model")
	if err := c.CheckOpen(context.Background(), same); !errors.Is(err, ErrCircuitOpen) {
		t.Fatalf("canonical endpoint did not share the circuit: %v", err)
	}
	for _, other := range []Key{
		NewKey("another", "https://models.example.test/v1", "model"),
		NewKey("provider", "https://models.example.test/v2", "model"),
		NewKey("provider", "https://models.example.test/v1", "Model"),
	} {
		finishCircuitRequest(t, c, other, http.StatusOK)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://models.example.test", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Do(nil, request, key); !errors.Is(err, context.Canceled) || c.Snapshot().Rejected != 1 {
		t.Fatalf("client cancellation affected circuit accounting: %v %+v", err, c.Snapshot())
	}
}

func TestCircuitAdmitsSingleRecoveryProbeAndIgnoresLateResults(t *testing.T) {
	now := time.Unix(0, 0)
	c := newCircuit(func() time.Time { return now }, 2)
	key := NewKey("provider", "https://models.example.test/v1", "model")
	late, oldGeneration, err := c.admit(key)
	if err != nil {
		t.Fatal(err)
	}
	for range failureThreshold {
		finishCircuitRequest(t, c, key, http.StatusServiceUnavailable)
	}
	now = now.Add(cooldown - time.Nanosecond)
	if err := c.CheckOpen(context.Background(), key); !errors.Is(err, ErrCircuitOpen) {
		t.Fatalf("cooldown ended early: %v", err)
	}
	now = now.Add(time.Nanosecond)
	probe, generation, err := c.admit(key)
	if err != nil {
		t.Fatal(err)
	}
	// 旧请求此时返回成功，也不能解除尚未完成的恢复试探。
	c.complete(key, late, oldGeneration, http.StatusOK)
	const concurrent = 20
	blocked := make(chan error, concurrent)
	for range concurrent {
		go func() {
			_, _, err := c.admit(key)
			blocked <- err
		}()
	}
	for range concurrent {
		if err := <-blocked; !errors.Is(err, ErrCircuitOpen) {
			t.Fatalf("another half-open request was admitted: %v", err)
		}
	}
	c.complete(key, probe, generation, 0)
	finishCircuitRequest(t, c, key, http.StatusTooManyRequests)
	if got := c.Snapshot(); got.Open != 1 || got.Opened != 2 || got.Rejected != concurrent+1 {
		t.Fatalf("failed probe did not renew the cooldown: %+v", got)
	}
	now = now.Add(stateRetention)
	probe, generation, err = c.admit(key)
	if err != nil || c.Snapshot().Open != 1 {
		t.Fatalf("long-idle circuit skipped the recovery probe: %v %+v", err, c.Snapshot())
	}
	c.complete(key, probe, generation, http.StatusOK)
	finishCircuitRequest(t, c, key, http.StatusServiceUnavailable)
	if c.Snapshot().Open != 0 {
		t.Fatal("successful probe did not reset the failure sequence")
	}
}

func TestCircuitBoundsTrackedEndpoints(t *testing.T) {
	now := time.Unix(0, 0)
	c := newCircuit(func() time.Time { return now }, 1)
	first := NewKey("provider", "https://models.example.test", "model-1")
	second := NewKey("provider", "https://models.example.test", "model-2")
	finishCircuitRequest(t, c, first, http.StatusServiceUnavailable)
	entry, _, err := c.admit(second)
	if err != nil || entry != nil || c.Snapshot().Untracked != 1 || len(c.states) != 1 {
		t.Fatalf("capacity policy did not isolate the second model: %v %+v", err, c.Snapshot())
	}
	now = now.Add(stateRetention)
	finishCircuitRequest(t, c, second, http.StatusServiceUnavailable)
	if _, exists := c.states[first]; exists {
		t.Fatal("expired closed state occupied the only slot")
	}
}

func TestCircuitLocalAdmissionRunsAfterOpenCheckAndReleasesHalfOpenProbe(t *testing.T) {
	now := time.Unix(0, 0)
	c := newCircuit(func() time.Time { return now }, 4)
	key := NewKey("provider", "https://models.example.test", "model")
	for range failureThreshold {
		finishCircuitRequest(t, c, key, http.StatusServiceUnavailable)
	}
	request, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "https://models.example.test", nil)
	if err != nil {
		t.Fatal(err)
	}
	denial := errors.New("local dispatch refused")
	checks := 0
	admit := func(context.Context) error {
		checks++
		return denial
	}
	if _, err := c.DoWithAdmission(nil, request, key, admit); !errors.Is(err, ErrCircuitOpen) || checks != 0 {
		t.Fatalf("open circuit consulted local admission: err=%v checks=%d", err, checks)
	}
	now = now.Add(cooldown)
	for range 2 {
		if _, err := c.DoWithAdmission(nil, request, key, admit); !errors.Is(err, denial) {
			t.Fatalf("local rejection did not release the half-open slot: %v", err)
		}
	}
	if got := c.Snapshot(); got.Open != 0 || got.Opened != 1 || got.Rejected != 1 || checks != 2 {
		t.Fatalf("local rejection changed circuit health: %+v checks=%d", got, checks)
	}
}

func finishCircuitRequest(t *testing.T, c *Circuit, key Key, status int) {
	t.Helper()
	entry, generation, err := c.admit(key)
	if err != nil || entry == nil {
		t.Fatalf("generation was not tracked: %v", err)
	}
	c.complete(key, entry, generation, status)
}
