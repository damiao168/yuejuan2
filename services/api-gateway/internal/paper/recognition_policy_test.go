package paper

import (
	"encoding/json"
	"testing"
)

func TestPaperRecognitionPolicyUsesMathOnlyFormulaRoute(t *testing.T) {
	mathPolicy, ok := paperRecognitionPolicy("数学")
	if !ok || !mathPolicy.FormulaEnabled || mathPolicy.Version != "paper-recognition.v6" || mathPolicy.FormulaMode != "managed_multimodal_api" {
		t.Fatalf("unexpected mathematics policy: %#v, ok=%v", mathPolicy, ok)
	}
	if mathPolicy.FormulaBatchSize != 0 || mathPolicy.FormulaBatchMode != "deployment_profile" || mathPolicy.MaxROIPaddingPixels != 96 || mathPolicy.MaxPaddingHeightRatio != .75 || mathPolicy.AcceptDetectorScore != .65 || mathPolicy.ValidationVersion != "latex-structure-render-v2" {
		t.Fatalf("mathematics policy did not snapshot the formula review thresholds: %#v", mathPolicy)
	}
	raw, _ := paperRecognitionPolicyJSON(mathPolicy)
	var snapshot map[string]json.RawMessage
	if err := json.Unmarshal(raw, &snapshot); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"layout_model", "primary_formula_model", "fallback_formula_model"} {
		if _, present := snapshot[key]; present {
			t.Errorf("managed API policy must not advertise a worker-local model through %s", key)
		}
	}
	chinesePolicy, ok := paperRecognitionPolicy("chinese")
	if !ok || chinesePolicy.FormulaEnabled || chinesePolicy.FormulaMode != "text_only" {
		t.Fatalf("unexpected chinese policy: %#v, ok=%v", chinesePolicy, ok)
	}
}

func TestPaperRecognitionPolicyHashIsDeterministic(t *testing.T) {
	policy, _ := paperRecognitionPolicy("mathematics")
	firstJSON, firstHash := paperRecognitionPolicyJSON(policy)
	secondJSON, secondHash := paperRecognitionPolicyJSON(policy)
	if string(firstJSON) != string(secondJSON) || firstHash == "" || firstHash != secondHash {
		t.Fatalf("policy snapshot is not deterministic")
	}
}
