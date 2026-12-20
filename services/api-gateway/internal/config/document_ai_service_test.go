package config

import (
	"strings"
	"testing"
)

func TestLoadDocumentAIServiceEndpoint(t *testing.T) {
	for _, loader := range []struct {
		name string
		load func(string) (Config, error)
	}{{"gateway", Load}, {"worker", LoadWorker}} {
		t.Run(loader.name, func(t *testing.T) {
			t.Setenv("EDUGRADE_ENV", "production")
			setSecureProductionEnvironment(t)
			t.Setenv("EDUGRADE_AI_GRADING_ENABLED", "false")
			t.Setenv("EDUGRADE_ENABLE_EMBEDDED_WORKERS", "false")
			t.Setenv("EDUGRADE_DOCUMENT_AI_SERVICE_URL", "")
			cfg, err := loader.load("")
			if err != nil || cfg.AIService.DocumentURL != "" || cfg.AIService.DocumentServiceURL() != cfg.AIService.URL {
				t.Fatalf("legacy endpoint did not load: %v", err)
			}

			t.Setenv("EDUGRADE_AI_SERVICE_URL", "")
			t.Setenv("EDUGRADE_DOCUMENT_AI_SERVICE_URL", " https://document-ai-service.internal:8100/ ")
			cfg, err = loader.load("")
			if err != nil || cfg.AIService.URL != "" || cfg.AIService.DocumentServiceURL() != "https://document-ai-service.internal:8100/" {
				t.Fatalf("document-only endpoint did not load: %v", err)
			}

			t.Setenv("EDUGRADE_AI_GRADING_ENABLED", "true")
			if _, err := loader.load(""); err == nil || !strings.Contains(err.Error(), "AI service") && !strings.Contains(err.Error(), "EDUGRADE_AI_SERVICE_URL") {
				t.Fatalf("a document endpoint must not satisfy required grading configuration: %v", err)
			}
		})
	}
}

func TestLoadRejectsInvalidExplicitDocumentAIService(t *testing.T) {
	for _, tc := range []struct {
		name, environment, endpoint, invalidEnv, value, want string
	}{
		{name: "relative", environment: "test", endpoint: "/document", want: "HTTP(S) URL"},
		{name: "non HTTP scheme", environment: "test", endpoint: "ftp://document-ai-service", want: "HTTP(S) URL"},
		{name: "userinfo", environment: "test", endpoint: "https://fake:fake@document-ai-service", want: "HTTP(S) URL"},
		{name: "query", environment: "test", endpoint: "https://document-ai-service?value=1", want: "HTTP(S) URL"},
		{name: "empty query", environment: "test", endpoint: "https://document-ai-service?", want: "HTTP(S) URL"},
		{name: "fragment", environment: "test", endpoint: "https://document-ai-service#", want: "HTTP(S) URL"},
		{name: "out of range port", environment: "test", endpoint: "https://document-ai-service:65536", want: "port between 1 and 65535"},
		{name: "production plaintext", environment: "production", endpoint: "http://document-ai-service:8100", want: "https outside loopback"},
		{name: "demo plaintext", environment: "demo", endpoint: "http://document-ai-service:8100", want: "https outside loopback"},
		{name: "missing token", environment: "test", endpoint: "https://document-ai-service", invalidEnv: "EDUGRADE_GRADING_AGENT_TOKEN", want: "32 characters"},
		{name: "nonpositive timeout", environment: "test", endpoint: "https://document-ai-service", invalidEnv: "EDUGRADE_AI_SERVICE_TIMEOUT", value: "0s", want: "positive EDUGRADE_AI_SERVICE_TIMEOUT"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("EDUGRADE_ENV", tc.environment)
			t.Setenv("EDUGRADE_AI_GRADING_ENABLED", "false")
			t.Setenv("EDUGRADE_ENABLE_EMBEDDED_WORKERS", "false")
			t.Setenv("EDUGRADE_AI_SERVICE_URL", "https://grading-agent.internal")
			t.Setenv("EDUGRADE_GRADING_AGENT_TOKEN_FILE", "")
			t.Setenv("EDUGRADE_GRADING_AGENT_TOKEN", "synthetic-service-token-with-32-characters")
			t.Setenv("EDUGRADE_DOCUMENT_AI_SERVICE_URL", tc.endpoint)
			if tc.invalidEnv != "" {
				t.Setenv(tc.invalidEnv, tc.value)
			}
			for _, load := range []func(string) (Config, error){Load, LoadWorker} {
				if _, err := load(""); err == nil || !strings.Contains(err.Error(), "EDUGRADE_DOCUMENT_AI_SERVICE_URL") || !strings.Contains(err.Error(), tc.want) {
					t.Fatalf("invalid document endpoint configuration error = %v, want %q", err, tc.want)
				}
			}
		})
	}
}
