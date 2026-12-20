package main

import (
	_ "embed"
	"testing"
)

//go:embed testdata/exam_blueprint_section_rls_seed.sql
var examBlueprintSectionRLSSeed string

//go:embed testdata/exam_blueprint_section_rls_verify.sql
var examBlueprintSectionRLSVerify string

func TestMigratePostgresExamBlueprintSectionTenantRLS(t *testing.T) {
	// 既有活动分区和软删除分区都要保留，并继续通过复合外键约束考试归属。
	testPostgresTenantRLSUpgrade(t, "000282_question_assessment_material_tenant_rls.sql", "000283_exam_blueprint_section_tenant_rls.sql",
		examBlueprintSectionRLSSeed, examBlueprintSectionRLSVerify)
}
