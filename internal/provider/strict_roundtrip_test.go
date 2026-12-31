package provider

import (
	"strings"
	"testing"
)

func TestStrictRuleRoundTrip(t *testing.T) {
	g := Group{Members: []string{"a/m", "b/m"}}
	original := Rule{Use: "a/m", More: []string{"b/m"}, Tokens: 5, Strict: true}
	got, _, _, err := ParseRule(g, strings.Fields(original.Line()))
	if err != nil || !got.Strict || got.Line() != original.Line() {
		t.Fatalf("strict rule lost on edit: %q, %v", got.Line(), err)
	}
	if _, _, _, err := ParseRule(g, []string{"use=a/m", "images", "strict=typo"}); err == nil {
		t.Fatal("accepted invalid strict flag")
	}
}
