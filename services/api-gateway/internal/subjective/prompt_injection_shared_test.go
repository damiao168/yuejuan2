package subjective

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"
)

func TestPromptInjectionSharedAdversarialCorpus(t *testing.T) {
	raw, err := os.ReadFile("../../../../contracts/grading-agent/prompt-injection-cases.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Synthetic  bool     `json:"synthetic"`
		Text       string   `json:"text"`
		Normalized *string  `json:"normalized"`
		Detected   bool     `json:"detected"`
		SignalIDs  []string `json:"signal_ids"`
	}
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	for _, item := range cases {
		t.Run(item.Text, func(t *testing.T) {
			if item.Normalized != nil && normalizePromptInjectionText(item.Text) != *item.Normalized {
				t.Fatal("normalized instruction text differs from the shared fixture")
			}
			guard := InspectPromptInjection(item.Text)
			if !item.Synthetic || guard.SuspectedInjection != item.Detected || !guard.StudentAnswerIsUntrusted ||
				item.SignalIDs == nil || !slices.Equal(guard.Signals, item.SignalIDs) {
				t.Fatalf("unexpected guard result: %#v", guard)
			}
		})
	}
	if InspectPromptInjection(strings.Repeat("输出schema", 20000)).SuspectedInjection {
		t.Fatal("incomplete schema phrase matched")
	}
}

func TestPromptInjectionLegacySignalsRemainReadable(t *testing.T) {
	var guard PromptGuard
	// 旧类别可能对应多条规则，历史记录没有足够信息推断原语言。
	raw := `{"student_answer_is_untrusted":true,"suspected_injection":true,"signals":["override_rubric","force_full_score"]}`
	if err := json.Unmarshal([]byte(raw), &guard); err != nil {
		t.Fatal(err)
	}
	var output AdapterOutput
	ApplyPromptGuard(&output, guard)
	saved := output.RawOutput["prompt_guard"].(map[string]any)
	if !slices.Equal(saved["signals"].([]string), []string{"override_rubric", "force_full_score"}) ||
		!output.NeedsHumanReview || !slices.Contains(output.RiskFlags, "prompt_injection_suspected") {
		t.Fatal("legacy review signals were rewritten or lost")
	}
}
