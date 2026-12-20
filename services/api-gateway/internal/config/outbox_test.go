package config

import "testing"

func TestOutboxLogDispatchDefaultsOnAndCanBeDisabled(t *testing.T) {
	t.Setenv("EDUGRADE_ENV", "development")
	for _, tc := range []struct {
		value    string
		disabled bool
	}{
		{"", false},
		{"true", false},
		{"false", true},
	} {
		t.Setenv("EDUGRADE_OUTBOX_LOG_DISPATCH_ENABLED", tc.value)
		cfg, err := Load("")
		if err != nil {
			t.Fatal(err)
		}
		if cfg.DisableOutboxLogDispatch != tc.disabled {
			t.Fatalf("EDUGRADE_OUTBOX_LOG_DISPATCH_ENABLED=%q: disabled=%v, want %v", tc.value, cfg.DisableOutboxLogDispatch, tc.disabled)
		}
	}
}
