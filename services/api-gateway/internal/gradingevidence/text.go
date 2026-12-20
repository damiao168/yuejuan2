// Package gradingevidence 提供 AI 评分结算与事后证据核验共用的规则。
package gradingevidence

import (
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

// TextIssue 表示引文核验的失败原因，空值表示该引文已定位到答案。
type TextIssue string

const (
	TextNotFound TextIssue = "evidence_text_not_found"
	TextTooShort TextIssue = "evidence_text_too_short"
)

// NormalizeText 统一排版差异，保留负号、小数点和分数线等决定数学含义的符号。
func NormalizeText(value string) string {
	return strings.Map(func(current rune) rune {
		if unicode.IsSpace(current) {
			return -1
		}
		return current
	}, strings.ToLower(norm.NFKC.String(value)))
}

// CheckTextQuote 要求引文出现在原答案中。答案中的单字或符号不足以支持得分点，
// 只有当它就是学生的完整简短答案时才接受。输入均须先经过 NormalizeText。
func CheckTextQuote(answer, quote string) TextIssue {
	if quote == "" || !strings.Contains(answer, quote) {
		return TextNotFound
	}
	meaningful := 0
	for _, current := range quote {
		if unicode.IsLetter(current) || unicode.IsNumber(current) || unicode.IsSymbol(current) {
			meaningful++
			if meaningful == 2 {
				return ""
			}
		}
	}
	if meaningful == 1 && quote == answer {
		return ""
	}
	return TextTooShort
}
