package config

import (
	"strings"
	"testing"
)

func TestManagedChatRequestQuotaIsOptInAndSeparateFromAssistant(t *testing.T) {
	const key = "EDUGRADE_MANAGED_CHAT_REQUESTS_PER_MINUTE"
	t.Setenv("EDUGRADE_ASSISTANT_REQUESTS_PER_MINUTE", "27")
	t.Setenv(key, "")
	cfg, err := Load("")
	if err != nil || cfg.ManagedChatRequestsPerMinute != 0 || cfg.SchoolAssistant.RequestsPerMinute != 27 {
		t.Fatalf("chat quota default or assistant independence changed: chat=%d assistant=%d err=%v", cfg.ManagedChatRequestsPerMinute, cfg.SchoolAssistant.RequestsPerMinute, err)
	}
	for _, value := range []string{"not-a-limit", "-1", "10001", "99999999999999999999999"} {
		t.Setenv(key, value)
		if _, err := Load(""); err == nil || !strings.Contains(err.Error(), key) {
			t.Fatalf("expected invalid quota to fail startup: %v", err)
		}
	}
	t.Setenv(key, "18")
	cfg, err = Load("")
	if err != nil || cfg.ManagedChatRequestsPerMinute != 18 || cfg.SchoolAssistant.RequestsPerMinute != 27 {
		t.Fatalf("chat quota did not preserve separate limits: chat=%d assistant=%d err=%v", cfg.ManagedChatRequestsPerMinute, cfg.SchoolAssistant.RequestsPerMinute, err)
	}
}
