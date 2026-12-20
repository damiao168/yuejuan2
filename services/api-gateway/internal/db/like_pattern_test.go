package db

import "testing"

func TestEscapeLikePattern(t *testing.T) {
	for _, tc := range []struct {
		name string
		raw  string
		want string
	}{
		{name: "empty"},
		{name: "plain", raw: " Grade 中文 ", want: " Grade 中文 "},
		{name: "percent", raw: "100%", want: `100\%`},
		{name: "underscore", raw: "A_B", want: `A\_B`},
		{name: "adjacent metacharacters", raw: `\%_`, want: `\\\%\_`},
		{name: "trailing backslash", raw: "A\\", want: "A\\\\"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := EscapeLikePattern(tc.raw); got != tc.want {
				t.Fatalf("EscapeLikePattern(%q) = %q, want %q", tc.raw, got, tc.want)
			}
		})
	}
}
