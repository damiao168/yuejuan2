package main

import (
	"io"
	"strings"
	"testing"

	"edugrade-enterprise/services/api-gateway/migrations"
)

func TestMigrationHistoryChecksAllAppliedFilesBeforeContinuing(t *testing.T) {
	// 用已发行草案的实际校验和验证历史记录。引用生产常量会掩盖允许值被改错的问题。
	const historicalPanelSHA = "dfca807d099fe84d1f12d522c232c4120a617d31e2b659cc9e4426ae15c60c23"
	plan, err := readMigrations(migrations.Files)
	if err != nil {
		t.Fatal(err)
	}
	var panelCurrent, panelRepair migration
	for _, item := range plan {
		switch item.filename {
		case panelDraftFile:
			panelCurrent = item
		case panelRepairFile:
			panelRepair = item
		}
	}
	if panelCurrent.checksum != panelCurrentSHA || panelRepair.checksum == "" {
		t.Fatal("embedded SQL no longer matches the recognized historical 000155 pair")
	}
	plan = []migration{plan[0], panelCurrent, panelRepair}
	for _, sample := range []struct {
		name, wantFailure string
		stored            map[string]string
	}{
		{name: "historical draft preserved", stored: map[string]string{plan[0].filename: plan[0].checksum, panelDraftFile: historicalPanelSHA}},
		{name: "wrong checksum", stored: map[string]string{plan[0].filename: "wrong"}, wantFailure: "checksum mismatch"},
		{name: "ledger gap", stored: map[string]string{panelDraftFile: panelCurrentSHA}, wantFailure: "skips"},
		{name: "unknown migration", stored: map[string]string{"999999_future.sql": "some-checksum"}, wantFailure: "absent"},
	} {
		t.Run(sample.name, func(t *testing.T) {
			next, err := validateHistory(plan, sample.stored, io.Discard)
			if sample.wantFailure == "" {
				if err != nil || next != len(sample.stored) {
					t.Fatalf("validated %d migrations: %v", next, err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), sample.wantFailure) {
				t.Fatalf("expected %q, got %v", sample.wantFailure, err)
			}
		})
	}
	if _, err = validateHistory(plan[:2], map[string]string{plan[0].filename: plan[0].checksum, panelDraftFile: historicalPanelSHA}, io.Discard); err == nil {
		t.Fatal("accepted legacy 000155 without the repair migration")
	}
}
