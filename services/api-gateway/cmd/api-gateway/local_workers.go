package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"strings"

	"edugrade-enterprise/services/api-gateway/internal/auth"
	"edugrade-enterprise/services/api-gateway/internal/config"
	"edugrade-enterprise/services/api-gateway/internal/db"
)

func localWorkerInputs(environment string, get func(string) string, filePasswords map[string]string) ([]auth.LocalWorkerInput, error) {
	if environment != "local" && environment != "development" && environment != "dev" && environment != "test" {
		return nil, errors.New("worker auto-provisioning is limited to local development")
	}
	capabilities := map[string]struct{ prefix, role string }{
		"ocr":        {"EDUGRADE_OCR_WORKER", auth.RoleOCRWorker},
		"quality":    {"EDUGRADE_IMAGE_QUALITY", auth.RoleImageQualityWorker},
		"processing": {"EDUGRADE_PAGE_PROCESSING", auth.RolePageProcessingWorker},
	}
	selected := strings.Split(get("EDUGRADE_PROVISION_WORKERS"), ",")
	workers := []auth.LocalWorkerInput{}
	seen := map[string]bool{}
	filePasswordsUsed := 0
	for _, name := range selected {
		capability, ok := capabilities[name]
		if !ok || seen[name] || get(capability.prefix+"_TENANT_CODE") != "platform" {
			return nil, auth.ErrLocalWorkerProvision
		}
		seen[name] = true
		passwordKey := capability.prefix + "_PASSWORD"
		password := get(passwordKey)
		if filePassword, ok := filePasswords[passwordKey]; ok {
			if password != "" || filePassword == "" {
				return nil, auth.ErrLocalWorkerProvision
			}
			password = filePassword
			filePasswordsUsed++
		}
		workers = append(workers, auth.LocalWorkerInput{Username: get(capability.prefix + "_USERNAME"), Password: password, RoleCode: capability.role})
	}
	// 一次性任务只消费本次选择的受限账号。不接受拼错或属于其他角色的密码键。
	if filePasswordsUsed != len(filePasswords) {
		return nil, auth.ErrLocalWorkerProvision
	}
	return workers, nil
}

func readLocalWorkerPasswords(input io.Reader) (map[string]string, error) {
	// 一次最多传三个 Worker 密码。限制输入，并避免将 JSON 内容带入日志。
	const maxInputBytes = 64 * 1024
	data, err := io.ReadAll(io.LimitReader(input, maxInputBytes+1))
	var passwords map[string]string
	if err != nil || len(data) > maxInputBytes || json.Unmarshal(data, &passwords) != nil || len(passwords) == 0 {
		return nil, auth.ErrLocalWorkerProvision
	}
	return passwords, nil
}

func runProvisionLocalWorkers(ctx context.Context, cfg config.Config, passwordsFromStdin bool) error {
	var filePasswords map[string]string
	if passwordsFromStdin {
		var err error
		filePasswords, err = readLocalWorkerPasswords(os.Stdin)
		if err != nil {
			return err
		}
	}
	workers, err := localWorkerInputs(cfg.Service.Environment, os.Getenv, filePasswords)
	if err != nil {
		return err
	}
	ctx = db.WithTenantMaintenance(ctx)
	database, closeDB, err := db.OpenMaintenancePostgres(cfg.Postgres)
	if err != nil {
		return err
	}
	defer closeDB()
	return auth.NewPostgresStore(database).ProvisionLocalWorkers(ctx, workers)
}
