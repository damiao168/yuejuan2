package scoreunit

import (
	"math"
	"testing"
)

func TestFromStoredPreservesDatabaseScale(t *testing.T) {
	for _, tc := range []struct {
		value float64
		want  Cent
	}{
		{value: 0, want: 0},
		{value: 0.01, want: 1},
		{value: 0.29, want: 29},
		{value: 999999.99, want: 99999999},
	} {
		got, ok := FromStored(tc.value)
		if !ok || got != tc.want || got.Float64() != tc.value {
			t.Fatalf("分数 %v 转换为 %v（合法 %t），预期为 %v", tc.value, got, ok, tc.want)
		}
	}
	for _, value := range []float64{-0.01, 0.001, 0.105, 1000000, math.Inf(1), math.NaN()} {
		if _, ok := FromStored(value); ok {
			t.Errorf("接受了无效分数 %v", value)
		}
	}
}
