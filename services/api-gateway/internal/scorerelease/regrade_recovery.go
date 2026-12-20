package scorerelease

import (
	"encoding/json"
	"slices"
	"sort"
)

func sameRegradeFacts(expected, actual []SubmissionFact) bool {
	// 比较整份冻结事实及评分来源ID，不能以同分、同名或相同说明回认另一项历史复评。
	normalize := func(items []SubmissionFact) []SubmissionFact {
		out := slices.Clone(items)
		for i := range out {
			out[i].Questions = slices.Clone(out[i].Questions)
			sort.Slice(out[i].Questions, func(a, b int) bool { return out[i].Questions[a].QuestionID < out[i].Questions[b].QuestionID })
		}
		sort.Slice(out, func(i, j int) bool { return out[i].SubmissionID < out[j].SubmissionID })
		return out
	}
	left, leftErr := json.Marshal(normalize(expected))
	right, rightErr := json.Marshal(normalize(actual))
	return leftErr == nil && rightErr == nil && string(left) == string(right)
}
