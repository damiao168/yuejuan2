package modelgovernance

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"edugrade-enterprise/services/api-gateway/internal/modelprovider"
)

func TestManagedGenerationCircuitSharedAcrossStreamingChatAndPaidProbes(t *testing.T) {
	var listed, generated atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			listed.Add(1)
			_, _ = io.WriteString(w, `{"data":[{"id":"school-model"}]}`)
			return
		}
		generated.Add(1)
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer server.Close()
	ctx := context.Background()
	connection := agentTestConnection(server, "openai_compatible")
	model := agentTestModel(t, server)
	request := AgentRequest{Messages: []AgentMessage{{Role: "user", Content: "synthetic question"}}}
	_, err := model.Complete(ctx, connection, request)
	var upstream ManagedChatProviderError
	if !errors.As(err, &upstream) || upstream.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("first provider failure changed: %v", err)
	}
	prober := newTestHTTPManagedAPIProber(server.Client())
	if result := prober.Probe(ctx, connection); !result.GeneratedRequest || result.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("second provider failure changed: %+v", result)
	}
	_, err = model.Stream(ctx, connection, request, func(AgentEvent) error { return nil })
	if !errors.As(err, &upstream) || upstream.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("third provider failure changed: %v", err)
	}
	connection.APIKey = "another-synthetic-test-key"
	chatter := NewHTTPManagedAPIChatter(0)
	messages := []ManagedChatMessage{{Role: "user", Content: "synthetic question"}}
	if _, err := chatter.Chat(ctx, connection, messages); !errors.Is(err, modelprovider.ErrCircuitOpen) {
		t.Fatalf("legacy chat bypassed the shared circuit: %v", err)
	}
	if err := chatter.StreamChat(ctx, connection, messages, func(ManagedChatEvent) error { return nil }); !errors.Is(err, modelprovider.ErrCircuitOpen) {
		t.Fatalf("legacy streaming chat bypassed the shared circuit: %v", err)
	}
	if result := prober.ProbeText(ctx, connection); result.GeneratedRequest || result.ErrorCode != modelprovider.CircuitOpenCode ||
		result.ConnectionDiagnostic.Attempts != 0 || !transientManagedProbeFailure(result) {
		t.Fatalf("blocked paid probe was counted or marked permanent: %+v", result)
	}
	if result := prober.ProbeQuick(ctx, connection); !result.OK || result.GeneratedRequest {
		t.Fatalf("zero-generation probe was blocked: %+v", result)
	}
	if generated.Load() != 3 || listed.Load() != 2 {
		t.Fatalf("unexpected upstream traffic: generation=%d list=%d", generated.Load(), listed.Load())
	}
}
