package org

import (
	"context"
	"slices"

	"edugrade-enterprise/services/api-gateway/internal/db"
)

type OnboardingReadinessSummary struct {
	HasSchool            bool
	HasTeachingStructure bool
	HasStudents          bool
}

type OnboardingReadinessStore interface {
	HasManagedTenant(ctx context.Context) (bool, error)
	OnboardingReadiness(ctx context.Context, tenantID string, schoolIDs []string, tenantWide bool) (OnboardingReadinessSummary, error)
}

func (s *PostgresStore) HasManagedTenant(ctx context.Context) (bool, error) {
	var ready bool
	err := s.db.QueryRowContext(ctx, `
SELECT EXISTS (
  SELECT 1 FROM public.platform_tenant_directory()
  WHERE id <> $1::uuid AND code <> 'platform' AND status = 'active'
)`, onboardingPlatformTenantID).Scan(&ready)
	return ready, err
}

// 准备度只统计当前访问范围内的 active 学校、教学结构和学生，不能把别的学校算进来。
func (s *PostgresStore) OnboardingReadiness(ctx context.Context, tenantID string, schoolIDs []string, tenantWide bool) (OnboardingReadinessSummary, error) {
	var summary OnboardingReadinessSummary
	err := s.db.QueryRowContext(ctx, `
WITH allowed_school AS (
  SELECT id
  FROM school
  WHERE tenant_id = $1::uuid AND deleted_at IS NULL AND status = 'active'
    AND ($2 OR id = ANY($3::uuid[]))
)
SELECT
  EXISTS (SELECT 1 FROM allowed_school),
  EXISTS (
    SELECT 1 FROM grade g JOIN allowed_school s ON s.id = g.school_id
    WHERE g.tenant_id = $1::uuid AND g.deleted_at IS NULL AND g.status = 'active'
  ) AND EXISTS (
    SELECT 1 FROM school_class c JOIN allowed_school s ON s.id = c.school_id
    WHERE c.tenant_id = $1::uuid AND c.deleted_at IS NULL AND c.status = 'active'
  ),
  EXISTS (
    SELECT 1 FROM student st JOIN allowed_school s ON s.id = st.school_id
    WHERE st.tenant_id = $1::uuid AND st.deleted_at IS NULL AND st.status = 'active'
  )
`, tenantID, tenantWide, db.CanonicalUUIDFilters(schoolIDs)).Scan(&summary.HasSchool, &summary.HasTeachingStructure, &summary.HasStudents)
	return summary, err
}

func (s *MemoryStore) HasManagedTenant(_ context.Context) (bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, tenant := range s.tenants {
		if tenant.ID != onboardingPlatformTenantID && tenant.Code != "platform" && tenant.Status == "active" {
			return true, nil
		}
	}
	return false, nil
}

func (s *MemoryStore) OnboardingReadiness(_ context.Context, tenantID string, schoolIDs []string, tenantWide bool) (OnboardingReadinessSummary, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	allowsSchool := func(schoolID string) bool { return tenantWide || slices.Contains(schoolIDs, schoolID) }
	var summary OnboardingReadinessSummary
	for _, school := range s.schools {
		if school.TenantID == tenantID && school.Status == "active" && allowsSchool(school.ID) {
			summary.HasSchool = true
			break
		}
	}
	summary.HasTeachingStructure = s.hasActiveTeachingStructureLocked(tenantID, allowsSchool)
	for _, student := range s.students {
		if student.TenantID == tenantID && student.Status == "active" && allowsSchool(student.SchoolID) {
			summary.HasStudents = true
			break
		}
	}
	return summary, nil
}

// 调用方保持原读锁；年级与班级分别按同一租户和学校范围判断，不在 helper 内重新加锁。
func (s *MemoryStore) hasActiveTeachingStructureLocked(tenantID string, allowsSchool func(string) bool) bool {
	hasGrade := false
	for _, grade := range s.grades {
		if !s.deletedGrades[grade.ID] && grade.TenantID == tenantID && grade.Status == "active" && allowsSchool(grade.SchoolID) {
			hasGrade = true
			break
		}
	}
	hasClass := false
	for _, class := range s.classes {
		if !s.deletedClasses[class.ID] && class.TenantID == tenantID && class.Status == "active" && allowsSchool(class.SchoolID) {
			hasClass = true
			break
		}
	}
	return hasGrade && hasClass
}

const onboardingPlatformTenantID = "00000000-0000-0000-0000-000000000001"
