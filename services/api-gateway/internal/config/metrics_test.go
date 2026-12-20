package config

import (
	"os"
	"strings"
	"testing"
)

func TestMetricsListenerDefaultsDisabledAndUsesIndependentAddress(t *testing.T) {
	t.Setenv("EDUGRADE_ENV", "development")
	t.Setenv("EDUGRADE_HTTP_HOST", "127.0.0.1")
	// 先登记环境恢复，再移除变量，验证旧配置未声明指标地址时仍默认绑定回环。
	t.Setenv("EDUGRADE_METRICS_HOST", "")
	if err := os.Unsetenv("EDUGRADE_METRICS_HOST"); err != nil {
		t.Fatal(err)
	}
	t.Setenv("EDUGRADE_METRICS_PORT", "")
	cfg, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Service.MetricsPort != 0 || cfg.Service.MetricsHost != "127.0.0.1" {
		t.Fatalf("metrics must be disabled by default: %#v", cfg.Service)
	}
	t.Setenv("EDUGRADE_METRICS_HOST", "::1")
	t.Setenv("EDUGRADE_METRICS_PORT", "9091")
	cfg, err = Load("")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Service.MetricsAddr() != "[::1]:9091" || cfg.Service.Host == cfg.Service.MetricsHost {
		t.Fatalf("metrics listener must use its independent host: %#v", cfg.Service)
	}
}

func TestMetricsListenerRejectsInvalidOrSharedBindings(t *testing.T) {
	t.Setenv("EDUGRADE_ENV", "development")
	for _, tc := range []struct {
		name, host, port, internalPort, want string
	}{
		{"negative port", "127.0.0.1", "-1", "0", "EDUGRADE_METRICS_PORT"},
		{"port overflow", "127.0.0.1", "65536", "0", "EDUGRADE_METRICS_PORT"},
		{"public API port", "127.0.0.1", "8080", "0", "EDUGRADE_METRICS_PORT"},
		{"internal API port", "127.0.0.1", "8443", "8443", "EDUGRADE_METRICS_PORT"},
		{"empty host", "", "9091", "0", "EDUGRADE_METRICS_HOST"},
		{"invalid host", "127.0.0.1:9091", "9091", "0", "EDUGRADE_METRICS_HOST"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("EDUGRADE_HTTP_PORT", "8080")
			t.Setenv("EDUGRADE_METRICS_HOST", tc.host)
			t.Setenv("EDUGRADE_METRICS_PORT", tc.port)
			t.Setenv("EDUGRADE_INTERNAL_TLS_PORT", tc.internalPort)
			t.Setenv("EDUGRADE_INTERNAL_TLS_CERT_FILE", "")
			t.Setenv("EDUGRADE_INTERNAL_TLS_KEY_FILE", "")
			if tc.internalPort != "0" {
				t.Setenv("EDUGRADE_INTERNAL_TLS_CERT_FILE", "synthetic.crt")
				t.Setenv("EDUGRADE_INTERNAL_TLS_KEY_FILE", "synthetic.key")
			}
			if _, err := Load(""); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("invalid metrics binding must fail: %v", err)
			}
		})
	}
}
