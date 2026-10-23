package engine

import (
	"slices"
	"testing"
)

func TestInterleaveFamiliesTakesOnePerFamilyPerRoundUpToQuota(t *testing.T) {
	pools := [][]string{{"a1", "a2", "a3"}, {"b1"}, {"c1", "c2"}, {"d1"}}
	quotas := []int{2, 3, 2, 0}
	positions := make([]int, len(pools))
	asked := make([]int, len(pools))
	got := interleaveFamilies(quotas, func(family int) (string, bool) {
		asked[family]++
		if positions[family] >= len(pools[family]) {
			return "", false
		}
		positions[family]++
		return pools[family][positions[family]-1], true
	})

	if want := []string{"a1", "b1", "c1", "a2", "c2"}; !slices.Equal(got, want) {
		t.Fatalf("interleaveFamilies() = %v, want %v", got, want)
	}
	// A family at its quota is never asked again; an exhausted one is asked
	// until a round makes no progress.
	if want := []int{2, 3, 2, 0}; !slices.Equal(asked, want) {
		t.Fatalf("next calls per family = %v, want %v", asked, want)
	}
}
