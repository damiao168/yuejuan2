package main

import (
	_ "embed"
	"strings"
	"testing"
)

//go:embed testdata/subjective_batch_rls_probe.sql
var subjectiveBatchRLSProbe string

func TestMigratePostgresSubjectiveBatchTenantRLS(t *testing.T) {
	seed, assertions, found := strings.Cut(subjectiveBatchRLSProbe, "-- AFTER MIGRATION")
	if !found {
		t.Fatal("subjective batch probe is missing its migration boundary")
	}
	// 真实答卷、评分运行和批次在历史库中已存在。迁移后按完整行核对排队请求及完成回执。
	testPostgresTenantRLSUpgrade(t, "000298_grading_facts_tenant_rls.sql",
		"000299_subjective_batch_tenant_rls.sql", gradingAnswerRuleRLSSeed+"\n"+seed, assertions)
}
