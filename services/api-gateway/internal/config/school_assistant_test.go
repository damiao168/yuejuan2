package config

import (
	"strings"
	"testing"
)

func TestSchoolAssistantOptimizationSwitchesHaveConservativeDefaultsAndIndependentRollback(t *testing.T) {
	for _, key := range []string{"EDUGRADE_ASSISTANT_DIRECT_ANSWER_ENABLED", "EDUGRADE_ASSISTANT_MEMORY_DISABLED", "EDUGRADE_ASSISTANT_CACHE_COALESCING_DISABLED", "EDUGRADE_ASSISTANT_REQUESTS_PER_MINUTE"} {
		t.Setenv(key, "")
	}
	cfg, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.SchoolAssistant != (SchoolAssistantConfig{}) {
		t.Fatal("experimental direct answer should be opt-in")
	}
	t.Setenv("EDUGRADE_ASSISTANT_DIRECT_ANSWER_ENABLED", "true")
	t.Setenv("EDUGRADE_ASSISTANT_MEMORY_DISABLED", "true")
	t.Setenv("EDUGRADE_ASSISTANT_CACHE_COALESCING_DISABLED", "true")
	cfg, err = Load("")
	if err != nil || !cfg.SchoolAssistant.DirectAnswerEnabled || !cfg.SchoolAssistant.DisableMemory || !cfg.SchoolAssistant.DisableCacheCoalescing {
		t.Fatalf("optimization rollback switches were ignored: %+v %v", cfg.SchoolAssistant, err)
	}
}

func TestSchoolAssistantRequestQuotaConfigRejectsInvalidExplicitValues(t *testing.T) {
	const key = "EDUGRADE_ASSISTANT_REQUESTS_PER_MINUTE"
	for _, input := range []string{"not-a-number", "-1", "10001", "99999999999999999999999"} {
		t.Setenv(key, input)
		if _, err := Load(""); err == nil || !strings.Contains(err.Error(), key) || strings.Contains(err.Error(), input) && len(input) > 6 {
			t.Fatalf("quota must fail with a key-only diagnostic: %v", err)
		}
	}
	t.Setenv(key, "27")
	cfg, err := Load("")
	if err != nil || cfg.SchoolAssistant.RequestsPerMinute != 27 {
		t.Fatalf("explicit quota: %+v %v", cfg.SchoolAssistant, err)
	}
}
