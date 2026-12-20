package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"edugrade-enterprise/services/api-gateway/internal/captureupload"
)

func TestCaptureLegacyUploadDrainRejectsEachBlocker(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status captureupload.LegacyUploadDrainStatus
	}{
		{name: "empty"},
		{name: "pending first chunk", status: captureupload.LegacyUploadDrainStatus{UploadingSessions: 1}},
		{name: "finalizing", status: captureupload.LegacyUploadDrainStatus{FinalizingSessions: 1}},
		{name: "terminal session retained chunks", status: captureupload.LegacyUploadDrainStatus{ChunkRows: 2, PayloadBytes: 8}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var output bytes.Buffer
			err := writeCaptureLegacyUploadDrainStatus(&output, tc.status)
			var got struct {
				captureupload.LegacyUploadDrainStatus
				LegacyDataDrained bool `json:"legacy_data_drained"`
			}
			if err := json.NewDecoder(&output).Decode(&got); err != nil {
				t.Fatal(err)
			}
			wantDrained := tc.name == "empty"
			if got.LegacyUploadDrainStatus != tc.status || got.LegacyDataDrained != wantDrained || (err == nil) != wantDrained {
				t.Fatalf("unexpected drain result %+v, error %v", got, err)
			}
		})
	}
}

func TestCaptureLegacyUploadDrainKeepsDatabaseCredentialsPrivate(t *testing.T) {
	const secret = "synthetic-capture-maintenance-password"
	const invalidDSN = "postgres://maintenance:" + secret + "@localhost/fixture?sslmode=" + secret
	t.Setenv("EDUGRADE_DATABASE_URL", invalidDSN)
	var output, help bytes.Buffer
	if err := checkCaptureLegacyUploadDrain([]string{"--help"}, &output, &help); err != nil ||
		!strings.Contains(help.String(), "EDUGRADE_DATABASE_URL") || strings.Contains(help.String(), secret) || output.Len() != 0 {
		t.Fatal("drain check help is missing usage or exposes the DSN")
	}
	for _, args := range [][]string{nil, {"--unknown=" + invalidDSN}, {"--apply"}} {
		err := checkCaptureLegacyUploadDrain(args, &output, &help)
		if err == nil || strings.Contains(err.Error(), secret) || output.Len() != 0 {
			t.Fatal("drain check accepted invalid input or exposed the DSN")
		}
	}
}
