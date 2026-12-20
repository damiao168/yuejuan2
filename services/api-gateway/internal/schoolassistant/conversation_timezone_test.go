package schoolassistant

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"
)

type conversationClockReader func(context.Context, string, time.Time) (time.Time, error)

func (read conversationClockReader) TenantLocalTime(ctx context.Context, tenantID string, instant time.Time) (time.Time, error) {
	return read(ctx, tenantID, instant)
}

func TestPublicSearchUsesOneAuthenticatedTenantClockForAllModelCalls(t *testing.T) {
	var tenantIDs []string
	var localTime time.Time
	clock := conversationClockReader(func(_ context.Context, tenantID string, instant time.Time) (time.Time, error) {
		tenantIDs = append(tenantIDs, tenantID)
		localTime = instant.In(time.FixedZone("Pacific/Honolulu", -10*60*60))
		return localTime, nil
	})
	const query = "洛杉矶 公开活动 时间"
	const excerpt = "活动时间为9点。"
	model := &publicLoopModel{replies: []string{
		publicLoopSearch("公开活动时间", query),
		publicLoopAnswer(excerpt+"[1]", webSearchEvidence{SourceID: "candidate-1", Quote: excerpt}),
	}}
	search := &researchSearchProvider{results: [][]Source{{researchSource("event", excerpt)}}}
	service := NewConversationService(NewService(Dependencies{}), ConversationDependencies{
		Models: conversationStore(), Model: model, Search: search, TenantClock: clock,
	})
	input := researchConversationInput("洛杉矶今天的公开活动何时开始？")
	err := service.Converse(toolTestContext(t, "school_admin"), input, nil)
	if err != nil || len(model.requests) != 2 {
		t.Fatalf("err=%v model calls=%d", err, len(model.requests))
	}
	if len(tenantIDs) != 1 || tenantIDs[0] != toolTestTenant || len(search.queries) != 1 || search.queries[0] != query {
		t.Fatalf("clock lookup tenants=%v search queries=%v", tenantIDs, search.queries)
	}
	wantClock := "当前服务器时间（Pacific/Honolulu）：" + localTime.Format(time.RFC3339)
	for i, request := range model.requests {
		var clocks []string
		for _, message := range request.Messages {
			if message.Role == "system" && strings.HasPrefix(message.Content, "当前服务器时间") {
				clocks = append(clocks, message.Content)
			}
		}
		if len(clocks) != 1 || clocks[0] != wantClock {
			t.Fatalf("model call %d clocks=%v want=%q", i, clocks, wantClock)
		}
	}
}

func TestPublicSearchStopsWhenTenantClockCannotBeRead(t *testing.T) {
	clock := conversationClockReader(func(context.Context, string, time.Time) (time.Time, error) {
		return time.Time{}, errors.New("timezone lookup failed")
	})
	model := &publicLoopModel{}
	search := &researchSearchProvider{}
	service := NewConversationService(NewService(Dependencies{}), ConversationDependencies{
		Models: conversationStore(), Model: model, Search: search, TenantClock: clock,
	})
	err := service.Converse(toolTestContext(t, "school_admin"), researchConversationInput("今天的公开活动"), nil)
	var rejected *queryError
	if !errors.As(err, &rejected) || rejected.status != http.StatusServiceUnavailable || rejected.code != "resource_lookup_unavailable" {
		t.Fatalf("unexpected timezone error: %v", err)
	}
	if len(model.requests) != 0 || len(search.queries) != 0 {
		t.Fatalf("unverified clock reached model or search: calls=%d searches=%d", len(model.requests), len(search.queries))
	}
}
