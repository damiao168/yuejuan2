package auth

import (
	"context"
	"database/sql"
	"strings"
)

// 登录同时匹配用户名、工号和规范化手机号。各列的唯一索引无法阻止把工号改成别人的用户名。
// 仅检查本次新增的别名，避免历史重名妨碍修改姓名或解绑旧工号。
type profileAliases struct {
	employee, employeePhone, phone string
}

func changedProfileAliases(user ManagedUser, oldPhone string, input UpdateManagedUserProfileInput) profileAliases {
	var aliases profileAliases
	if input.EmployeeNo != user.EmployeeNo {
		aliases.employee = input.EmployeeNo
		aliases.employeePhone, _ = NormalizePhone(input.EmployeeNo)
	}
	if input.Phone != nil && *input.Phone != oldPhone {
		aliases.phone = *input.Phone
	}
	return aliases
}

func (a profileAliases) conflicts(other UserWithPassword) bool {
	if a.employee != "" && (other.Username == a.employee || other.EmployeeNo == a.employee) ||
		a.employeePhone != "" && other.PhoneNormalized == a.employeePhone {
		return true
	}
	if a.phone == "" {
		return false
	}
	username, _ := NormalizePhone(other.Username)
	employee, _ := NormalizePhone(other.EmployeeNo)
	return a.phone == other.PhoneNormalized || a.phone == username || a.phone == employee
}

func (a profileAliases) checkAvailable(ctx context.Context, tx *sql.Tx, tenantID, userID string) error {
	if a.employee == "" && a.phone == "" {
		return nil
	}
	// 同租户的自助别名变更依次查重，避免两个账号同时把相同值分别写入工号和手机号。
	// 跨列检查只覆盖参与该锁的写入路径，同列冲突仍由唯一索引兜底。
	if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1,0))`, tenantID+"|profile-alias"); err != nil {
		return err
	}
	// 反查工号、用户名时须兼容 NormalizePhone 支持的国内号码前缀和分隔符。
	var formats []string
	if a.phone != "" {
		formats = append(formats, a.phone)
		if local, ok := strings.CutPrefix(a.phone, "+86"); ok {
			formats = append(formats, "0086"+local)
			if len(local) == 11 {
				formats = append(formats, "86"+local)
				if strings.HasPrefix(local, "1") {
					formats = append(formats, local)
				}
			}
		}
	}
	var taken bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS (
  SELECT 1 FROM app_user
  WHERE tenant_id=$1::uuid AND id<>$2::uuid AND deleted_at IS NULL AND (
    ($3<>'' AND (username=$3 OR employee_no=$3))
    OR phone_normalized IN (NULLIF($4,''), NULLIF($5,''))
    OR ($5<>'' AND (
      regexp_replace(username,'[[:space:]()-]','','g')=ANY($6::text[])
      OR regexp_replace(employee_no,'[[:space:]()-]','','g')=ANY($6::text[])
    ))
  )
)`, tenantID, userID, a.employee, a.employeePhone, a.phone, formats).Scan(&taken)
	if err != nil {
		return err
	}
	if taken {
		return ErrIdentityExists
	}
	return nil
}
