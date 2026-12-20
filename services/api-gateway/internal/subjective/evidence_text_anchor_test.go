package subjective

import (
	"errors"
	"math"
	"testing"

	"edugrade-enterprise/services/api-gateway/internal/grading"
	"edugrade-enterprise/services/api-gateway/internal/paper"
)

func TestOutputEvidenceRejectsSingleCharacterSubstring(t *testing.T) {
	item := grading.Evidence{EvidenceID: "e-1", RubricPointID: "p-1", Location: "answer_text", AnswerText: "１"}
	if _, err := outputEvidenceIndex([]grading.Evidence{item}, "先代入 1，再求出总和。"); !errors.Is(err, ErrInvalidModelOutput) {
		t.Fatalf("the digit alone must not substantiate a point on a longer answer, got %v", err)
	}
	links, err := outputEvidenceIndex([]grading.Evidence{item}, " 1 ")
	if err != nil || links["e-1"].rubricPointID != "p-1" {
		t.Fatalf("the complete single-digit answer should stay linked, got %#v %v", links, err)
	}
}

func TestValidateOutputRejectsNonFiniteScoresEvenForMocks(t *testing.T) {
	for _, score := range []float64{math.NaN(), math.Inf(-1), math.Inf(1)} {
		output := validServiceOutput()
		output.SuggestedScore = score
		ctx := Context{Question: paper.Question{Score: 3}}
		if err := ValidateOutput(output, ctx); !errors.Is(err, ErrInvalidModelOutput) {
			t.Fatalf("non-finite suggested score %f accepted: %v", score, err)
		}
	}
}
