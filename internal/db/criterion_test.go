package db

import "testing"

func TestCriterionEditions(t *testing.T) {
	sevenSamurai := int64(346) // spine 2 in the embedded list
	got := criterionEditions(MediaMovie, &sevenSamurai)
	if len(got) == 0 || got[0].Spine == nil || *got[0].Spine != 2 {
		t.Errorf("Seven Samurai: %+v", got)
	}
	// TV ids are a separate TMDB namespace.
	if got := criterionEditions(MediaTV, &sevenSamurai); got == nil || len(got) != 0 {
		t.Errorf("series: %#v, want an empty list", got)
	}
	if got := criterionEditions(MediaMovie, nil); got == nil || len(got) != 0 {
		t.Errorf("unmatched title: %#v, want an empty list", got)
	}
}
