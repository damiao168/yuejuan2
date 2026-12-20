package db

import "strings"

var likePatternEscaper = strings.NewReplacer("\\", "\\\\", "%", "\\%", "_", "\\_")

// EscapeLikePattern 转义按字面匹配的用户文本。查询显式以反斜杠作为 ESCAPE，
// 并在转义后按需添加前后通配符。空字符串原样返回，便于保留无筛选条件。
func EscapeLikePattern(raw string) string {
	return likePatternEscaper.Replace(raw)
}
