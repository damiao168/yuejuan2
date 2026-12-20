package org

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"edugrade-enterprise/services/api-gateway/internal/auth"
	"edugrade-enterprise/services/api-gateway/internal/db"
	"edugrade-enterprise/services/api-gateway/internal/pagination"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
)

type PostgresStore struct {
	db *sql.DB
}

func NewPostgresStore(db *sql.DB) *PostgresStore {
	return &PostgresStore{db: db}
}

// CreateTenant 在同一事务内创建租户、默认模型策略、角色权限和首个管理员。调用方须先校验平台开户权限。
func (s *PostgresStore) CreateTenant(ctx context.Context, input TenantProvision) (Tenant, error) {
	template, err := s.tenantGrantTemplate(ctx)
	if err != nil {
		return Tenant{}, err
	}
	id, err := uuid.NewRandom()
	if err != nil {
		return Tenant{}, err
	}
	tenantID := id.String()
	// 在开户事务开启前绑定服务端签发的新 ID。租户插入触发的默认策略也按该租户写入。
	ctx = db.WithTenant(ctx, tenantID)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Tenant{}, err
	}
	defer tx.Rollback()

	row := tx.QueryRowContext(ctx, `
INSERT INTO tenant (id, tenant_id, name, code, status)
VALUES ($1::uuid, $1::uuid, $2, $3, COALESCE(NULLIF($4::text, ''), 'active'))
RETURNING id::text, name, code, status
`, tenantID, input.Name, input.Code, input.Status)
	var out Tenant
	if err := row.Scan(&out.ID, &out.Name, &out.Code, &out.Status); err != nil {
		return Tenant{}, err
	}

	if err := applyTenantGrantTemplate(ctx, tx, out.ID, template); err != nil {
		return Tenant{}, err
	}

	var schoolID string
	if err := tx.QueryRowContext(ctx, `
INSERT INTO school (tenant_id, name, code, status)
VALUES ($1::uuid, $2, $3, 'active')
RETURNING id::text
`, out.ID, input.Name, input.Code).Scan(&schoolID); err != nil {
		return Tenant{}, err
	}
	var userID string
	if err := tx.QueryRowContext(ctx, `
INSERT INTO app_user (tenant_id, school_id, username, display_name, password_hash, status)
VALUES ($1::uuid, $2::uuid, $3, $4, $5, 'active')
RETURNING id::text
`, out.ID, schoolID, input.AdminUsername, input.AdminDisplayName, input.PasswordHash).Scan(&userID); err != nil {
		return Tenant{}, err
	}
	roleResult, err := tx.ExecContext(ctx, `
INSERT INTO user_role (tenant_id, user_id, role_id, data_scope)
  SELECT $1::uuid, $2::uuid, role.id,
         jsonb_build_object('scope', 'school', 'school_id', $3::text, 'school_name', $4::text)
FROM role
WHERE tenant_id = $1::uuid AND code = 'school_admin' AND deleted_at IS NULL
`, out.ID, userID, schoolID, input.Name)
	if err != nil {
		return Tenant{}, err
	}
	assigned, err := roleResult.RowsAffected()
	if err != nil || assigned != 1 {
		return Tenant{}, fmt.Errorf("school administrator role provisioning failed")
	}
	if err := tx.Commit(); err != nil {
		return Tenant{}, err
	}
	return out, nil
}

func (s *PostgresStore) ListTenants(ctx context.Context, tenantID string, canListAll bool, filter TenantListFilter) ([]Tenant, error) {
	query := `SELECT id::text, name, code, status FROM tenant WHERE deleted_at IS NULL`
	args := []any{}
	// 平台只能从目录取得列表列。普通成员继续用本租户连接，不能通过列表参数扩大范围。
	if canListAll {
		query = `SELECT id::text, name, code, status FROM public.platform_tenant_directory() WHERE true`
	} else {
		args = append(args, tenantID)
		query += fmt.Sprintf(` AND id = $%d::uuid`, len(args))
	}
	if filter.Query != "" {
		args = append(args, "%"+db.EscapeLikePattern(filter.Query)+"%")
		query += fmt.Sprintf(` AND (name ILIKE $%[1]d ESCAPE E'\\' OR code ILIKE $%[1]d ESCAPE E'\\')`, len(args))
	}
	if filter.CursorCode != "" && filter.CursorID != "" {
		if !canonicalOrganizationID(filter.CursorID) {
			return nil, pagination.ErrInvalidCursor
		}
		args = append(args, filter.CursorCode, filter.CursorID)
		query += fmt.Sprintf(` AND (code > $%d OR (code = $%d AND id > $%d::uuid))`, len(args)-1, len(args)-1, len(args))
	}
	limit := filter.Limit
	if limit <= 0 {
		limit = 51
	}
	args = append(args, limit)
	query += fmt.Sprintf(` ORDER BY code, id LIMIT $%d`, len(args))
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Tenant{}
	for rows.Next() {
		var item Tenant
		if err := rows.Scan(&item.ID, &item.Name, &item.Code, &item.Status); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

// UpdateTenantStatus 由路由先校验平台管理权限和近期认证。仅本次更新及其强审计进入目标租户，
// 操作人审计仍用原平台请求。允许重新启用已停用的租户，不能更新已删除的租户。
func (s *PostgresStore) UpdateTenantStatus(ctx context.Context, id string, status string) (Tenant, error) {
	if caller, ok := db.TenantFromContext(ctx); !ok || caller != auth.PlatformTenantID {
		return Tenant{}, auth.ErrForbidden
	}
	target, err := uuid.Parse(id)
	if err != nil {
		return Tenant{}, sql.ErrNoRows
	}
	tenantID := target.String()
	row := s.db.QueryRowContext(db.WithTenant(ctx, tenantID), `
UPDATE tenant SET status = $2, updated_at = now()
WHERE id = $1::uuid AND tenant_id = $1 AND deleted_at IS NULL
RETURNING id::text, name, code, status`, tenantID, status)
	var out Tenant
	if err := row.Scan(&out.ID, &out.Name, &out.Code, &out.Status); err != nil {
		return Tenant{}, err
	}
	return out, nil
}

func (s *PostgresStore) CreateSchool(ctx context.Context, tenantID string, input School) (School, error) {
	row := s.db.QueryRowContext(ctx, `
WITH school AS (
  INSERT INTO school (tenant_id, name, code, status) VALUES ($1, $2, $3, COALESCE(NULLIF($4, ''), 'active'))
  RETURNING id, tenant_id, name, code, education_stages, status
)
SELECT `+schoolProjection+` FROM school`+schoolCalendarJoins, tenantID, input.Name, input.Code, input.Status)
	out, err := scanSchoolProjection(row)
	if postgresConstraint(err, "23505", "school_tenant_id_code_key") {
		return School{}, ErrSchoolCodeConflict
	}
	return out, err
}

func (s *PostgresStore) ListSchools(ctx context.Context, tenantID string) ([]School, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+schoolProjection+` FROM school`+schoolCalendarJoins+`
WHERE school.tenant_id = $1 AND school.deleted_at IS NULL ORDER BY school.created_at DESC`, tenantID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []School{}
	for rows.Next() {
		item, err := scanSchoolProjection(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

const schoolProjection = `school.id::text, school.tenant_id::text, school.name, school.code, school.education_stages, school.status, ` + schoolCalendarFields

func scanSchoolProjection(row interface{ Scan(...any) error }) (School, error) {
	var out School
	var stages []byte
	var calendar schoolCalendar
	if err := row.Scan(&out.ID, &out.TenantID, &out.Name, &out.Code, &stages, &out.Status, &calendar.startMonth, &calendar.configuredYear, &calendar.localDate); err != nil {
		return School{}, err
	}
	// 历史 JSON null 继续表示未设置阶段。类型错误可能留下不完整数组，不能作为成功的学校资料返回。
	if err := json.Unmarshal(stages, &out.EducationStages); err != nil {
		return School{}, fmt.Errorf("decode school education stages: %w", err)
	}
	out.CurrentAcademicYearStart = calendar.startYear()
	return out, nil
}

func (s *PostgresStore) ListAcademicYears(ctx context.Context, tenantID, schoolID string) ([]AcademicYear, error) {
	school, ok := db.OptionalCanonicalUUIDFilter(schoolID)
	if !ok {
		return []AcademicYear{}, nil
	}
	// 读取时标明有效学年，使接口随租户日历换年。表内的标记继续表示存量学校覆盖。
	rows, err := s.db.QueryContext(ctx, `SELECT ay.id::text,ay.tenant_id::text,ay.school_id::text,ay.name,ay.start_year,ay.end_year,ay.starts_at::text,ay.ends_at::text,ay.status,`+schoolCalendarFields+`
FROM academic_year ay
JOIN school ON school.tenant_id=ay.tenant_id AND school.id=ay.school_id`+schoolCalendarJoins+`
WHERE ay.tenant_id=$1 AND ay.deleted_at IS NULL AND ($2::uuid IS NULL OR ay.school_id=$2::uuid) ORDER BY ay.start_year DESC`, tenantID, school)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []AcademicYear{}
	for rows.Next() {
		var item AcademicYear
		var calendar schoolCalendar
		if err := rows.Scan(&item.ID, &item.TenantID, &item.SchoolID, &item.Name, &item.StartYear, &item.EndYear, &item.StartsAt, &item.EndsAt, &item.Status, &calendar.startMonth, &calendar.configuredYear, &calendar.localDate); err != nil {
			return nil, err
		}
		item.IsCurrent = item.StartYear == calendar.startYear()
		out = append(out, item)
	}
	return out, rows.Err()
}

func (s *PostgresStore) ListGradeCohorts(ctx context.Context, tenantID, schoolID string) ([]GradeCohort, error) {
	school, ok := db.OptionalCanonicalUUIDFilter(schoolID)
	if !ok {
		return []GradeCohort{}, nil
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id::text,tenant_id::text,school_id::text,education_stage,entry_year,expected_graduation_year,name,status FROM grade_cohort WHERE tenant_id=$1 AND deleted_at IS NULL AND ($2::uuid IS NULL OR school_id=$2::uuid) ORDER BY entry_year DESC`, tenantID, school)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []GradeCohort{}
	for rows.Next() {
		var item GradeCohort
		if err := rows.Scan(&item.ID, &item.TenantID, &item.SchoolID, &item.EducationStage, &item.EntryYear, &item.ExpectedGraduationYear, &item.Name, &item.Status); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

func (s *PostgresStore) CreateGrade(ctx context.Context, tenantID string, input Grade) (Grade, error) {
	if err := validateGradeInput(input); err != nil {
		return Grade{}, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Grade{}, err
	}
	defer tx.Rollback()
	if err = lockGradeSchool(ctx, tx, tenantID, input.SchoolID); err != nil {
		return Grade{}, err
	}
	calendar, err := readSchoolCalendar(ctx, tx, tenantID, input.SchoolID)
	if err != nil {
		return Grade{}, err
	}
	schoolYear := calendar.startYear()
	input, err = normalizeCurrentGrade(input, schoolYear)
	if err != nil {
		return Grade{}, err
	}
	existing, err := schoolGradesTx(ctx, tx, tenantID, input.SchoolID)
	if err != nil {
		return Grade{}, err
	}
	if err = validateCurrentGradeConflict(input, existing, schoolYear, true); err != nil {
		return Grade{}, err
	}
	// 固定入学届别只在新建时确定；同校检查与插入共用父锁，不允许并发追加同届年度记录。
	// 日期沿用本次校验的租户开学月；自动建立学年不设置 is_current，避免日历换年后继续锁定旧学年。
	row := tx.QueryRowContext(ctx, `
WITH parent_school AS (
  SELECT id FROM school WHERE tenant_id=$1 AND id=$2::uuid AND deleted_at IS NULL
), school_stage AS (
  UPDATE school target
  SET education_stages=(
    SELECT jsonb_agg(stage ORDER BY stage)
    FROM (
      SELECT DISTINCT jsonb_array_elements_text(target.education_stages || jsonb_build_array($6::text)) AS stage
    ) stages
  ),updated_at=now()
  FROM parent_school
  WHERE target.id=parent_school.id
  RETURNING target.id
), year_row AS (
  INSERT INTO academic_year(tenant_id,school_id,name,start_year,end_year,starts_at,ends_at)
  SELECT $1,parent_school.id,$5::text||'学年',$9::int,$9::int+1,
    make_date($9::int,$10::int,1),make_date($9::int+1,$10::int,1)-1
  FROM parent_school CROSS JOIN school_stage
  ON CONFLICT(tenant_id,school_id,start_year) DO UPDATE SET updated_at=now()
  RETURNING id
), cohort_row AS (
  INSERT INTO grade_cohort(tenant_id,school_id,education_stage,entry_year,expected_graduation_year,name)
  SELECT $1,parent_school.id,$6,$8::int,$8::int+3,$8::int::text||'级'
  FROM parent_school
  ON CONFLICT(tenant_id,school_id,education_stage,entry_year) DO UPDATE SET updated_at=now()
  RETURNING id,entry_year
)
, inserted AS (INSERT INTO grade (tenant_id,school_id,name,level_no,academic_year,education_stage,academic_year_id,grade_cohort_id,status)
SELECT $1,parent_school.id,$3,$4,$5,$6,year_row.id,cohort_row.id,COALESCE(NULLIF($7,''),'active')
FROM parent_school CROSS JOIN year_row CROSS JOIN cohort_row
RETURNING id::text,tenant_id::text,school_id::text,name,COALESCE(level_no,0),COALESCE(academic_year,''),education_stage,academic_year_id::text,grade_cohort_id::text,status
) SELECT inserted.*,cohort_row.entry_year FROM inserted CROSS JOIN cohort_row
`, tenantID, input.SchoolID, input.Name, input.LevelNo, input.AcademicYear, input.EducationStage, input.Status, input.EntryYear, schoolYear, calendar.startMonth)
	var out Grade
	if err := row.Scan(&out.ID, &out.TenantID, &out.SchoolID, &out.Name, &out.LevelNo, &out.AcademicYear, &out.EducationStage, &out.AcademicYearID, &out.GradeCohortID, &out.Status, &out.EntryYear); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Grade{}, ErrInvalidParent
		}
		return Grade{}, err
	}
	if err = tx.Commit(); err != nil {
		return Grade{}, err
	}
	return out, nil
}

func (s *PostgresStore) ListGrades(ctx context.Context, tenantID string, schoolID string) ([]Grade, error) {
	query := `SELECT g.id::text,g.tenant_id::text,g.school_id::text,g.name,COALESCE(g.level_no,0),COALESCE(g.academic_year,''),g.education_stage,g.academic_year_id::text,g.grade_cohort_id::text,g.status,cohort.entry_year FROM grade g JOIN grade_cohort cohort ON cohort.tenant_id=g.tenant_id AND cohort.id=g.grade_cohort_id WHERE g.tenant_id=$1 AND g.deleted_at IS NULL`
	args := []any{tenantID}
	if schoolID != "" {
		query += ` AND g.school_id = $2`
		args = append(args, schoolID)
	}
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Grade{}
	for rows.Next() {
		var item Grade
		if err := rows.Scan(&item.ID, &item.TenantID, &item.SchoolID, &item.Name, &item.LevelNo, &item.AcademicYear, &item.EducationStage, &item.AcademicYearID, &item.GradeCohortID, &item.Status, &item.EntryYear); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

func (s *PostgresStore) CreateClass(ctx context.Context, tenantID string, input Class) (Class, error) {
	if !canonicalOrganizationID(input.SchoolID) || !canonicalOrganizationID(input.GradeID) {
		return Class{}, ErrInvalidParent
	}
	// 创建与软删除共用父年级行锁，等待删除提交后重新检查 deleted_at。
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Class{}, err
	}
	defer tx.Rollback()
	var cohortID string
	// 与整届删除保持 cohort→grade 的锁顺序，避免跨年度班级插入和删除互相漏检。
	err = tx.QueryRowContext(ctx, `SELECT cohort.id::text FROM grade_cohort cohort JOIN grade g ON g.tenant_id=cohort.tenant_id AND g.grade_cohort_id=cohort.id WHERE g.tenant_id=$1 AND g.id=$2::uuid AND g.school_id=$3::uuid AND g.deleted_at IS NULL FOR SHARE OF cohort`, tenantID, input.GradeID, input.SchoolID).Scan(&cohortID)
	if errors.Is(err, sql.ErrNoRows) {
		return Class{}, ErrInvalidParent
	}
	if err != nil {
		return Class{}, err
	}
	row := tx.QueryRowContext(ctx, `
WITH parent_school AS (
  SELECT id FROM school WHERE tenant_id = $1 AND id = $2::uuid AND deleted_at IS NULL
),
parent_grade AS (
  SELECT id,academic_year_id,grade_cohort_id FROM grade WHERE tenant_id = $1 AND id = $3::uuid AND school_id = $2::uuid AND deleted_at IS NULL FOR SHARE
)
INSERT INTO school_class (tenant_id,school_id,grade_id,academic_year_id,grade_cohort_id,class_no,name,code,status)
SELECT $1,parent_school.id,parent_grade.id,parent_grade.academic_year_id,parent_grade.grade_cohort_id,NULLIF($7,0),$4,$5,COALESCE(NULLIF($6,''),'active')
FROM parent_school
CROSS JOIN parent_grade
RETURNING id::text,tenant_id::text,school_id::text,grade_id::text,academic_year_id::text,grade_cohort_id::text,COALESCE(class_no,0),name,code,status
`, tenantID, input.SchoolID, input.GradeID, input.Name, input.Code, input.Status, input.ClassNo)
	var out Class
	if err := row.Scan(&out.ID, &out.TenantID, &out.SchoolID, &out.GradeID, &out.AcademicYearID, &out.GradeCohortID, &out.ClassNo, &out.Name, &out.Code, &out.Status); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Class{}, ErrInvalidParent
		}
		if postgresConstraint(err, "23505", "school_class_tenant_id_grade_id_code_key") {
			return Class{}, ErrClassCodeConflict
		}
		return Class{}, err
	}
	if err = tx.Commit(); err != nil {
		return Class{}, err
	}
	return out, nil
}

func (s *PostgresStore) ListClasses(ctx context.Context, tenantID string, gradeID string) ([]Class, error) {
	query := `SELECT id::text,tenant_id::text,school_id::text,grade_id::text,academic_year_id::text,grade_cohort_id::text,COALESCE(class_no,0),name,code,status FROM school_class WHERE tenant_id=$1 AND deleted_at IS NULL`
	args := []any{tenantID}
	if gradeID != "" {
		query += ` AND grade_id = $2`
		args = append(args, gradeID)
	}
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Class{}
	for rows.Next() {
		var item Class
		if err := rows.Scan(&item.ID, &item.TenantID, &item.SchoolID, &item.GradeID, &item.AcademicYearID, &item.GradeCohortID, &item.ClassNo, &item.Name, &item.Code, &item.Status); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

func (s *PostgresStore) CreateStudent(ctx context.Context, tenantID string, input Student) (Student, error) {
	return createStudentRecord(ctx, s.db, tenantID, input)
}

type studentQueryer interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func createStudentRecord(ctx context.Context, query studentQueryer, tenantID string, input Student) (Student, error) {
	if !canonicalOrganizationID(input.SchoolID) || !canonicalOrganizationID(input.ClassID) {
		return Student{}, ErrInvalidParent
	}
	// 低层名册入口供内部数据准备使用；HTTP 新增通过外层事务同时开通账号。
	// 锁住目标班级直到学生和初始学籍一并提交，防止空班删除漏过新学生。
	row := query.QueryRowContext(ctx, `
WITH parent_school AS (
  SELECT id FROM school WHERE tenant_id = $1 AND id = $2::uuid AND deleted_at IS NULL
),
parent_class AS (
  SELECT cls.id,cls.academic_year_id,cls.grade_cohort_id,cohort.entry_year,year.starts_at
  FROM (
    SELECT id,tenant_id,academic_year_id,grade_cohort_id
    FROM school_class WHERE tenant_id = $1 AND id = $3::uuid AND school_id = $2::uuid AND deleted_at IS NULL FOR SHARE
  ) cls
  JOIN grade_cohort cohort ON cohort.tenant_id=cls.tenant_id AND cohort.id=cls.grade_cohort_id
  JOIN academic_year year ON year.tenant_id=cls.tenant_id AND year.id=cls.academic_year_id
), inserted AS (
  INSERT INTO student (tenant_id,school_id,class_id,student_no,name,gender,status,admission_year)
  SELECT $1,parent_school.id,parent_class.id,$4,$5,$6,COALESCE(NULLIF($7,''),'active'),parent_class.entry_year
  FROM parent_school CROSS JOIN parent_class
  RETURNING *
), enrollment AS (
  INSERT INTO student_enrollment(tenant_id,school_id,student_id,academic_year_id,grade_cohort_id,class_id,status,start_date)
  SELECT inserted.tenant_id,inserted.school_id,inserted.id,parent_class.academic_year_id,parent_class.grade_cohort_id,parent_class.id,'enrolled',parent_class.starts_at
  FROM inserted CROSS JOIN parent_class RETURNING id
)
SELECT inserted.id::text,inserted.tenant_id::text,inserted.school_id::text,parent_class.id::text,
  parent_class.academic_year_id::text,parent_class.grade_cohort_id::text,inserted.student_no,inserted.name,
  COALESCE(inserted.gender,''),inserted.status,COALESCE(inserted.admission_year,0)
FROM inserted CROSS JOIN parent_class CROSS JOIN enrollment
`, tenantID, input.SchoolID, input.ClassID, input.StudentNo, input.Name, input.Gender, input.Status)
	var out Student
	if err := row.Scan(&out.ID, &out.TenantID, &out.SchoolID, &out.ClassID, &out.AcademicYearID, &out.GradeCohortID, &out.StudentNo, &out.Name, &out.Gender, &out.Status, &out.AdmissionYear); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Student{}, ErrInvalidParent
		}
		if postgresConstraint(err, "23505", "student_tenant_id_school_id_student_no_key") {
			return Student{}, ErrStudentNoConflict
		}
		return Student{}, err
	}
	out.AccountStatus = "not_provisioned"
	return out, nil
}

func postgresConstraint(err error, code string, constraint string) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == code && pgErr.ConstraintName == constraint
}

func (s *PostgresStore) ListStudents(ctx context.Context, tenantID string, filter StudentListFilter) ([]Student, error) {
	class, valid := db.OptionalCanonicalUUIDFilter(filter.ClassID)
	if !valid {
		return []Student{}, nil
	}
	cursor, valid := db.OptionalCanonicalUUIDFilter(filter.CursorID)
	if !valid {
		return nil, pagination.ErrInvalidCursor
	}
	// 本人和所授权班级为并集。无效的本人编号只能令本人分支失效，不能扩大班级范围。
	student, valid := db.OptionalCanonicalUUIDFilter(filter.StudentID)
	if !valid {
		student = nil
	}

	// 当前在读关系优先于存档学年；跨年转班后不能因为旧学年仍标为 current 而回显已转出的班级。
	query := studentProjectionSQL + ` WHERE st.tenant_id=$1 AND st.deleted_at IS NULL
  AND ($2::uuid IS NULL OR current_enrollment.class_id=$2::uuid)
  AND ($3='' OR st.student_no ILIKE '%'||$3||'%' ESCAPE E'\\' OR st.name ILIKE '%'||$3||'%' ESCAPE E'\\')
  AND ($5::uuid IS NULL OR (st.student_no,st.id)>($4,$5::uuid))
  AND (NOT $6 OR current_enrollment.class_id = ANY($7::uuid[]) OR st.id=$8::uuid)`
	args := []any{tenantID, class, db.EscapeLikePattern(filter.Query), filter.CursorStudentNo, cursor, filter.RestrictClasses, db.CanonicalUUIDFilters(filter.ClassIDs), student}
	if len(filter.StudentIDs) > 0 {
		placeholders := make([]string, len(filter.StudentIDs))
		for index, id := range filter.StudentIDs {
			placeholders[index] = fmt.Sprintf("$%d::uuid", len(args)+1)
			args = append(args, id)
		}
		query += ` AND st.id IN (` + strings.Join(placeholders, ",") + `)`
	}
	args = append(args, filter.Limit)
	query += fmt.Sprintf(" ORDER BY st.student_no ASC, st.id ASC LIMIT NULLIF($%d, 0)", len(args))
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Student{}
	for rows.Next() {
		item, err := scanStudentProjection(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

func (s *PostgresStore) UpdateStudentStatus(ctx context.Context, tenantID string, id string, status string) (Student, error) {
	return s.UpdateStudent(ctx, tenantID, id, StudentPatch{Status: &status})
}
