package gateway

import (
	"encoding/json"
	"github.com/yetone/magpie/internal/provider"
	"testing"
)

func TestStrictRuleScope(t *testing.T) {
	var g provider.Group
	if err := json.Unmarshal([]byte(`{"members":["a/m","b/m","c/m"],"rules":[{"use":"a/m","more":["b/m"],"strict":true},{"use":"c/m"}]}`), &g); err != nil {
		t.Fatal(err)
	}
	ms := []provider.Member{{ID: "a/m"}, {ID: "b/m"}, {ID: "c/m"}}
	for _, tc := range []struct {
		n           int
		use         string
		start, want int
	}{{1, "a/m", 0, 2}, {1, "a/m", 1, 1}, {1, "a/m", 2, 0}, {2, "c/m", 0, 3}, {0, "", 0, 3}} {
		got := strictMembers(g, &RuleHit{N: tc.n, Use: tc.use}, ms[tc.start:])
		if len(got) != tc.want {
			t.Fatalf("%+v got %d", tc, len(got))
		}
		if tc.n == 1 {
			for _, m := range got {
				if m.ID == "c/m" {
					t.Fatal("cross-rule fallback")
				}
			}
		}
	}
}

func TestStrictOverlap(t *testing.T) {
	g := provider.Group{Rules: []provider.Rule{{Use: "group/B", More: []string{"group/A"}, Strict: true}}}
	ms := []provider.Member{
		{ID: "group/A", Model: "shared", At: 1, Also: []provider.Member{{ID: "group/B", Model: "shared", At: 3}}},
		{ID: "group/B", Model: "first", At: 2},
		{ID: "other", Model: "outside"},
	}
	got := strictMembers(g, &RuleHit{N: 1}, ms)
	if len(got) != 2 || got[0].At != 2 || got[1].At != 3 || got[1].ID != "group/B" {
		t.Fatalf("wrong strict order or scope: %v", got)
	}
}
