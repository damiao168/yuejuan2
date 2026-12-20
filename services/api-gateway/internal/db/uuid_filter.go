package db

import "github.com/google/uuid"

// OptionalCanonicalUUIDFilter 保留旧 UUID 文本等值查询的行为。空值表示未指定条件，其他非规范格式应返回空列表。
func OptionalCanonicalUUIDFilter(value string) (any, bool) {
	if value == "" {
		return nil, true
	}
	return value, IsCanonicalUUID(value)
}

// IsCanonicalUUID 只接受与 PostgreSQL uuid 文本输出相同的写法，保留旧等值查询的匹配范围。
func IsCanonicalUUID(value string) bool {
	parsed, err := uuid.Parse(value)
	return err == nil && parsed.String() == value
}

// CanonicalUUIDFilters 保留旧文本集合能匹配的值。丢弃其他格式，避免把无效授权值转换成可访问的记录。
func CanonicalUUIDFilters(values []string) []string {
	valid := make([]string, 0, len(values))
	for _, value := range values {
		if IsCanonicalUUID(value) {
			valid = append(valid, value)
		}
	}
	return valid
}
