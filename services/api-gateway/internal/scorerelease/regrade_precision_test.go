package scorerelease

import (
	"math"
	"testing"
)

func TestRegradeTotalUsesStoredHundredths(t *testing.T) {
	fact := SubmissionFact{MaxScore: 35, Questions: make([]QuestionFact, 100)}
	for i := range fact.Questions {
		fact.Questions[i] = QuestionFact{Score: []float64{0.1, 0.2, 0.5, 0.6}[i%4], MaxScore: 1}
	}
	if !reconcileRegradeTotal(&fact) || fact.TotalScore != 35 {
		t.Fatalf("100 个百分位分数应精确得到 35 分，实际为 %v", fact.TotalScore)
	}
	for _, item := range []struct {
		name      string
		lastScore float64
	}{
		{name: "超出满分百分之一", lastScore: 0.61},
		{name: "超过百分位精度", lastScore: 0.601},
		{name: "非数值题分", lastScore: math.NaN()},
		{name: "超出存储范围", lastScore: 1e6},
	} {
		t.Run(item.name, func(t *testing.T) {
			invalid := cloneFact(fact)
			invalid.Questions[99].Score = item.lastScore
			if reconcileRegradeTotal(&invalid) || invalid.TotalScore != fact.TotalScore {
				t.Fatalf("无效核分不能覆盖已有总分，实际为 %v", invalid.TotalScore)
			}
		})
	}
}
