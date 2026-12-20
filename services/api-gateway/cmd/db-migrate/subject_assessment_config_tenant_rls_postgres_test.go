package main

import (
	_ "embed"
	"testing"
)

//go:embed testdata/subject_assessment_config_rls_seed.sql
var subjectAssessmentConfigRLSSeed string

//go:embed testdata/subject_assessment_config_rls_verify.sql
var subjectAssessmentConfigRLSVerify string

func TestMigratePostgresSubjectAssessmentConfigTenantRLS(t *testing.T) {
	// 旧配置关联实际的租户预设和试题。保留已有版本，并验证运行身份下仍能读取生效策略。
	testPostgresTenantRLSUpgrade(t, "000294_capture_upload_tenant_rls.sql", "000295_subject_assessment_config_tenant_rls.sql",
		questionAssessmentMaterialRLSSeed+"\n"+subjectAssessmentConfigRLSSeed, subjectAssessmentConfigRLSVerify)
}
