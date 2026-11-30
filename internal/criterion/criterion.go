// Package criterion holds the Criterion Collection's release list, so the
// catalogue can point out titles that have a Criterion edition.
//
// The list comes from https://www.criterion.com/shop/browse/list. The site is
// behind a Cloudflare challenge that plain HTTP clients cannot pass, so the
// page is saved from a browser and imported with "moviecatalog criterion",
// which matches each film to a TMDB id and rewrites criterion.json. The JSON
// is committed and embedded in the binary.
package criterion

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"strings"
	"sync"

	"golang.org/x/net/html"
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

// Parse reads the saved list page and returns its rows in page order.
func Parse(r io.Reader) ([]Release, error) {
	doc, err := html.Parse(r)
	if err != nil {
		return nil, err
	}
	var releases []Release
	var rowErr error
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if rowErr != nil {
			return
		}
		if n.Type == html.ElementNode && n.Data == "tr" && hasClass(n, "gridFilm") {
			rel, err := parseRow(n)
			if err != nil {
				rowErr = err
				return
			}
			releases = append(releases, rel)
			return
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(doc)
	if rowErr != nil {
		return nil, rowErr
	}
	if len(releases) == 0 {
		return nil, fmt.Errorf("no releases found: is this the saved page of %s?", SourceURL)
	}
	return releases, nil
}

func parseRow(tr *html.Node) (Release, error) {
	rel := Release{URL: attr(tr, "data-href")}
	switch {
	case strings.Contains(rel.URL, "/films/"):
		rel.Kind = KindFilm
	case strings.Contains(rel.URL, "/boxsets/"):
		rel.Kind = KindBoxset
	default:
		return rel, fmt.Errorf("row with unknown link %q", rel.URL)
	}
	for td := tr.FirstChild; td != nil; td = td.NextSibling {
		if td.Type != html.ElementNode || td.Data != "td" {
			continue
		}
		text := cellText(td)
		switch {
		case hasClass(td, "g-spine"):
			if text != "" {
				n, err := strconv.Atoi(text)
				if err != nil {
					return rel, fmt.Errorf("%s: spine %q: %w", rel.URL, text, err)
				}
				rel.Spine = &n
			}
		case hasClass(td, "g-title"):
			rel.Title = text
		case hasClass(td, "g-director"):
			rel.Director = text
		case hasClass(td, "g-country"):
			for _, c := range strings.Split(text, ",") {
				if c = strings.TrimSpace(c); c != "" {
					rel.Countries = append(rel.Countries, c)
				}
			}
		case hasClass(td, "g-year"):
			if text != "" {
				n, err := strconv.Atoi(text)
				if err != nil {
					return rel, fmt.Errorf("%s: year %q: %w", rel.URL, text, err)
				}
				rel.Year = &n
			}
		}
	}
	if rel.Title == "" {
		return rel, fmt.Errorf("%s: row without a title", rel.URL)
	}
	return rel, nil
}

// cellText returns a cell's text with whitespace (including &nbsp;, which
// empty box set cells hold) collapsed.
func cellText(n *html.Node) string {
	var b strings.Builder
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.TextNode {
			b.WriteString(n.Data)
			b.WriteByte(' ')
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(n)
	return strings.Join(strings.Fields(strings.ReplaceAll(b.String(), " ", " ")), " ")
}

func attr(n *html.Node, key string) string {
	for _, a := range n.Attr {
		if a.Key == key {
			return a.Val
		}
	}
	return ""
}

func hasClass(n *html.Node, class string) bool {
	for _, c := range strings.Fields(attr(n, "class")) {
		if c == class {
			return true
		}
	}
	return false
}

//go:embed criterion.json
var listJSON []byte

var (
	loadOnce sync.Once
	byTMDB   map[int64][]Release
)

// ByTMDB returns the Criterion releases of a TMDB movie, usually one.
func ByTMDB(id int64) []Release {
	loadOnce.Do(func() {
		var l List
		if err := json.Unmarshal(listJSON, &l); err != nil {
			// The file is committed and checked by tests.
			panic(fmt.Sprintf("criterion.json: %v", err))
		}
		byTMDB = make(map[int64][]Release)
		for _, r := range l.Releases {
			if r.TMDBID != nil {
				byTMDB[*r.TMDBID] = append(byTMDB[*r.TMDBID], r)
			}
		}
	})
	return byTMDB[id]
}
