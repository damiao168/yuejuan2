package main

import (
	"testing"

	"edugrade-enterprise/services/api-gateway/internal/db"
)

func TestGatewaySchemaProbeUsesCompiledRangeBeforeConfig(t *testing.T) {
	t.Setenv("EDUGRADE_HTTP_PORT", "invalid-port")
	t.Setenv("EDUGRADE_SCHEMA_VERSION", "000000")
	if code := run([]string{"--check-schema-version", db.MinCompatibleSchemaVersion}); code != 0 {
		t.Fatalf("compatible migration probe returned %d", code)
	}
	if code := run([]string{"--check-schema-version", "000000"}); code != 1 {
		t.Fatalf("incompatible migration probe returned %d", code)
	}
	if code := run([]string{"--check-schema-version", db.MinCompatibleSchemaVersion, "extra"}); code != 2 {
		t.Fatalf("invalid probe arguments returned %d", code)
	}
}

// 即使配置无法解析，已剥离的夹具命令也应先按未知命令退出，不能进入开库或监听器启动路径。
func TestGatewayRejectsRemovedFixtureCommandBeforeLoadingConfig(t *testing.T) {
	t.Setenv("EDUGRADE_HTTP_PORT", "invalid-port")
	if code := run([]string{"provision-story060-users"}); code != 2 {
		t.Fatalf("removed fixture command must exit with usage error before config: %d", code)
	}
}
