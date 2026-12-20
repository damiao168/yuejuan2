package auth

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/db"
)

func (s *MemoryStore) ReadAccountProfile(ctx context.Context, tenantID, userID string) (AccountProfile, error) {
	user, err := s.FindUserByID(ctx, tenantID, userID)
	if err != nil {
		return AccountProfile{}, err
	}
	return AccountProfile{ID: user.ID, Username: user.Username, DisplayName: user.DisplayName,
		PhoneMasked: MaskPhone(user.PhoneNormalized), EmployeeNo: user.EmployeeNo,
		SchoolID: user.SchoolID, TeachingSubjects: append([]string{}, user.TeachingSubjects...)}, nil
}

func (s *PostgresStore) ReadAccountProfile(ctx context.Context, tenantID, userID string) (AccountProfile, error) {
	var profile AccountProfile
	var phone string
	// 本人资料按会话身份直接读取；登录查询没有学科投影，也不应为查看资料多读取密码哈希。
	err := s.db.QueryRowContext(ctx, `
SELECT u.id::text, u.username, u.display_name, COALESCE(u.phone_normalized,''),
       COALESCE(u.employee_no,''), COALESCE(u.school_id::text,''), u.teaching_subjects
FROM app_user u JOIN tenant t ON t.id=u.tenant_id
WHERE u.tenant_id=$1::uuid AND u.id=$2::uuid AND u.status='active' AND u.deleted_at IS NULL
  AND t.status='active' AND t.deleted_at IS NULL
`, tenantID, userID).Scan(&profile.ID, &profile.Username, &profile.DisplayName, &phone,
		&profile.EmployeeNo, &profile.SchoolID, pqArray(&profile.TeachingSubjects))
	if errors.Is(err, sql.ErrNoRows) {
		return AccountProfile{}, ErrInvalidCredentials
	}
	if err != nil {
		return AccountProfile{}, err
	}
	profile.PhoneMasked = MaskPhone(phone)
	return profile, nil
}

func (p UpdateAccountProfileInput) normalized() (UpdateManagedUserProfileInput, error) {
	// 复用人员资料的校验规则，但本人输入不包含学科，不能替换管理员维护的任教资格。
	return normalizeManagedProfileInput(UpdateManagedUserProfileInput{
		DisplayName: p.DisplayName, EmployeeNo: p.EmployeeNo, Phone: p.Phone,
		ExpectedDisplayName: p.ExpectedDisplayName, ExpectedEmployeeNo: p.ExpectedEmployeeNo, ExpectedPhoneMasked: p.ExpectedPhoneMasked,
	})
}

func validateOwnProfile(user ManagedUser, studentBound bool, input UpdateManagedUserProfileInput) error {
	if IsServiceUser(User{Roles: user.Roles}) {
		return ErrUserStatusForbidden
	}
	// 学生使用学号登录，不可通过本人资料占用教职工号。兼顾仅有旧学生角色和仅保留学籍绑定的账号。
	// 姓名修改只影响账号显示名，不回写学籍。
	if (studentBound || slices.Contains(user.Roles, "student")) && user.EmployeeNo != input.EmployeeNo {
		return ErrUserStatusForbidden
	}
	return validateExpectedProfile(user, input)
}

func updatedAccountProfile(user ManagedUser, changed bool, err error) (AccountProfile, bool, error) {
	if err != nil {
		return AccountProfile{}, false, err
	}
	// 从锁内快照返回结果，避免提交后再次查询读到他人的后续修改。
	return AccountProfile{
		ID: user.ID, Username: user.Username, DisplayName: user.DisplayName, EmployeeNo: user.EmployeeNo,
		PhoneMasked: user.PhoneMasked, SchoolID: user.SchoolID, TeachingSubjects: append([]string{}, user.TeachingSubjects...), Roles: append([]string{}, user.Roles...),
	}, changed, nil
}

// UpdateAccountProfile 只锁定已认证租户中的本人。等待账户锁期间，管理员可能已停用账号或撤销凭据，
// 所以取得账户锁后再次验证当前会话，再与管理入口共用资料提交和撤销事务。
func (s *PostgresStore) UpdateAccountProfile(ctx context.Context, actor User, tokenHash string, patch UpdateAccountProfileInput) (AccountProfile, bool, error) {
	input, err := patch.normalized()
	if err != nil {
		return AccountProfile{}, false, err
	}
	if tenantID, bound := db.TenantFromContext(ctx); bound && tenantID != actor.TenantID {
		return AccountProfile{}, false, ErrUnauthenticated
	}
	ctx = db.WithTenant(ctx, actor.TenantID)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return AccountProfile{}, false, err
	}
	defer tx.Rollback()
	user, err := loadManagedAccessUser(ctx, tx, actor.TenantID, actor.ID)
	if errors.Is(err, ErrManagedUserNotFound) {
		return AccountProfile{}, false, ErrUnauthenticated
	}
	if err != nil {
		return AccountProfile{}, false, err
	}
	var oldPhone string
	var studentBound bool
	// 身份查询只返回只读投影。资料保存还要锁定会话行，防止校验后和撤销操作交错。
	err = tx.QueryRowContext(ctx, `
SELECT COALESCE(u.phone_normalized,''), u.student_id IS NOT NULL
FROM auth_session s
JOIN app_user u ON u.tenant_id=s.tenant_id AND u.id=s.user_id
JOIN tenant t ON t.id=u.tenant_id
WHERE s.token_hash=$1 AND s.expires_at>greatest($2,statement_timestamp())
  AND s.revoked_at IS NULL AND s.locked_at IS NULL AND s.security_epoch=u.security_epoch
  AND t.status='active' AND t.deleted_at IS NULL AND u.status='active' AND u.deleted_at IS NULL
  AND u.tenant_id=$3::uuid AND u.id=$4::uuid AND NOT u.must_change_password
FOR UPDATE OF s`, tokenHash, time.Now().UTC(), actor.TenantID, actor.ID).Scan(&oldPhone, &studentBound)
	if errors.Is(err, sql.ErrNoRows) {
		return AccountProfile{}, false, ErrUnauthenticated
	}
	if err != nil {
		return AccountProfile{}, false, err
	}
	if err := validateOwnProfile(user, studentBound, input); err != nil {
		return AccountProfile{}, false, err
	}
	aliases := changedProfileAliases(user, oldPhone, input)
	if err := aliases.checkAvailable(ctx, tx, actor.TenantID, actor.ID); err != nil {
		return AccountProfile{}, false, err
	}
	return updatedAccountProfile(commitProfileUpdate(ctx, tx, actor.TenantID, user, oldPhone, input))
}

// UpdateAccountProfile 在同一写锁下核对会话、旧资料和登录别名。
// 本人资料不依赖学校管理范围，也不能把数据范围中的学校回填为账号所属学校。
func (s *MemoryStore) UpdateAccountProfile(_ context.Context, actor User, tokenHash string, patch UpdateAccountProfileInput) (AccountProfile, bool, error) {
	input, err := patch.normalized()
	if err != nil {
		return AccountProfile{}, false, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	session, ok := s.sessions[tokenHash]
	if !ok || session.TenantID != actor.TenantID || session.UserID != actor.ID || !session.LockedAt.IsZero() ||
		!session.ExpiresAt.After(time.Now()) || s.tenantStatuses[actor.TenantID] != "active" {
		return AccountProfile{}, false, ErrUnauthenticated
	}
	for key, target := range s.users {
		if target.TenantID != actor.TenantID || target.ID != actor.ID {
			continue
		}
		if target.Status != "active" || target.MustChangePassword || target.SecurityEpoch != session.SecurityEpoch {
			return AccountProfile{}, false, ErrUnauthenticated
		}
		user := managedUserFromMemory(target, target.SchoolID)
		if err := validateOwnProfile(user, false, input); err != nil {
			return AccountProfile{}, false, err
		}
		aliases := changedProfileAliases(user, target.PhoneNormalized, input)
		for _, other := range s.users {
			if other.TenantID == actor.TenantID && other.ID != actor.ID && other.Status != "deleted" && aliases.conflicts(other) {
				return AccountProfile{}, false, ErrIdentityExists
			}
		}
		return updatedAccountProfile(s.saveProfileLocked(key, target, user, input))
	}
	return AccountProfile{}, false, ErrUnauthenticated
}
