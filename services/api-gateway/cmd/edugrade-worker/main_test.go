package main

import (
	"bytes"
	"errors"
	"flag"
	"strings"
	"testing"

	"edugrade-enterprise/services/api-gateway/internal/db"
)

func TestWorkerSchemaProbeUsesCompiledRangeBeforeConfig(t *testing.T) {
	t.Setenv("EDUGRADE_ENABLE_EMBEDDED_WORKERS", "true")
	t.Setenv("EDUGRADE_SCHEMA_VERSION", "000000")
	if code := run([]string{"--check-schema-version", db.MaxSupportedSchemaVersion}); code != 0 {
		t.Fatalf("compatible migration probe returned %d", code)
	}
	if code := run([]string{"--check-schema-version", "999999"}); code != 1 {
		t.Fatalf("incompatible migration probe returned %d", code)
	}
	if code := run([]string{"--check-schema-version"}); code != 2 {
		t.Fatalf("missing probe argument returned %d", code)
	}
}

func TestNativeSubjectiveQueueCapabilityCheck(t *testing.T) {
	// 无效启动配置必须在正常启动时报错，离线能力探针不读取这些配置。
	t.Setenv("EDUGRADE_ENV", "production")
	t.Setenv("EDUGRADE_ENABLE_EMBEDDED_WORKERS", "true")
	for _, probe := range []string{"--check-subjective-worker-cutover", "--check-native-subjective-queue"} {
		if code := run([]string{probe}); code != 0 {
			t.Fatalf("offline capability check %s exited with %d", probe, code)
		}
		if code := run([]string{probe, "unexpected"}); code != 2 {
			t.Fatalf("capability check %s accepted extra arguments: %d", probe, code)
		}
	}
}

func TestWorkerConcurrencyFlag(t *testing.T) {
	for _, test := range []struct {
		name string
		args []string
		want int
	}{
		{name: "existing capacity", want: 1},
		{name: "parallel paper parse", args: []string{"--concurrency", "2"}, want: 2},
		{name: "zero", args: []string{"--concurrency=0"}},
		{name: "over limit", args: []string{"--concurrency=9"}},
		{name: "not an integer", args: []string{"--concurrency=all"}},
		{name: "typo after a valid flag", args: []string{"--concurrency=2", "extra"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			var output bytes.Buffer
			value, err := parseWorkerConcurrency(test.args, &output)
			if value != test.want || (err == nil) != (test.want > 0) {
				t.Fatalf("parse %v = %d, %v", test.args, value, err)
			}
		})
	}
	var output bytes.Buffer
	if _, err := parseWorkerConcurrency([]string{"--help"}, &output); !errors.Is(err, flag.ErrHelp) ||
		!strings.Contains(output.String(), "number of concurrent paper-parse tasks per process") {
		t.Fatalf("help did not describe the paper-parse limit: %q, %v", output.String(), err)
	}
}
