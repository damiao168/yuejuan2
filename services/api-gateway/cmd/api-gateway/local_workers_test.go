package main

import (
	"strings"
	"testing"

	"edugrade-enterprise/services/api-gateway/internal/auth"
)

func TestLocalWorkerInputsAreExplicitAndDoNotAcceptProductionOrOtherTenants(t *testing.T) {
	settings := map[string]string{"EDUGRADE_PROVISION_WORKERS": "ocr,processing", "EDUGRADE_OCR_WORKER_TENANT_CODE": "platform", "EDUGRADE_OCR_WORKER_USERNAME": "ocr_worker", "EDUGRADE_OCR_WORKER_PASSWORD": strings.Repeat("a", 32), "EDUGRADE_PAGE_PROCESSING_TENANT_CODE": "platform", "EDUGRADE_PAGE_PROCESSING_USERNAME": "page_worker", "EDUGRADE_PAGE_PROCESSING_PASSWORD": strings.Repeat("b", 32)}
	get := func(key string) string { return settings[key] }
	workers, err := localWorkerInputs("local", get, nil)
	if err != nil || len(workers) != 2 || workers[1].Username != "page_worker" ||
		workers[0].RoleCode != auth.RoleOCRWorker || workers[1].RoleCode != auth.RolePageProcessingWorker {
		t.Fatalf("unexpected local worker inputs: %v", err)
	}
	if _, err = localWorkerInputs("production", get, nil); err == nil {
		t.Fatal("production auto provisioning accepted")
	}
	settings["EDUGRADE_PROVISION_WORKERS"] = "subjective"
	if workers, err = localWorkerInputs("local", get, nil); err == nil || len(workers) != 0 {
		t.Fatalf("retired subjective adapter can still provision an account: %v", err)
	}
	settings["EDUGRADE_PROVISION_WORKERS"] = "ocr,ocr"
	if _, err = localWorkerInputs("local", get, nil); err == nil {
		t.Fatal("duplicate capability accepted")
	}
	settings["EDUGRADE_PROVISION_WORKERS"] = "ocr"
	settings["EDUGRADE_OCR_WORKER_TENANT_CODE"] = "demo"
	if _, err = localWorkerInputs("local", get, nil); err == nil {
		t.Fatal("non-platform tenant accepted")
	}
}

func TestLocalWorkerPasswordsFromStdinRemainScopedAndRejectConflicts(t *testing.T) {
	const passwordKey = "EDUGRADE_OCR_WORKER_PASSWORD"
	passwords, err := readLocalWorkerPasswords(strings.NewReader(`{"EDUGRADE_OCR_WORKER_PASSWORD":"synthetic-密-password"}`))
	if err != nil {
		t.Fatal(err)
	}
	settings := map[string]string{
		"EDUGRADE_PROVISION_WORKERS":      "ocr",
		"EDUGRADE_OCR_WORKER_TENANT_CODE": "platform",
		"EDUGRADE_OCR_WORKER_USERNAME":    "ocr_worker",
	}
	get := func(key string) string { return settings[key] }
	workers, err := localWorkerInputs("local", get, passwords)
	if err != nil || len(workers) != 1 || workers[0].Password != "synthetic-密-password" {
		t.Fatal("the selected Worker did not receive the stdin password")
	}
	passwords["EDUGRADE_IMAGE_QUALITY_PASSWORD"] = "synthetic-unselected-password"
	if _, err := localWorkerInputs("local", get, passwords); err == nil {
		t.Fatal("an unselected Worker password was accepted")
	}
	delete(passwords, "EDUGRADE_IMAGE_QUALITY_PASSWORD")
	settings[passwordKey] = "synthetic-inline"
	if _, err := localWorkerInputs("local", get, passwords); err == nil {
		t.Fatal("dual password sources were accepted")
	}
	for _, source := range []string{`{}`, `{"marker": "private"`, `{"a":"b"} {}`, strings.Repeat(" ", 65537)} {
		if _, err := readLocalWorkerPasswords(strings.NewReader(source)); err != auth.ErrLocalWorkerProvision {
			t.Fatal("unsafe stdin input was not rejected with a generic error")
		}
	}
}
