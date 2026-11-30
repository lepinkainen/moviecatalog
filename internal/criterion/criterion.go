// Package criterion holds the Criterion Collection's release list, so the
// catalogue can point out titles that have a Criterion edition.
//
// The list comes from https://www.criterion.com/shop/browse/list. The site is
// behind a Cloudflare challenge that plain HTTP clients cannot pass, so the
// page is saved from a browser and imported with "moviecatalog criterion"
// (package importer), which matches each film to a TMDB id and rewrites
// criterion.json. The JSON is committed and embedded in the binary.
//
// This package only holds the data, so the database layer can use it.
package criterion

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"sync"
)

// Kinds of release on the list.
const (
	KindFilm   = "film"
	KindBoxset = "boxset"
)

// Release is one row of the Criterion list.
type Release struct {
	Kind      string   `json:"kind"`
	Spine     *int     `json:"spine"` // nil for releases without a spine number
	Title     string   `json:"title"`
	Director  string   `json:"director,omitempty"`
	Countries []string `json:"countries,omitempty"`
	Year      *int     `json:"year"`
	URL       string   `json:"url"`
	// TMDBID is the matching TMDB movie, nil for box sets and for films the
	// import could not match.
	TMDBID *int64 `json:"tmdb_id"`
}

// List is the content of criterion.json.
type List struct {
	Source   string    `json:"source"`
	Releases []Release `json:"releases"`
}

// SourceURL is the page the list is imported from.
const SourceURL = "https://www.criterion.com/shop/browse/list"

//go:embed criterion.json
var listJSON []byte

// Edition is a Criterion release of a movie, as shown in hints.
type Edition struct {
	Spine *int   `json:"spine"`
	URL   string `json:"url"`
}

var (
	loadOnce sync.Once
	byTMDB   map[int64][]Edition
)

// Editions returns the Criterion releases of a TMDB movie, usually one, and
// never nil, so JSON gets a list.
func Editions(tmdbID int64) []Edition {
	loadOnce.Do(func() {
		var l List
		if err := json.Unmarshal(listJSON, &l); err != nil {
			// The file is committed and checked by tests.
			panic(fmt.Sprintf("criterion.json: %v", err))
		}
		byTMDB = make(map[int64][]Edition)
		for _, r := range l.Releases {
			if r.TMDBID != nil {
				byTMDB[*r.TMDBID] = append(byTMDB[*r.TMDBID], Edition{Spine: r.Spine, URL: r.URL})
			}
		}
	})
	if e := byTMDB[tmdbID]; e != nil {
		return e
	}
	return []Edition{}
}
