package main

import (
	_ "embed"
	"testing"
)

//go:embed testdata/question_assessment_material_rls_seed.sql
var questionAssessmentMaterialRLSSeed string

//go:embed testdata/question_assessment_material_rls_verify.sql
var questionAssessmentMaterialRLSVerify string

func TestMigratePostgresQuestionAssessmentMaterialTenantRLS(t *testing.T) {
	// 两个租户各保留一套考试答案、解析和版本化量规，正式升级后对照完整历史行。
	testPostgresTenantRLSUpgrade(t, "000281_registration_upload_intent.sql", "000282_question_assessment_material_tenant_rls.sql",
		questionAssessmentMaterialRLSSeed, questionAssessmentMaterialRLSVerify)
}
