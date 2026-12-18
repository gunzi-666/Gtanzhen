package cron

import (
	"slices"
	"testing"
)

func TestUniqueCronTargets(t *testing.T) {
	got := parseIDs("2, 1,2, ,01,0,x,3")
	if !slices.Equal(got, []uint64{2, 1, 3}) {
		t.Fatalf("unexpected targets: %v", got)
	}
}
