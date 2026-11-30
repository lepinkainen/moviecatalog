package criterion

import (
	"encoding/json"
	"testing"
)

// The committed list must parse and have matched films, or Editions would
// panic or never hint.
func TestEmbeddedList(t *testing.T) {
	var l List
	if err := json.Unmarshal(listJSON, &l); err != nil {
		t.Fatal(err)
	}
	matched := 0
	for _, r := range l.Releases {
		if r.TMDBID != nil {
			matched++
			if len(Editions(*r.TMDBID)) == 0 {
				t.Fatalf("Editions(%d) is empty", *r.TMDBID)
			}
		}
	}
	if matched < 1000 {
		t.Errorf("only %d matched films in criterion.json", matched)
	}
}
