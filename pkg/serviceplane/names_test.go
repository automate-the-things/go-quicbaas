package serviceplane

import (
	"strings"
	"testing"
)

func TestIsDNSLabel(t *testing.T) {
	for s, want := range map[string]bool{
		"a": true, "blue": true, "0": true, "web-1": true, "a--b": true,
		strings.Repeat("a", 63): true,
		strings.Repeat("a", 64): false,
		"":                      false, "-a": false, "a-": false, "Blue": false, "a.b": false,
		"a_b": false, "a/b": false, "a\n": false, "é": false,
	} {
		if got := IsDNSLabel(s); got != want {
			t.Errorf("IsDNSLabel(%q) = %v, want %v", s, got, want)
		}
	}
}
