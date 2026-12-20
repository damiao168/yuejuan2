package server

import (
	"bytes"
	"errors"
	"reflect"
	"strings"
	"testing"

	"edugrade-enterprise/services/api-gateway/internal/logger"
)

func TestInfrastructureCleanupContinuesAfterBackgroundFailure(t *testing.T) {
	var output bytes.Buffer
	var closed []string
	infra := &Infrastructure{
		Logger: logger.New(&output, "info"),
		cleanup: []func() error{
			func() error { closed = append(closed, "postgres"); return nil },
			func() error { closed = append(closed, "redis"); return nil },
			func() error { closed = append(closed, "sampler"); return errors.New("timeout") },
		},
	}
	infra.Close()
	if !reflect.DeepEqual(closed, []string{"sampler", "redis", "postgres"}) {
		t.Fatalf("unexpected cleanup order: %v", closed)
	}
	if logs := output.String(); !strings.Contains(logs, `"message":"infrastructure cleanup finished with errors"`) || !strings.Contains(logs, `"failed_steps":1`) {
		t.Fatalf("missing cleanup failure summary: %s", logs)
	}
}
