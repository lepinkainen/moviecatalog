package importer

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode"

	"golang.org/x/text/unicode/norm"

	"github.com/lepinkainen/moviecatalog/internal/criterion"
	"github.com/lepinkainen/moviecatalog/internal/db"
	"github.com/lepinkainen/moviecatalog/internal/identify"
)

// Searcher is the part of the TMDB client the import needs.
type Searcher interface {
	Search(ctx context.Context, mediaType, query string, year *int) ([]identify.Candidate, error)
}

// MatchSummary counts the outcome of Match.
type MatchSummary struct {
	Films, Reused, Matched, Unmatched int
	UnmatchedTitles                   []string // "Title (year)"
}

// Match fills TMDBID for every film in releases. A film found in previous
// (an earlier import, by Criterion URL) keeps its id without a search, so a
// corrected id in the JSON survives re-imports. Box sets are left alone.
func Match(ctx context.Context, tmdb Searcher, releases []criterion.Release, previous []criterion.Release, workers int) (MatchSummary, error) {
	known := make(map[string]*int64, len(previous))
	for _, p := range previous {
		if p.TMDBID != nil {
			known[p.URL] = p.TMDBID
		}
	}

	var sum MatchSummary
	var todo []int
	for i := range releases {
		r := &releases[i]
		if r.Kind != criterion.KindFilm {
			continue
		}
		sum.Films++
		if id, ok := known[r.URL]; ok {
			r.TMDBID = id
			sum.Reused++
			continue
		}
		todo = append(todo, i)
	}

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	jobs := make(chan int)
	var wg sync.WaitGroup
	var mu sync.Mutex
	var firstErr error
	for range max(workers, 1) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range jobs {
				id, err := matchOne(ctx, tmdb, releases[i])
				if err != nil {
					mu.Lock()
					if firstErr == nil {
						firstErr = err
						cancel()
					}
					mu.Unlock()
					continue
				}
				releases[i].TMDBID = id
			}
		}()
	}
	for _, i := range todo {
		select {
		case jobs <- i:
		case <-ctx.Done():
		}
	}
	close(jobs)
	wg.Wait()
	if firstErr != nil {
		return sum, firstErr
	}

	for _, i := range todo {
		r := releases[i]
		if r.TMDBID != nil {
			sum.Matched++
			continue
		}
		sum.Unmatched++
		year := "?"
		if r.Year != nil {
			year = fmt.Sprint(*r.Year)
		}
		sum.UnmatchedTitles = append(sum.UnmatchedTitles, fmt.Sprintf("%s (%s)", r.Title, year))
	}
	return sum, nil
}

// matchOne searches TMDB for a film. It searches with the year first, then
// without it (TMDB's release year sometimes differs from Criterion's), and
// accepts only a candidate whose title agrees and whose year is within one.
func matchOne(ctx context.Context, tmdb Searcher, r criterion.Release) (*int64, error) {
	if r.Year == nil {
		return nil, nil // anthologies and compilations; too ambiguous to match
	}
	for _, title := range queries(r.Title) {
		for _, year := range []*int{r.Year, nil} {
			cands, err := searchRetrying(ctx, tmdb, title, year)
			if err != nil {
				return nil, err
			}
			if c := pick(title, *r.Year, cands); c != nil {
				return &c.ID, nil
			}
		}
	}
	return nil, nil
}

var akaRe = regexp.MustCompile(`^(.*?)\s*\(a\.k\.a\.\s*(.*)\)$`)

// queries returns the titles to search for: Criterion's typographic quotes
// and dashes made plain (TMDB's search does not find "Don’t" for "Don't"),
// and both names of "All That Money Can Buy (a.k.a. The Devil and Daniel
// Webster)".
func queries(title string) []string {
	title = strings.NewReplacer("’", "'", "‘", "'", "“", `"`, "”", `"`, "—", " ", "–", " ").Replace(title)
	if m := akaRe.FindStringSubmatch(title); m != nil {
		return []string{m[1], m[2]}
	}
	return []string{title}
}

// retryDelay is the first pause after a transient TMDB error; it doubles.
var retryDelay = time.Second

func searchRetrying(ctx context.Context, tmdb Searcher, title string, year *int) ([]identify.Candidate, error) {
	delay := retryDelay
	for attempt := 1; ; attempt++ {
		cands, err := tmdb.Search(ctx, db.MediaMovie, title, year)
		if err == nil || !identify.IsTransient(err) || attempt == 5 {
			return cands, err
		}
		select {
		case <-time.After(delay):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		delay *= 2
	}
}

// pick returns the first candidate whose title equals the Criterion title,
// or failing that the first whose title contains it or is contained in it,
// in both cases with a release year within one of Criterion's.
func pick(title string, year int, cands []identify.Candidate) *identify.Candidate {
	want := normalize(title)
	near := func(c identify.Candidate) bool {
		return c.Year != nil && *c.Year >= year-1 && *c.Year <= year+1
	}
	for i, c := range cands {
		if near(c) && (normalize(c.Title) == want || normalize(c.OriginalTitle) == want) {
			return &cands[i]
		}
	}
	for i, c := range cands {
		if !near(c) {
			continue
		}
		for _, t := range []string{normalize(c.Title), normalize(c.OriginalTitle)} {
			// Short titles ("M", "Ran") would be contained in too much.
			if len(t) >= 5 && len(want) >= 5 && (strings.Contains(t, want) || strings.Contains(want, t)) {
				return &cands[i]
			}
		}
	}
	return nil
}

// normalize lowercases a title and drops accents, punctuation, a leading
// article and spacing, so "Dr. Strangelove, or: How…" equals "Dr.
// Strangelove or How…" and "André" equals "Andre".
func normalize(s string) string {
	s = strings.ToLower(strings.ReplaceAll(s, "&", " and "))
	s = norm.NFD.String(s)
	// After NFD, accents are separate marks, which are neither letters nor digits.
	words := strings.FieldsFunc(s, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
	if len(words) > 1 && (words[0] == "the" || words[0] == "a" || words[0] == "an") {
		words = words[1:]
	}
	return strings.Join(words, "")
}
