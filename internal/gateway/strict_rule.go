package gateway

import (
	"slices"

	"github.com/yetone/magpie/internal/provider"
)

// Filter before planning so retries and quota reserves share the same scope.
// An all-strict group uses its first configured member when undecided, never
// the first currently available member. Manual picks remain authoritative.
func strictMembers(g provider.Group, h *RuleHit, ms []provider.Member) []provider.Member {
	if g.Routing == provider.Manual || len(g.Rules) == 0 {
		return ms
	}
	var allowed []string
	if h != nil && h.N > 0 && h.N <= len(g.Rules) && !h.Waits {
		r := g.Rules[h.N-1]
		if !r.Strict || r.Pause {
			return ms
		}
		allowed = r.Uses()
	} else {
		any := false
		for _, r := range g.Rules {
			if r.Pause {
				continue
			}
			if !r.Strict {
				return ms
			}
			any = true
		}
		if !any || len(g.Members) == 0 {
			return ms
		}
		allowed = g.Members[:1]
	}
	// Each expanded model belongs to its first allowed target only.
	// Use that location's path and order even when the model was
	// encountered earlier under a different subgroup.
	remaining := slices.Clone(ms)
	var out []provider.Member
	for _, id := range allowed {
		out = append(out, membersNamed(id, remaining)...)
		remaining = slices.DeleteFunc(remaining, func(m provider.Member) bool { return named(m, id) })
	}
	return out
}
