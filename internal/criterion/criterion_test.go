package criterion

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/lepinkainen/moviecatalog/internal/identify"
)

// page mimics the saved list: a film, a film without a spine, a box set with
// &nbsp; cells and an anthology without a year.
const page = `<html><body><table id="gridview"><tbody>
<tr class="gridFilm" data-role="grid-film" data-href="https://www.criterion.com/films/1333-2-or-3-things-i-know-about-her">
	<td class="g-spine">
		482
	</td>
	<td class="g-img"><img src="x.jpg" alt="2 or 3 Things I Know About Her" /></td>
	<td class="g-title"><span>2 or 3 Things I Know About Her

</span></td>
	<td class="g-director">
				Jean-Luc Godard
			</td>
	<td class="g-country">
					France<span class="g-country__comma">,</span>
		</span>
			</td>
	<td class="g-year">
				1967
			</td>
</tr>
<tr class="gridFilm" data-href="https://www.criterion.com/films/35120-20th-century-women">
	<td class="g-spine"> </td>
	<td class="g-title"><span>20th Century Women</span></td>
	<td class="g-director">Mike Mills</td>
	<td class="g-country">United States<span class="g-country__comma">,</span></td>
	<td class="g-year">2016</td>
</tr>
<tr class="gridFilm" data-href="https://www.criterion.com/boxsets/397-3-films-by-louis-malle">
	<td class="g-spine">327</td>
	<td class="g-title"><span>3 Films by Louis Malle</span></td>
	<td class="g-director">&nbsp;</td>
	<td class="g-country"></td>
	<td class="g-year">&nbsp;</td>
</tr>
<tr class="gridFilm" data-href="https://www.criterion.com/films/1-kennedy">
	<td class="g-spine">808</td>
	<td class="g-title"><span>The Kennedy Films of Robert Drew &amp; Associates</span></td>
	<td class="g-director">Robert Drew</td>
	<td class="g-country">United States<span class="g-country__comma">,</span></td>
	<td class="g-year"></td>
</tr>
</tbody></table></body></html>`

func TestParse(t *testing.T) {
	got, err := Parse(strings.NewReader(page))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 4 {
		t.Fatalf("got %d releases, want 4", len(got))
	}
	godard := got[0]
	if godard.Kind != KindFilm || godard.Spine == nil || *godard.Spine != 482 ||
		godard.Title != "2 or 3 Things I Know About Her" || godard.Director != "Jean-Luc Godard" ||
		len(godard.Countries) != 1 || godard.Countries[0] != "France" ||
		godard.Year == nil || *godard.Year != 1967 {
		t.Errorf("first row: %+v", godard)
	}
	if got[1].Spine != nil {
		t.Errorf("film without a spine got %d", *got[1].Spine)
	}
	box := got[2]
	if box.Kind != KindBoxset || box.Director != "" || box.Year != nil || box.Countries != nil {
		t.Errorf("box set: %+v", box)
	}
	if got[3].Title != "The Kennedy Films of Robert Drew & Associates" || got[3].Year != nil {
		t.Errorf("anthology: %+v", got[3])
	}
}

func TestParseRejectsOtherPages(t *testing.T) {
	// What the Cloudflare challenge returns instead of the list.
	if _, err := Parse(strings.NewReader(`<html><head><title>Just a moment...</title></head></html>`)); err == nil {
		t.Fatal("parsed a page without releases")
	}
}

// fakeTMDB serves /search/movie from results (by query, filtered by the year
// parameter), answering 429 to the first fails requests.
type fakeTMDB struct {
	results map[string][]identify.Candidate
	fails   atomic.Int32
}

func (f *fakeTMDB) client(t *testing.T) *identify.TMDB {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if f.fails.Add(-1) >= 0 {
			http.Error(w, "slow down", http.StatusTooManyRequests)
			return
		}
		type result struct {
			ID            int64  `json:"id"`
			Title         string `json:"title"`
			OriginalTitle string `json:"original_title"`
			ReleaseDate   string `json:"release_date"`
		}
		out := []result{}
		year := r.URL.Query().Get("year")
		for _, c := range f.results[r.URL.Query().Get("query")] {
			y := strconv.Itoa(*c.Year)
			if year == "" || year == y {
				out = append(out, result{c.ID, c.Title, c.OriginalTitle, y + "-01-01"})
			}
		}
		json.NewEncoder(w).Encode(map[string]any{"results": out})
	}))
	t.Cleanup(ts.Close)
	return &identify.TMDB{APIKey: "k", BaseURL: ts.URL, HTTP: ts.Client()}
}

func cand(id int64, title string, year int) identify.Candidate {
	return identify.Candidate{ID: id, Title: title, OriginalTitle: title, Year: &year}
}

func film(title string, year int, url string) Release {
	return Release{Kind: KindFilm, Title: title, Year: &year, URL: url}
}

func TestMatch(t *testing.T) {
	old := int64(999)
	releases := []Release{
		film("Dr. Strangelove, or: How I Learned to Stop Worrying and Love the Bomb", 1964, "u/strangelove"),
		film("Seven Samurai", 1954, "u/samurai"),   // TMDB says 1954: year search finds it
		film("Le samouraï", 1967, "u/samourai"),    // TMDB says 1968: found without the year
		film("M", 1931, "u/m"),                     // only a different film comes back
		film("Already Matched", 2000, "u/matched"), // reused from the earlier import
		{Kind: KindBoxset, Title: "3 Films by Louis Malle", URL: "u/box"},
		film("Eight Hours Don’t Make a Day", 1972, "u/eight"),                                   // searched with a plain '
		film("My Dinner with André", 1981, "u/andre"),                                           // TMDB drops the accent
		film("All That Money Can Buy (a.k.a. The Devil and Daniel Webster)", 1941, "u/webster"), // TMDB has the a.k.a.
	}
	retryDelay = time.Millisecond
	f := &fakeTMDB{results: map[string][]identify.Candidate{
		releases[0].Title:              {cand(935, "Dr. Strangelove or: How I Learned to Stop Worrying and Love the Bomb", 1964)},
		"Seven Samurai":                {cand(1, "Samurai Cop", 1954), cand(346, "Seven Samurai", 1954)},
		"Le samouraï":                  {cand(5511, "Le Samouraï", 1968)},
		"M":                            {cand(77, "Mommy", 1931)},
		"Eight Hours Don't Make a Day": {cand(88, "Eight Hours Don't Make a Day", 1972)},
		"My Dinner with André":         {cand(25, "My Dinner with Andre", 1981)},
		"The Devil and Daniel Webster": {cand(41, "The Devil and Daniel Webster", 1941)},
	}}
	f.fails.Store(2)
	sum, err := Match(context.Background(), f.client(t), releases, []Release{{URL: "u/matched", TMDBID: &old}}, 3)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]int64{"u/strangelove": 935, "u/samurai": 346, "u/samourai": 5511, "u/matched": 999,
		"u/eight": 88, "u/andre": 25, "u/webster": 41}
	for _, r := range releases {
		id, ok := want[r.URL]
		switch {
		case ok && (r.TMDBID == nil || *r.TMDBID != id):
			t.Errorf("%s: got %v, want %d", r.Title, r.TMDBID, id)
		case !ok && r.TMDBID != nil:
			t.Errorf("%s: matched %d, want none", r.Title, *r.TMDBID)
		}
	}
	if sum.Films != 8 || sum.Reused != 1 || sum.Matched != 6 || sum.Unmatched != 1 || sum.UnmatchedTitles[0] != "M (1931)" {
		t.Errorf("summary %+v", sum)
	}
}

func TestMatchStopsOnPermanentError(t *testing.T) {
	f := &failingSearch{}
	_, err := Match(context.Background(), f, []Release{film("A", 2000, "u/a")}, nil, 2)
	if err == nil {
		t.Fatal("no error")
	}
}

type failingSearch struct{}

func (failingSearch) Search(context.Context, string, string, *int) ([]identify.Candidate, error) {
	return nil, errors.New("401 Unauthorized")
}

// The committed list must parse and have matched films, or ByTMDB would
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
			if len(ByTMDB(*r.TMDBID)) == 0 {
				t.Fatalf("ByTMDB(%d) is empty", *r.TMDBID)
			}
		}
	}
	if matched < 1000 {
		t.Errorf("only %d matched films in criterion.json", matched)
	}
}
